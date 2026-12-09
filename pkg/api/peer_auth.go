package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"sort"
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
	peerNonceHeader            = "X-APEXLoad-Peer-Nonce"
	peerBodySHA256Header       = "X-APEXLoad-Peer-Body-SHA256"
	peerSignatureHeader        = "X-APEXLoad-Peer-Signature"

	peerHeaderPrefix       = "x-apexload-peer-"
	peerClockSkewTolerance = 60 * time.Second
	peerKeyReloadThrottle  = time.Second
	peerKeyIDActive        = "active"
	peerKeyIDPrevious      = "previous"
	maxPeerNonceCacheSize  = 8192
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
	if peer, ok := verifiedPeerFromContext(r.Context()); ok {
		return peer.OrigProto == "https"
	}
	return r.TLS != nil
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
	lastFileInfo   os.FileInfo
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
	info, statErr := os.Stat(p.path)
	unchangedOnDisk := statErr == nil && p.hasRing && p.lastFileInfo != nil &&
		os.SameFile(info, p.lastFileInfo) && info.ModTime().Equal(p.lastModTime) && info.Size() == p.lastSize
	if unchangedOnDisk && time.Since(p.lastForceCheck) < peerKeyReloadThrottle {
		return p.ring, true
	}
	if unchangedOnDisk {
		p.lastForceCheck = time.Now()
	}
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
	if !force && p.hasRing && p.lastFileInfo != nil && os.SameFile(info, p.lastFileInfo) && info.ModTime().Equal(p.lastModTime) && info.Size() == p.lastSize {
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
	p.lastFileInfo = info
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

var peerForwardedSignedHeaders = []string{
	"Authorization",
	"Cookie",
	"X-APEXLoad-API-Key",
	"X-Auth-Request-User",
	"X-Auth-Request-Name",
	"X-Auth-Request-Email",
	"X-Auth-Request-Groups",
	"X-APEXLoad-Roles",
	"X-APEXLoad-Project-Roles",
	"X-APEXLoad-Domain-Roles",
	"X-APEXLoad-Application-Repository-Roles",
	"X-APEXLoad-Proxy-Secret",
	"X-Forwarded-For",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"Forwarded",
}

func (s *Server) effectivePeerForwardedSignedHeaders() []string {
	if s == nil || s.runner == nil {
		return peerForwardedSignedHeaders
	}
	auth := s.authSettingsForPeerSigning()
	seen := make(map[string]struct{}, len(peerForwardedSignedHeaders)+8)
	for _, h := range peerForwardedSignedHeaders {
		seen[textproto.CanonicalMIMEHeaderKey(h)] = struct{}{}
	}
	var extras []string
	for _, raw := range []string{
		auth.UserHeader,
		auth.NameHeader,
		auth.EmailHeader,
		auth.RolesHeader,
		auth.ProjectRolesHeader,
		auth.DomainRolesHeader,
		auth.RepositoryRolesHeader,
	} {
		h := strings.TrimSpace(raw)
		if h == "" {
			continue
		}
		canon := textproto.CanonicalMIMEHeaderKey(h)
		if _, exists := seen[canon]; exists {
			continue
		}
		seen[canon] = struct{}{}
		extras = append(extras, canon)
	}
	if len(extras) == 0 {
		return peerForwardedSignedHeaders
	}
	sort.Strings(extras)
	out := make([]string, 0, len(peerForwardedSignedHeaders)+len(extras))
	out = append(out, peerForwardedSignedHeaders...)
	out = append(out, extras...)
	return out
}

func peerRequestHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	if h := strings.TrimSpace(r.Host); h != "" {
		return h
	}
	if r.URL != nil {
		return strings.TrimSpace(r.URL.Host)
	}
	return ""
}

func peerForwardedHeadersDigest(h http.Header) string {
	return peerForwardedHeadersDigestForHeaders(h, peerForwardedSignedHeaders)
}

