package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

// Each table holds both kinds of mistake for the rules it is of: false claims that
// must be refused and true ones that must pass.

func TestNarrationClaimsReadEveryWordForMoving(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceMedium)
	var sentences []narrationSentence
	for _, down := range []string{"plummeted", "plunged", "sank", "tumbled", "eased", "slid", "slumped", "collapsed", "cratered", "nosedived", "receded", "subsided", "dwindled", "slipped"} {
		sentences = append(sentences, narrationSentence{cited("Checkout p95 latency "+down+" by 300 ms", narrationSlowed), false},
			narrationSentence{cited("Cart throughput "+down+" by 20/s", narrationCart), true})
	}
	for _, up := range []string{"soared", "skyrocketed", "rocketed", "ballooned", "swelled", "escalated", "exploded", "leapt", "leaped"} {
		sentences = append(sentences, narrationSentence{cited("Checkout p95 latency "+up+" by 300 ms", narrationSlowed), true},
			narrationSentence{cited("Cart throughput "+up+" by 20/s", narrationCart), false})
	}
	checkNarrationSentences(t, bundle, append(sentences, []narrationSentence{
		// A verb no list holds says no direction, and its amount none either.
		{cited("Checkout p95 latency zigged by 300 ms", narrationSlowed), false},
		{cited("Checkout p95 latency differed by 300 ms", narrationSlowed), true},
		{cited("Checkout p95 latency changed by 300 ms", narrationSlowed), true},
		{cited("Checkout p95 latency moved by +300 ms", narrationSlowed), true},
		{cited("Checkout p95 latency rose (300 ms slower)", narrationSlowed), true},
		{cited("Checkout p95 latency rose (300 ms worse)", narrationSlowed), true},
		{cited("Checkout p95 latency rose (300 ms faster)", narrationSlowed), false},
		{cited("Checkout p95 latency rose (200 ms slower)", narrationSlowed), false},
	}...))
}

func TestNarrationClaimsReadAmountsInWords(t *testing.T) {
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceMedium), []narrationSentence{
		{cited("Checkout p95 latency rose by a third", narrationSlowed), false},
		{cited("Checkout p95 latency rose by over a third", narrationSlowed), false},
		{cited("Checkout p95 latency rose by two thirds", narrationSlowed), false},
		{cited("Checkout p95 latency rose a fifth", narrationSlowed), false},
		{cited("Checkout p95 latency was a tenth higher", narrationSlowed), false},
		{cited("Checkout p95 latency rose by a factor of ten", narrationSlowed), false},
		{cited("Checkout p95 latency rose to ten times its baseline", narrationSlowed), false},
		{cited("Checkout p95 latency rose to several times the baseline", narrationSlowed), false},
		{cited("Checkout p95 latency rose by more than a second", narrationSlowed), false},
		{cited("Checkout p95 latency rose by nearly one second", narrationSlowed), false},
		{cited("Checkout p95 latency rose to over a minute", narrationSlowed), false},
		{cited("Checkout p95 latency rose by 300 ms in the third stage", narrationSlowed), true},
		{cited("Checkout p95 latency rose by 300 ms for a third reason", narrationSlowed), true},
		{cited("Checkout p95 latency rose by 300 ms a second time", narrationSlowed), true},
		{cited("Checkout p95 latency rose by 300 ms a second", narrationSlowed), false},
		{"Look at a third host before the next run.", true},
		{"Repeat the run three times.", true},
		{"The third thing to try is more connections.", true},
	})
}

func TestNarrationClaimsReadDoubtInAConfidence(t *testing.T) {
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		var sentences []narrationSentence
		for _, doubt := range []string{"This lowers", "The analysis lacks", "This undermines", "The missing host metrics reduce", "This weakens", "That erodes", "We are losing", "I have shaky", "There is limited"} {
			sentences = append(sentences, narrationSentence{cited(doubt+" confidence in resource pressure", narrationLead), true})
		}
		high := confidence == rca.ConfidenceHigh
		checkNarrationSentences(t, narrationCorpusBundle(confidence), append(sentences, []narrationSentence{
			{cited("There is excellent confidence in resource pressure", narrationLead), high},
			{cited("The confidence in resource pressure is excellent", narrationLead), high},
			{cited("The confidence in resource pressure remains rock-solid", narrationLead), high},
			{cited("The confidence in resource pressure is open to question", narrationLead), true},
			{cited("The confidence in resource pressure is overstated", narrationLead), true},
			{cited("The confidence in resource pressure is not excellent", narrationLead), true},
			{cited("The confidence in resource pressure is shaky", narrationLead), true},
			{cited("The confidence in resource pressure is "+confidence, narrationLead), true},
			{cited("I am convinced of resource pressure", narrationLead), high},
			{cited("I am persuaded of resource pressure", narrationLead), high},
			{cited("I am not convinced of resource pressure", narrationLead), true},
			{cited("I am not fully convinced of resource pressure", narrationLead), true},
			{cited("I would need to be convinced of resource pressure", narrationLead), true},
		}...))
	}
}

