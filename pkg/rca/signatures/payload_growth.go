package signatures

import (
	"fmt"
	"math"
)

// payloadMinShare is the least part of the added download time that the added
// bytes, at the time each byte took before, must account for.
const payloadMinShare = 0.5

// PayloadGrowth: a dependency the symptom's actions call began to return more
// bytes per response, so each took longer to download.
var PayloadGrowth = Signature{
	Name:          "payload_growth",
	Title:         "Larger responses",
	Required:      []string{KindPayloadSize},
	Indicators:    []Indicator{{KindPayloadSize, Increase}},
	Symptoms:      []string{KindLatency, KindThroughput},
	Competing:     []string{"network_phase", "downstream_slowdown"},
	Falsification: "the bytes per response are unchanged, or the time per byte rose instead",
	Disproof:      disprovePayload,
	Phases:        []PhaseIndicator{{Phase: PhaseDownload}},
	Extra:         judgePayloadTime,
}

// judgePayloadTime compares what the larger responses add to the symptom's
// download time, each dependency's growth over the time its own calls took to
// download before, with what was added. Without that larger responses are only
// a possible cause, and when they add too little they are not the main one.
func judgePayloadTime(ctx Context, r *Result) {
	if len(r.Supporting) == 0 {
		return
	}
	if ctx.Phase != nil && ctx.Phase.Dominant != "" && ctx.Phase.Dominant != PhaseDownload {
		// The phases say so themselves (judgePhases).
		return
	}
	var download *PhaseGrowth
	if ctx.Phase != nil {
		for i := range ctx.Phase.Grown {
			if ctx.Phase.Grown[i].Phase == PhaseDownload {
				download = &ctx.Phase.Grown[i]
			}
		}
	}
	if download == nil {
		r.Reasons = append(r.Reasons, "nothing measured shows that the symptom's downloads took longer")
		return
	}
	added, known, unknown, minor := 0.0, false, false, true
	for _, o := range r.Supporting {
		switch {
		case !o.Connected:
		case o.Growth <= 0 || !o.DownloadKnown && o.DownloadMs <= 0:
			unknown = true
		default:
			unknown = unknown || !o.DownloadKnown
			known = true
			added += o.DownloadMs * math.Max(o.Growth-1, 0)
			minor = minor && o.Minor
		}
	}
	enough := known && added >= payloadMinShare*download.DeltaMs
	switch {
	case enough && !minor:
		r.PhaseExplained = true
	case unknown || !known:
		r.Reasons = append(r.Reasons, "whether the larger responses account for the added download time is not known")
	case enough:
		r.PhaseContradicted = true
		r.Reasons = append(r.Reasons, "the symptom's own calls whose responses grew account for little of its change")
	default:
		r.PhaseContradicted = true
		r.Reasons = append(r.Reasons, fmt.Sprintf("the larger responses account for about %.0f ms of the %.0f ms added to %s's download time: other downloads grew, or each byte took longer", added, download.DeltaMs, ctx.Phase.Transaction))
	}
	if r.PhaseContradicted {
		r.Score -= ctx.weights().PenaltyPhase
	}
}
