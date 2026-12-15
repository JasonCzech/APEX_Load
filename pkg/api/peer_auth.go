package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	peerTargetControllerHeader = "X-APEXLoad-Peer-Target-Controller"
	peerSenderRoleHeader       = "X-APEXLoad-Peer-Sender-Role"
	peerSenderSlotHeader       = "X-APEXLoad-Peer-Sender-Slot"
	peerSenderGenerationHeader = "X-APEXLoad-Peer-Sender-Generation"
	peerSenderOwnerHeader      = "X-APEXLoad-Peer-Sender-Owner"
	peerOrigRemoteAddrHeader   = "X-APEXLoad-Peer-Orig-Remote-Addr"
	peerOrigProtoHeader        = "X-APEXLoad-Peer-Orig-Proto"
	peerNonceHeader            = "X-APEXLoad-Peer-Nonce"
	peerBodySHA256Header       = "X-APEXLoad-Peer-Body-SHA256"
	peerSignatureHeader        = "X-APEXLoad-Peer-Signature"

	peerAuthFailedHeader         = "X-APEXLoad-Peer-Auth-Failed"
	peerResponseControllerHeader = "X-APEXLoad-Peer-Responder-Controller"
	peerResponseSignatureHeader  = "X-APEXLoad-Peer-Response-Signature"
	// peerResponseKeyIDHeader echoes the request's key id: the responder signs
	// with the exact key that verified the request, which is the key the
	// sender signed with, so the sender verifies with that key and not with
	// whatever its own ring calls active (SO-59).
	peerResponseKeyIDHeader = "X-APEXLoad-Peer-Response-Key-ID"

	peerHeaderPrefix       = "x-apexload-peer-"
	peerClockSkewTolerance = 60 * time.Second
	peerKeyReloadThrottle  = time.Second
	peerKeyIDActive        = "active"
	peerKeyIDPrevious      = "previous"
	// maxPeerNonceCacheSize bounds the replay cache. An entry lives only as
	// long as its timestamp is acceptable (peerClockSkewTolerance past the
	// signed time), so this admits about 2,000 verified peer requests per
	// second per controller. Only HMAC-verified requests reach the cache, and
	// when it is full new requests are refused rather than evicting a nonce
	// that could still be replayed (SO-34).
	maxPeerNonceCacheSize  = 1 << 17
	peerNonceSweepInterval = time.Second
)

type verifiedPeerContextKey struct{}
type peerVerifyCheckedContextKey struct{}

// verifiedPeerInfo records the authenticated 1-hop peer envelope attached by
// an upstream controller instance.
type verifiedPeerInfo struct {
	SourceController string
	TargetController string
	SenderRole       string
	SenderSlot       int
	HasSenderSlot    bool
	SenderGeneration uint64
	// SenderOwner is the sender's full execution lease owner token, signed in
	// the envelope; empty when the sender holds no lease term.
	SenderOwner    string
	OrigRemoteAddr string
	OrigProto      string
	Nonce          string
	// KeyID is the request's key id; verifyingKey is the exact key that
	// verified the request and signs the response.
	KeyID        string
	verifyingKey []byte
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
		if errors.Is(err, os.ErrNotExist) {
			p.ring = config.PeerKeyRing{}
			p.hasRing = false
			p.lastFileInfo = nil
			p.lastModTime = time.Time{}
			p.lastSize = 0
			return config.PeerKeyRing{}, err
		}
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
		if info.Size() == 0 || errors.Is(err, config.ErrPeerKeyRingRevoked) {
			p.ring = config.PeerKeyRing{}
			p.hasRing = false
			p.lastFileInfo = recordFileIdentity(info)
			p.lastModTime = info.ModTime()
			p.lastSize = info.Size()
			return config.PeerKeyRing{}, err
		}
		if p.hasRing {
			// Preserve last good key ring across transient atomic-rename races.
			return p.ring, nil
		}
		return config.PeerKeyRing{}, err
	}
	p.ring = ring
	p.hasRing = true
	p.lastFileInfo = recordFileIdentity(info)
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
	return peerForwardedSignedHeadersFor(s.authSettingsForPeerSigning())
}

