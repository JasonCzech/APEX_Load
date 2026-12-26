package collectoragent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// The ibmmq-queues pack reads local queues' depth, maximum depth and oldest
// message age through the administrative REST API of an mqweb server, with two
// fixed DISPLAY commands per queue. docs/OBSERVABILITY_INTEGRATIONS.md has its
// design.

const (
	ibmMQPack              = "ibmmq-queues"
	ibmMQResponseBodyLimit = 64 << 10
	ibmMQProfile           = "mqweb_v2"
	// Reason codes of a command that MQ itself refused.
	ibmMQNotAuthorized = 2035
	ibmMQUnknownObject = 2085
)

// IBMMQManagementSettings is local routing approval: the one address of the
// mqweb server, never one that is looked up.
type IBMMQManagementSettings struct {
	Profile     string `json:"profile"`
	DialAddress string `json:"dial_address"`
}

func (s *IBMMQManagementSettings) clone() *IBMMQManagementSettings {
	if s == nil {
		return nil
	}
	x := *s
	return &x
}
func (s *IBMMQManagementSettings) UnmarshalJSON(body []byte) error {
	type plain IBMMQManagementSettings
	var x plain
	if err := strictManagementJSON(body, &x); err != nil {
		return err
	}
	*s = IBMMQManagementSettings(x)
	return nil
}

// ibmMQManagementApproval is what startup made of the target. digest covers
// all of the target, so that one changed since is not used.
type ibmMQManagementApproval struct {
	roots         *x509.CertPool
	address       netip.AddrPort
	network, host string
	digest        string
}

func (a *ibmMQManagementApproval) clone() *ibmMQManagementApproval {
	if a == nil {
		return nil
	}
	x := *a
	x.roots = a.roots.Clone()
	return &x
}

func ibmMQConfigError() error {
	return errors.New("IBM MQ management approval is unavailable or invalid")
}

