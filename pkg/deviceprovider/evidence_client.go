package deviceprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	// maxAPIResponseBytes bounds one JSON answer of a device cloud's API.
	maxAPIResponseBytes = 4 << 20
	// apiCallTimeout bounds one JSON call; a download is bounded by its
	// caller's context.
	apiCallTimeout = 20 * time.Second
	// maxEvidenceRedirects is how many redirects a call or download follows.
	maxEvidenceRedirects = 5
)

// ErrArtifactTooLarge is a provider artifact over the size its caller
// keeps. A cut video does not play, so none of it is kept.
var ErrArtifactTooLarge = errors.New("the provider's artifact is larger than the run keeps")

// errRefused is a request the client may not send: a link that is not plain
// https, or a host that is private or outside the run's target policy.
// Asking again would not change it, unlike a dropped connection.
var errRefused = errors.New("refused")

// errUnauthorized is an API that does not take the account's user name or
// key. Its other refusals can be about one call only.
var errUnauthorized = errors.New("the device provider's API answered HTTP 401")

// apiNotReady is an ErrArtifactNotReady with the status it was read from.
type apiNotReady struct{ status int }

func (e apiNotReady) Error() string { return ErrArtifactNotReady.Error() }

func (e apiNotReady) Unwrap() error { return ErrArtifactNotReady }

// evidenceClient calls a device cloud's API and downloads what its answers
// link to. The API host is the adapter's own constant and the only host the
// credentials are sent to; links are https only, and neither they nor their
// redirects may reach a private address or, in a governed run, a host
// outside its target policy. Its errors never hold a URL, which may be
// pre-signed.
type evidenceClient struct {
	api         *url.URL
	username    string
	password    string
	policyHosts []string
	http        *http.Client
}

// newEvidenceClient reads the credentials from the server URL's user info.
func newEvidenceClient(api, serverURL string, policyHosts []string) (*evidenceClient, error) {
	base, err := url.Parse(api)
	if err != nil {
		return nil, err
	}
	hub, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil {
		return nil, errors.New("the device provider's server_url is not a valid URL")
	}
	client := &evidenceClient{api: base, policyHosts: policyHosts, username: hub.User.Username()}
	client.password, _ = hub.User.Password()
	client.http = &http.Client{
		Transport: newPublicTransport(policyHosts),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxEvidenceRedirects {
				return fmt.Errorf("%w: too many redirects", errRefused)
			}
			if err := client.checkURL(req.URL); err != nil {
				return err
			}
			// Go keeps the header on a redirect to a subdomain.
			if !client.isAPI(req.URL) {
				req.Header.Del("Authorization")
			}
			req.Header.Del("Referer")
			return nil
		},
	}
	return client, nil
}

func (c *evidenceClient) isAPI(target *url.URL) bool {
	return strings.EqualFold(target.Host, c.api.Host)
}

func (c *evidenceClient) checkURL(target *url.URL) error {
	if target.Scheme != "https" || target.Host == "" || target.User != nil {
		return fmt.Errorf("%w: the device provider linked to a URL that is not plain https", errRefused)
	}
	if err := protocol.ValidateTargetURL(target.String(), c.policyHosts); err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	return nil
}

func (c *evidenceClient) get(ctx context.Context, target *url.URL) (*http.Response, error) {
	if err := c.checkURL(target); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("the device provider linked to an invalid URL")
	}
	if c.isAPI(target) {
		req.SetBasicAuth(c.username, c.password)
	}
	response, err := c.http.Do(req)
	if err != nil {
		// url.Error prints the URL.
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		if !errors.Is(err, errRefused) {
			return nil, fmt.Errorf("%w: %s did not answer: %w", ErrArtifactNotReady, target.Hostname(), err)
		}
		return nil, fmt.Errorf("the device provider's %s was not asked: %w", target.Hostname(), err)
	}
	return response, nil
}

// getJSON reads one API answer into out. A session the API does not list
// yet, and an API that is busy, down or unreachable, answer ErrArtifactNotReady: the
// caller asks again until its time runs out.
func (c *evidenceClient) getJSON(ctx context.Context, path string, out any) error {
	return c.getJSONFrom(ctx, c.api.JoinPath(path), out)
}

