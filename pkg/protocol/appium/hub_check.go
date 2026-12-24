package appium

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// hubCheckRetryWait is the pause before CheckHub asks a second time.
const hubCheckRetryWait = 500 * time.Millisecond

// CheckHub asks an Appium server or a device cloud's hub for its /status,
// without opening a session. Only a server that cannot be reached or answers
// HTTP 5xx, twice, is an error: how the clouds' hubs answer /status is not
// verified, so any other HTTP answer says that the server is there. ctx
// bounds both tries. The URL's credentials are not sent, and the error names
// the host only. policyHosts is the run's target policy, which holds here as
// for a session: for the server and for the environment's proxy.
func CheckHub(ctx context.Context, serverURL string, policyHosts []string) error {
	driver, err := newWebDriver(serverURL, policyHosts)
	if err != nil {
		return err
	}
	if err := protocol.ValidateTargetURL(serverURL, policyHosts); err != nil {
		return err
	}
	defer driver.client.CloseIdleConnections()
	// A redirect is an answer; where it leads is not this check's business.
	driver.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	driver.base.User = nil
	reason := driver.unreachable(ctx)
	if reason == "" {
		return nil
	}
	timer := time.NewTimer(hubCheckRetryWait)
	defer timer.Stop()
	select {
	case <-timer.C:
		if reason = driver.unreachable(ctx); reason == "" {
			return nil
		}
	case <-ctx.Done():
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return fmt.Errorf("the appium server %s %s", driver.base.Host, reason)
}

// unreachable asks for /status once and says why the server counts as not
// there; empty when it is.
func (d *webdriver) unreachable(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.endpoint("/status"), nil)
	if err != nil {
		return "cannot be asked: its URL is not valid"
	}
	if transport, ok := d.client.Transport.(*http.Transport); ok && transport.Proxy != nil {
		// Its error may quote the proxy's credentials.
		if _, err := transport.Proxy(req); err != nil {
			return "cannot be asked: the environment's proxy is not valid, or the run's target policy does not allow it"
		}
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return "cannot be reached: " + dialFailure(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Sprintf("answered HTTP %d", resp.StatusCode)
	}
	return ""
}

// dialFailure words a transport error without its text, which quotes the
// URL and may quote a proxy's.
func dialFailure(err error) string {
	var dns *net.DNSError
	var timeout net.Error
	switch {
	case errors.As(err, &dns):
		return "its name was not resolved"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "no answer in time"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	}
	return "the connection failed"
}