func peerForwardedHeadersDigestForHeaders(h http.Header, headers []string) string {
	var b strings.Builder
	for _, name := range headers {
		appendLenPrefixed(&b, name)
		if h == nil {
			appendLenPrefixed(&b, "")
			continue
		}
		vals := h.Values(name)
		appendLenPrefixed(&b, strings.Join(vals, "\x00"))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func isInternalPeerCommandRequest(r *http.Request) bool {
	return r != nil && r.URL != nil && strings.HasPrefix(r.URL.Path, "/internal/v1/commands/")
}

func generatePeerNonce() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return strconv.FormatInt(time.Now().UTC().UnixNano(), 16)
}

func computePeerBodySHA256AndRewind(r *http.Request) (string, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:]), nil
	}
	maxBody := int64(internalCommandMaxBodyBytes)
	if r.URL != nil && strings.HasPrefix(r.URL.Path, "/internal/v1/commands/") {
		cmd := strings.TrimPrefix(r.URL.Path, "/internal/v1/commands/")
		maxBody = internalPeerCommandMaxBodyBytes(cmd)
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	_ = r.Body.Close()
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > maxBody {
		return "", fmt.Errorf("internal command body exceeds %d bytes", maxBody)
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	r.ContentLength = int64(len(raw))
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func peerCanonicalMessage(method, pathAndQuery, host, hop, timestamp, keyID, sourceController, origRemoteAddr, origProto, nonce, bodySHA256, headersDigest string) string {
	var b strings.Builder
	b.Grow(256 + len(pathAndQuery) + len(host))
	b.WriteString("apexload-peer-v2\n")
	appendLenPrefixed(&b, method)
	appendLenPrefixed(&b, pathAndQuery)
	appendLenPrefixed(&b, host)
	appendLenPrefixed(&b, hop)
	appendLenPrefixed(&b, timestamp)
	appendLenPrefixed(&b, keyID)
	appendLenPrefixed(&b, sourceController)
	appendLenPrefixed(&b, origRemoteAddr)
	appendLenPrefixed(&b, origProto)
	appendLenPrefixed(&b, nonce)
	appendLenPrefixed(&b, bodySHA256)
	appendLenPrefixed(&b, headersDigest)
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
	return s.signPeerRequestWithKey(req, activeKey, peerKeyIDActive, origRemoteAddr, origProto, now)
}

func (s *Server) signPeerRequestWithKey(req *http.Request, key []byte, keyID, origRemoteAddr, origProto string, now time.Time) error {
	if req == nil || len(key) == 0 {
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
	if keyID == "" {
		keyID = peerKeyIDActive
	}
	nonce := generatePeerNonce()
	isCommand := isInternalPeerCommandRequest(req)
	bodySHA256 := ""
	if isCommand {
		var err error
		bodySHA256, err = computePeerBodySHA256AndRewind(req)
		if err != nil {
			return err
		}
	}
	signedHeaders := peerForwardedSignedHeaders
	if !isCommand {
		signedHeaders = s.effectivePeerForwardedSignedHeaders()
	}
	headersDigest := peerForwardedHeadersDigestForHeaders(req.Header, signedHeaders)
	msg := peerCanonicalMessage(req.Method, urlPathAndQuery(req.URL), peerRequestHost(req), hop, ts, keyID, controllerID, origRemoteAddr, origProto, nonce, bodySHA256, headersDigest)
	sig := signPeerCanonicalMessage(key, msg)

	req.Header.Set(peerHopHeader, hop)
	req.Header.Set(peerTimestampHeader, ts)
	req.Header.Set(peerKeyIDHeader, keyID)
	req.Header.Set(peerSourceControllerHeader, controllerID)
	req.Header.Set(peerOrigRemoteAddrHeader, origRemoteAddr)
	req.Header.Set(peerOrigProtoHeader, origProto)
	req.Header.Set(peerNonceHeader, nonce)
	if bodySHA256 != "" {
		req.Header.Set(peerBodySHA256Header, bodySHA256)
	} else {
		req.Header.Del(peerBodySHA256Header)
	}
	req.Header.Set(peerSignatureHeader, sig)
	return nil
}

func stripAndExtractPeerEnvelope(r *http.Request) (sawAny bool, hop, ts, keyID, sourceController, origRemoteAddr, origProto, nonce, bodySHA256, sig string) {
	if r == nil || r.Header == nil {
		return false, "", "", "", "", "", "", "", "", ""
	}
	hop = strings.TrimSpace(r.Header.Get(peerHopHeader))
	ts = strings.TrimSpace(r.Header.Get(peerTimestampHeader))
	keyID = strings.TrimSpace(r.Header.Get(peerKeyIDHeader))
	sourceController = strings.TrimSpace(r.Header.Get(peerSourceControllerHeader))
	origRemoteAddr = strings.TrimSpace(r.Header.Get(peerOrigRemoteAddrHeader))
	origProto = strings.TrimSpace(r.Header.Get(peerOrigProtoHeader))
	nonce = strings.TrimSpace(r.Header.Get(peerNonceHeader))
	bodySHA256 = strings.TrimSpace(r.Header.Get(peerBodySHA256Header))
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
	return sawAny, hop, ts, keyID, sourceController, origRemoteAddr, origProto, nonce, bodySHA256, sig
}

func (s *Server) checkAndRecordPeerCommandNonce(keyID, nonce string, now time.Time) bool {
	if s == nil || nonce == "" {
		return false
	}
	cacheKey := keyID + ":" + nonce
	s.peerNonceMu.Lock()
	defer s.peerNonceMu.Unlock()
	if s.peerSeenNonces == nil {
		s.peerSeenNonces = make(map[string]time.Time)
	}
	for k, exp := range s.peerSeenNonces {
		if !now.Before(exp) {
			delete(s.peerSeenNonces, k)
		}
	}
	if _, exists := s.peerSeenNonces[cacheKey]; exists {
		return false
	}
	if len(s.peerSeenNonces) >= maxPeerNonceCacheSize {
		for k := range s.peerSeenNonces {
			delete(s.peerSeenNonces, k)
			if len(s.peerSeenNonces) < maxPeerNonceCacheSize/2 {
				break
			}
		}
	}
	s.peerSeenNonces[cacheKey] = now.Add(2 * peerClockSkewTolerance)
	return true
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
	sawAny, hop, tsStr, keyID, sourceController, origRemoteAddr, origProto, nonce, bodySHA256, sig := stripAndExtractPeerEnvelope(r)
	if !sawAny {
		return r.WithContext(context.WithValue(r.Context(), peerVerifyCheckedContextKey{}, true)), true
	}
	if s == nil || !s.scaleOutEnabled {
		// With scale-out disabled, strip any spoofed X-APEXLoad-Peer-* headers
		// without changing normal API error behavior; internal commands still fail closed.
		if isInternalPeerCommandRequest(r) {
			writePeerAuthFailure(w)
			return r, false
		}
		return r.WithContext(context.WithValue(r.Context(), peerVerifyCheckedContextKey{}, true)), true
	}
	if s.peerKeyRing == nil {
		writePeerAuthFailure(w)
		return r, false
	}
	if hop != "1" || (keyID != peerKeyIDActive && keyID != peerKeyIDPrevious) ||
		sourceController == "" || sourceController == s.controllerID ||
		(origProto != "http" && origProto != "https") || origRemoteAddr == "" || nonce == "" || sig == "" {
		writePeerAuthFailure(w)
		return r, false
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		writePeerAuthFailure(w)
		return r, false
	}
	now := time.Now().UTC()
	skew := now.Sub(time.Unix(tsUnix, 0).UTC())
	if skew < -peerClockSkewTolerance || skew > peerClockSkewTolerance {
		writePeerAuthFailure(w)
		return r, false
	}
	isCommand := isInternalPeerCommandRequest(r)
	if isCommand {
		actualBodySHA, bodyErr := computePeerBodySHA256AndRewind(r)
		if bodyErr != nil || bodySHA256 == "" || actualBodySHA != bodySHA256 {
			writePeerAuthFailure(w)
			return r, false
		}
	}
	signedHeaders := peerForwardedSignedHeaders
	if !isCommand {
		signedHeaders = s.effectivePeerForwardedSignedHeaders()
	}
	headersDigest := peerForwardedHeadersDigestForHeaders(r.Header, signedHeaders)
	canonical := peerCanonicalMessage(r.Method, urlPathAndQuery(r.URL), peerRequestHost(r), hop, tsStr, keyID, sourceController, origRemoteAddr, origProto, nonce, bodySHA256, headersDigest)
	ring, ringErr := s.peerKeyRing.currentRing()
	verified := ringErr == nil && verifyPeerSignatureWithRing(ring, keyID, canonical, sig)
	if !verified {
		if reloaded, ok := s.peerKeyRing.forceReload(); ok {
			ring = reloaded
			verified = verifyPeerSignatureWithRing(ring, keyID, canonical, sig)
		}
	}
	if !verified && !isCommand && s.runner != nil {
		s.runner.refreshSystemSettingsFromStore(true)
		refreshedHeaders := s.effectivePeerForwardedSignedHeaders()
		refreshedDigest := peerForwardedHeadersDigestForHeaders(r.Header, refreshedHeaders)
		if refreshedDigest != headersDigest {
			canonical = peerCanonicalMessage(r.Method, urlPathAndQuery(r.URL), peerRequestHost(r), hop, tsStr, keyID, sourceController, origRemoteAddr, origProto, nonce, bodySHA256, refreshedDigest)
			verified = verifyPeerSignatureWithRing(ring, keyID, canonical, sig)
		}
	}
	if !verified {
		writePeerAuthFailure(w)
		return r, false
	}
	if isCommand && !s.checkAndRecordPeerCommandNonce(keyID, nonce, now) {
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