func ibmMQTargetDigest(t *ManagementTarget) string {
	body, err := json.Marshal(t)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

type ibmMQDialFunc func(context.Context, *ibmMQManagementApproval) (net.Conn, error)

func dialIBMMQ(ctx context.Context, a *ibmMQManagementApproval) (net.Conn, error) {
	dialer := net.Dialer{KeepAlive: -1}
	return dialer.DialTCP(ctx, a.network, netip.AddrPort{}, a.address)
}

type ibmMQManagementObserver struct{ dial ibmMQDialFunc }

var _ managementObserver = ibmMQManagementObserver{}

func (ibmMQManagementObserver) prepareTarget(t *ManagementTarget) error {
	if t == nil || t.IBMMQ == nil || t.Kafka != nil || t.ServiceBus != nil || t.Solace != nil || t.Scope.Kind != analysis.ManagementKindIBMMQ || t.Scope.Validate() != nil || t.Identity.Validate() != nil {
		return ibmMQConfigError()
	}
	if t.IBMMQ.Profile != ibmMQProfile || t.Identity.Mode != "basic" || strings.Contains(t.Identity.Principal, ":") || t.Identity.CredentialRef == "" || t.Identity.CredentialVersion == "" {
		return ibmMQConfigError()
	}
	if len(t.Endpoints) != 1 || t.MinIntervalSeconds != 0 && (t.MinIntervalSeconds < 30 || t.MinIntervalSeconds > 3600) || !filepath.IsAbs(t.TLSCAFile) {
		return ibmMQConfigError()
	}
	// An IBM MQ endpoint is an origin like a Solace broker's.
	origin, host, port, err := canonicalSolaceOrigin(t.Endpoints[0])
	if err != nil || t.Scope.Provider != host {
		return ibmMQConfigError()
	}
	address, network, err := solaceStaticAddress(t.IBMMQ.DialAddress, port)
	if err != nil {
		return ibmMQConfigError()
	}
	roots, _, _, err := loadKafkaManagementTrust(t.TLSCAFile)
	if err != nil {
		return errors.New("IBM MQ approved CA trust is unavailable")
	}
	t.Endpoints, t.IBMMQ.DialAddress = []string{origin}, address.String()
	t.ibmMQApproval = &ibmMQManagementApproval{roots: roots, address: address, network: network, host: host, digest: ibmMQTargetDigest(t)}
	return nil
}

func (ibmMQManagementObserver) validateTarget(t *ManagementTarget) error {
	if t == nil || t.IBMMQ == nil || t.ibmMQApproval == nil || t.ibmMQApproval.roots == nil || t.ibmMQApproval.digest == "" || t.ibmMQApproval.digest != ibmMQTargetDigest(t) {
		return ibmMQConfigError()
	}
	return nil
}

// ibmMQConn holds the poll open until its socket is closed.
type ibmMQConn struct {
	net.Conn
	release func()
}

func (c ibmMQConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

// client keeps one connection, to the one approved address, for a poll. It
// follows no redirect, uses no proxy and keeps no cookie.
func (o ibmMQManagementObserver) client(poll *managementObservation) *http.Client {
	approval := poll.target.ibmMQApproval
	dial := o.dial
	if dial == nil {
		dial = dialIBMMQ
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			release, err := poll.retainResource()
			if err != nil {
				return nil, err
			}
			conn, err := dial(ctx, approval)
			if err != nil {
				release()
				return nil, err
			}
			return ibmMQConn{conn, release}, nil
		},
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: approval.roots.Clone(), ServerName: approval.host, NextProtos: []string{"http/1.1"}},
		TLSHandshakeTimeout:    5 * time.Second,
		MaxConnsPerHost:        1,
		MaxIdleConnsPerHost:    1,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 32 << 10,
	}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func ibmMQMissing(reason string) analysis.ManagementInteger {
	return kafkaManagementUnavailableInteger(reason)
}

func ibmMQUnavailableRow(entity analysis.ManagementEntity, reason string) analysis.MessagingManagementRow {
	missing := ibmMQMissing(reason)
	return analysis.MessagingManagementRow{Entity: entity.Clone(), State: missing.State, Reason: reason, IBMMQQueue: &analysis.IBMMQQueue{Depth: missing.Clone(), MaxDepth: missing.Clone(), OldestMessageAgeSeconds: missing.Clone()}}
}

// ibmMQQueueError is what was answered of one queue, or with manager set of its
// queue manager, and so of all that one's queues; every other error is of the
// server or the way to it, and so of all queues.
type ibmMQQueueError struct {
	reason  string
	manager bool
}

func (*ibmMQQueueError) Error() string { return "IBM MQ did not display the queue" }

func (o ibmMQManagementObserver) observe(ctx context.Context, poll *managementObservation) (*analysis.MessagingManagementSnapshot, error) {
	if o.validateTarget(&poll.target) != nil || !poll.credentials.MatchesIdentity(poll.target.Identity) || poll.credentials.Basic == nil {
		return nil, &managementObservationError{reason: "permission_denied"}
	}
	client := o.client(poll)
	defer client.CloseIdleConnections()
	started := time.Now()
	entities := poll.target.Scope.Entities
	rows := make([]analysis.MessagingManagementRow, len(entities))
	for i, entity := range entities {
		rows[i] = ibmMQUnavailableRow(entity, "not_observed")
	}
	incomplete := false
	captured := make([]time.Time, len(rows))
	// A poll too short for every queue starts elsewhere the next time.
	sequence, _ := strconv.ParseInt(poll.grant.PollSequence, 10, 64)
	first := ibmMQFirstQueue(sequence, len(rows))
	stopped := ""
	// down are the queue managers that do not answer, and why.
	down := map[string]string{}
	for n := range rows {
		i := (first + n) % len(rows)
		if deadline, ok := ctx.Deadline(); stopped == "" && ok && time.Until(deadline) < 2*time.Second {
			stopped = "budget_exhausted"
		}
		if stopped != "" {
			rows[i] = ibmMQUnavailableRow(entities[i], stopped)
			continue
		}
		manager := entities[i].IBMMQ.QueueManager
		if reason := down[manager]; reason != "" {
			rows[i] = ibmMQUnavailableRow(entities[i], reason)
			continue
		}
		queue, at, err := readIBMMQQueue(ctx, client, poll, *entities[i].IBMMQ)
		var own *ibmMQQueueError
		if errors.As(err, &own) && own.manager {
			down[manager] = own.reason
		}
		if err != nil && own == nil {
			// Asking again would repeat a failed sign-in or wait out the poll.
			stopped = kafkaManagementErrorReason(err)
		}
		switch {
		case queue.Depth.State == analysis.ManagementStateObserved:
			observed := at.UTC()
			rows[i].State, rows[i].Reason, rows[i].ObservedAt, rows[i].IBMMQQueue = analysis.ManagementStateObserved, "", &observed, &queue
			captured[i] = at
			incomplete = incomplete || err != nil || queue.MaxDepth.State != analysis.ManagementStateObserved || queue.OldestMessageAgeSeconds.State == analysis.ManagementStateMissing
		case own != nil:
			rows[i] = ibmMQUnavailableRow(entities[i], own.reason)
		default:
			rows[i] = ibmMQUnavailableRow(entities[i], stopped)
		}
	}
	if err := managementContextError(ctx); err != nil {
		return nil, err
	}
	completed := time.Now()
	snapshot := poll.base(started, completed, completed.Sub(started), managementMinimumInterval(ibmMQPack, poll.target), 0)
	snapshot.Rows, snapshot.InventoryComplete, snapshot.Incomplete = rows, true, incomplete
	snapshot.RequestCount, snapshot.PageCount = poll.counts()
	for i := range rows {
		if captured[i].IsZero() {
			snapshot.InventoryComplete, snapshot.Incomplete = false, true
			continue
		}
		age := max(int64(0), completed.Sub(captured[i]).Milliseconds())
		rows[i].ObservationAgeMS = &age
	}
	if err := snapshot.ValidateFor(poll.target.Scope, poll.target.Identity); err != nil {
		return nil, &managementObservationError{reason: "invalid"}
	}
	return &snapshot, nil
}

// ibmMQFirstQueue is where a poll of n queues starts: about a third of them
// further each time, by a step that shares no divisor with n, so that n polls
// start at every one.
func ibmMQFirstQueue(sequence int64, n int) int {
	divisor := func(a, b int) int {
		for b != 0 {
			a, b = b, a%b
		}
		return a
	}
	step := n/3 + 1
	for divisor(step, n) != 1 {
		step++
	}
	return int(sequence % int64(n) * int64(step) % int64(n))
}

// readIBMMQQueue displays one queue and its status. The time is that of the
// depth, which stands when only its status could not be read: the error then
// says what the next queue would meet too.
func readIBMMQQueue(ctx context.Context, client *http.Client, poll *managementObservation, entity analysis.IBMMQManagementEntity) (analysis.IBMMQQueue, time.Time, error) {
	var out analysis.IBMMQQueue
	definition, err := displayIBMMQ(ctx, client, poll, entity, "qlocal", "curdepth", "maxdepth")
	if err != nil {
		return out, time.Time{}, err
	}
	at := time.Now()
	var has bool
	if out.Depth, has = ibmMQInteger(definition["curdepth"]); !has {
		return out, at, &ibmMQQueueError{reason: "invalid"}
	}
	if out.MaxDepth, has = ibmMQInteger(definition["maxdepth"]); !has {
		out.MaxDepth = ibmMQMissing("not_observed")
	}
	out.OldestMessageAgeSeconds = ibmMQMissing("not_observed")
	status, err := displayIBMMQ(ctx, client, poll, entity, "qstatus", "msgage")
	var own *ibmMQQueueError
	if errors.As(err, &own) {
		out.OldestMessageAgeSeconds = ibmMQMissing(own.reason)
		return out, at, err
	}
	if err != nil {
		out.OldestMessageAgeSeconds = ibmMQMissing(kafkaManagementErrorReason(err))
		return out, at, err
	}
	if age, has := ibmMQInteger(status["msgage"]); has {
		out.OldestMessageAgeSeconds = age
	} else if blank := ""; json.Unmarshal(status["msgage"], &blank) == nil && strings.TrimSpace(blank) == "" {
		// Blank: queue monitoring (MONQ) is off.
		out.OldestMessageAgeSeconds = ibmMQMissing("unsupported")
	}
	return out, at, nil
}

// ibmMQInteger reads a number, which MQ may write as text.
func ibmMQInteger(raw json.RawMessage) (analysis.ManagementInteger, bool) {
	text := strings.TrimSpace(strings.Trim(strings.TrimSpace(string(raw)), `"`))
	n, err := analysis.ParseManagementInteger(text)
	if err != nil {
		return analysis.ManagementInteger{}, false
	}
	v, err := analysis.ObservedManagementInteger(n)
	return v, err == nil
}

// displayIBMMQ runs DISPLAY for one queue. The command, what it is of and the
// parameters are constants of this file, and the queue is an approved one.
func displayIBMMQ(ctx context.Context, client *http.Client, poll *managementObservation, entity analysis.IBMMQManagementEntity, qualifier string, parameters ...string) (map[string]json.RawMessage, error) {
	origin := poll.target.Endpoints[0]
	command, err := json.Marshal(map[string]any{"type": "runCommandJSON", "command": "display", "qualifier": qualifier, "name": entity.Queue, "responseParameters": parameters})
	if err != nil {
		return nil, err
	}
	var out map[string]json.RawMessage
	err = poll.request(ctx, origin, false, func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/ibmmq/rest/v2/admin/action/qmgr/"+url.PathEscape(entity.QueueManager)+"/mqsc", bytes.NewReader(command))
		if err != nil {
			return &managementObservationError{reason: "invalid"}
		}
		req.SetBasicAuth(poll.credentials.Basic.Username, poll.credentials.Basic.Password)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		// mqweb wants the header on every POST; its value does not matter.
		req.Header.Set("ibm-mq-rest-csrf-token", "apexload")
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ibmMQTransportError(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return &ibmMQQueueError{reason: "not_observed", manager: true} // no such queue manager
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			return &ibmMQQueueError{reason: "not_observed", manager: true} // it is not running
		}
		if err := serviceBusManagementStatusError(resp.StatusCode); err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, ibmMQResponseBodyLimit+1))
		if err != nil {
			return ibmMQTransportError(err)
		}
		if len(body) > ibmMQResponseBodyLimit {
			return &managementObservationError{reason: "budget_exhausted"}
		}
		out, err = decodeIBMMQDisplay(body, entity.Queue)
		return err
	})
	return out, err
}

