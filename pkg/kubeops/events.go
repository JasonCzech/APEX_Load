package kubeops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxEventPageSize keeps one page of events within the response bound.
const maxEventPageSize = 500

// EventRecord is one event object of a namespace. Message is for the caller to
// classify by; it can hold anything a controller wrote.
type EventRecord struct {
	UID       string
	Type      string
	Reason    string
	Message   string
	Host      string
	Kind      string
	Namespace string
	Name      string
	// First and Last are when it happened first and most recently; zero when the
	// object does not say.
	First, Last time.Time
}

type eventList struct {
	Metadata struct {
		Continue string `json:"continue"`
	} `json:"metadata"`
	Items []struct {
		Metadata struct {
			UID               string    `json:"uid"`
			CreationTimestamp time.Time `json:"creationTimestamp"`
		} `json:"metadata"`
		InvolvedObject struct {
			Kind      string `json:"kind"`
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"involvedObject"`
		Source struct {
			Host string `json:"host"`
		} `json:"source"`
		Series *struct {
			LastObservedTime time.Time `json:"lastObservedTime"`
		} `json:"series"`
		Type           string    `json:"type"`
		Reason         string    `json:"reason"`
		Message        string    `json:"message"`
		FirstTimestamp time.Time `json:"firstTimestamp"`
		LastTimestamp  time.Time `json:"lastTimestamp"`
		EventTime      time.Time `json:"eventTime"`
	} `json:"items"`
}

// ListEvents reads one page of a namespace's core/v1 events, and the token of
// the next page ("" on the last).
func (c *Client) ListEvents(ctx context.Context, namespace, continueToken string) ([]EventRecord, string, error) {
	if c == nil {
		return nil, "", fmt.Errorf("kubernetes client is not initialized")
	}
	query := url.Values{"limit": {strconv.Itoa(maxEventPageSize)}}
	if continueToken != "" {
		query.Set("continue", continueToken)
	}
	payload, err := c.do(ctx, http.MethodGet, "/api/v1/namespaces/"+pathEscape(namespace)+"/events?"+query.Encode(), "", nil)
	if err != nil {
		return nil, "", err
	}
	var list eventList
	if err := json.Unmarshal(payload, &list); err != nil {
		return nil, "", fmt.Errorf("decode events response: %w", err)
	}
	out := make([]EventRecord, 0, len(list.Items))
	for _, item := range list.Items {
		first := item.FirstTimestamp
		for _, at := range []time.Time{item.EventTime, item.LastTimestamp, item.Metadata.CreationTimestamp} {
			if first.IsZero() {
				first = at
			}
		}
		last := item.LastTimestamp
		if item.Series != nil && item.Series.LastObservedTime.After(last) {
			last = item.Series.LastObservedTime
		}
		if last.Before(first) {
			last = first
		}
		out = append(out, EventRecord{
			UID: strings.TrimSpace(item.Metadata.UID), Type: item.Type, Reason: item.Reason, Message: item.Message, Host: strings.TrimSpace(item.Source.Host),
			Kind: item.InvolvedObject.Kind, Namespace: item.InvolvedObject.Namespace, Name: item.InvolvedObject.Name, First: first.UTC(), Last: last.UTC(),
		})
	}
	return out, list.Metadata.Continue, nil
}