// effectivePeerForwardedSignedHeadersCached is the receiver's first guess at
// the signed header list: it uses the runner's cached settings, so an
// unverified envelope costs no forced database read. A mismatch is retried
// after a throttled durable refresh (see ensurePeerVerified).
func (s *Server) effectivePeerForwardedSignedHeadersCached() []string {
	if s == nil || s.runner == nil {
		return peerForwardedSignedHeaders
	}
	current := s.authSettingsForRuntime(s.runner.GetSystemSettings().Auth)
	if productionMode() && isAuthBypassMode(current.Mode) {
		return s.effectivePeerForwardedSignedHeaders()
	}
	return peerForwardedSignedHeadersFor(current)
}

func peerForwardedSignedHeadersFor(auth AuthSettings) []string {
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
	maxBody := int64(internalCommandMaxBodyBytes)
	if r != nil && r.URL != nil && strings.HasPrefix(r.URL.Path, "/internal/v1/commands/") {
		cmd := strings.TrimPrefix(r.URL.Path, "/internal/v1/commands/")
		maxBody = internalPeerCommandMaxBodyBytes(cmd)
	} else if r != nil {
		maxBody = defaultMaxRequestBodyBytes
	}
	return computePeerBodySHA256AndRewindWithLimit(r, maxBody)
}