func TestNarrationClaimsReadALimitInEveryWord(t *testing.T) {
	failed := narrationCorpusBundle(rca.ConfidenceMedium)
	passed := narrationCorpusBundle(rca.ConfidenceMedium)
	observed := 2900.0
	target := &passed.Assessment.Anomalies[1].Targets[0]
	target.Status, target.Observed = rca.TargetPass, &observed
	for _, of := range []struct {
		bundle RCABundle
		met    bool
	}{{failed, false}, {passed, true}} {
		checkNarrationSentences(t, of.bundle, []narrationSentence{
			{cited("Checkout p95 latency barely met its target", narrationSlowed), of.met},
			{cited("Checkout p95 latency scarcely met its target", narrationSlowed), of.met},
			{cited("Checkout p95 latency barely breached its limit", narrationSlowed), !of.met},
			{cited("Checkout p95 latency not only breached its limit but took minutes to recover", narrationSlowed), !of.met},
			{cited("Checkout p95 latency not merely missed its target", narrationSlowed), !of.met},
			{cited("Checkout p95 latency met its SLO", narrationSlowed), of.met},
			{cited("Checkout p95 latency complied with its SLA", narrationSlowed), of.met},
			{cited("Checkout p95 latency was compliant with its objective", narrationSlowed), of.met},
			{cited("Checkout p95 latency was not compliant with its SLO", narrationSlowed), !of.met},
			{cited("Checkout p95 latency breached", narrationSlowed), !of.met},
			{cited("Checkout p95 latency did not breach", narrationSlowed), of.met},
		})
	}
}

func TestNarrationClaimsReadAFailureToRecover(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceMedium)
	var sentences []narrationSentence
	for _, not := range []string{"failed to recover", "has yet to recover", "was unable to recover", "failed to return to its baseline", "fails to fully recover"} {
		sentences = append(sentences, narrationSentence{cited("Checkout p95 latency "+not, narrationSlowed), false}, narrationSentence{cited("Cart throughput "+not, narrationCart), true})
	}
	checkNarrationSentences(t, bundle, append(sentences, []narrationSentence{
		{cited("Checkout p95 latency did not fail to recover", narrationSlowed), true},
		{cited("Cart throughput did not fail to recover", narrationCart), false},
		{cited("Cart throughput fell by 20/s and failed to recover", narrationCart), true},
	}...))
}

// A recovery in the sentence does not make a denied change pass: only the denial that
// belongs to the recovery is of the recovery.
func TestNarrationClaimsRefuseADeniedChangeBesideARecovery(t *testing.T) {
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceMedium), []narrationSentence{
		{cited("Checkout p95 latency did not rise by 300 ms before it recovered", narrationSlowed), false},
		{cited("Checkout p95 latency never rose by 300 ms and ended", narrationSlowed), false},
		{cited("Checkout p95 latency didn't rise and recovered", narrationSlowed), false},
		{cited("Checkout p95 latency did not rise by 300 ms and is back to normal", narrationSlowed), false},
		{cited("Checkout p95 latency did not rise by 300 ms and did not fail to recover", narrationSlowed), false},
		{cited("Checkout p95 latency rose by 300 ms with no recovery", narrationSlowed), false},
		{cited("Cart throughput did not fall by 20/s and failed to recover", narrationCart), false},
		{cited("Cart throughput did not fall by 20/s and had not recovered", narrationCart), false},
		{cited("Checkout p95 latency rose by 300 ms and recovered", narrationSlowed), true},
		{cited("Checkout p95 latency rose by 300 ms and did not fail to recover", narrationSlowed), true},
		{cited("Checkout p95 latency rose by 300 ms and did not once fail to return to its baseline", narrationSlowed), true},
		{cited("Cart throughput fell by 20/s and had not yet recovered", narrationCart), true},
		{cited("Cart throughput fell by 20/s and never returned to normal", narrationCart), true},
	})
}

