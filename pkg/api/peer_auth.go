package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
)

const (
	peerHopHeader              = "X-APEXLoad-Peer-Hop"
	peerTimestampHeader        = "X-APEXLoad-Peer-Timestamp"
	peerKeyIDHeader            = "X-APEXLoad-Peer-Key-ID"
	peerSourceControllerHeader = "X-APEXLoad-Peer-Source-Controller"
	peerOrigRemoteAddrHeader   = "X-APEXLoad-Peer-Orig-Remote-Addr"
	peerOrigProtoHeader        = "X-APEXLoad-Peer-Orig-Proto"
	peerSignatureHeader        = "X-APEXLoad-Peer-Signature"

	peerHeaderPrefix       = "x-apexload-peer-"
	peerClockSkewTolerance = 60 * time.Second
	peerKeyReloadThrottle  = time.Second
	peerKeyIDActive        = "active"
	peerKeyIDPrevious      = "previous"
)

type verifiedPeerContextKey struct{}
type peerVerifyCheckedContextKey struct{}

// verifiedPeerInfo records the authenticated 1-hop peer envelope attached by
// an upstream controller instance.
type verifiedPeerInfo struct {
	SourceController string
	OrigRemoteAddr   string
	OrigProto        string
}

func verifiedPeerFromContext(ctx context.Context) (verifiedPeerInfo, bool) {
	if ctx == nil {
		return verifiedPeerInfo{}, false
	}
	info, ok := ctx.Value(verifiedPeerContextKey{}).(verifiedPeerInfo)
	return info, ok && info.SourceController != ""
}

// requestDirectOrPeerTLS reports whether the client connection terminated TLS at
// this controller or at a verified hop-0 peer controller.
func requestDirectOrPeerTLS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if peer, ok := verifiedPeerFromContext(r.Context()); ok {
		return peer.OrigProto == "https"
	}
	return false
}

// requestOriginalProto captures the transport scheme at hop == 0 before peer
// forwarding replaces r.URL/TLS on the internal hop.
func requestOriginalProto(r *http.Request) string {
	if r == nil {
		return "http"
	}
	if r.TLS != nil || (r.URL != nil && strings.EqualFold(r.URL.Scheme, "https")) {
		return "https"
	}
	return "http"
}

// requestOriginalRemoteAddr extracts the client/proxy host IP at hop == 0 for
// peer envelope propagation.
func requestOriginalRemoteAddr(r *http.Request) string {
	if ip := requestSourceIP(r); ip != nil {
		return ip.String()
	}
	if r == nil {
		return ""
	}
	remote := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = strings.TrimSpace(host)
	}
	return remote
}

type peerKeyRingStore struct {
	path           string
	mu             sync.Mutex
	ring           config.PeerKeyRing
	hasRing        bool
	lastCheck      time.Time
	lastForceCheck time.Time
	lastModTime    time.Time
	lastSize       int64
}

func newPeerKeyRingStore(path string) *peerKeyRingStore {
	return &peerKeyRingStore{path: strings.TrimSpace(path)}
}

