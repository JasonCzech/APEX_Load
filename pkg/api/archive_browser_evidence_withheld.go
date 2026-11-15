package api

import (
	"sort"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// A browser context that withholds screenshots or its HAR because the run
// holds secret-store material (a project secret, or a typed override
// credential sealed as a run secret) reports a warning code once, in a step's
// protocol_evidence.warnings. The run report lists each code with readable
// text and how many sessions reported it, so missing evidence is explained.

// BrowserEvidenceWithheld is one kind of browser evidence the run's sessions
// withheld for run secret material.
type BrowserEvidenceWithheld struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Sessions int64  `json:"sessions"`
}

// browserEvidenceWithheldMessage is the readable text for an
// evidence-withheld warning code.
func browserEvidenceWithheldMessage(code string) string {
	switch code {
	case protocol.WarningBrowserHARUnavailableRuntimeSecrets:
		return "No HAR was recorded: this run uses secrets (a project secret or a typed override credential stored as a run secret)."
	case protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets:
		return "Screenshots were not kept: this run uses secrets (a project secret or a typed override credential stored as a run secret)."
	}
	return ""
}

type archiveBrowserEvidenceWithheldAccumulator struct {
	sessions map[string]int64
}

func newArchiveBrowserEvidenceWithheldAccumulator() *archiveBrowserEvidenceWithheldAccumulator {
	return &archiveBrowserEvidenceWithheldAccumulator{sessions: map[string]int64{}}
}

func (a *archiveBrowserEvidenceWithheldAccumulator) merge(tx TransactionEvent) {
	var codes []string
	switch typed := tx.ProtocolEvidence["warnings"].(type) {
	case []string:
		codes = typed
	case []any:
		for _, item := range typed {
			if code, ok := item.(string); ok {
				codes = append(codes, code)
			}
		}
	}
	seen := map[string]bool{}
	for _, code := range codes {
		if protocol.IsEvidenceWithheldWarning(code) && !seen[code] {
			seen[code] = true
			a.sessions[code]++
		}
	}
}

// result is the withheld kinds, HAR first, or nil when none was reported.
func (a *archiveBrowserEvidenceWithheldAccumulator) result() []BrowserEvidenceWithheld {
	if len(a.sessions) == 0 {
		return nil
	}
	out := make([]BrowserEvidenceWithheld, 0, len(a.sessions))
	for code, sessions := range a.sessions {
		out = append(out, BrowserEvidenceWithheld{Code: code, Message: browserEvidenceWithheldMessage(code), Sessions: sessions})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}