// What a sentence with a change and a recovery may deny: nothing of the change, in
// whatever words, but that somebody had to step in.
func TestNarrationClaimsWhatIsDeniedBesideAChange(t *testing.T) {
	var sentences []narrationSentence
	slowed := func(said string, valid bool) {
		sentences = append(sentences, narrationSentence{cited("Checkout p95 latency "+said, narrationSlowed), valid})
	}
	cart := func(said string, valid bool) {
		sentences = append(sentences, narrationSentence{cited("Cart throughput "+said, narrationCart), valid})
	}
	for _, denial := range []string{"failed to", "refused to", "was unable to", "was not able to", "has yet to", "failed to even", "failed to noticeably", "did not", "never", "didn't"} {
		slowed(denial+" rise by 300 ms and recovered", false)
		slowed(denial+" rise by 300 ms", false)
		slowed(denial+" rise", false)
		slowed(denial+" change and recovered", false)
		cart(denial+" fall by 20/s and failed to recover", false)
	}
	for _, said := range []string{"failed to go up by 300 ms and recovered", "failed to become slower and recovered", "avoided rising by 300 ms and recovered", "stopped short of a rise of 300 ms and recovered",
		"failed to get worse and recovered", "failed to show a rise of 300 ms and recovered", "rose by 300 ms and recovered without ever rising", "recovered without a rise of 300 ms",
		"rose by 300 ms and recovered without breaching its limit", "rose by 300 ms without a recovery", "rose by 300 ms with no recovery", "rose by 300 ms and recovered with no change",
		"rose by 300 ms and recovered without impact", "rose by 300 ms and recovered without a restart", "did not rise by 300 ms and recovered without intervention",
		"failed to rise by 300 ms and recovered without intervention", "never recovered without intervention after it rose by 300 ms"} {
		slowed(said, false)
	}
	for _, said := range []string{"without intervention", "without any manual intervention", "with no intervention", "without operator action", "with no outside help"} {
		slowed("rose by 300 ms and recovered "+said, true)
		slowed("recovered "+said+" after it rose by 300 ms", true)
		// It had not recovered at all.
		cart("fell by 20/s and recovered "+said, false)
	}
	// Whatever governs the change and says that it did not come, or only would have.
	for _, said := range []string{"recovered instead of rising by 300 ms", "recovered rather than rising by 300 ms", "recovered rather than rise by 300 ms", "was far from rising by 300 ms and recovered", "was far from a rise of 300 ms and recovered",
		"nearly rose by 300 ms and recovered", "almost rose by 300 ms and recovered", "very nearly rose by 300 ms", "all but rose by 300 ms", "came close to rising by 300 ms", "was close to a rise of 300 ms", "was on the verge of a rise of 300 ms",
		"would have risen by 300 ms", "could have risen by 300 ms and recovered", "should have risen by 300 ms", "would rise by 300 ms", "was expected to rise by 300 ms", "was about to rise by 300 ms", "threatened to rise by 300 ms", "tended to rise by 300 ms",
		"was kept from rising by 300 ms", "was prevented from rising by 300 ms and recovered", "escaped a rise of 300 ms", "resisted a rise of 300 ms", "recovered in place of rising by 300 ms", "recovered as if it had risen by 300 ms",
		"would have recovered if it had risen by 300 ms", "would have recovered had it risen by 300 ms", "rose by 300 ms and nearly recovered", "rose by 300 ms and would have recovered", "would have changed", "nearly changed", "recovered instead of changing"} {
		slowed(said, false)
	}
	free := func(text string, valid bool) {
		sentences = append(sentences, narrationSentence{cited(text, narrationSlowed), valid})
	}
	for _, text := range []string{"If it had risen by 300 ms, Checkout p95 latency would have recovered", "Had it risen by 300 ms, Checkout p95 latency would have recovered", "Had Checkout p95 latency risen by 300 ms, it would have recovered",
		"If Checkout p95 latency rose by 300 ms, it recovered", "Unless Checkout p95 latency rose by 300 ms, it recovered", "A rise of 300 ms in Checkout p95 latency was avoided", "The slowdown of Checkout p95 latency was narrowly averted",
		"The team scaled out and avoided the slowdown of Checkout p95 latency", "The team managed to avoid the slowdown of Checkout p95 latency"} {
		free(text, false)
	}
	// That it did happen, in the forms the rule looks at.
	for _, said := range []string{"began to rise by 300 ms", "started to slowly rise", "was seen to rise by 300 ms", "went on rising", "began rising", "recovered after rising by 300 ms", "recovered from a rise", "recovered from the slowdown",
		"rose by 300 ms before it recovered", "had risen by 300 ms", "had already risen by 300 ms and recovered", "showed a rise", "saw a rise", "showed a 300 ms rise", "was up by 300 ms and it had recovered"} {
		slowed(said, true)
	}
	// A recommendation is no claim of what happened; what it says beside is.
	for _, text := range []string{"Scale the service out to avoid the slowdown of Checkout p95 latency", "Scale out the service to avoid a 300 ms rise in Checkout p95 latency", "Add more replicas to prevent the slowdown of Checkout p95 latency",
		"Raise the connection limit to avoid a rise in Checkout p95 latency", "Reduce the pool wait to avoid the slowdown of Checkout p95 latency", "Add an index to reduce Checkout p95 latency", "Consider adding a replica to lower Checkout p95 latency",
		"We recommend scaling the service out to avoid the slowdown of Checkout p95 latency", "Next, add a replica to keep Checkout p95 latency", "Scale the service out if Checkout p95 latency rises by 300 ms again"} {
		free(text, true)
	}
	for _, text := range []string{"Scale the service out to avoid the 500 ms slowdown of Checkout p95 latency", "Scale the service out to avoid the drop in Checkout p95 latency", "Scale the service out, as Checkout p95 latency fell by 300 ms",
		"Scale the service out, as Checkout p95 latency avoided rising by 300 ms", "Scale the service out, as Checkout p95 latency recovered instead of rising by 300 ms", "Reduce the pool, as Checkout p95 latency did not rise"} {
		free(text, false)
	}
	slowed("rose by 300 ms and did not fail to recover", true)
	slowed("rose by 300 ms and recovered", true)
	cart("fell by 20/s and was unable to recover", true)
	cart("fell by 20/s and has yet to return to normal", true)
	cart("fell by 20/s and never recovered", true)
	cart("fell by 20/s with no recovery", true)
	bundle := narrationCorpusBundle(rca.ConfidenceMedium)
	checkNarrationSentences(t, bundle, sentences)
	// What the product says of a recovery passes as it stands.
	told := 0
	for _, claim := range narrativeOf(&bundle.Assessment).Claims {
		if claim.Kind == rcaClaimWhen {
			told++
			checkNarrationSentences(t, bundle, []narrationSentence{{cited(strings.TrimSuffix(claim.Text, "."), claim.References...), true}})
		}
	}
	if told == 0 {
		t.Error("the narrative says nothing of when")
	}
}