func computePeerBodySHA256AndRewindWithLimit(r *http.Request, maxBody int64) (string, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:]), nil
	}
	if maxBody <= 0 {
		maxBody = defaultMaxRequestBodyBytes
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	_ = r.Body.Close()
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > maxBody {
		return "", fmt.Errorf("peer request body exceeds %d bytes", maxBody)
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	r.ContentLength = int64(len(raw))
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func computePeerForwardBodySHA256ForSigning(r *http.Request) (string, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:]), nil
	}
	if isWebSocketUpgradeRequest(r) || isMultipartFormDataContentType(r.Header.Get("Content-Type")) {
		return "", nil
	}
	maxBody := defaultMaxRequestBodyBytes
	if r.ContentLength > maxBody {
		return "", nil
	}
	if r.GetBody == nil {
		return "", nil
	}
	rc, err := r.GetBody()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxBody+1))
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > maxBody {
		return "", nil
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func peerCanonicalMessage(method, pathAndQuery, host, hop, timestamp, keyID, sourceController, targetController, senderRole, senderSlot, senderGeneration, senderOwner, origRemoteAddr, origProto, nonce, bodySHA256, headersDigest string) string {
	var b strings.Builder
	b.Grow(384 + len(pathAndQuery) + len(host) + len(senderOwner))
	b.WriteString("apexload-peer-v4\n")
	appendLenPrefixed(&b, method)
	appendLenPrefixed(&b, pathAndQuery)
	appendLenPrefixed(&b, host)
	appendLenPrefixed(&b, hop)
	appendLenPrefixed(&b, timestamp)
	appendLenPrefixed(&b, keyID)
	appendLenPrefixed(&b, sourceController)
	appendLenPrefixed(&b, targetController)
	appendLenPrefixed(&b, senderRole)
	appendLenPrefixed(&b, senderSlot)
	appendLenPrefixed(&b, senderGeneration)
	appendLenPrefixed(&b, senderOwner)
	appendLenPrefixed(&b, origRemoteAddr)
	appendLenPrefixed(&b, origProto)
	appendLenPrefixed(&b, nonce)
	appendLenPrefixed(&b, bodySHA256)
	appendLenPrefixed(&b, headersDigest)
	return b.String()
}

func peerResponseCanonicalMessage(nonce, responderControllerID string, statusCode int) string {
	var b strings.Builder
	b.Grow(96 + len(nonce) + len(responderControllerID))
	b.WriteString("apexload-peer-resp-v1\n")
	appendLenPrefixed(&b, nonce)
	appendLenPrefixed(&b, responderControllerID)
	appendLenPrefixed(&b, strconv.Itoa(statusCode))
	return b.String()
}

func verifyPeerResponseSignatureWithRing(ring config.PeerKeyRing, nonce, expectedControllerID, actualControllerID string, statusCode int, signatureHex string) bool {
	return verifyPeerResponseSignatureWithKeys(nonce, expectedControllerID, actualControllerID, statusCode, signatureHex, ring.Active, ring.Previous)
}

// verifyPeerResponseSignatureWithKeys checks a responder signature against
// each candidate key in order. Senders pass the exact key they signed the
// request with first: a responder signs with the key that verified the
// request, so the pair agrees even while the two controllers' rings are
// mid-rotation and name different keys active (SO-59).
func verifyPeerResponseSignatureWithKeys(nonce, expectedControllerID, actualControllerID string, statusCode int, signatureHex string, keys ...[]byte) bool {
	actualControllerID = strings.TrimSpace(actualControllerID)
	expectedControllerID = strings.TrimSpace(expectedControllerID)
	if nonce == "" || actualControllerID == "" || strings.TrimSpace(signatureHex) == "" {
		return false
	}
	if expectedControllerID != "" && actualControllerID != expectedControllerID {
		return false
	}
	msg := peerResponseCanonicalMessage(nonce, actualControllerID, statusCode)
	for _, key := range keys {
		if verifyPeerCanonicalSignature(key, msg, signatureHex) {
			return true
		}
	}
	return false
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
	return verifyingPeerKeyWithRing(ring, keyID, canonical, signatureHex) != nil
}

// verifyingPeerKeyWithRing returns the exact key that verifies signatureHex,
// or nil. The responder signs its response with that key (SO-59).
func verifyingPeerKeyWithRing(ring config.PeerKeyRing, keyID, canonical, signatureHex string) []byte {
	if key := peerKeyForID(ring, keyID); verifyPeerCanonicalSignature(key, canonical, signatureHex) {
		return key
	}
	// An unrotated peer always stamps X-APEXLoad-Peer-Key-ID=active while signing
	// with its active key, which becomes ring.Previous on receivers that rotated first.
	if keyID == peerKeyIDActive && len(ring.Previous) > 0 && verifyPeerCanonicalSignature(ring.Previous, canonical, signatureHex) {
		return ring.Previous
	}
	return nil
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

// currentPeerSenderEnvelopeFields returns the sender identity the envelope
// signs: role, slot, and, while this controller holds an execution lease term,
// that term's exact generation and full owner token. Receivers compare the
// last two with the lease row for the claimed slot (SO-15).
func (s *Server) currentPeerSenderEnvelopeFields() (role, slotStr, genStr, owner string) {
	if s == nil {
		return "", "", "", ""
	}
	role = s.controllerInstanceRole()
	if s.haExecution && s.leadership != nil {
		if !s.leadership.IsLeader() {
			return role, "", "", ""
		}
		if gen, ownerID, _, valid := s.leadership.executionGeneratorClaim(); valid && gen > 0 {
			slot := s.leadership.slot()
			if s.runner != nil {
				slot = s.runner.runnerExecutionSlot()
			}
			if slot < 0 {
				return role, "", "", ""
			}
			return role, strconv.Itoa(slot), strconv.FormatUint(gen, 10), strings.TrimSpace(ownerID)
		}
		if slot := s.leadership.slot(); slot >= 0 {
			return role, strconv.Itoa(slot), "", ""
		}
		return role, "", "", ""
	}
	slot := 0
	if s.runner != nil {
		slot = s.runner.runnerExecutionSlot()
	}
	if slot < 0 {
		return role, "", "", ""
	}
	return role, strconv.Itoa(slot), "", ""
}

func (s *Server) signPeerRequestWithKey(req *http.Request, key []byte, keyID, origRemoteAddr, origProto string, now time.Time) error {
	if req == nil || len(key) == 0 {
		return fmt.Errorf("invalid peer request or active key")
	}
	controllerID := ""
	if s != nil {
		controllerID = s.controllerID
	}
	targetController := strings.TrimSpace(req.Header.Get(peerTargetControllerHeader))
	if targetController == "" {
		// Every envelope names the controller it is for, so a captured
		// request cannot be replayed against another controller (SO-34).
		return fmt.Errorf("peer request has no target controller")
	}
	senderRole, senderSlot, senderGeneration, senderOwner := s.currentPeerSenderEnvelopeFields()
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
	var (
		bodySHA256 string
		err        error
	)
	if isCommand {
		bodySHA256, err = computePeerBodySHA256AndRewind(req)
	} else {
		bodySHA256, err = computePeerForwardBodySHA256ForSigning(req)
	}
	if err != nil {
		return err
	}
	signedHeaders := peerForwardedSignedHeaders
	if !isCommand {
		signedHeaders = s.effectivePeerForwardedSignedHeaders()
	}
	headersDigest := peerForwardedHeadersDigestForHeaders(req.Header, signedHeaders)
	msg := peerCanonicalMessage(req.Method, urlPathAndQuery(req.URL), peerRequestHost(req), hop, ts, keyID, controllerID, targetController, senderRole, senderSlot, senderGeneration, senderOwner, origRemoteAddr, origProto, nonce, bodySHA256, headersDigest)
	sig := signPeerCanonicalMessage(key, msg)

	req.Header.Set(peerHopHeader, hop)
	req.Header.Set(peerTimestampHeader, ts)
	req.Header.Set(peerKeyIDHeader, keyID)
	req.Header.Set(peerSourceControllerHeader, controllerID)
	req.Header.Set(peerTargetControllerHeader, targetController)
	if senderRole != "" {
		req.Header.Set(peerSenderRoleHeader, senderRole)
	} else {
		req.Header.Del(peerSenderRoleHeader)
	}
	if senderSlot != "" {
		req.Header.Set(peerSenderSlotHeader, senderSlot)
	} else {
		req.Header.Del(peerSenderSlotHeader)
	}
	if senderGeneration != "" {
		req.Header.Set(peerSenderGenerationHeader, senderGeneration)
	} else {
		req.Header.Del(peerSenderGenerationHeader)
	}
	if senderOwner != "" {
		req.Header.Set(peerSenderOwnerHeader, senderOwner)
	} else {
		req.Header.Del(peerSenderOwnerHeader)
	}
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

type peerEnvelopeHeaders struct {
	sawAny           bool
	hop              string
	ts               string
	keyID            string
	sourceController string
	targetController string
	senderRole       string
	senderSlot       string
	senderGeneration string
	senderOwner      string
	origRemoteAddr   string
	origProto        string
	nonce            string
	bodySHA256       string
	sig              string
}

func stripAndExtractPeerEnvelope(r *http.Request) peerEnvelopeHeaders {
	var env peerEnvelopeHeaders
	if r == nil || r.Header == nil {
		return env
	}
	env.hop = strings.TrimSpace(r.Header.Get(peerHopHeader))
	env.ts = strings.TrimSpace(r.Header.Get(peerTimestampHeader))
	env.keyID = strings.TrimSpace(r.Header.Get(peerKeyIDHeader))
	env.sourceController = strings.TrimSpace(r.Header.Get(peerSourceControllerHeader))
	env.targetController = strings.TrimSpace(r.Header.Get(peerTargetControllerHeader))
	env.senderRole = strings.TrimSpace(r.Header.Get(peerSenderRoleHeader))
	env.senderSlot = strings.TrimSpace(r.Header.Get(peerSenderSlotHeader))
	env.senderGeneration = strings.TrimSpace(r.Header.Get(peerSenderGenerationHeader))
	env.senderOwner = strings.TrimSpace(r.Header.Get(peerSenderOwnerHeader))
	env.origRemoteAddr = strings.TrimSpace(r.Header.Get(peerOrigRemoteAddrHeader))
	env.origProto = strings.TrimSpace(r.Header.Get(peerOrigProtoHeader))
	env.nonce = strings.TrimSpace(r.Header.Get(peerNonceHeader))
	env.bodySHA256 = strings.TrimSpace(r.Header.Get(peerBodySHA256Header))
	env.sig = strings.TrimSpace(r.Header.Get(peerSignatureHeader))

	// Strip all X-APEXLoad-Peer-* headers and any Connection tokens trying to
	// smuggle them as hop-by-hop headers.
	for name := range r.Header {
		if strings.HasPrefix(strings.ToLower(name), peerHeaderPrefix) {
			env.sawAny = true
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
					env.sawAny = true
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
	return env
}

// peerNonceSeen reports whether nonce is already recorded and unexpired,
// without recording it. Verified replays are refused before their body is
// hashed.
func (s *Server) peerNonceSeen(nonce string, now time.Time) bool {
	if s == nil || nonce == "" {
		return true
	}
	s.peerNonceMu.Lock()
	defer s.peerNonceMu.Unlock()
	exp, ok := s.peerSeenNonces[nonce]
	return ok && now.Before(exp)
}

type peerNonceResult int

const (
	peerNonceAccepted peerNonceResult = iota
	peerNonceReplayed
	// peerNonceCacheFull: the cache holds only unexpired nonces. The request
	// is refused as a retryable overload, not as an authentication failure.
	peerNonceCacheFull
)

// recordPeerNonce records a verified request's nonce for as long as its
// signed timestamp stays acceptable. It refuses a nonce already recorded, and
// refuses new nonces while the cache is full of unexpired entries instead of
// evicting one that could still be replayed (SO-34). Expired entries are swept
// at most once per peerNonceSweepInterval, also while the cache is full, so a
// full cache does not cost a full sweep per request.
func (s *Server) recordPeerNonce(nonce string, signedAt, now time.Time) peerNonceResult {
	if s == nil || nonce == "" {
		return peerNonceReplayed
	}
	s.peerNonceMu.Lock()
	defer s.peerNonceMu.Unlock()
	if s.peerSeenNonces == nil {
		s.peerSeenNonces = make(map[string]time.Time)
	}
	if now.Sub(s.peerNonceLastSweep) >= peerNonceSweepInterval || now.Before(s.peerNonceLastSweep) {
		for k, exp := range s.peerSeenNonces {
			if !now.Before(exp) {
				delete(s.peerSeenNonces, k)
			}
		}
		s.peerNonceLastSweep = now
	}
	if exp, exists := s.peerSeenNonces[nonce]; exists && now.Before(exp) {
		return peerNonceReplayed
	}
	if len(s.peerSeenNonces) >= maxPeerNonceCacheSize {
		return peerNonceCacheFull
	}
	// The timestamp is accepted while |now - signedAt| <= tolerance, so the
	// nonce must be remembered until signedAt + tolerance (plus a second for
	// the timestamp's whole-second truncation).
	expiry := signedAt.Add(peerClockSkewTolerance + time.Second)
	if !expiry.After(now) {
		expiry = now.Add(time.Second)
	}
	s.peerSeenNonces[nonce] = expiry
	return peerNonceAccepted
}

// checkAndRecordPeerNonce reports whether the nonce was accepted.
func (s *Server) checkAndRecordPeerNonce(nonce string, signedAt, now time.Time) bool {
	return s.recordPeerNonce(nonce, signedAt, now) == peerNonceAccepted
}

// peerSettingsRefreshInterval bounds the forced settings re-reads that an
// unverified peer envelope on a forwarded (non-command) request can trigger.
const peerSettingsRefreshInterval = time.Second

func (s *Server) allowUnverifiedPeerSettingsRefresh(now time.Time) bool {
	if s == nil {
		return false
	}
	last := s.peerSettingsRefreshAt.Load()
	if last != 0 && now.UnixNano()-last < int64(peerSettingsRefreshInterval) && now.UnixNano() >= last {
		return false
	}
	return s.peerSettingsRefreshAt.CompareAndSwap(last, now.UnixNano())
}

// peerBusyHeader marks a retryable refusal of a correctly signed peer request
// (the replay cache is full). The sender must not treat it as a key mismatch.
const peerBusyHeader = "X-APEXLoad-Peer-Busy"

func writePeerBusy(w http.ResponseWriter) {
	w.Header().Set(peerBusyHeader, "1")
	w.Header().Set("Retry-After", "1")
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": "controller peer replay cache is full; retry shortly",
		"code":  "peer_replay_cache_full",
	})
}

func writePeerAuthFailure(w http.ResponseWriter) {
	if w != nil {
		w.Header().Set(peerAuthFailedHeader, "1")
	}
	writeJSON(w, http.StatusUnauthorized, map[string]string{
		"error": "invalid peer request signature",
		"code":  "invalid_peer_signature",
	})
}

func isPeerBodySHA256Hex(v string) bool {
	if len(v) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func (s *Server) ensurePeerVerified(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if r == nil {
		return nil, false
	}
	if checked, ok := r.Context().Value(peerVerifyCheckedContextKey{}).(bool); ok && checked {
		return r, true
	}
	env := stripAndExtractPeerEnvelope(r)
	if !env.sawAny {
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
	// The envelope must name this controller as its target (SO-34): an
	// envelope without one could be replayed against any controller.
	if env.hop != "1" || (env.keyID != peerKeyIDActive && env.keyID != peerKeyIDPrevious) ||
		env.sourceController == "" || env.sourceController == s.controllerID ||
		env.targetController == "" || env.targetController != s.controllerID ||
		(env.origProto != "http" && env.origProto != "https") || env.origRemoteAddr == "" || env.nonce == "" || env.sig == "" {
		writePeerAuthFailure(w)
		return r, false
	}
	if env.senderRole != "primary" && env.senderRole != "worker" && env.senderRole != "standby" {
		writePeerAuthFailure(w)
		return r, false
	}
	var (
		senderSlot    int
		hasSenderSlot bool
		senderGen     uint64
	)
	if env.senderSlot != "" {
		parsedSlot, slotErr := strconv.Atoi(env.senderSlot)
		if slotErr != nil || parsedSlot < 0 {
			writePeerAuthFailure(w)
			return r, false
		}
		senderSlot = parsedSlot
		hasSenderSlot = true
	}
	if env.senderGeneration != "" {
		parsedGen, genErr := strconv.ParseUint(env.senderGeneration, 10, 64)
		if genErr != nil {
			writePeerAuthFailure(w)
			return r, false
		}
		senderGen = parsedGen
	}
	tsUnix, err := strconv.ParseInt(env.ts, 10, 64)
	if err != nil {
		writePeerAuthFailure(w)
		return r, false
	}
	now := time.Now().UTC()
	signedAt := time.Unix(tsUnix, 0).UTC()
	skew := now.Sub(signedAt)
	if skew < -peerClockSkewTolerance || skew > peerClockSkewTolerance {
		writePeerAuthFailure(w)
		return r, false
	}
	isCommand := isInternalPeerCommandRequest(r)
	checkBody := isCommand || env.bodySHA256 != ""
	if checkBody && !isPeerBodySHA256Hex(env.bodySHA256) {
		writePeerAuthFailure(w)
		return r, false
	}
	// SO-66: the signature covers the CLAIMED body digest, so the HMAC,
	// timestamp and nonce are all checked before a single body byte is read.
	// An unauthenticated client sending dummy peer headers is refused without
	// making this controller buffer its body.
	signedHeaders := peerForwardedSignedHeaders
	if !isCommand {
		signedHeaders = s.effectivePeerForwardedSignedHeadersCached()
	}
	headersDigest := peerForwardedHeadersDigestForHeaders(r.Header, signedHeaders)
	canonicalFor := func(digest string) string {
		return peerCanonicalMessage(r.Method, urlPathAndQuery(r.URL), peerRequestHost(r), env.hop, env.ts, env.keyID, env.sourceController, env.targetController, env.senderRole, env.senderSlot, env.senderGeneration, env.senderOwner, env.origRemoteAddr, env.origProto, env.nonce, env.bodySHA256, digest)
	}
	canonical := canonicalFor(headersDigest)
	var verifyingKey []byte
	ring, ringErr := s.peerKeyRing.currentRing()
	if ringErr == nil {
		verifyingKey = verifyingPeerKeyWithRing(ring, env.keyID, canonical, env.sig)
	}
	if verifyingKey == nil {
		if reloaded, ok := s.peerKeyRing.forceReload(); ok {
			ring = reloaded
			verifyingKey = verifyingPeerKeyWithRing(ring, env.keyID, canonical, env.sig)
		}
	}
	if verifyingKey == nil && !isCommand && s.runner != nil && s.allowUnverifiedPeerSettingsRefresh(now) {
		// The forwarded-header list may have changed on another controller;
		// re-read it, at most once per second for all unverified envelopes so
		// forged peer headers cannot turn every request into a database read.
		s.runner.refreshSystemSettingsFromStore(true)
		refreshedHeaders := s.effectivePeerForwardedSignedHeadersCached()
		refreshedDigest := peerForwardedHeadersDigestForHeaders(r.Header, refreshedHeaders)
		if refreshedDigest != headersDigest {
			verifyingKey = verifyingPeerKeyWithRing(ring, env.keyID, canonicalFor(refreshedDigest), env.sig)
		}
	}
	if verifyingKey == nil {
		writePeerAuthFailure(w)
		return r, false
	}
	// A verified replay is refused before its body is read.
	if s.peerNonceSeen(env.nonce, now) {
		writePeerAuthFailure(w)
		return r, false
	}
	if checkBody {
		actualBodySHA, bodyErr := computePeerBodySHA256AndRewind(r)
		if bodyErr != nil || actualBodySHA != env.bodySHA256 {
			writePeerAuthFailure(w)
			return r, false
		}
	}
	// Recorded only once the body matched: a tampered copy racing the real
	// request cannot burn the real request's nonce.
	switch s.recordPeerNonce(env.nonce, signedAt, now) {
	case peerNonceAccepted:
	case peerNonceCacheFull:
		if last := s.peerBusyWarnAt.Load(); now.UnixNano()-last >= int64(time.Minute) && s.peerBusyWarnAt.CompareAndSwap(last, now.UnixNano()) {
			slog.Warn("controller peer replay cache full; refusing signed peer requests as retryable", "source_controller", env.sourceController, "capacity", maxPeerNonceCacheSize)
		}
		writePeerBusy(w)
		return r, false
	default:
		writePeerAuthFailure(w)
		return r, false
	}
	ctx := context.WithValue(r.Context(), peerVerifyCheckedContextKey{}, true)
	ctx = context.WithValue(ctx, verifiedPeerContextKey{}, verifiedPeerInfo{
		SourceController: env.sourceController,
		TargetController: env.targetController,
		SenderRole:       env.senderRole,
		SenderSlot:       senderSlot,
		HasSenderSlot:    hasSenderSlot,
		SenderGeneration: senderGen,
		SenderOwner:      env.senderOwner,
		OrigRemoteAddr:   env.origRemoteAddr,
		OrigProto:        env.origProto,
		Nonce:            env.nonce,
		KeyID:            env.keyID,
		verifyingKey:     verifyingKey,
	})
	return r.WithContext(ctx), true
}

type peerSignedResponseWriter struct {
	w     http.ResponseWriter
	srv   *Server
	nonce string
	// key is the exact key that verified the request; keyID is the request's
	// key id, echoed so the sender knows which of its keys signed (SO-59).
	key      []byte
	keyID    string
	wrote    bool
	hijacked bool
}

func (rw *peerSignedResponseWriter) Header() http.Header {
	return rw.w.Header()
}

func (rw *peerSignedResponseWriter) stampResponseHeaders(statusCode int) {
	hdr := rw.upgradeResponseHeaders(statusCode)
	for k, vals := range hdr {
		rw.w.Header()[k] = vals
	}
}

func (rw *peerSignedResponseWriter) upgradeResponseHeaders(statusCode int) http.Header {
	if rw == nil || rw.srv == nil || rw.nonce == "" || strings.TrimSpace(rw.srv.controllerID) == "" {
		return nil
	}
	key := rw.key
	if len(key) == 0 {
		// Only a writer built without a verified request (tests) lacks the
		// verifying key; fall back to this controller's active key.
		if rw.srv.peerKeyRing == nil {
			return nil
		}
		ring, err := rw.srv.peerKeyRing.currentRing()
		if err != nil || len(ring.Active) == 0 {
			return nil
		}
		key = ring.Active
	}
	hdr := make(http.Header, 3)
	hdr.Set(peerResponseControllerHeader, rw.srv.controllerID)
	if rw.keyID != "" {
		hdr.Set(peerResponseKeyIDHeader, rw.keyID)
	}
	hdr.Set(peerResponseSignatureHeader, signPeerCanonicalMessage(key, peerResponseCanonicalMessage(rw.nonce, rw.srv.controllerID, statusCode)))
	return hdr
}

func (rw *peerSignedResponseWriter) WriteHeader(code int) {
	if rw.wrote {
		return
	}
	rw.stampResponseHeaders(code)
	rw.wrote = true
	rw.w.WriteHeader(code)
}

func (rw *peerSignedResponseWriter) Write(b []byte) (int, error) {
	if !rw.wrote {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.w.Write(b)
}

func (rw *peerSignedResponseWriter) Flush() {
	if !rw.wrote {
		rw.WriteHeader(http.StatusOK)
	}
	if flusher, ok := rw.w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (rw *peerSignedResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rw.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, brw, err := hijacker.Hijack()
	if err == nil {
		rw.hijacked = true
	}
	return conn, brw, err
}

func (rw *peerSignedResponseWriter) Unwrap() http.ResponseWriter {
	return rw.w
}

// finish stamps the implicit 200 net/http sends when a handler returns
// without writing anything, so the sender does not report a 503 for a
// handler that ran.
func (rw *peerSignedResponseWriter) finish() {
	if rw == nil || rw.wrote || rw.hijacked {
		return
	}
	rw.WriteHeader(http.StatusOK)
}

func peerUpgradeResponseHeaders(w http.ResponseWriter) http.Header {
	for w != nil {
		if sw, ok := w.(*peerSignedResponseWriter); ok {
			return sw.upgradeResponseHeaders(http.StatusSwitchingProtocols)
		}
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = unwrapper.Unwrap()
	}
	return nil
}

func (s *Server) peerVerifyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r, public := s.guardPublicListener(w, r)
		if !public {
			return
		}
		verifiedReq, ok := s.ensurePeerVerified(w, r)
		if !ok {
			return
		}
		if !s.peerListenerRequestVerified(w, r, verifiedReq) {
			return
		}
		outW := w
		var signed *peerSignedResponseWriter
		if peer, isPeer := verifiedPeerFromContext(verifiedReq.Context()); isPeer && peer.Nonce != "" {
			signed = &peerSignedResponseWriter{
				w:     w,
				srv:   s,
				nonce: peer.Nonce,
				key:   peer.verifyingKey,
				keyID: peer.KeyID,
			}
			outW = signed
		}
		next.ServeHTTP(outW, verifiedReq)
		signed.finish()
		if verifiedReq != r && r.Pattern == "" && verifiedReq.Pattern != "" {
			r.Pattern = verifiedReq.Pattern
		}
	})
}

func (s *Server) withPeerEnvelope(next http.Handler) http.Handler {
	return s.peerVerifyMiddleware(next)
}