func (p *peerKeyRingStore) currentRing() (config.PeerKeyRing, error) {
	if p == nil || p.path == "" {
		return config.PeerKeyRing{}, fmt.Errorf("peer key file is not configured")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasRing && time.Since(p.lastCheck) < peerKeyReloadThrottle {
		return p.ring, nil
	}
	return p.reloadLocked(false)
}

func (p *peerKeyRingStore) forceReload() (config.PeerKeyRing, bool) {
	if p == nil || p.path == "" {
		return config.PeerKeyRing{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasRing && time.Since(p.lastForceCheck) < peerKeyReloadThrottle {
		return p.ring, true
	}
	p.lastForceCheck = time.Now()
	ring, err := p.reloadLocked(true)
	return ring, err == nil
}

func (p *peerKeyRingStore) reloadLocked(force bool) (config.PeerKeyRing, error) {
	now := time.Now()
	p.lastCheck = now
	info, err := os.Stat(p.path)
	if err != nil {
		if p.hasRing {
			return p.ring, nil
		}
		return config.PeerKeyRing{}, err
	}
	if !force && p.hasRing && info.ModTime().Equal(p.lastModTime) && info.Size() == p.lastSize {
		return p.ring, nil
	}
	ring, err := config.ReadPeerKeyRingFile(p.path)
	if err != nil {
		if p.hasRing {
			// Preserve last good key ring across transient atomic-rename races.
			return p.ring, nil
		}
		return config.PeerKeyRing{}, err
	}
	p.ring = ring
	p.hasRing = true
	p.lastModTime = info.ModTime()
	p.lastSize = info.Size()
	return p.ring, nil
}

func urlPathAndQuery(u *url.URL) string {
	if u == nil {
		return "/"
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		return path + "?" + u.RawQuery
	}
	return path
}

func appendLenPrefixed(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
	b.WriteByte('\n')
}

func peerCanonicalMessage(method, pathAndQuery, hop, timestamp, keyID, sourceController, origRemoteAddr, origProto string) string {
	var b strings.Builder
	b.Grow(128 + len(pathAndQuery))
	b.WriteString("apexload-peer-v1\n")
	appendLenPrefixed(&b, method)
	appendLenPrefixed(&b, pathAndQuery)
	appendLenPrefixed(&b, hop)
	appendLenPrefixed(&b, timestamp)
	appendLenPrefixed(&b, keyID)
	appendLenPrefixed(&b, sourceController)
	appendLenPrefixed(&b, origRemoteAddr)
	appendLenPrefixed(&b, origProto)
	return b.String()
}

func signPeerCanonicalMessage(key []byte, message string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyPeerCanonicalSignature(key []byte, message, signatureHex string) bool {
	if len(key) == 0 || signatureHex == "" {
		return false
	}
	decoded, err := hex.DecodeString(strings.TrimSpace(signatureHex))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(message))
	expected := mac.Sum(nil)
	return hmac.Equal(decoded, expected)
}

func peerKeyForID(ring config.PeerKeyRing, keyID string) []byte {
	switch keyID {
	case peerKeyIDActive:
		return ring.Active
	case peerKeyIDPrevious:
		return ring.Previous
	default:
		return nil
	}
}

func verifyPeerSignatureWithRing(ring config.PeerKeyRing, keyID, canonical, signatureHex string) bool {
	if verifyPeerCanonicalSignature(peerKeyForID(ring, keyID), canonical, signatureHex) {
		return true
	}
	// An unrotated peer always stamps X-APEXLoad-Peer-Key-ID=active while signing
	// with its active key, which becomes ring.Previous on receivers that rotated first.
	if keyID == peerKeyIDActive && len(ring.Previous) > 0 {
		return verifyPeerCanonicalSignature(ring.Previous, canonical, signatureHex)
	}
	return false
}

func (s *Server) signPeerRequest(req *http.Request, origRemoteAddr, origProto string, now time.Time) error {
	if s == nil || s.peerKeyRing == nil {
		return fmt.Errorf("peer key ring unavailable")
	}
	ring, err := s.peerKeyRing.currentRing()
	if err != nil || len(ring.Active) == 0 {
		return fmt.Errorf("active peer key unavailable: %w", err)
	}
	return s.signPeerRequestWithActiveKey(req, ring.Active, origRemoteAddr, origProto, now)
}

func (s *Server) signPeerRequestWithActiveKey(req *http.Request, activeKey []byte, origRemoteAddr, origProto string, now time.Time) error {
	if req == nil || len(activeKey) == 0 {
		return fmt.Errorf("invalid peer request or active key")
	}
	controllerID := ""
	if s != nil {
		controllerID = s.controllerID
	}
	if origProto != "http" && origProto != "https" {
		origProto = "http"
	}
	origRemoteAddr = strings.TrimSpace(origRemoteAddr)
	ts := strconv.FormatInt(now.UTC().Unix(), 10)
	hop := "1"
	keyID := peerKeyIDActive
	msg := peerCanonicalMessage(req.Method, urlPathAndQuery(req.URL), hop, ts, keyID, controllerID, origRemoteAddr, origProto)
	sig := signPeerCanonicalMessage(activeKey, msg)

	req.Header.Set(peerHopHeader, hop)
	req.Header.Set(peerTimestampHeader, ts)
	req.Header.Set(peerKeyIDHeader, keyID)
	req.Header.Set(peerSourceControllerHeader, controllerID)
	req.Header.Set(peerOrigRemoteAddrHeader, origRemoteAddr)
	req.Header.Set(peerOrigProtoHeader, origProto)
	req.Header.Set(peerSignatureHeader, sig)
	return nil
}

func stripAndExtractPeerEnvelope(r *http.Request) (sawAny bool, hop, ts, keyID, sourceController, origRemoteAddr, origProto, sig string) {
	if r == nil || r.Header == nil {
		return false, "", "", "", "", "", "", ""
	}
	hop = strings.TrimSpace(r.Header.Get(peerHopHeader))
	ts = strings.TrimSpace(r.Header.Get(peerTimestampHeader))
	keyID = strings.TrimSpace(r.Header.Get(peerKeyIDHeader))
	sourceController = strings.TrimSpace(r.Header.Get(peerSourceControllerHeader))
	origRemoteAddr = strings.TrimSpace(r.Header.Get(peerOrigRemoteAddrHeader))
	origProto = strings.TrimSpace(r.Header.Get(peerOrigProtoHeader))
	sig = strings.TrimSpace(r.Header.Get(peerSignatureHeader))

	// Strip all X-APEXLoad-Peer-* headers and any Connection tokens trying to
	// smuggle them as hop-by-hop headers.
	for name := range r.Header {
		if strings.HasPrefix(strings.ToLower(name), peerHeaderPrefix) {
			sawAny = true
			delete(r.Header, name)
		}
	}
	if connValues := r.Header.Values("Connection"); len(connValues) > 0 {
		kept := make([]string, 0, len(connValues))
		modified := false
		for _, raw := range connValues {
			parts := strings.Split(raw, ",")
			outParts := make([]string, 0, len(parts))
			for _, part := range parts {
				token := strings.TrimSpace(part)
				if token == "" {
					continue
				}
				if strings.HasPrefix(strings.ToLower(token), peerHeaderPrefix) {
					sawAny = true
					modified = true
					continue
				}
				outParts = append(outParts, token)
			}
			if len(outParts) > 0 {
				kept = append(kept, strings.Join(outParts, ", "))
			}
		}
		if modified {
			if len(kept) == 0 {
				r.Header.Del("Connection")
			} else {
				r.Header["Connection"] = kept
			}
		}
	}
	return sawAny, hop, ts, keyID, sourceController, origRemoteAddr, origProto, sig
}

func writePeerAuthFailure(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{
		"error": "invalid peer request signature",
		"code":  "invalid_peer_signature",
	})
}

func (s *Server) ensurePeerVerified(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if r == nil {
		return nil, false
	}
	if checked, ok := r.Context().Value(peerVerifyCheckedContextKey{}).(bool); ok && checked {
		return r, true
	}
	sawAny, hop, tsStr, keyID, sourceController, origRemoteAddr, origProto, sig := stripAndExtractPeerEnvelope(r)
	if !sawAny {
		return r.WithContext(context.WithValue(r.Context(), peerVerifyCheckedContextKey{}, true)), true
	}
	if s == nil || !s.scaleOutEnabled || s.peerKeyRing == nil {
		writePeerAuthFailure(w)
		return r, false
	}
	if hop != "1" || (keyID != peerKeyIDActive && keyID != peerKeyIDPrevious) ||
		sourceController == "" || sourceController == s.controllerID ||
		(origProto != "http" && origProto != "https") || origRemoteAddr == "" || sig == "" {
		writePeerAuthFailure(w)
		return r, false
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		writePeerAuthFailure(w)
		return r, false
	}
	skew := time.Since(time.Unix(tsUnix, 0).UTC())
	if skew < -peerClockSkewTolerance || skew > peerClockSkewTolerance {
		writePeerAuthFailure(w)
		return r, false
	}
	canonical := peerCanonicalMessage(r.Method, urlPathAndQuery(r.URL), hop, tsStr, keyID, sourceController, origRemoteAddr, origProto)
	ring, ringErr := s.peerKeyRing.currentRing()
	verified := ringErr == nil && verifyPeerSignatureWithRing(ring, keyID, canonical, sig)
	if !verified {
		if reloaded, ok := s.peerKeyRing.forceReload(); ok {
			verified = verifyPeerSignatureWithRing(reloaded, keyID, canonical, sig)
		}
	}
	if !verified {
		writePeerAuthFailure(w)
		return r, false
	}
	ctx := context.WithValue(r.Context(), peerVerifyCheckedContextKey{}, true)
	ctx = context.WithValue(ctx, verifiedPeerContextKey{}, verifiedPeerInfo{
		SourceController: sourceController,
		OrigRemoteAddr:   origRemoteAddr,
		OrigProto:        origProto,
	})
	return r.WithContext(ctx), true
}

func (s *Server) peerVerifyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifiedReq, ok := s.ensurePeerVerified(w, r)
		if !ok {
			return
		}
		next.ServeHTTP(w, verifiedReq)
		if verifiedReq != r && r.Pattern == "" && verifiedReq.Pattern != "" {
			r.Pattern = verifiedReq.Pattern
		}
	})
}

func (s *Server) withPeerEnvelope(next http.Handler) http.Handler {
	return s.peerVerifyMiddleware(next)
}