func TestNarrationClaimsTellWhatIsSeenFromWhatActs(t *testing.T) {
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium} {
		checkNarrationSentences(t, narrationCorpusBundle(confidence), []narrationSentence{
			{cited("Users saw increased Checkout p95 latency", narrationSlowed), true},
			{cited("The run showed reduced Cart throughput", narrationCart), true},
			{cited("The devices reported increased Checkout p95 latency", narrationSlowed), true},
			{cited("The team found reduced Cart throughput", narrationCart), true},
			{cited("The release increased Checkout p95 latency", narrationSlowed), false},
			{cited("The new cache reduced Cart throughput", narrationCart), false},
			{cited("The new release strangled Checkout p95 latency", narrationSlowed), false},

			{cited("Checkout p95 latency was slowed by the new release", narrationSlowed), false},
			{cited("Checkout p95 latency was increased by the new release", narrationSlowed), false},
			{cited("Checkout p95 latency was badly degraded by a deployment", narrationSlowed), false},
			{cited("Cart throughput was reduced by the proxy", narrationCart), false},
			{cited("Checkout p95 latency was increased by 300 ms", narrationSlowed), true},
			{cited("Checkout p95 latency was increased by about 300 ms", narrationSlowed), true},

			{cited("Resource pressure, linked to the release, sank Cart throughput", narrationLead, narrationCart), false},
			{cited("Resource pressure, linked to the release, sank Checkout p95 latency", narrationLead, narrationSlowed), false},
			{cited("Resource pressure, linked to no release, strangled Checkout p95 latency", narrationLead, narrationSlowed), false},
			{cited("Resource pressure, linked to the release, broke Checkout p95 latency", narrationLead, narrationSlowed), false},
			{"Resource pressure did it.", false},
			{"Resource pressure is the explanation.", false},
			{"Resource pressure is the real offender.", false},
			{"Resource pressure shut the service down.", false},
			{"Resource pressure took the service down.", false},
			{"Check whether resource pressure is the explanation.", true},
			{"Resource pressure-related metrics are missing.", true},
			{"Resource pressure is worth a look, and profiling it is cheap.", true},
			{"Resource pressure measured on other hosts should be compared.", true},
			{"Resource pressure strangled the service.", false},
		})
	}
}

func TestNarrationClaimsSeeThroughSpacesAndLetters(t *testing.T) {
	var sentences []narrationSentence
	for _, space := range []string{"\u00a0", "\u2002", "\u2003", "\u2009", "\u202f", "\u3000"} {
		sentences = append(sentences, narrationSentence{cited("Checkout p95 latency rose by 300 ms due"+space+"to the database", narrationSlowed), false},
			narrationSentence{cited("Checkout p95 latency rose by 300"+space+"ms", narrationSlowed), true})
	}
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceMedium), append(sentences, []narrationSentence{
		{cited("Checkout p95 latency \ua730\u1d07\u029f\u029f", narrationSlowed), false},
		{cited("Checkout p95 latency rose\u2028by 300 ms", narrationSlowed), false},
		{cited("Checkout p95 latency rose by 300 ms, Žižka found", narrationSlowed), true},
	}...))
}