func (c *evidenceClient) getJSONFrom(ctx context.Context, target *url.URL, out any) error {
	ctx, cancel := context.WithTimeout(ctx, apiCallTimeout)
	defer cancel()
	response, err := c.get(ctx, target)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusOK:
	case response.StatusCode == http.StatusNotFound, response.StatusCode == http.StatusTooManyRequests, response.StatusCode >= 500:
		return apiNotReady{response.StatusCode}
	case response.StatusCode == http.StatusUnauthorized:
		return errUnauthorized
	default:
		return fmt.Errorf("the device provider's API answered HTTP %d", response.StatusCode)
	}
	return decodeAnswer(response.Body, out)
}

func decodeAnswer(source io.Reader, out any) error {
	body, err := io.ReadAll(io.LimitReader(source, maxAPIResponseBytes+1))
	if err != nil {
		return ErrArtifactNotReady
	}
	if len(body) > maxAPIResponseBytes {
		return errors.New("the device provider's API answer is too large")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("the device provider's API answer is not the documented JSON")
	}
	return nil
}

// download writes the file raw links to into w, at most limit bytes. A
// link that is not there yet (object stores answer 403 or 404), or that
// answers a page instead of a file, is ErrArtifactNotReady.
func (c *evidenceClient) download(ctx context.Context, raw string, w io.Writer, limit int64) (int64, error) {
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return 0, errors.New("the device provider linked to an invalid URL")
	}
	response, err := c.get(ctx, target)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusOK:
	case response.StatusCode == http.StatusForbidden, response.StatusCode == http.StatusNotFound,
		response.StatusCode == http.StatusAccepted, response.StatusCode == http.StatusNoContent,
		response.StatusCode == http.StatusTooManyRequests, response.StatusCode >= 500:
		return 0, ErrArtifactNotReady
	default:
		return 0, fmt.Errorf("the device provider's download answered HTTP %d", response.StatusCode)
	}
	if response.ContentLength > limit {
		return 0, ErrArtifactTooLarge
	}
	body := &readFailure{Reader: response.Body}
	written, err := io.Copy(w, io.LimitReader(body, limit))
	switch {
	case body.err != nil:
		return written, fmt.Errorf("%w: the download stopped: %w", ErrArtifactNotReady, body.err)
	case err != nil:
		return written, err
	}
	if written == limit {
		if extra, _ := io.CopyN(io.Discard, response.Body, 1); extra > 0 {
			return written, ErrArtifactTooLarge
		}
	}
	return written, nil
}

// readFailure tells a download that broke off (asked for again) from a
// writer that refused more.
type readFailure struct {
	io.Reader
	err error
}

func (r *readFailure) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

var errNotPublic = fmt.Errorf("%w: the device provider's host is not a public address", errRefused)

// publicTransport sends each request directly, to a public address only, or
// through the environment's proxy when it names one for the URL. The proxy
// resolves the name itself, so there only a literal address can be checked.
type publicTransport struct {
	direct  *http.Transport
	proxied *http.Transport
	proxy   func(*http.Request) (*url.URL, error)
	allow   func(netip.Addr) bool
}

func newPublicTransport(policyHosts []string) *publicTransport {
	t := &publicTransport{
		proxy: protocol.NewTargetPolicyProxy(http.ProxyFromEnvironment, policyHosts),
		allow: netpolicy.IsPublicInternetAddr,
	}
	t.proxied = http.DefaultTransport.(*http.Transport).Clone()
	t.proxied.Proxy = t.proxy
	t.proxied.MaxIdleConns, t.proxied.MaxIdleConnsPerHost = 4, 1
	t.direct = t.proxied.Clone()
	t.direct.Proxy = nil
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: t.checkDial}
	t.direct.DialContext = dialer.DialContext
	return t
}

// checkDial runs on the address the dialer is about to connect to, after
// name resolution, so a name cannot resolve to one address when checked and
// another when dialed.
func (t *publicTransport) checkDial(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !t.allow(addr.Addr()) {
		return errNotPublic
	}
	return nil
}

func (t *publicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	selected, err := t.proxy(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRefused, err)
	}
	if selected == nil {
		return t.direct.RoundTrip(req)
	}
	host := strings.ToLower(strings.TrimSuffix(req.URL.Hostname(), "."))
	if addr, literal := netpolicy.LiteralAddr(host); literal && !t.allow(addr) || netpolicy.IsLocalHostname(host) {
		return nil, errNotPublic
	}
	return t.proxied.RoundTrip(req)
}