// ibmMQTransportError keeps only that it timed out: the text can name hosts.
func ibmMQTransportError(err error) error {
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return &managementObservationError{reason: "timeout"}
	}
	return &managementObservationError{reason: "not_observed"}
}

func decodeIBMMQDisplay(body []byte, queue string) (map[string]json.RawMessage, error) {
	var response struct {
		CommandResponse []struct {
			CompletionCode int                        `json:"completionCode"`
			ReasonCode     int                        `json:"reasonCode"`
			Parameters     map[string]json.RawMessage `json:"parameters"`
		} `json:"commandResponse"`
		OverallCompletionCode int `json:"overallCompletionCode"`
		OverallReasonCode     int `json:"overallReasonCode"`
	}
	if json.Unmarshal(body, &response) != nil {
		return nil, &managementObservationError{reason: "invalid"}
	}
	codes := []int{response.OverallReasonCode}
	failed := response.OverallCompletionCode != 0
	for _, r := range response.CommandResponse {
		codes = append(codes, r.ReasonCode)
		failed = failed || r.CompletionCode != 0
	}
	if failed {
		reason := "invalid"
		for _, code := range codes {
			switch code {
			case ibmMQNotAuthorized:
				reason = "permission_denied"
			case ibmMQUnknownObject:
				reason = "not_observed"
			}
		}
		return nil, &ibmMQQueueError{reason: reason}
	}
	if len(response.CommandResponse) != 1 {
		return nil, &ibmMQQueueError{reason: "invalid"}
	}
	parameters := response.CommandResponse[0].Parameters
	var name string
	if json.Unmarshal(parameters["queue"], &name) != nil || strings.TrimSpace(name) != queue {
		return nil, &ibmMQQueueError{reason: "identity_mismatch"}
	}
	return parameters, nil
}
