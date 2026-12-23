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
	Required:      []string{KindPayloadSize},
	Indicators:    []Indicator{{KindPayloadSize, Increase}},
	Symptoms:      []string{KindLatency, KindThroughput},
	Competing:     []string{"network_phase", "downstream_slowdown"},
	Falsification: "the bytes per response are unchanged, or the time per byte rose instead",
	Phases:        []PhaseIndicator{{Phase: PhaseDownload}},
	Extra:         judgePayloadTime,
}

// judgePayloadTime compares the growth of the responses with that of the
// symptom's download time. Without the latter larger responses are only a
// possible cause, and when each byte took longer they are not the main one.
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
	growth := 0.0
	for _, o := range r.Supporting {
		if o.Connected {
			growth = math.Max(growth, o.Growth)
		}
	}
	switch {
	case download == nil:
		r.Reasons = append(r.Reasons, "nothing measured shows that the symptom's downloads took longer")
	case !download.FromKnown || growth <= 0:
		r.Reasons = append(r.Reasons, "whether the larger responses account for the added download time is not known")
	case download.FromMs*(growth-1) < payloadMinShare*download.DeltaMs:
		r.Score -= penaltyPhase
		r.PhaseContradicted = true
		r.Reasons = append(r.Reasons, fmt.Sprintf("%s's download time grew from %.0f ms by %s while the responses grew %.1f times: each byte took longer", ctx.Phase.Transaction, download.FromMs, signedMs(download.DeltaMs), growth))
	default:
		r.PhaseExplained = true
	}
}
