package api

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/jasonczech/apexload/pkg/rca"
)

// Version 2 of the narration check. Every claim answers for itself: what it
// states must be cited, and its numbers, times, directions and causes are held
// against the very things it cites, not against the bundle at large.
//
// It is for critiques: texts of a person or an agent, shown as theirs. They may hold
// opinions the check does not read, and it does not know every wording by which a cause
// can be claimed (TestNarrationClaimsKnownLimits), so passing it makes no text the
// analysis's own. That is why nothing here has a model write one.

// The kinds of issue version 2 adds.
const (
	narrationMissingCitation  = "missing_citation"
	narrationWrongBinding     = "wrong_binding"
	narrationOverstatedCause  = "overstated_cause"
	narrationWrongSignature   = "wrong_signature"
	narrationUncheckedWording = "unchecked_wording"
)

// narrationWordSet splits a list of words.
func narrationWordSet(words string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(words) {
		out[word] = true
	}
	return out
}

var (
	narrationUp   = narrationWordSet("rose rise rises risen rising increase increased increases increasing grew grow grows grown growing growth climb climbed climbs climbing jump jumped jumps jumping spike spiked spikes surge surged surges higher up elevated soared soar soars soaring skyrocketed skyrockets rocketed ballooned balloons swelled swells escalated escalates exploded explodes leapt leaped leaps")
	narrationDown = narrationWordSet("fell fall falls fallen falling decrease decreased decreases decreasing drop dropped drops dropping decline declined declines declining lower lowered reduced reduction shrank shrink shrunk down dip dipped plummeted plummet plummets plummeting plunged plunge plunges plunging sank sinks sinking sunk tumbled tumbles tumbling eased slid slumped slumps collapsed collapses cratered nosedived receded subsided dwindled dwindles slipped")
	// Slow and fast are of times, worse and better of failures too.
	narrationSlow   = narrationWordSet("slow slowed slower slows slowing slowdown longer")
	narrationFast   = narrationWordSet("fast faster shorter sped")
	narrationWorse  = narrationWordSet("worse worsened worsening degraded degrade degradation regressed regression")
	narrationBetter = narrationWordSet("better improved improve improvement improving")
	// A listed change did change.
	narrationCalm    = narrationWordSet("stable steady unchanged flat constant normal healthy unaffected stayed remained")
	narrationChanged = narrationWordSet("change changed changes moved shifted")
	narrationNegator = narrationWordSet("not no never none neither nor without cannot hardly barely scarcely un non false untrue wrong incorrect opposite")
	narrationBreach  = narrationWordSet("breached breach breaches breaching failed fail fails failing missed miss misses missing violated violate violates violating exceeded exceed exceeds")
	narrationMet     = narrationWordSet("met meet meets meeting passed satisfied satisfies satisfy complied comply complies complying compliant honoured honored adhered")
	narrationLimit   = narrationWordSet("limit limits target targets threshold sla slas slo slos objective objectives")
	narrationMetrics = narrationWordSet("latency throughput error errors failure failures cpu memory median average mean disk network heap queue lag")
	narrationFiller  = narrationWordSet("about around roughly approximately the a an its ~")
	narrationBound   = narrationWordSet("over under above below more less than least most nearly almost up until beyond exceeding < > ≤ ≥")
	// Amounts in words escape the comparison with the bundle's.
	narrationAmount   = narrationWordSet("hundred hundreds thousand thousands million dozen dozens half halved quarter double doubled doubles doubling triple tripled tripling quadrupled twice fold twenty thirty forty fifty sixty seventy eighty ninety")
	narrationOtherDay = narrationWordSet("yesterday today tomorrow tonight midnight noon midday overnight monday tuesday wednesday thursday friday saturday sunday")
	narrationCertain  = narrationWordSet("certain certainly certainty definitely definitive definitively clearly undoubtedly doubt doubtless proven proves prove proved proof confirmed confirms surely sure obviously unquestionably conclusively undeniably must guaranteed always only solely entirely purely exclusively")
	narrationProof    = narrationWordSet("proven proves prove proved proof confirmed confirms")
	narrationSmall    = map[string]float64{"zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12,
		"thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19}
	// What an analysis lists or a run counts, so that a number of them is a claim.
	narrationTallied = narrationWordSet("devices hosts services transactions components containers pods nodes users vusers runs errors requests anomalies causes databases queries crashes restarts generators regions endpoints")
	// Words for an amount that say no number.
	narrationVague = narrationWordSet("several few couple many multiple some numerous countless")
	// What a sentence says of a series beside how it moved.
	narrationState      = narrationWordSet("recovered recover recovers began begin begins started is was were has had did does ended stays remains")
	narrationCounted    = narrationWordSet("hypotheses hypothesis symptoms symptom targets slas series")
	narrationPercentile = regexp.MustCompile(`^p\d{1,2}$|^p99\d*$`)
	narrationGrammar    = narrationWordSet("the a an it its and or which that this is was were be been had has have in on at by to from for with of as but if because due may might could can than then began started starting beginning since ended end recovered recovering ongoing persisted continued changed baseline run analysis bursts short slowest results against compared relative before after between hypothesis leading cause caused causes likely probably possibly consistent coincided confidence high medium moderate low valid invalid suspect rank ranked observed reached hit uncertainty root")

	// "By a third", "a fifth of it": an amount, where no other word says a third what.
	narrationFraction = narrationWordSet("third thirds fourth fourths fifth fifths sixth sixths seventh sevenths eighth eighths ninth ninths tenth tenths")
	narrationThan     = narrationWordSet("higher lower slower faster longer shorter more less worse better larger smaller greater bigger")
	// Words that see or tell of a change: "users saw increased latency". What follows
	// them describes it, and they do nothing to it.
	narrationPerceived = narrationWordSet("saw see sees seeing seen showed show shows showing shown reported report reports reporting found find finds observed observe observes recorded record records experienced experience experiences suffered suffer suffers noticed notice noted detected detect detects revealed reveals measured indicates indicated faced")

	narrationFold = func() map[string]bool {
		out := map[string]bool{"manyfold": true}
		for word := range narrationSmall {
			out[word+"fold"] = true
		}
		return out
	}()

	narrationReserved = func() map[string]bool {
		out := map[string]bool{}
		for _, set := range []map[string]bool{narrationUp, narrationDown, narrationSlow, narrationFast, narrationWorse, narrationBetter, narrationCalm, narrationChanged, narrationNegator, narrationFraction, narrationBreach, narrationMet, narrationLimit,
			narrationMetrics, narrationFiller, narrationBound, narrationAmount, narrationFold, narrationOtherDay, narrationCertain, narrationCounted, narrationGrammar, narrationMonthNames} {
			for word := range set {
				out[word] = true
			}
		}
		for word := range narrationSmall {
			out[word] = true
		}
		return out
	}()
)

// narrationOtherLevels are the confidences a claim states in words that are no level of
// the analysis's, as narrationLevel's matches: each says at least high.
func narrationOtherLevels(form string) (out [][]string) {
	for _, of := range []*regexp.Regexp{narrationConfidence, narrationConfidenceIs, narrationConfidenceSaid} {
		for _, m := range of.FindAllStringSubmatch(form, -1) {
			word := m[1]
			if narrationLevelWord[word] || of == narrationConfidence && (narrationOfNoLevel[word] || narrationNegates(word) || narrationHelping[word] || !narrationNames(word) || narrationFiller[word] || strings.HasSuffix(word, "'s") || strings.Contains(word, "§")) {
				continue
			}
			if of == narrationConfidenceSaid && (narrationNoHigh[word] || narrationOfNoLevel[word] || narrationNegates(word) || narrationHelping[word] || !narrationNames(word) || narrationFiller[word] || narrationSmall[word] > 0 ||
				strings.HasSuffix(word, "ed") || strings.HasSuffix(word, "ing") || strings.Contains(word, "§")) {
				continue
			}
			qualifier := ""
			if narrationWhole[word] {
				qualifier = "very "
			}
			out = append(out, []string{m[0], qualifier, rca.ConfidenceHigh, "", ""})
		}
	}
	return out
}

func narrationNegates(word string) bool {
	return narrationNegator[word] || strings.HasSuffix(word, "n't")
}

// The placeholders of a claim's plain form: a series named whole, another series
// or target, a signature, a graph node, a number and a moment.
const (
	narrationFormSeries    = "§n"
	narrationFormOther     = "§o"
	narrationFormSignature = "§s"
	narrationFormNode      = "§k"
	narrationFormNumber    = "§d"
	narrationFormMoment    = "§t"
)

const (
	narrationStrong = `(?:caused|causes|cause|causing|because|due to|owing to|led to|leads to|leading to|lead to|results in|resulted in|resulting in|resulted from|results from|result of|results of|stems from|stemmed from|stem from|triggered|triggers|trigger|triggering|drove|drives|drive|driven|driving|explained|explains|explain|accounts for|accounted for|account for|responsible for|to blame|blamed|culprit|reason for|the reason|source of|origin of|originated|attributed to|attributable to|behind|thanks to|produced|induced|brought about|made|forced|pushed|sent|is why|was why|at fault|fault of|comes from|came from|coming from)`
	// narrationOpenVerbs cause something only where a signature is named.
	narrationOpenVerbs = `^(?:made|forced|pushed|sent|behind|produced|trigger|drive|is why|was why|at fault|fault of|comes from|came from|coming from)$`
	// narrationSurely are the adverbs of what is certain.
	narrationSurely = `(?:certainly|definitely|definitively|clearly|undoubtedly|doubtless|surely|obviously|unquestionably|conclusively|undeniably)`
	// narrationIrregular are verbs that act on a thing without looking like one.
	narrationIrregular = `(?:sank|sinks|sunk|froze|freezes|struck|strikes|blew|blows|tore|tears|threw|throws|shut|shuts|crippled|strangled)`
	// narrationActs are the ways a thing moves another: "slowed Checkout".
	narrationActs = `(?:raise|raises|raised|raising|increase|increases|increased|increasing|slow|slows|slowed|slowing|degrade|degrades|degraded|degrading|worsen|worsens|worsened|worsening|lower|lowers|lowered|lowering|reduce|reduces|reduced|reducing|drop|drops|dropped|dropping|lengthen|lengthens|lengthened|affect|affects|affected|affecting|hurt|hurts|hit|hits|broke|breaks|starved|starves|delayed|delays|blocked|blocks|failed|fails|spiked|jumped|shrank|decreased|decreases|decrease|changed|changes|moved|moves|` + narrationIrregular + `)`
)

var (
	narrationStrongCause = regexp.MustCompile(`(?:^| )(` + narrationStrong + `)(?: |$)`)
	narrationWeakVerb    = regexp.MustCompile(narrationOpenVerbs)
	// A cause that acts on a series is one, whatever the verb.
	narrationActing    = regexp.MustCompile(`§s(?: on §k)?(?: \S+)*? (` + narrationActs + `) (?:(?:the|its|both|also) )?§[no]`)
	narrationActingAny = regexp.MustCompile(`(?:^| )(` + narrationActs + `) (?:(?:the|its|both|also) )?§[no](?: |$)`)
	// A cause that a verb the check does not know has do something to the change, or that
	// is the problem. Right after the cause or its pronoun any word is a verb; after a
	// comma or "and" it must look like one, for "to relieve it, give it memory" asks.
	narrationUnreadVerb = regexp.MustCompile(`(?:^| )(?:(?:(?:§s(?: on §k)?|which|that)(?: (\p{L}+ly))? (\p{L}+))|(?:(?:,|and|but|then|it)(?: (\p{L}+ly))? (\p{L}+(?:ed|ing|[^su]s)|` + narrationIrregular + `|broke|hit|hurt|drove|brought|took))) (?:(?:the|its|both|also) )?(?:§[no]|it|them)(?: |$)`)
	narrationUnreadBy   = regexp.MustCompile(`(?:^| )(\p{L}+) by (?:the |an? )?§s(?: |$)`)
	narrationUnreadThe  = regexp.MustCompile(`^(?:(?:so|then|this|that|the) )?§s(?: on §k)? (\p{L}+ed|` + narrationIrregular + `|broke|hurt|brought)(?: (\S+))?(?: |$)`)
	// The passive of the same verbs, by a thing that is no amount and no time.
	narrationActedOn = regexp.MustCompile(`(?:^| )(?:is|are|was|were|be|been|being|got|gets)(?: \p{L}+ly)? ((?:raised|increased|slowed|degraded|worsened|lowered|reduced|dropped|lengthened|affected|hurt|hit|broken|starved|delayed|blocked|decreased|changed|moved|sunk|struck|crippled|strangled|shut down|torn|frozen|thrown) by) (?:the |an? |our |your |this |that |its )?(\S+)(?: |$)`)
	// What may follow "by" beside a cause: how much, and when.
	narrationNoActor = narrationWordSet("§d §t about around roughly approximately over under above below more less than least most nearly almost up at as end start time then now same margin amount factor half several few couple many some much lot minute minutes second seconds hour hours point points percent design hand comparison contrast far itself themselves")
	// A participle that says which thing, not what it did: "retries configured in the
	// client", "resource pressure-related metrics".
	narrationWhichOne = narrationWordSet("in on at for with within across to from during after before since by per")
	narrationFinite   = narrationWordSet("is was would will can could should may might must helps helped needs needed takes took costs cost shows showed gives gave")
	narrationProblem  = regexp.MustCompile(`(?:§s(?: on §k)?|(?:^| )(?:which|that|it)) (?:is|was)(?: \p{L}+ly)? (?:the|our|your) (?:(?:\p{L}+ )?(?:problem|issue|trouble)|(?:(?:real|actual|true|only|sole|full|whole|simple|obvious) )?(?:explanation|answer|reason|offender))(?: |$)` +
		`|§s(?: on §k)? did (?:it|this|that)(?: [^\s\p{L}\p{N}§_]+| $|$)|§s(?: on §k)? (?:took|brought|knocked) (?:\S+ ){1,3}?(?:down|offline)(?: |$)`)
	narrationNoVerb = narrationWordSet("we i you they he she did cited noted reported observed measured found followed preceded accompanied ranked listed coincided appeared seemed looked remained stayed occurred happened existed emerged started ended needed deserved warranted increased decreased dropped declined changed persisted continued recovered matched suggested most more less regarding concerning considering seeing being during")
	// A series that moved from, under or as a cause is caused by it.
	narrationJoined = regexp.MustCompile(`(?:^| )(from|under|via|through|given|amid|as) (?:the |an? )?§s(?: |$)`)
	// What is said of a hypothesis itself: how sure it is, and that it leads.
	narrationOfItself = regexp.MustCompile(`confidence in (?:the |an? )?§s|§s(?: on §k)? (?:has|had|is|was|with|of) (?:\S+ )?(?:high|medium|moderate|low) confidence|§s(?: on §k)? (?:is|was|remains) (?:\S+ ){0,2}?(?:leading|top|main|primary|strongest|best|principal|key|likeliest) (?:\S+ )?(?:hypothesis|hypotheses|cause|causes|explanation|suspect)`)
	narrationTurn     = regexp.MustCompile(`(?:^| )(?:but|however|yet|though|although|while|instead|rather|and|only)(?: |$)`)
	// A cause that follows its verb, as against one that comes before it.
	narrationPassive = regexp.MustCompile(`^(?:because|due to|owing to|resulted from|results from|result of|results of|stems from|stemmed from|stem from|originated|attributed to|attributable to|thanks to|fault of|comes from|came from|coming from|from|under|via|through|given|amid|as)$`)
	narrationBy      = regexp.MustCompile(`^(?: in part| directly)? by(?: |$)`)
	// A denial stands right before what it denies: "is not the root cause of", "is
	// unlikely to have caused". "Not the only cause" and "not the main cause" are none.
	narrationDenied = regexp.MustCompile(`(?:^| )(?:not|never|cannot|unlikely|\S*n't)(?: (?:have|has|been|be|necessarily|directly|to|the|an?|any|root|real|actual|true|direct|likely|probable|what|is|was))*$`)
	// Words that deny by themselves that two things go together.
	narrationApart = regexp.MustCompile(`(?:^| )(unrelated to|independent of|unexplained by|nothing to do with)(?: |$)`)
	// "Did not cause it alone" and "does not explain all of it" say that it had a
	// part, and "that it did not is false" that it did. Neither is
	// so of "not at all" and "most likely did not".
	narrationPartly    = narrationWordSet("alone only solely entirely exclusively purely just itself own all whole wholly entire full fully complete completely total totally altogether every everything isolation both most mostly much some many part partly partially half false untrue wrong incorrect")
	narrationNextPoint = regexp.MustCompile(`(?:^| )(?:[;:]|so|therefore|hence)(?: |$)`)
	// The same words after a denial's own clause, which narrationTakesBack reads: some
	// limit whatever follows them, and an amount does where nothing follows that it
	// could be of. The leads may stand before either.
	narrationLimits    = narrationWordSet("only solely alone entirely wholly fully completely totally partly partially mostly altogether")
	narrationAmounts   = narrationWordSet("all most much some many half part whole full itself own everything every isolation")
	narrationLimitLead = narrationWordSet("at least though however but or and not just except save if even by on in its of for to a the extent degree")
	narrationTakenBack = regexp.MustCompile(`(?:^| )as a whole(?: |$)|(?:^| )(?:false|untrue|wrong|incorrect)(?: |$)`)
	// Where what is denied ends, for the words that say how much of it is.
	narrationObjectEnd = regexp.MustCompile(`(?:^| )(?:[^\s\p{L}\p{N}§_]+|and|but|however|yet|though|although|while|whereas|because|so|that|which|as|since|when)(?: |$)`)
	// The words that name the change a denial is of: "the later rise in it".
	narrationOfChange = narrationWordSet("rise rises increase increases fall drop decrease decline change changes slowdown jump spike surge growth climb degradation regression breach movement")
	// The words for what was seen of a series: "the Login errors", "the errors on Login".
	narrationOfSeries  = narrationWordSet("error errors failure failures latency latencies slowness delay delays timeout timeouts problem problems issue issues symptom symptoms finding findings pattern patterns anomaly anomalies trend rate rates time times response responses request requests throughput percentile spikes jumps drops breaches")
	narrationWasSeen   = narrationWordSet("seen observed reported recorded measured")
	narrationSpokenOf  = narrationWordSet("it this that these them either")
	narrationAroundIt  = narrationWordSet("the a an any its this that these of in for to by with behind between later earlier early late initial first second sudden sharp large small big slight observed reported recent high higher low lower same why how §d")
	narrationHelping   = narrationWordSet("is are was were be been being has have had do does did can could would will may might should also still")
	narrationGoesOn    = narrationWordSet("at by to in on during for from after before since when until under over with as if unless here now then either anymore directly or nor than against compared relative across within")
	narrationAsideGoes = narrationWordSet("and but or nor so because as since while whereas although though however yet therefore hence if when which who")
	narrationAsideOpen = regexp.MustCompile(`(?:^| )(?:which|that)(?: |$)`)
	// Words that turn a denial round: "it is unlikely to be unrelated to".
	narrationDoubts = narrationWordSet("doubt doubts deny denies disagree dispute impossible unlikely")
	// Where one clause ends and another begins.
	narrationClauseEnd = regexp.MustCompile(`(?:^| )(?:[^\s\p{L}\p{N}§_]+|and|but|however|yet|though|although|while|whereas|because|so|that|which)(?: |$)`)
	// The same, but that what is said of a clause holds inside "that": "I doubt that".
	narrationSaidOf = regexp.MustCompile(`(?:^| )(?:[^\s\p{L}\p{N}§_]+|and|but|however|yet|though|although|while|whereas|because|so)(?: |$)`)
	// The cause right after a verb that takes it there: "caused by resource pressure".
	narrationCauseAfter   = regexp.MustCompile(`^(?: (?:directly|in part))?(?: (?:by|of|to|from))?(?: (?:the|an?|any))?(?: \p{L}+)? §s(?: |$)`)
	narrationCauseAfterBy = regexp.MustCompile(`^(?: \p{L}+)? by(?: (?:the|an?|any))?(?: \p{L}+)? §s(?: |$)`)
	// What may stand between a cause and the denial of what it did. Any other word may
	// be another subject: "resource pressure, which the release did not cause".
	narrationCauseBefore = regexp.MustCompile(`^(?: on §k)?(?: (?:,|did|does|do|is|are|was|were|has|have|had|be|been|can|could|would|will|may|might|should|which|that|it|this|also|and|but|though|yet|still|simply|really|probably|likely|certainly|clearly|definitely|undoubtedly|obviously|surely|most|therefore|the|leading|top|hypothesis|explanation))* ?$`)
	narrationClauseOpens = regexp.MustCompile(`(?:^| )(?:[^\s\p{L}\p{N}§_]+|and|but|however|yet|though|although|while|whereas|because|so|that|which)(?: (?:i|we) (?:think|believe))?(?: (?:the|an?))? ?$`)
	// A denial of an effect by something that is no signature. A word that is a
	// direction too denies an effect only where it acts on a series: "the release did
	// not slow Checkout" does, "Checkout did not slow" denies the change.
	narrationNoEffect = regexp.MustCompile(`(?:not|never|cannot|n't) (?:\S+ )?(?:cause|affect|explain|account for|trigger|drive|lead to)(?: |$)` +
		`|(?:(?:did|does|do|could|can|would|will|may|might) not|cannot|n't) (?:\p{L}+ly )?(?:slow|raise|increase|lower|reduce|degrade) (?:the )?§[no](?: |$)`)
	narrationRootCause = regexp.MustCompile(`(?:^| )(?:root causes?|culprit|to blame|responsible for)(?: |$)`)
	narrationNoCause   = regexp.MustCompile(`(?:^| )no (?:(?:supported|known|likely|other) )?causes?(?: |$)`)
	narrationMedium    = regexp.MustCompile(`(?:^| )(?:consistent with|suggest|suggests|suggesting|points to|point to|pointing to|indicates|indicate|indicating|implicates|implicate)(?: |$)`)
	narrationCoincided = regexp.MustCompile(`(?:^| )(?:coincided with|coincides with|coincide with|coinciding with|at the same time as|alongside|correlates with|correlated with|associated with|linked to|related to|connected to|tied to)(?: |$)`)
	narrationPerhaps   = regexp.MustCompile(`(?:^| )(?:may|might|could|can|possibly|potentially|perhaps|possible)(?: |$)`)
	narrationLikely    = regexp.MustCompile(`(?:^| )(?:likely|probably|probable)(?: |$)`)
	// The same words where they stand right before a verb.
	narrationModal = regexp.MustCompile(`(?:^| )(?:may|might|could|can|possibly|potentially|perhaps|possible)(?: (?:have|been|be|well))*$`)
	narrationHedge = regexp.MustCompile(`(?:^| )(?:likely|probably|probable)(?: (?:to|have|been|be|the|a))*$`)
	narrationLevel = regexp.MustCompile(`(?:^| )(\S+ )?(high|medium|moderate|low) confidence(?: |$)|(?:^| )confidence (?:\S+ ){0,6}?(?:is|was|of|at|:) (\S+ )??(high|medium|moderate|low)(?: |$)`)
	// Any other word for how sure, before "confidence" or said of it.
	narrationConfidence   = regexp.MustCompile(`(?:^| )(\S+) confidence(?: |$)`)
	narrationConfidenceIs = regexp.MustCompile(`(?:^| )confidence (?:\S+ ){0,6}?: (?:very |quite |so |extremely )?(full|strong|great|complete|total|absolute|utmost|firm|solid|overwhelming|considerable|substantial|unshakable|unwavering|immense|enormous|maximal|maximum)(?: |$)`)
	// Whatever is said that a confidence is says that it is high, but for the words of
	// narrationNoHigh.
	narrationConfidenceSaid = regexp.MustCompile(`(?:^| )confidence (?:\S+ ){0,6}?(?:is|was|remains) (?:(?:very|quite|so|extremely|still|also|really|just|rather|only) )*(\S+)(?: |$)`)
	narrationNoHigh         = narrationWordSet("open worth unknown unclear uncertain missing absent there one up poor shaky thin slim slender scant slight small tiny minimal minor lacking wanting partial tentative doubtful dubious questionable premature mixed fair average middling adequate acceptable reasonable restricted capped judged different separate relative too bad false wrong right correct appropriate important relevant due subject easy hard difficult")
	narrationLevelWord      = narrationWordSet("high medium moderate low")
	narrationWhole          = narrationWordSet("full complete total absolute utmost unshakable unwavering maximal maximum")
	narrationOfNoLevel      = narrationWordSet("our your my their his her this that these any what which whose of in with and or but analysis hypothesis cause same recorded reported stated given ranked overall resulting less lower lowest little limited some more higher enough insufficient reduced weak weaker modest confidence lowers lowering lose loses losing lost lack lacks lacked lacking reduce reduces reducing lessen lessens lessened lessening weaken weakens weakened weakening undermine undermines undermined undermining erode erodes eroded eroding limits limiting cut cuts cutting dent dents dented shake shakes shook shaken diminish diminishes diminished diminishing decrease decreases decreased decreasing damage damages damaged hurts question questions questioned doubt doubts drop drops dropped shaky poor questionable doubtful dubious uncertain unclear tentative partial scant slim thin low-ish unwarranted undue misplaced false premature")
	narrationLeading        = regexp.MustCompile(`(?:^| )(one of the )?(?:leading|top|main|primary|strongest|best|principal|key|likeliest) (?:\S+ )?(?:hypothesis|hypotheses|cause|causes|explanation|suspect)(?: |$)`)
	narrationRunState       = regexp.MustCompile(`(?:^| )(?:run (?:is|was) (?:\S+ )?(valid|invalid|suspect)|(valid|invalid|suspect) run)(?: |$)`)
	narrationConfident      = regexp.MustCompile(`(?:^| )(?:(\S+) )?(?:confident|convinced|persuaded)(?: |$)`)
	narrationNoneFound      = regexp.MustCompile(`(?:^| )(?:found|finds|find|supports|supported|identified|identifies|named|names|gives|gave|has|had|with|is|was) no (?:\S+ )?(?:causes?|hypothes[ei]s|explanation)(?: |$)|(?:^| )no (?:supported|known|likely|probable|clear) (?:causes?|hypothes[ei]s|explanation)(?: (?:was|is|were|has been|could be|emerged|exists)| \.|$)`)
	narrationNoMove         = regexp.MustCompile(`(?:^| )(?:(?:not|never|\S+n't) (?:\S+ )?(?:change|changed|move|moved|shift|shifted|vary|varied|budge)|no change)(?: |$)` +
		// "To reduce" is a word for what is done to a thing too, so it is read here alone.
		`|(?:not|\S*n't) (?:\p{L}+ly )?reduce(?: (?:by|to|from|at|in|for|during|after|since|because|,)(?: |$)|$)`)
	// The words that say of a change that it did not happen, or only might have
	// (unhappened). Between them and the change stand only words of these.
	narrationBetween = narrationWordSet("the a an any its their it this that they to is are was were be been being has have had even ever once go goes going get gets getting become becoming show see at all by about around")
	// "To rise" says what was meant or feared, unless a word such as these is before it:
	// it began to, was seen to, was made to.
	narrationInfinitive = narrationWordSet("rise grow climb jump spike surge soar increase escalate explode leap fall drop decrease decline lower reduce shrink dip plummet plunge sink tumble slide slump collapse slow degrade worsen improve change move shift vary budge go get become be have show see")
	narrationDidSo      = narrationWordSet("began begin begins beginning started start starts starting continued continue continues went on proceeded came cause caused causes causing make makes let lead led leads leading drove drives forced forces forcing pushed pushes made seen observed found seemed seems appeared appears due owing contributed contributes")
	// What is done to a change so that there is none.
	narrationAverts  = narrationWordSet("avoid avoids avoided avoiding avert averts averted averting prevent prevents prevented preventing escape escapes escaped escaping resist resists resisted resisting evade evades evaded evading refrain refrains refrained refraining forestall forestalled threatened threatens threatening risked risks risking")
	narrationKeeps   = narrationWordSet("far away kept keep keeps keeping held holds stopped stops stop saved saves spared spares protected protects shielded shields")
	narrationInstead = narrationWordSet("instead short place lieu verge brink edge risk danger threat fear")
	narrationAverted = regexp.MustCompile(`(?:^| )(?:was|were|is|are|been|being|got|gets) (?:\p{L}+ly )?(?:avoided|averted|prevented|forestalled|escaped)(?: |$)`)
	// A sentence that recommends begins with what to do, or says who should.
	narrationRecommends = regexp.MustCompile(`^(?:(?:next|then|first|please|also|so|consider|try|instead)(?: ,)? )*(?:(?:we|i) (?:recommend|suggest|advise|propose) |it (?:is|may be|might be|would be) (?:worth|better|best) )?(?:scal(?:e|ing)|add(?:ing)?|rais(?:e|ing)|increas(?:e|ing)|reduc(?:e|ing)|lower(?:ing)?|limit(?:ing)?|cap(?:ping)?|tun(?:e|ing)|set(?:ting)?|mov(?:e|ing)|enabl(?:e|ing)|disabl(?:e|ing)|restart(?:ing)?|roll(?:ing)?|revert(?:ing)?|split(?:ting)?|shard(?:ing)?|cach(?:e|ing)|index(?:ing)?|resiz(?:e|ing)|upgrad(?:e|ing)|provision(?:ing)?|allocat(?:e|ing)|giv(?:e|ing)|keep(?:ing)?|us(?:e|ing)|review(?:ing)?|fix(?:ing)?|optimi[sz](?:e|ing)|throttl(?:e|ing)|batch(?:ing)?|warm(?:ing)?|extend(?:ing)?|shorten(?:ing)?|chang(?:e|ing)|replac(?:e|ing)|remov(?:e|ing)|run(?:ning)?|check(?:ing)?|profil(?:e|ing)|inspect(?:ing)?|compar(?:e|ing)|monitor(?:ing)?|alert(?:ing)?)` +
		` (?:(?:out|up|back|down|in|for|on|to|with) )?(?:the|a|an|its|your|our|more|fewer|another|each|every|this|that|these|those|§[knosd]) `)
	narrationMoveWord   = narrationWordSet("change changing move moving shift shifting vary varying budge worsen improve")
	narrationStillMoved = regexp.MustCompile(`(?:^| )(?:remains?|stays?|still|keeps?) (?:\S+ )?(?:up|elevated|high|higher|slow|slower|longer|worse|degraded|down|lower|low|reduced)(?: |$)`)
	// narrationSure are the words that call a cause proven, whatever the sentence says
	// that it caused. The adverbs count only beside the cause: a critique may say that
	// something else is definitely worth a look.
	narrationSure = regexp.MustCompile(`(?:^| )(prove[ns]|proved|proof|confirmed|confirms|(?:been|is|was) established|(?:is|are|was|were|am|be|been|feels?|seems?|looks?|quite|now|\S+ly|\S+'(?:s|re|m)) (?:certain|sure)|definitive|conclusive|indisputable|undeniable|undisputed|guaranteed|a certainty|a fact|(?:no|without|beyond) (?:an?y? )?(?:reasonable )?(?:doubt|question))(?: |$)` +
		`|(?:^| )(?:\p{L}+s|they|we|both) (confirm|prove)(?: |$)` +
		`|§s(?: on §k)?(?: (?:is|was|has|had|been))* (` + narrationSurely + `)(?: |$)|(?:^| )(` + narrationSurely + `)(?: ,)? (?:the |an? )?§s(?: |$)`)
	// What a critique says is not proven, or asks to have proven.
	narrationUnsure  = regexp.MustCompile(`(?:^| )(?:(?:not|never|cannot|\S+n't|nothing|none|no|nor|neither|hardly|without|lacks?|needs?|requires?|should|would|could|can|may|might|must|(?:yet|remains?|needs|has|have|had|still) to)(?: [^\s,:§]+){0,2}|(?:if|unless|until|whether|once|before)(?: [^\s,:]+)*)$`)
	narrationIf      = regexp.MustCompile(`(?:^| )(?:if|unless|until|whether|once|before|when)(?: [^\s,:]+)*$`)
	narrationNotOnly = regexp.MustCompile(`(?:^| )not (?:only|just|merely)(?: \S+){0,2}$`)
	// "Clearly the leading hypothesis" is of its rank.
	narrationSureOfLess = regexp.MustCompile(`^ ?(?:not|worth|possible|plausible|an? (?:\S+ )?(?:candidate|suspect|possibility|hypothesis)|(?:one of )?(?:the )?(?:leading|top|main|primary|strongest|best|principal|key|likeliest))(?: |$)`)
	// What was seen may be confirmed, for that is no cause: "the breach is confirmed".
	narrationSeen = regexp.MustCompile(`^(?: ?(?:the|this|that|a|and|but|while|as|although|though) )*(?:(?:rise|fall|increase|decrease|drop|change|slowdown) (?:in|of) )?(?:the )?(?:§[no]|breach|rise|fall|increase|decrease|drop|change|slowdown|symptom|regression|recovery|release|deployment|run|failure|failures|errors)(?: (?:has|have|had|is|was|are|were|been|now|also))*$`)
	narrationSoIs = regexp.MustCompile(`(?:^| )(?:(?:so|as) (?:is|are|was|were|has|does)|as well|with it|likewise|equally|too|also|both|same)(?: |$)`)
	// A cause named after that is not what was confirmed where it has a verb of its own,
	// or where the words before it say less of it. A colon or a dash tells what was.
	narrationOwnVerb = regexp.MustCompile(`^§s(?: on §k)? (?:is|was|are|were|has|had|may|might|could|can|should|would|will|needs|remains|did|does|coincided|coincides|looks|seems|ranks|leads)(?: |$)`)
	narrationLesser  = regexp.MustCompile(`(?:^| )(?:hypothesis|suspect|candidate|suspected|check|profile|test|look|investigate|consider|may|might|could|should|would|possibly|perhaps|probably|likely|not|nothing|never|cannot|\S+n't|unrelated to)(?: |$)`)
	// The same after the cause, right on it: "with resource pressure as the leading
	// hypothesis", "resource pressure most likely caused it", "resource pressure ranked
	// first". And before it: "the analysis ranks", "(leading hypothesis:".
	narrationLessAfter = regexp.MustCompile(`^§s(?: on §k)?(?:` +
		`(?: (?:as|is|was|remains|being|still|only|just|the|an?|one|of))*(?: (?:leading|top|main|primary|strongest|best|principal|key|likeliest|first|second|current|working))* (?:hypothes[ei]s|candidates?|suspects?)` +
		`|(?: (?:as|is|was|has|had|being|the|an?|one|of))*(?: (?:most|very|quite|more))? (?:likely|probably|possibly|perhaps|probable|possible|plausible|suspected|may|might|could)` +
		`|(?: (?:is|was|being))? (?:ranked|ranks|ranking))(?: |$)`)
	narrationRanks     = regexp.MustCompile(`(?:^| )(?:ranks?|ranked|lists?|listed|places?|placed|puts?) (?:the |an? )?$`)
	narrationSureness  = regexp.MustCompile(`(?:^| )confidence in (?:the |an? )?$`)
	narrationRankLabel = regexp.MustCompile(`(?:^| )[^\s\p{L}\p{N}§_]+(?: (?:the|its|our|an?|one|of|most))*(?: (?:leading|top|main|primary|strongest|best|principal|key|likeliest|first|second|likely|probable|possible|current|working))+ (?:hypothes[ei]s|candidates?|suspects?|causes?|explanations?) [:–—-]+ (?:the |an? )?$`)
	narrationTells     = regexp.MustCompile(`(?:^| )[:–—-]+(?: |$)`)
	// "The check that confirms or refutes it" leaves both open: the two verbs have one
	// subject, and nothing but the cause stands between them.
	narrationEither = regexp.MustCompile(`^(?:confirms?|proves?)(?: (?:the |an? )?(?:§s(?: on §k)?|it|this|that|them|hypothesis|cause|explanation|diagnosis))? or (?:(?:else|it) )?(?:refutes?|disproves?|denies|deny|rejects?|excludes?|rules? (?:\S+ ){0,3}?out)(?: |$)`)
	// A check that a sentence asks for has proven nothing yet. The sentence is an order:
	// it begins with a verb and what is to be done, and gets the proof by that. What
	// makes it a statement instead is narrationObtained's to say.
	narrationAsks = regexp.MustCompile(`^(?:(?:next|then|first|please|also)(?: ,)? )?(?:` +
		`(?:get|find|gather|seek|obtain|collect)` +
		`|(?:collect|inspect|compare|gather|seek|enable|add|take|get|find|rerun|profile|run|repeat|check|capture|record|trace|test|measure|use|look (?:at|for|in|into|through))(?: [^\s,;:]+)*? (?:for|(?:to|and) (?:get|gather|find|obtain|collect|seek)|to have)` +
		`|look for)(?: (?:the|a|any|some|more|real|clear|hard|better|direct))*$`)
	// "Run" and "trace" are things too, so "run data" and "trace analysis" order nothing.
	narrationThing = regexp.MustCompile(`^(?:(?:next|then|first|please|also)(?: ,)? )?(?:profile|run|repeat|record|trace|test)(?: §[knos])? (?:data|analys[ei]s|results?|throughput|output|records?|reports?|findings|evidence|history|numbers)(?: |$)`)
	// Words by which something was done, or is told of what was.
	narrationDone = narrationWordSet("managed able enough helped helps was were is are has had have did gave gives showed shows let lets allow allows allowed enable enables enabled make makes made led leads got sufficed yielded yields provided provides offer offers offered suffice suffices serve serves served found came went took us me them that which who")
	// "That it did not is certain", "it did not, that is certain", "it did not, the logs
	// confirm": the proof is of the denial.
	narrationSaysThat  = regexp.MustCompile(`^(?:the fact )?that (?:the |an? )?§`)
	narrationThatIs    = regexp.MustCompile(`^ ?[^\s\p{L}\p{N}§_]+(?: and)? (?:this|that)(?: (?:is|was|has|been|now|\p{L}+ly))*$`)
	narrationWhichIs   = regexp.MustCompile(`^ ?[^\s\p{L}\p{N}§_]+ which(?: (?:is|was|has|been|now|\p{L}+ly))*$`)
	narrationOnlyHelps = regexp.MustCompile(`^[^\p{L}§]*(?:(?:is|was|has|been|now|\p{L}+ly)(?: |$))*$`)
	narrationEnded     = regexp.MustCompile(`^(?: (?:it|this|that))?[^\p{L}\p{N}§]*$`)
	// "Clearly, resource pressure did not", as against "proven resource pressure did not".
	narrationOpens       = regexp.MustCompile(`^ [,:] (?:the |an? )?§s(?: on §k)?(?: (?:did|does|do|is|was|has|had|could|can|would|will|\p{L}+ly))*$`)
	narrationProvenCause = regexp.MustCompile(`^(?:proven|proved|confirmed) §s(?: |$)`)
	// The denials that are or hold a verb. "Never linked to" may be none.
	narrationDeniesAsVerb = regexp.MustCompile(`^ ?(?:(?:cannot|\S*n't) |never (?:caus|explain|affect|trigger|dr[io]ve|led|made|produc|account|result)\S* (?:[^b]|b[^y]))`)
	narrationNoSubject    = regexp.MustCompile(`(?:^|(?:^| )(?:the|an?|[^\s\p{L}\p{N}§_]+|and|but)) ?$`)
	narrationWhoseCause   = regexp.MustCompile(`§s(?: on §k)? (?:that|which)(?: |$)|(?:^| )which(?: |$)`)
	// Without its name, a cited hypothesis is spoken of as one of these.
	narrationItself    = regexp.MustCompile(`(?:^| )(?:this|it|that|it's|that's|causes?|hypothesis|explanation|diagnosis)(?: |$)`)
	narrationInside    = regexp.MustCompile(`(?:^| )(?:(\S+) )?(within|inside|under|below|over|above|past|beyond|outside) (?:its |the |an? )?(?:§d )?(?:\S+ )?(?:limits?|targets?|thresholds?|slas?)(?: |$)`)
	narrationVaried    = regexp.MustCompile(`(?:^| )(?:varied|varies|vary) (more|less)(?: |$)`)
	narrationOver      = narrationWordSet("recovered recovery recovers ended")
	narrationMagnitude = regexp.MustCompile(`(?:^| )(?:orders? of magnitude|by (?:an? |the )?factor of|(?:two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|fifteen|several|many|few|§d) times (?:its|the|as|what|higher|lower|slower|faster|longer|more|less|worse|better|larger|smaller|greater|bigger))(?: |$)`)
	narrationNotOver   = regexp.MustCompile(`(?:^| )(?:not|never|\S+n't) (?:\S+ )?(?:recover(?:ed)?|(?:return(?:ed)?|gone|go|went|come|came) (?:back )?to (?:its |the )?(?:normal|baseline|usual))(?: |$)|(?:^| )(?:without|with no) (?:(?:an?|any) )?recovery(?: |$)`)
	// Whoever ended it, it ended: this denies nothing of the change.
	narrationUnaided   = regexp.MustCompile(`(?:^| )(?:without|with no) (?:(?:an?|any|manual|human|operator|outside|external|further|other) )*(?:intervention|action|help|assistance)(?: |$)`)
	narrationFailsTo   = regexp.MustCompile(`(?:^| )(?:fail(?:s|ed|ing)? to|yet to|unable to|refus(?:es|ed|ing) to|struggl(?:es|ed|ing) to) (?:\S+ )?(?:recover|(?:return|go|come|get) (?:back )?to (?:its |the )?(?:normal|baseline|usual))(?: |$)`)
	narrationDeniedEnd = regexp.MustCompile(`(?:^| )(?:not|never|\S+n't)(?: (?:once|ever))?$`)
	narrationReturned  = regexp.MustCompile(`(?:^| )(?:(?:returned|returns|went|came|is|was) (?:back )?|back )to (?:its |the )?(?:normal|baseline|usual)(?: |$)`)
	narrationOrder     = regexp.MustCompile(`(?:^| )(?:before|after|preceded|precedes|followed|follows|following|earlier|later|first|then|until|prior to|ahead of)(?: |$)`)
	// The same where it is of two series a claim names, cited or not.
	narrationOrderOf    = regexp.MustCompile(`(?:^| )(?:before|after|preceded|precedes|preceding|followed|follows|following|prior to|ahead of|earlier than|later than|led)(?: |$)`)
	narrationOrdered    = regexp.MustCompile(`^(?:.* , )?(?:the )?§n (?:began|started|changed|began to change|started to change) (before|after) (?:the )?§n$`)
	narrationUnderstood = regexp.MustCompile(`(?:^| )root cause analys[ei]s(?: |$)`)
)

// narrationCauseRank orders how much a claim says of a cause; past high is more
// than an analysis ever says.
const (
	narrationSaysNothing = iota
	narrationSaysLow
	narrationSaysMedium
	narrationSaysHigh
	narrationSaysProof
)

func narrationConfidenceRank(confidence string) int {
	switch confidence {
	case rca.ConfidenceHigh:
		return narrationSaysHigh
	case rca.ConfidenceMedium:
		return narrationSaysMedium
	}
	return narrationSaysLow
}

// checkRCANarrationClaims is version 2 of the check.
func checkRCANarrationClaims(bundle RCABundle, narrative string) RCANarrationCheck {
	return newNarrationFacts(bundle).check(narrative, bundle.Truncated)
}

func (f *narrationFacts) check(narrative string, truncated bool) RCANarrationCheck {
	out := RCANarrationCheck{CheckVersion: narrationCheckV2, References: []string{}, Issues: []RCANarrationIssue{}, BundleTruncated: truncated}
	for _, c := range f.claims(narrative) {
		j := narrationJudge{f: f, c: c, text: narrative}
		j.judge()
		for _, cite := range c.cites {
			if !slices.Contains(out.References, cite.id) {
				out.References = append(out.References, cite.id)
			}
		}
		out.Numbers += j.numbers
		out.Issues = append(out.Issues, j.issues...)
	}
	slices.SortStableFunc(out.Issues, func(x, y RCANarrationIssue) int { return x.Offset - y.Offset })
	out.OK = len(out.Issues) == 0
	return out
}

// narrationJudge holds one claim against what it cites.
type narrationJudge struct {
	f    *narrationFacts
	c    narrationClaim
	text string

	changes    []rca.Anomaly
	refs       map[string][]string
	targets    []rca.Target
	hypotheses []rca.Hypothesis
	analysis   bool
	covered    map[string]bool
	form       string
	numbers    int
	issues     []RCANarrationIssue
}

func (j *narrationJudge) issue(kind string, start, end int, detail string) {
	text := strings.TrimSpace(j.text[start:min(end, len(j.text))])
	if len(text) > 200 {
		text = strings.ToValidUTF8(text[:200], "") + "…"
	}
	j.issues = append(j.issues, RCANarrationIssue{Kind: kind, Text: text, Offset: start, Detail: detail})
}

func (j *narrationJudge) claimIssue(kind, detail string) { j.issue(kind, j.c.start, j.c.end, detail) }

func (j *narrationJudge) tokenIssue(kind string, t narrationToken, detail string) {
	j.issue(kind, t.start, t.end, detail)
}

func (j *narrationJudge) judge() {
	known := j.resolve()
	if j.c.quote != nil {
		var missing []string
		for _, ref := range j.c.quote.refs {
			if !slices.ContainsFunc(j.c.cites, func(c narrationCite) bool { return c.id == ref }) {
				missing = append(missing, ref)
			}
		}
		if len(missing) > 0 {
			j.claimIssue(narrationMissingCitation, "this text of the analysis rests on more than is cited: "+strings.Join(missing, ", "))
		}
		for _, cite := range j.c.cites {
			if j.f.ids[cite.id] && cite.id != j.f.a.AnalysisID && !slices.Contains(j.c.quote.refs, cite.id) && !j.f.tells(j.c.quote, cite.id) {
				j.issue(narrationWrongBinding, cite.start, cite.start+len(cite.id), "this text of the analysis does not rest on the reference")
			}
		}
		return
	}
	if len(j.c.tokens) == 0 {
		return
	}
	if len(j.c.cites) == 0 && j.heading() {
		return
	}
	if len(j.c.tokens) > maxNarrationTokens {
		j.claimIssue(narrationUncheckedWording, fmt.Sprintf("a sentence or list item is checked up to %d words; write it in several", maxNarrationTokens))
		return
	}
	bad := false
	for i := 0; i < len(j.c.tokens); i++ {
		j.numeral(i)
		t := &j.c.tokens[i]
		if t.kind == narrationNumber {
			j.numbers++
		}
	}
	j.normalize()
	for _, t := range j.c.tokens {
		if t.bad != "" {
			bad = true
			j.tokenIssue(t.badKind, t, t.bad)
		}
	}
	switch {
	case bad:
		return
	case !known && len(j.c.cites) > 0:
		// It is said already that the bundle has no such reference.
		return
	case len(j.c.cites) == 0:
		if what := j.needs(); what != "" {
			j.claimIssue(narrationMissingCitation, "a claim that holds "+what+" cites the IDs it rests on, in the same sentence or list item")
		}
		return
	}
	j.names()
	j.words()
	j.amounts()
	j.moments()
	j.cause()
	j.states()
	j.order()
}

// numeral reads a number in words as the same number in digits: where it counts
// what an analysis or a run does, has a unit, or says how much. Elsewhere it is a
// word ("one of these", "two things to try"). An amount in words that say no number
// cannot be held against anything.
func (j *narrationJudge) numeral(i int) {
	t := &j.c.tokens[i]
	if t.kind != narrationWord {
		return
	}
	previous := i - 1
	for previous >= 0 && narrationFiller[j.word(previous)] {
		previous--
	}
	before, next := j.word(previous), j.word(i+1)
	unit := narrationUnitNames[next]
	if next == "h" || next == "s" {
		unit = ""
	}
	if value, ok := narrationSmall[t.text]; ok {
		ends := i+1 == len(j.c.tokens) || next != "" && !narrationWordRune([]rune(next)[0])
		switch {
		case unit != "":
			t.kind, t.value, t.unit, t.end = narrationNumber, value, unit, j.c.tokens[i+1].end
			j.c.tokens = slices.Delete(j.c.tokens, i+1, i+2)
		case narrationCounted[next], narrationTallied[next] && value > 1, ends && slices.Contains([]string{"by", "to", "from"}, before):
			t.kind, t.value = narrationNumber, value
		}
		return
	}
	// "By more than a second", "to over a minute": the bound hides that it is one.
	if narrationUnitNames[t.text] != "" && !narrationNames(next) {
		from := i - 1
		bound := false
		for ; from >= 0; from-- {
			word := j.word(from)
			if _, small := narrationSmall[word]; !small && !narrationFiller[word] && !narrationBound[word] {
				break
			}
			bound = bound || narrationBound[word]
		}
		if word := j.word(from); bound && (word == "by" || j.moves() && (word == "to" || word == "from" || narrationUp[word] || narrationDown[word])) {
			t.kind, t.bad, t.badKind = narrationNumber, "an amount is written in digits, with its unit", narrationUnsupportedNumber
			return
		}
	}
	// "By a third", "a fifth higher", "two thirds of it".
	if narrationFraction[t.text] && (!narrationNames(next) || next == "of" || narrationThan[next]) {
		from, article := i-1, false
		for ; from >= 0; from-- {
			word := j.word(from)
			_, small := narrationSmall[word]
			if article = article || small || word == "a" || word == "an"; !small && !narrationFiller[word] && !narrationBound[word] {
				break
			}
		}
		word := j.word(from)
		if article && (word == "by" || word == "to" || next == "of" || narrationThan[next] || narrationUp[word] || narrationDown[word]) && j.moves() {
			t.kind, t.bad, t.badKind = narrationNumber, "an amount is written in digits, with its unit", narrationUnsupportedNumber
			return
		}
	}
	// "By seconds", "several minutes", "a couple of seconds".
	vague := narrationVague[t.text] && (unit != "" && (unit != "pts" || before == "by") || next == "of" && narrationUnitNames[j.word(i+2)] != "")
	if vague || narrationUnitNames[t.text] != "" && before == "by" {
		t.kind, t.bad, t.badKind = narrationNumber, "an amount is written in digits, with its unit", narrationUnsupportedNumber
	}
}

// heading reports a title of the narrative's own.
func (j *narrationJudge) heading() bool {
	return narrationTitle(strings.TrimSpace(j.text[j.c.start:j.c.end]))
}

// resolve looks up what the claim cites, and reports whether any of it is known.
func (j *narrationJudge) resolve() bool {
	j.covered, j.refs = map[string]bool{}, map[string][]string{}
	known := false
	change := func(id, ref string) {
		x, ok := j.f.changes[id]
		if !ok {
			return
		}
		if !slices.ContainsFunc(j.changes, func(y rca.Anomaly) bool { return y.ID == id }) {
			j.changes = append(j.changes, x)
		}
		if ref != "" {
			j.refs[id] = append(j.refs[id], ref)
		}
		j.covered[id] = true
		for _, node := range x.Nodes {
			j.covered[narrationNodeOwner(node)] = true
		}
		for _, t := range x.Targets {
			j.covered[t.ID] = true
		}
	}
	for _, cite := range j.c.cites {
		if !j.f.ids[cite.id] {
			j.issue(narrationUnknownReference, cite.start, cite.start+len(cite.id), "the bundle has no reference with this ID")
			continue
		}
		known = true
		j.covered[cite.id] = true
		j.analysis = j.analysis || cite.id == j.f.a.AnalysisID
		change(cite.id, "")
		// A reference that several changes share is evidence of none in particular.
		if owners := slices.Compact(slices.Sorted(slices.Values(j.f.evidence[cite.id]))); len(owners) == 1 {
			change(owners[0], cite.id)
		}
		if t, ok := j.f.targets[cite.id]; ok {
			j.targets = append(j.targets, t)
		}
		if h, ok := j.f.hypotheses[cite.id]; ok && !slices.ContainsFunc(j.hypotheses, func(x rca.Hypothesis) bool { return x.ID == h.ID }) {
			j.hypotheses = append(j.hypotheses, h)
			for _, list := range [][]string{h.Symptoms, h.States} {
				for _, id := range list {
					j.covered[id] = true
				}
			}
			for _, step := range h.Chain {
				j.covered[step.From], j.covered[step.To] = true, true
			}
			for _, list := range [][]string{h.Nodes, h.ExplainsWhere} {
				for _, id := range list {
					j.covered[narrationNodeOwner(id)] = true
				}
			}
		}
	}
	return known
}

func (j *narrationJudge) word(i int) string {
	if i < 0 || i >= len(j.c.tokens) {
		return ""
	}
	if k := j.c.tokens[i].kind; k != narrationWord && k != narrationMark {
		return ""
	}
	return j.c.tokens[i].text
}

// measures reports whether a name is of a series, rather than of a node or a
// signature alone.
func (j *narrationJudge) measures(n *narrationNamed) bool {
	for owner := range n.owners {
		if !strings.HasPrefix(owner, "node:") {
			return true
		}
	}
	return false
}

// normalize writes the claim's plain form, in which what it names, counts and
// times is a placeholder.
func (j *narrationJudge) normalize() {
	var parts []string
	for i := range j.c.tokens {
		t := &j.c.tokens[i]
		switch t.kind {
		case narrationNumber:
			parts = append(parts, narrationFormNumber)
		case narrationMoment:
			parts = append(parts, narrationFormMoment)
		case narrationName:
			switch {
			case len(t.name.signatures) > 0:
				parts = append(parts, narrationFormSignature)
			case t.name.whole && j.direct(t.name):
				parts = append(parts, narrationFormSeries)
			case i > 1 && parts[i-1] == "on" && parts[i-2] == narrationFormSignature && len(j.hypotheses) > 0:
				if !j.located(t.name) {
					t.bad, t.badKind = "the hypothesis the claim cites is not on this", narrationWrongBinding
				}
				t.kind = narrationPlace
				parts = append(parts, narrationFormNode)
			case j.measures(t.name):
				parts = append(parts, narrationFormOther)
			default:
				parts = append(parts, narrationFormNode)
			}
		default:
			parts = append(parts, t.text)
		}
	}
	j.form = strings.Join(parts, " ")
}

// located reports a name of what the cited hypothesis is on: its components, or
// what the changes that come first in its chain are of.
func (j *narrationJudge) located(n *narrationNamed) bool {
	return slices.ContainsFunc(j.hypotheses, func(h rca.Hypothesis) bool {
		return slices.ContainsFunc(h.Nodes, func(id string) bool { return n.owners[narrationNodeOwner(id)] }) ||
			slices.ContainsFunc(h.Chain, func(step rca.ChainStep) bool { return n.owners[step.From] })
	})
}

// direct reports a name of a change that is itself cited, not one that a cited
// hypothesis is about.
func (j *narrationJudge) direct(n *narrationNamed) bool {
	return slices.ContainsFunc(j.changes, func(x rca.Anomaly) bool { return n.owners[x.ID] })
}

func (j *narrationJudge) any(set map[string]bool) bool {
	return slices.ContainsFunc(j.c.tokens, func(t narrationToken) bool { return t.kind == narrationWord && set[t.text] })
}

func (j *narrationJudge) moves() bool {
	return slices.ContainsFunc([]map[string]bool{narrationUp, narrationDown, narrationSlow, narrationFast, narrationWorse, narrationBetter}, j.any)
}

// needs says why a claim without a citation needs one, or nothing.
func (j *narrationJudge) needs() string {
	metric := false
	for _, t := range j.c.tokens {
		switch {
		case t.kind == narrationNumber:
			return "a number"
		case t.kind == narrationMoment:
			return "a time"
		case t.kind == narrationName && len(t.name.signatures) == 0 && j.measures(t.name):
			return "the name of a series"
		}
		metric = metric || t.kind == narrationWord && (narrationMetrics[t.text] || narrationPercentile.MatchString(t.text))
	}
	if metric && (j.moves() || j.any(narrationChanged) || j.any(narrationCalm)) {
		return "a change"
	}
	if says, _, _ := j.causal(); says > narrationSaysNothing {
		return "a cause"
	}
	named := strings.Contains(j.form, narrationFormSignature)
	if narrationLevel.MatchString(j.form) || named && (narrationConfident.MatchString(j.form) || len(narrationOtherLevels(j.form)) > 0) || j.certain() {
		return "a confidence"
	}
	if named && narrationLeading.MatchString(j.form) {
		return "the rank of a cause"
	}
	if narrationNoneFound.MatchString(j.form) || narrationRunState.MatchString(j.form) {
		return "what the analysis decided"
	}
	if j.moves() && (j.any(narrationAmount) || j.any(narrationFold) || narrationMagnitude.MatchString(j.form)) {
		return "an amount"
	}
	return ""
}

// one is the only change the claim cites.
func (j *narrationJudge) one() (rca.Anomaly, bool) {
	if len(j.changes) != 1 {
		return rca.Anomaly{}, false
	}
	return j.changes[0], true
}

// series are the names the claim gives series, each once.
func (j *narrationJudge) series() []*narrationNamed {
	var out []*narrationNamed
	for _, t := range j.c.tokens {
		if t.kind == narrationName && len(t.name.signatures) == 0 && j.measures(t.name) && !slices.Contains(out, t.name) {
			out = append(out, t.name)
		}
	}
	return out
}

// oneChange refuses a claim about a change that cites none, or several.
func (j *narrationJudge) oneChange(t narrationToken, what string) {
	if len(j.changes) == 0 {
		j.tokenIssue(narrationMissingCitation, t, "a claim of "+what+" cites the change it is of")
	} else {
		j.tokenIssue(narrationWrongBinding, t, "the claim cites several changes, so it does not say which one it is of; state one change in a sentence")
	}
}

// tells reports a change that a text of the analysis is about, beside what it rests
// on: one it names or, where it names none, a symptom of the hypotheses it cites.
func (f *narrationFacts) tells(quote *narrationQuote, ref string) bool {
	about := func(id string) bool { return strings.Contains(quote.text, rcaSeriesTitle(f.changes[id].Series)) }
	ids := f.evidence[ref]
	if _, ok := f.changes[ref]; ok {
		ids = []string{ref}
	}
	named := false
	var symptoms []string
	for _, id := range quote.refs {
		symptoms = append(symptoms, f.hypotheses[id].Symptoms...)
	}
	for _, id := range symptoms {
		_, ok := f.changes[id]
		named = named || ok && about(id)
	}
	return slices.ContainsFunc(ids, func(id string) bool { return about(id) || !named && slices.Contains(symptoms, id) })
}

// names holds what the claim names against what it cites.
func (j *narrationJudge) names() {
	x, single := j.one()
	states := single && (j.moves() || j.any(narrationChanged) || slices.ContainsFunc(j.c.tokens, func(t narrationToken) bool { return t.kind == narrationNumber || t.kind == narrationMoment }))
	for _, t := range j.c.tokens {
		if t.kind != narrationName || len(t.name.signatures) > 0 {
			continue
		}
		covered := false
		for owner := range t.name.owners {
			covered = covered || j.covered[owner]
		}
		switch {
		case !covered:
			j.tokenIssue(narrationWrongBinding, t, "nothing the claim cites is of this")
		case states && j.measures(t.name) && !t.name.owners[x.ID] && !slices.ContainsFunc(x.Targets, func(target rca.Target) bool { return t.name.owners[target.ID] }):
			j.tokenIssue(narrationWrongBinding, t, "the change the claim cites is of "+rcaSeriesTitle(x.Series)+", not of this")
		}
	}
}

// words holds directions, metrics and the kinds of change against the change
// cited.
func (j *narrationJudge) words() {
	x, single := j.one()
	var directions, metrics, amounts []narrationToken
	for i, t := range j.c.tokens {
		if t.kind != narrationWord {
			continue
		}
		switch {
		case narrationUp[t.text], narrationDown[t.text], narrationSlow[t.text], narrationFast[t.text], narrationWorse[t.text], narrationBetter[t.text]:
			if t.text != "up" || j.word(i+1) != "to" {
				if !j.recommended(i) {
					directions = append(directions, t)
				}
			}
		case narrationMetrics[t.text], narrationPercentile.MatchString(t.text):
			metrics = append(metrics, t)
		case narrationAmount[t.text], narrationFold[t.text]:
			amounts = append(amounts, t)
		case narrationOtherDay[t.text]:
			j.tokenIssue(narrationUnsupportedTime, t, "a day is written as a date, and a time of day in digits")
		}
	}
	for _, t := range amounts {
		j.tokenIssue(narrationUnsupportedNumber, t, "an amount is written in digits, with its unit")
	}
	if narrationMagnitude.MatchString(j.form) {
		j.claimIssue(narrationUnsupportedNumber, "an amount is written in digits, with its unit")
	}
	if !single && len(directions) == 0 {
		for _, t := range j.c.tokens {
			if t.kind == narrationWord && narrationCalm[t.text] && (len(j.changes) > 0 || len(j.series()) > 0) {
				j.oneChange(t, "how a series moved")
				return
			}
		}
	}
	if len(directions) > 0 && !single {
		if len(j.changes) == 0 {
			j.tokenIssue(narrationMissingCitation, directions[0], "a claim that something changed cites the change")
		} else {
			j.tokenIssue(narrationWrongBinding, directions[0], "the claim cites several changes, so it does not say which one it is of; state one change in a sentence")
		}
		return
	}
	if !single {
		return
	}
	title := rcaSeriesTitle(x.Series)
	about := map[string]bool{}
	for _, word := range narrationReservedWord.FindAllString(strings.ReplaceAll(strings.ToLower(x.Series+" "+title), "_", " "), -1) {
		about[word], about[strings.TrimSuffix(word, "s")] = true, true
	}
	for _, t := range metrics {
		word := t.text
		if word == "failure" || word == "failures" {
			word = "error"
		}
		if !about[word] && !about[strings.TrimSuffix(word, "s")] && !(word == "latency" && x.Unit == "ms") {
			j.tokenIssue(narrationWrongBinding, t, "the change the claim cites is of "+title)
		}
	}
	changed := len(directions) > 0 || j.any(narrationChanged)
	if x.FDRRejected && (changed || j.numbers > 0 || strings.Contains(j.form, narrationFormMoment)) {
		j.claimIssue(narrationWrongBinding, "chance explains the change the claim cites")
	}
	notOver, over := j.recovery()
	back := notOver || over
	for i, t := range j.c.tokens {
		// "It stayed over its limit" says that it did not calm down.
		past := (t.text == "stayed" || t.text == "remained") && slices.Contains([]string{"over", "above", "beyond", "past", "outside"}, j.word(i+1)) && !x.Recovered
		if t.kind == narrationWord && narrationCalm[t.text] && !past && !(back && (t.text == "normal" || t.text == "baseline")) {
			j.tokenIssue(narrationWrongBinding, t, "the claim cites a change of "+title)
		}
	}
	if (narrationNoMove.MatchString(j.form) || j.neverMoved()) && !x.FDRRejected {
		j.claimIssue(narrationWrongBinding, title+" "+rcaChangeWords(x))
	}
	if m := narrationVaried.FindStringSubmatch(j.form); m != nil && (x.Pattern != rca.PatternDispersion || (m[1] == "less") != (x.Effect < 0)) {
		j.claimIssue(narrationWrongBinding, title+" "+rcaChangeWords(x))
	}
	for _, t := range directions {
		up := x.Effect > 0
		var says, applies bool
		failures := x.Unit == "%" && about["error"]
		switch word := t.text; {
		case narrationUp[word]:
			says, applies = true, true
		case narrationDown[word]:
			says, applies = false, true
		case narrationSlow[word]:
			says, applies = true, x.Unit == "ms"
		case narrationFast[word]:
			says, applies = false, x.Unit == "ms"
		case narrationWorse[word]:
			says, applies = true, x.Unit == "ms" || failures
		case narrationBetter[word]:
			says, applies = false, x.Unit == "ms" || failures
		}
		switch {
		case x.Pattern == rca.PatternDispersion:
			j.tokenIssue(narrationWrongBinding, t, title+" varied by more or less about the same middle; it did not rise or fall")
		case !applies:
			j.tokenIssue(narrationWrongBinding, t, "the word does not say which way "+title+" moved")
		case x.Effect == 0 || math.IsNaN(x.Effect) || says != up:
			j.tokenIssue(narrationWrongBinding, t, title+" "+rcaChangeWords(x))
		}
	}
	bursts, slowest := strings.Contains(j.form, "burst"), strings.Contains(j.form, "slowest") || strings.Contains(j.form, " tail")
	// That it changed at all is so whatever its shape.
	if len(directions) > 0 || changed && j.numbers > 0 || bursts || slowest {
		if bursts != (x.Pattern == rca.PatternBursts) {
			j.claimIssue(narrationWrongBinding, title+" "+rcaChangeWords(x)+", and the claim must say whether that was in bursts")
		}
		if slowest != (x.Pattern == rca.PatternTail) {
			j.claimIssue(narrationWrongBinding, title+" "+rcaChangeWords(x)+", and the claim must say whether that was for the slowest results only")
		}
	}
	if strings.Contains(j.form, "baseline run") && x.Scope != rca.ScopeLoad {
		j.claimIssue(narrationWrongBinding, title+" is measured against "+rcaAgainstText(x)+", not the baseline run")
	}
	// A critique may say that a cause did not make the change.
	if (len(directions) > 0 || j.numbers > 0) && !j.deniesOnlyACause() {
		ofRecovery := j.recoveryDenials()
		for i, t := range j.c.tokens {
			if t.kind == narrationWord && narrationNegates(t.text) && !ofRecovery[i] && !j.deniesNothing(i) {
				j.tokenIssue(narrationWrongBinding, t, "the check does not read a change and a denial in one sentence; say them apart")
			}
		}
	}
}

var (
	// That a series already differed at a time, as against that it moved then.
	narrationAlready = regexp.MustCompile(`(?:^at §t(?: ,)? |^| )(?:(?:the )?(?:§[no]|p\d{2,3}|latency|rate|throughput)) (?:(?:was|were) already|already (?:was|were)|had already been|already) (?:higher|high|lower|low|up|down|elevated|slow|slower|longer|worse|degraded|reduced|differed|different)(?: (?:by|at) §d)?(?: (?:than|from|against|compared with|compared to|relative to) (?:the |its )?(?:baseline(?: run)?|normal|usual))?(?: at §t)?(?: |$)`)
	narrationBegan   = narrationWordSet("began begin begins started start starts starting beginning onset")
	narrationDiffers = narrationWordSet("differed differs differ different difference varied varies vary change changes shift shifts")
	narrationRates   = narrationWordSet("second minute hour day request user")
)

// narrationAmountOf is a value a claim may state, in its unit.
type narrationAmountOf struct {
	value float64
	unit  string
	// slack is the most rounding may move it, in its unit; 0 is a tenth of it.
	slack float64
}

// matches reports whether a written number is the amount: in its unit or, for a
// time, another, to the rounding shown, which may not hide a tenth of it.
func (a narrationAmountOf) matches(t narrationToken, magnitude bool) bool {
	value, slack := a.value, a.slack
	if slack == 0 {
		slack = math.Abs(value) / 10
	}
	if of, in := narrationUnitOf(a.unit), narrationUnitOf(t.unit); of != in {
		scale := map[string]float64{"ms": 1, "s": 1000, "min": 60_000, "h": 3_600_000}
		if scale[of] == 0 || scale[in] == 0 {
			return false
		}
		value, slack = value*scale[of]/scale[in], slack*scale[of]/scale[in]
	}
	written := t.value
	if magnitude && !t.signed {
		value = math.Abs(value)
	}
	return math.Abs(value-written) <= min(0.5*math.Pow(10, -float64(t.decimals)), slack)+1e-9
}

// narrationUnitOf is a unit however it is written: the case of its letters says
// nothing, and "percent" is %.
func narrationUnitOf(unit string) string {
	unit = narrationLower(unit)
	return firstNonEmpty(narrationUnitNames[unit], unit)
}

// past reports a number that says how far a limit was passed: the word before it
// that says what it measures is of the limit, not of the change.
func (j *narrationJudge) past(i int) bool {
	if narrationFiller[j.word(i-1)] {
		i--
	}
	if before := j.word(i - 1); before != "by" {
		return false
	}
	for k := i - 2; k >= 0; k-- {
		switch word := j.word(k); {
		case narrationLimit[word], narrationBreach[word]:
			return true
		case narrationUp[word], narrationDown[word], narrationSlow[word], narrationFast[word], narrationWorse[word], narrationBetter[word], narrationChanged[word]:
			return false
		}
	}
	return false
}

// overshoot holds a number against how far the one target was passed.
func (j *narrationJudge) overshoot(t narrationToken) {
	targets := j.limits()
	if len(targets) != 1 || targets[0].Observed == nil {
		j.mismatch(t, "the claim must cite the one target whose limit was passed")
		return
	}
	by := math.Abs(*targets[0].Observed - targets[0].Threshold)
	fields := []narrationAmountOf{{by, targets[0].Unit, 0}}
	if narrationUnitOf(targets[0].Unit) == "%" {
		fields[0].unit = "pts"
	}
	if targets[0].Threshold != 0 {
		fields = append(fields, narrationAmountOf{by / math.Abs(targets[0].Threshold) * 100, "%", 0})
	}
	if !slices.ContainsFunc(fields, func(a narrationAmountOf) bool { return a.matches(t, true) }) {
		j.mismatch(t, "it is not how far the limit was passed: the target is "+rcaTargetText(targets[0]))
	}
}

// amounts holds each number against the field its wording names, of the thing
// the claim cites.
func (j *narrationJudge) amounts() {
	x, single := j.one()
	unpaired := j.unpaired()
	for i, t := range j.c.tokens {
		if t.kind != narrationNumber {
			continue
		}
		previous := i - 1
		for previous >= 0 && narrationFiller[j.word(previous)] {
			previous--
		}
		before, after := j.word(previous), j.word(i+1)
		if t.unit == "" && (after == "to" || after == "and") && i+2 < len(j.c.tokens) && j.c.tokens[i+2].kind == narrationNumber {
			t.unit = j.c.tokens[i+2].unit
		}
		if j.count(t, i, before, after) {
			continue
		}
		if after == "per" || after == "/" || slices.Contains([]string{"a", "an", "each", "every"}, after) && narrationRates[j.word(i+2)] && j.word(i+3) != "time" { // "Rose a second time" says no rate.
			j.tokenIssue(narrationWrongBinding, t, "the analysis states no rate of change")
			continue
		}
		if j.past(i) {
			j.overshoot(t)
			continue
		}
		limit := narrationLimit[after] || narrationLimit[before] || before == "of" && narrationLimit[j.word(previous-1)]
		if narrationBound[before] || before == "to" && j.word(previous-1) == "up" {
			j.tokenIssue(narrationWrongBinding, t, "the number is written as a bound, which the analysis does not state")
			continue
		}
		if limit || before == "observed" {
			j.limit(t, limit)
			continue
		}
		if len(j.changes) > 1 {
			j.tokenIssue(narrationWrongBinding, t, "the claim cites several changes, so it does not say which one the number is of; state one change in a sentence")
			continue
		}
		if !single {
			j.mismatch(t, "what the claim cites holds no such number; cite the change it is of")
			continue
		}
		title := rcaSeriesTitle(x.Series)
		// A level rounded by as much as the change would hide it.
		slack := math.Abs(x.Effect) / 10
		var fields []narrationAmountOf
		magnitude, what := false, ""
		switch {
		case before == "±" || before == "uncertainty":
			fields, what = append(fields, narrationAmountOf{float64(x.OnsetUncertainty.Nanoseconds()) / 1e6, "ms", 0}), "the uncertainty of its onset"
		case before == "from":
			what = "what it was"
			if x.ReferenceMedian != nil {
				fields = append(fields, narrationAmountOf{*x.ReferenceMedian, x.Unit, slack})
			}
		case slices.Contains([]string{"to", "reached", "hit", "at", "reaching", "hitting"}, before):
			what = "what it became"
			if len(unpaired) > 0 {
				// With a time, it is the series' value then.
				what = "its value then"
				for _, point := range j.pointsOf(x) {
					if point.Value != nil && !slices.ContainsFunc(unpaired, func(at narrationToken) bool { return !at.at.is(point.At) }) {
						fields = append(fields, narrationAmountOf{*point.Value, x.Unit, slack})
					}
				}
			} else if x.ObservedMedian != nil {
				fields = append(fields, narrationAmountOf{*x.ObservedMedian, x.Unit, slack})
			}
		case before == "by" || before == "(" && (after == "" || !narrationNames(after)) || t.signed || narrationChanged[before] || narrationUp[before] || narrationDown[before] || narrationUp[after] || narrationDown[after] || narrationSlow[after] || narrationFast[after] || narrationWorse[after] || narrationBetter[after] || narrationSlow[before]:
			if !t.signed && !j.moves() && !j.any(narrationChanged) && !j.any(narrationDiffers) {
				j.tokenIssue(narrationUncheckedWording, t, "the check does not read which way the claim says it moved; write rose or fell, or a sign")
				continue
			}
			unit := x.Unit
			if unit == "%" {
				unit = "pts"
			} else if narrationUnitOf(unit) == "%" {
				fields = append(fields, narrationAmountOf{x.Effect, "pts", 0})
			}
			fields, magnitude, what = append(fields, narrationAmountOf{x.Effect, unit, 0}), true, "the size of the change"
			if pct := x.ChangePct(); pct != nil {
				fields = append(fields, narrationAmountOf{*pct, "%", 0})
			}
		default:
			j.tokenIssue(narrationWrongBinding, t, "the wording does not say what the number is; write by for a change, from and to for its values, or limit of")
			continue
		}
		if !slices.ContainsFunc(fields, func(a narrationAmountOf) bool { return a.matches(t, magnitude) }) {
			j.mismatch(t, "it is not "+what+" for "+title)
		}
	}
}

// mismatch tells a number that is something else in the bundle from one that is
// nowhere in it.
func (j *narrationJudge) mismatch(t narrationToken, detail string) {
	kind := narrationUnsupportedNumber
	if t.value > 10 && narrationNumberSupported(t.value, t.decimals, j.f.numbers) {
		kind = narrationWrongBinding
	}
	j.tokenIssue(kind, t, detail)
}

func (j *narrationJudge) pointsOf(x rca.Anomaly) []RCAExcerptPoint {
	var out []RCAExcerptPoint
	for _, ref := range x.Evidence {
		out = append(out, j.f.points[ref.ID+"\x00"+x.ID]...)
	}
	return out
}

// count judges a number that ranks or counts, and reports whether it does.
func (j *narrationJudge) count(t narrationToken, i int, before, after string) bool {
	if t.unit != "" || t.signed || t.decimals > 0 {
		return false
	}
	if !narrationCounted[after] && (before == "#" || before == "rank" || before == "ranked") {
		if len(j.hypotheses) != 1 || float64(j.hypotheses[0].Rank) != t.value {
			j.tokenIssue(narrationWrongBinding, t, "it is not the rank of the one hypothesis the claim cites")
		}
		return true
	}
	if !narrationCounted[after] {
		return false
	}
	want := -1
	switch strings.TrimSuffix(after, "s") {
	case "hypothese", "hypothesi":
		if j.analysis {
			want = len(j.f.a.Hypotheses) + j.f.a.HypothesesCut
		}
	case "symptom":
		if len(j.hypotheses) == 1 {
			want = len(j.hypotheses[0].Symptoms)
		}
	case "target", "sla":
		if x, ok := j.one(); ok {
			want = len(x.Targets)
		}
	case "serie":
		if j.analysis {
			want = j.f.a.Detection.SeriesEvaluated
		}
	}
	if want < 0 {
		j.tokenIssue(narrationUnsupportedNumber, t, "what the claim cites does not hold these to count: hypotheses and series are the analysis's, symptoms a hypothesis's and targets a change's")
	} else if float64(want) != t.value {
		j.tokenIssue(narrationUnsupportedNumber, t, fmt.Sprintf("there are %d", want))
	}
	return true
}

// limits are the breached limits the claim may speak of.
func (j *narrationJudge) limits() []rca.Target {
	if len(j.targets) > 0 {
		return j.targets
	}
	if x, ok := j.one(); ok {
		return x.Targets
	}
	return nil
}

func (j *narrationJudge) limit(t narrationToken, threshold bool) {
	targets := j.limits()
	if len(targets) != 1 {
		j.mismatch(t, "the claim must cite the one target whose limit it states")
		return
	}
	target, unit := targets[0], narrationLower(targets[0].Unit)
	amount := narrationAmountOf{target.Threshold, unit, 0}
	if target.Observed != nil {
		amount.slack = math.Abs(*target.Observed-target.Threshold) / 10
	}
	if !threshold {
		if target.Observed == nil {
			j.mismatch(t, "nothing was observed for the target")
			return
		}
		amount.value = *target.Observed
	}
	if !amount.matches(t, false) {
		j.mismatch(t, "the target is "+rcaTargetText(target))
	}
}

// narrationMomentRole says which moment of a change a claim's time is: its onset,
// its end, or, without a word that says, whichever is meant.
func (j *narrationJudge) momentRole(i int) string {
	role := ""
	for k := i - 1; k >= 0 && role == ""; k-- {
		switch t := j.c.tokens[k]; {
		case t.kind == narrationMoment:
			// "from one to another", "between one and another".
			if word := j.word(i - 1); (word == "to" || word == "and" || word == "until") && slices.Contains([]string{"from", "between"}, j.word(k-1)) {
				return "end"
			}
			return ""
		case t.kind != narrationWord:
		case slices.Contains([]string{"recovered", "recovery", "ended", "until", "end", "returned", "back"}, t.text):
			role = "end"
		case slices.Contains([]string{"began", "begin", "started", "start", "starting", "beginning", "onset", "since", "from", "between"}, t.text):
			role = "onset"
		}
	}
	return role
}

// unpaired are the times that go with a value: those that no word says are of the
// onset or the end, in a claim of what a series reached.
func (j *narrationJudge) unpaired() []narrationToken {
	if j.moves() || j.any(narrationChanged) {
		return nil
	}
	level := false
	var out []narrationToken
	for i, t := range j.c.tokens {
		if t.kind == narrationNumber && slices.Contains([]string{"to", "reached", "hit", "at", "reaching", "hitting"}, j.word(i-1)) {
			level = true
		}
		if t.kind == narrationMoment && j.momentRole(i) == "" {
			out = append(out, t)
		}
	}
	if !level {
		return nil
	}
	return out
}

func (j *narrationJudge) moments() {
	x, single := j.one()
	paired := j.unpaired()
	for i, t := range j.c.tokens {
		if t.kind != narrationMoment {
			continue
		}
		if !single {
			if len(j.changes) == 0 {
				j.tokenIssue(narrationUnsupportedTime, t, "what the claim cites holds no time; cite the change it is of")
			} else {
				j.tokenIssue(narrationWrongBinding, t, "the claim cites several changes, so it does not say which one the time is of; state one change in a sentence")
			}
			continue
		}
		if before := j.word(i - 1); narrationBound[before] || slices.Contains([]string{"before", "after", "by"}, before) && j.momentRole(i) != "end" {
			j.tokenIssue(narrationWrongBinding, t, "the time is written as a bound, which the analysis does not state")
			continue
		}
		if slices.ContainsFunc(paired, func(p narrationToken) bool { return p.start == t.start }) {
			continue // The value it goes with is held against that time.
		}
		role := j.momentRole(i)
		// Nothing happened at that onset, whatever the word for it. That the series
		// already differed then is so.
		already := role != "end" && j.already(i)
		if role != "end" && !already && rcaChangedThroughout(j.f.a, x) {
			j.tokenIssue(narrationWrongBinding, t, rcaSeriesTitle(x.Series)+" already differed when its load level was first judged, so it is not known when it began")
			continue
		}
		at, what := x.Onset, "began to change"
		if role == "end" {
			at, what = x.End, "recovered"
			if !x.Recovered {
				j.tokenIssue(narrationWrongBinding, t, rcaSeriesTitle(x.Series)+rcaUnrecoveredText(x))
				continue
			}
		}
		if at.IsZero() || !t.at.is(at) {
			kind := narrationUnsupportedTime
			if !x.Onset.IsZero() && t.at.is(x.Onset) || !x.End.IsZero() && t.at.is(x.End) {
				kind = narrationWrongBinding
			}
			j.tokenIssue(kind, t, rcaSeriesTitle(x.Series)+" "+what+" at "+formatReportDateTime(at))
		}
	}
}

// already reports that the time at token i is one at which the claim says that the
// series already differed, and that it says of no movement beside that.
func (j *narrationJudge) already(i int) bool {
	at := narrationAlready.FindStringIndex(j.form)
	if at == nil || j.any(narrationBegan) {
		return false
	}
	nth := 0
	for _, t := range j.c.tokens[:i] {
		if t.kind == narrationMoment {
			nth++
		}
	}
	if before := strings.Count(j.form[:at[0]], narrationFormMoment); nth < before || nth >= before+strings.Count(j.form[at[0]:at[1]], narrationFormMoment) {
		return false
	}
	return !slices.ContainsFunc(strings.Fields(j.form[:at[0]]+" "+j.form[at[1]:]), func(word string) bool {
		return narrationUp[word] || narrationDown[word] || narrationSlow[word] || narrationFast[word] || narrationWorse[word] || narrationBetter[word] || narrationChanged[word]
	})
}

// causal says how much of a cause the claim states. It is one rule: a sentence that
// names a cause and a change ties the two, and says as much as its words do. Those
// that soften it are listed: the two coincided, the one is consistent with the
// other, may or most likely did cause it. Any other wording, read or not, says that
// it did, but for a plain denial and for what is said of the hypothesis itself: that
// it leads, and how sure it is.
//
// It says where too, and the word for it:
// by when the cause follows the verb, with when the two only go together. Of
// several statements it is the first's place and the boldest's strength.
func (j *narrationJudge) causal() (says int, at int, verb string) {
	r := j.statements()
	form, strong, denied, all := r.form, r.stated, r.denied, r.all
	signature := strings.Contains(form, narrationFormSignature)
	root := narrationRootCause.MatchString(form)
	for _, s := range strong {
		head := narrationNear(form[:s.at])
		if verb == "" {
			at, verb = s.at, s.word
			if narrationPassive.MatchString(s.word) || narrationBy.MatchString(form[s.end:]) {
				verb = "by"
			}
		}
		// Only a word on the verb itself softens it.
		bold := narrationSaysProof
		switch {
		case root:
		case narrationModal.MatchString(head):
			bold = narrationSaysMedium
		case narrationHedge.MatchString(head):
			bold = narrationSaysHigh
		}
		says = max(says, bold)
	}
	if says == narrationSaysNothing {
		// A denial of the cause takes back what comes before it, not what follows. One
		// of anything else takes back nothing: the rest says what it says without it.
		rest := form
		if all {
			rest = strings.Repeat(" ", denied) + form[denied:]
		}
		series := strings.Contains(form, narrationFormSeries) || strings.Contains(form, narrationFormOther)
		switch m := narrationMedium.FindStringIndex(rest); {
		case narrationRootCause.MatchString(rest):
			says = narrationSaysProof
		case signature && narrationActsUnread(rest):
			// Whatever softens the rest, this verb does not.
			says = narrationSaysProof
		case m != nil && signature:
			says, at, verb = narrationSaysMedium, m[0], "with"
		case signature && narrationLikely.MatchString(rest):
			says = narrationSaysHigh
		case signature && narrationPerhaps.MatchString(rest):
			says = narrationSaysMedium
		case signature && narrationCoincided.MatchString(rest):
			says, at, verb = narrationSaysLow, narrationCoincided.FindStringIndex(rest)[0], "with"
		case !signature || !series && !(len(j.changes)+len(j.targets) > 0 && j.moves()):
		case narrationOfItself.MatchString(form) || all && !narrationTurn.MatchString(rest) && !narrationRestates(r.after):
		default:
			says = narrationSaysProof
		}
	}
	// A word of proof may be of something else: "the breach is confirmed, and ...".
	if says > narrationSaysNothing && slices.ContainsFunc(j.c.tokens, func(t narrationToken) bool {
		return t.kind == narrationWord && narrationCertain[t.text] && (!narrationProof[t.text] || j.certain())
	}) {
		says = narrationSaysProof
	}
	return says, at, verb
}

// narrationActsUnread reports a cause that is said to do something to the change by a
// verb that the check has no meaning for.
func narrationActsUnread(form string) bool {
	verb := func(word string) bool {
		return word != "" && !narrationNoVerb[word] && narrationNames(word) && !narrationAroundIt[word] && !narrationHelping[word] && !narrationNegates(word) && !narrationOfSeries[word]
	}
	for _, of := range []*regexp.Regexp{narrationUnreadVerb, narrationUnreadBy, narrationUnreadThe, narrationProblem} {
		for _, m := range of.FindAllStringSubmatchIndex(form, -1) {
			group := func(i int) string {
				if 2*i+1 >= len(m) || m[2*i] < 0 {
					return ""
				}
				return form[m[2*i]:m[2*i+1]]
			}
			does, hedge := group(1), ""
			if of == narrationUnreadVerb {
				does, hedge = group(2)+group(4), group(1)+group(3)
			}
			head := narrationNear(form[:m[0]])
			unsure := narrationUnsure.MatchString(head)
			next, _, _ := strings.Cut(strings.TrimSpace(form[m[1]:]), " ")
			switch {
			case of == narrationUnreadThe && (does == "related" || does == "based" || narrationWhichOne[group(2)]):
				continue
			case of == narrationUnreadVerb && strings.HasSuffix(does, "ing") && narrationFinite[next]:
				continue // "And profiling it is cheap."
			case of == narrationUnreadVerb && group(4) != "" && strings.HasPrefix(strings.TrimSpace(form[m[0]:m[1]]), ","):
				// A comma ends the clause that a denial before it is of: "linked to no
				// release, strangled Checkout". A condition goes on over it.
				unsure = narrationIf.MatchString(head)
			}
			if (of == narrationProblem || verb(does)) && !unsure && !narrationHedge.MatchString(head) && !narrationModal.MatchString(head) && !narrationHedge.MatchString(hedge) && !narrationModal.MatchString(hedge) {
				return true
			}
		}
	}
	return false
}

// narrationHasSubject reports that the verb after head has something that does it, and
// is no adjective ("the increased latency") or denial ("the release did not slow").
func narrationHasSubject(head string) bool {
	words := strings.Fields(narrationNear(head))
	for len(words) > 0 {
		word := words[len(words)-1]
		if !narrationHelping[word] && !strings.HasSuffix(word, "ly") && word != "also" && word != "then" {
			break
		}
		words = words[:len(words)-1]
	}
	if len(words) == 0 {
		return false
	}
	switch word := words[len(words)-1]; word {
	case "which", "that", "it", "this", "who":
		return true
	case "":
		return false
	default:
		return narrationNames(word) && !narrationAroundIt[word] && !narrationFiller[word] && !narrationNegates(word) && !narrationPerceived[word]
	}
}

// narrationStatement is a word that ties a cause to a change, and its place in a
// claim's plain form.
type narrationStatement struct {
	at, end int
	word    string
}

// narrationDenial is a denial of a claim: of the cause a signature names, from the
// word that denies to the end of what it denies of it. after is that the signature
// follows it, as in "not caused by resource pressure".
type narrationDenial struct {
	by, end int
	after   bool
}

// narrationReading is what a claim states and denies. form is its plain form without
// what it denies, stated the words that state a cause, and denied where the last
// denial ends. all is that the claim names a signature and denies it, of the change
// it is about, wherever it does. after is what the claim says after its first denial of
// a cause, with the denials in it.
type narrationReading struct {
	form    string
	stated  []narrationStatement
	denials []narrationDenial
	denied  int
	all     bool
	after   string
}

// statements reads what a claim states and denies of a cause. A denial takes back a
// signature by one rule, which is narrationSettles: the signature is the cause in
// what is denied, the change that the claim is about is the effect, and the denial is
// what the sentence says of the signature and no aside. "Resource pressure, unrelated
// to the release, is the problem" and "resource pressure, which did not cause a
// restart" say of it what they would say without that. What cannot be told apart
// takes nothing back.
func (j *narrationJudge) statements() (r narrationReading) {
	blank := func(text string) string { return strings.Repeat(" ", len(text)) }
	form := narrationUnderstood.ReplaceAllStringFunc(j.form, blank)
	form = narrationNoCause.ReplaceAllStringFunc(form, blank)
	signature := strings.Contains(form, narrationFormSignature)
	find := func(of *regexp.Regexp, in string) (out []narrationStatement) {
		for start := 0; start < len(in); {
			m := of.FindStringSubmatchIndex(in[start:])
			if m == nil {
				break
			}
			from, to := m[0], m[1]
			if len(m) > 2 {
				from, to = m[2], m[3]
			}
			for from < to && in[start+from] == ' ' {
				from++
			}
			for to > from && in[start+to-1] == ' ' {
				to--
			}
			out = append(out, narrationStatement{start + from, start + to, in[start+from : start+to]})
			start += to
		}
		return out
	}
	stated := find(narrationStrongCause, form)
	var weak []narrationStatement
	if signature {
		stated = append(stated, find(narrationActing, form)...)
		stated = append(stated, find(narrationJoined, narrationCoincided.ReplaceAllStringFunc(narrationMedium.ReplaceAllStringFunc(form, blank), blank))...)
		weak = append(find(narrationMedium, form), find(narrationCoincided, form)...)
	} else {
		for _, s := range find(narrationActingAny, form) {
			if narrationHasSubject(form[:s.at]) {
				stated = append(stated, s)
			}
		}
		for _, m := range narrationActedOn.FindAllStringSubmatchIndex(form, -1) {
			_, small := narrationSmall[form[m[4]:m[5]]]
			if by := form[m[4]:m[5]]; !small && !narrationNoActor[by] && !narrationPoints(by) && !narrationAmount[by] && !narrationFraction[by] && !narrationFold[by] {
				stated = append(stated, narrationStatement{m[2], m[3], form[m[2]:m[3]]})
			}
		}
	}
	stated = slices.DeleteFunc(stated, func(s narrationStatement) bool { return narrationWeakVerb.MatchString(s.word) && !signature })
	slices.SortStableFunc(stated, func(x, y narrationStatement) int { return x.at - y.at })
	read, out := form, []byte(form)
	causes := map[int]bool{} // where the signatures stand that are denied
	tied := j.moves() || strings.Contains(form, narrationFormSeries) || strings.Contains(form, narrationFormOther)
	// deny takes a statement out of the form if it is denied in so many words, all of
	// it, and by one denial.
	deny := func(s narrationStatement, by int, eitherSide bool) bool {
		head := read[:by] + " "
		_, last := narrationLastEnd(narrationSaidOf, head)
		head = head[last:]
		// What is denied is read to its end, and what follows it only for words that
		// take a part of it back.
		object, later := read[s.end:], ""
		if end := narrationObjectEnd.FindStringIndex(object); end != nil {
			object, later = object[:end[0]], object[end[0]:]
		}
		if next := narrationNextPoint.FindStringIndex(later); next != nil && next[0] > 0 {
			later = later[:next[0]]
		}
		if slices.ContainsFunc(strings.Fields(narrationNoPart.ReplaceAllString(head, " ")), func(word string) bool {
			return narrationNegates(word) || narrationDoubts[word] || narrationPartly[word]
		}) || slices.ContainsFunc(strings.Fields(narrationNoPart.ReplaceAllString(object, " ")), func(word string) bool { return narrationPartly[word] }) || narrationTakesBack(later) {
			return false
		}
		copy(out[by:s.end], blank(read[by:s.end]))
		r.denied = max(r.denied, s.end)
		if at := narrationCauseOf(read, s, by, eitherSide); at >= 0 {
			end := s.end
			if at > by {
				end = at + len(narrationFormSignature)
			}
			r.denials = append(r.denials, narrationDenial{by, end, at > by})
			if narrationSettles(read, s, by, at, tied) {
				causes[at] = true
				// The clause's own words: "no supported cause" is blank in the form.
				rest := read[s.end:]
				if end := narrationPlainEnd.FindStringIndex(j.form[s.end:]); end != nil {
					rest = rest[:end[0]]
				}
				if len(rest) > len(r.after) {
					r.after = rest
				}
			}
		}
		return true
	}
	refused := func(s narrationStatement, eitherSide bool) bool {
		head := strings.TrimRight(read[:s.at], " ")
		near := narrationNear(head)
		m := narrationDenied.FindStringIndex(near)
		return m != nil && deny(s, len(head)-len(near)+m[0], eitherSide)
	}
	stated = slices.DeleteFunc(stated, func(s narrationStatement) bool { return refused(s, false) })
	for _, s := range weak {
		refused(s, true)
	}
	if signature {
		for _, s := range find(narrationApart, read) {
			deny(s, s.at, true)
		}
	}
	r.form, r.stated = string(out), stated
	r.all = signature && len(causes) == strings.Count(read, narrationFormSignature)
	return r
}

// maxNarrationTokens is how long a claim is read: what is judged of a word looks at
// those around it, so a longer one could hold a controller up.
const maxNarrationTokens = 400

// narrationNear is the end of a text, from a word's start, in which a verb's own words
// stand.
func narrationNear(head string) string {
	const near = 160
	head = strings.TrimSpace(head)
	if len(head) <= near {
		return head
	}
	if at := strings.IndexByte(head[len(head)-near:], ' '); at >= 0 {
		return head[len(head)-near+at:]
	}
	return head[len(head)-near:]
}

// narrationCauseOf finds the signature that is the cause in a statement denied from
// by on, or -1: right after a verb that takes its cause there, else the subject of
// the denial. Of two things that go together it may be either.
func narrationCauseOf(form string, s narrationStatement, by int, eitherSide bool) int {
	tail := form[s.end:]
	after := narrationCauseAfterBy
	passive := narrationPassive.MatchString(s.word) || narrationBy.MatchString(tail)
	if passive || eitherSide {
		after = narrationCauseAfter
	}
	if m := after.FindStringIndex(tail); m != nil {
		return s.end + strings.Index(tail, narrationFormSignature)
	}
	at := strings.LastIndex(form[:by], narrationFormSignature)
	if passive || at < 0 || !narrationCauseBefore.MatchString(form[at+len(narrationFormSignature):by]) {
		return -1
	}
	// "Login has a resource pressure problem" ties the two before anything is denied.
	head := form[:at]
	if series := max(strings.LastIndex(head, narrationFormSeries), strings.LastIndex(head, narrationFormOther)); series >= 0 && !narrationClauseOpens.MatchString(head[series:]) {
		return -1
	}
	return at
}

// narrationSettles reports whether a denial, from by to the end of s, of the cause at
// at takes back what the sentence would say of it: what is denied is an effect on the
// change, not on something else, and it is no aside. Where the claim is tied to no
// change in words, whatever it denies is all it says.
func narrationSettles(form string, s narrationStatement, by, at int, tied bool) bool {
	mark := func(word string) bool { return word == narrationFormSeries || word == narrationFormOther }
	if at > by { // "The rise was not caused by resource pressure."
		_, last := narrationLastEnd(narrationClauseEnd, form[:by])
		words := strings.Fields(form[last:by])
		return !tied || slices.ContainsFunc(words, mark) || !slices.ContainsFunc(words, func(word string) bool {
			return !narrationHelping[word] && !narrationAroundIt[word] && !narrationOfSeries[word] && !narrationOfChange[word] && !narrationSpokenOf[word] && !strings.HasSuffix(word, "ly")
		})
	}
	words := strings.Fields(form[s.end:])
	i, change := 0, false
	for ; i < len(words); i++ {
		word := words[i]
		if mark(word) {
			i, change = i+1, true
			break
		}
		if i > 0 && !change && (narrationOfSeries[words[i-1]] || narrationWasSeen[words[i-1]]) {
			if word == "on" || word == "at" || narrationWasSeen[word] {
				continue // "The errors on Login", "the errors seen on Login".
			}
			// "The second finding, Login error rate": the series is what the finding is.
			if (word == "," || word == ":") && i+1 < len(words) && mark(words[i+1]) && (i+2 == len(words) || narrationPoints(words[i+2])) {
				continue
			}
		}
		if !narrationAroundIt[word] && !narrationOfSeries[word] && !narrationOfChange[word] && !narrationSpokenOf[word] {
			// "The sustained rise": a word or two may say which rise it was.
			next := words[i+1 : min(i+3, len(words))]
			to := slices.IndexFunc(next, func(word string) bool { return narrationOfChange[word] })
			if i == 0 || to < 0 || slices.ContainsFunc(next[:to], func(word string) bool {
				return narrationAroundIt[word] || narrationHelping[word] || !narrationNames(word)
			}) {
				break
			}
			i += to
			continue
		}
		// "This" is the change where it stands alone, not in "this restart".
		change = narrationOfChange[word] || change && word != "a" && word != "an" || narrationSpokenOf[word] && (i+1 == len(words) || !narrationNames(words[i+1]))
	}
	if !change && (len(words) == 0 || !narrationNames(words[0]) && words[0] != "for" && words[0] != "to" && words[0] != "by") {
		i, change = 0, true // Nothing is named: "resource pressure is not the cause".
	}
	if tied && !change {
		return false
	}
	if !change { // Whatever it is of, it ends with its clause.
		for i = 0; i < len(words) && !narrationClauseEnd.MatchString(words[i]); i++ {
			if narrationHelping[words[i]] {
				return false
			}
		}
	}
	// "The Login errors", "the Login page errors seen": what was seen of the series.
	seen := func(at int) bool {
		return at < len(words) && (narrationOfChange[words[at]] || change && (narrationOfSeries[words[at]] || narrationWasSeen[words[at]]) || narrationUp[words[at]] || narrationDown[words[at]] || narrationSlow[words[at]] || narrationWorse[words[at]])
	}
	for seen(i) || i+1 < len(words) && change && narrationOfSeries[words[i+1]] && narrationNames(words[i]) && !narrationHelping[words[i]] && !narrationFiller[words[i]] && !mark(words[i]) {
		i++
	}
	if change && i+1 < len(words) && words[i] == "we" && (words[i+1] == "saw" || words[i+1] == "see") {
		i += 2
	}
	if i == len(words) {
		return true
	}
	if narrationNames(words[i]) && words[i] != "that" && !(narrationHelping[words[i]] && narrationSaysThat.MatchString(form)) {
		return false // "Resource pressure that did not cause it strangled Checkout."
	}
	// An aside is opened between the cause and its denial, and closed after it.
	between := form[at+len(narrationFormSignature) : by]
	open := narrationAsideOpen.MatchString(between)
	marks := 0
	for _, word := range strings.Fields(between) {
		if narrationPoints(word) {
			marks++
		}
	}
	if !open && marks%2 == 0 {
		return true
	}
	for i < len(words) && !narrationPoints(words[i]) {
		i++
	}
	// "Resource pressure that did not cause the Login errors in the run strangled
	// Checkout": with no mark to close it, the rest holds what is said of the cause.
	if i == len(words) && marks == 0 {
		return false
	}
	for i < len(words) && narrationPoints(words[i]) {
		i++
	}
	return i == len(words) || narrationAsideGoes[words[i]]
}

// narrationLastEnd finds the last clause end of a text. Two may share the space
// between them, as in ", but".
func narrationLastEnd(of *regexp.Regexp, text string) (from, to int) {
	for next := 0; ; {
		m := of.FindStringIndex(text[next:])
		if m == nil || m[0] == m[1] {
			return from, to
		}
		from, to = next+m[0], next+m[1]
		if next = to; text[to-1] == ' ' {
			next--
		}
		if next <= from {
			return from, to
		}
	}
}

// narrationPoints reports a word of a plain form that is punctuation.
func narrationPoints(word string) bool {
	return !strings.ContainsFunc(word, func(r rune) bool { return r == '§' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) })
}

// narrationNames reports a word that goes on with what is spoken of: no punctuation,
// and no word that adds where or when, or opens another clause.
func narrationNames(word string) bool {
	return !narrationPoints(word) && !narrationGoesOn[word] && !narrationAsideGoes[word] && !strings.HasSuffix(word, "ly")
}

// denies reports a claim that says of the cause it names only what it did not do.
func (j *narrationJudge) denies() bool {
	r := j.statements()
	return r.all && len(r.stated) == 0 && !narrationTurn.MatchString(r.form[r.denied:]) && !narrationRestates(r.after) && !narrationOfItself.MatchString(r.form)
}

// deniesOnlyACause reports a claim that denies nothing, or nothing but a cause.
func (j *narrationJudge) deniesOnlyACause() bool {
	return !slices.ContainsFunc(strings.Fields(narrationNoEffect.ReplaceAllString(j.statements().form, " ")), narrationNegates)
}

// certain reports a claim that calls the cause it names or cites proven. It is one
// rule: a word of proof is of the cause, unless it is denied or yet to come, it is of
// a denial of the cause, its own clause is of something seen (a breach, a change, a
// release) and the cause is not told as what that is, it leaves open whether a check
// confirms or refutes, or it is what the sentence orders a check to get.
func (j *narrationJudge) certain() bool {
	if named := strings.Contains(j.form, narrationFormSignature); !named && (len(j.hypotheses) == 0 || !narrationItself.MatchString(j.form)) {
		return false
	}
	var denials []narrationDenial
	for read, start := false, 0; start < len(j.form); {
		m := narrationSure.FindStringSubmatchIndex(j.form[start:])
		if m == nil {
			return false
		}
		if !read {
			read, denials = true, j.statements().denials
		}
		group := 2
		for m[group] < 0 {
			group += 2
		}
		from, to := start+m[group], start+m[group+1]
		start = to
		head, tail := strings.TrimRight(j.form[:from], " "), j.form[to:]
		_, last := narrationLastEnd(narrationClauseEnd, head)
		clause := head[last:]
		switch {
		case narrationSeen.MatchString(clause) && !narrationToldAs(tail):
		case narrationAsks.MatchString(head) && !narrationObtained(head):
		case narrationEither.MatchString(j.form[from:]):
		case slices.ContainsFunc(denials, func(d narrationDenial) bool { return j.provesDenial(d, from, to) }):
		case narrationUnsure.MatchString(head) && !narrationNotOnly.MatchString(head):
		case group > 4 && narrationSureOfLess.MatchString(tail):
		default:
			return true
		}
	}
	return false
}

// narrationToldAs reports that what follows a word of proof tells the cause as what
// was proven: "the breach is confirmed: resource pressure", "and so is it". A cause
// that has a clause of its own, or is said to be less, is not.
func narrationToldAs(tail string) bool {
	own := tail
	if end := narrationClauseEnd.FindStringIndex(tail); end != nil {
		own = tail[:end[0]]
	}
	// A rank that the clause of the proof adds is none of what it proves.
	ranked := strings.HasPrefix(own, " with ") && narrationLessAfter.MatchString(strings.TrimPrefix(strings.TrimPrefix(own, " with "), "the "))
	if !ranked && narrationItself.MatchString(own) || narrationSoIs.MatchString(tail) {
		return true
	}
	for position := 0; ; {
		next := strings.Index(tail[position:], narrationFormSignature)
		if next < 0 {
			return false
		}
		at := position + next
		position = at + len(narrationFormSignature)
		before, rest := tail[:at], tail[at:]
		opens, last := narrationLastEnd(narrationSaidOf, before)
		lead := before[last:]
		if last == 0 && !ranked {
			return true
		}
		if narrationLessAfter.MatchString(rest) || narrationRanks.MatchString(lead) || narrationSureness.MatchString(lead) || narrationRankLabel.MatchString(before) {
			continue
		}
		if narrationOfItself.MatchString(rest) || narrationLesser.MatchString(lead) || narrationMedium.MatchString(lead) || narrationCoincided.MatchString(lead) {
			continue
		}
		switch strings.TrimSpace(lead) {
		case "", "the", "a", "an":
			if !strings.ContainsAny(before[opens:last], "([") && !narrationTells.MatchString(before) && narrationOwnVerb.MatchString(rest) {
				continue
			}
		}
		return true
	}
}

// provesDenial reports that the word of proof from from to to is of the denial: it
// stands before it in its clause, or says of the whole of it that it is so.
func (j *narrationJudge) provesDenial(d narrationDenial, from, to int) bool {
	head, tail := j.form[:from], j.form[to:]
	if to <= d.by {
		between := j.form[to:d.by]
		// "The logs confirm resource pressure unrelated to the release" proves the cause,
		// and says which: the denial is a sentence of the cause only with a verb.
		if cause := strings.LastIndex(between, narrationFormSignature); cause >= 0 && !narrationDeniesAsVerb.MatchString(j.form[d.by:]) &&
			!slices.ContainsFunc(strings.Fields(between[cause:]), func(word string) bool { return narrationHelping[word] }) {
			return false
		}
		if strings.TrimSpace(head) == "" && narrationOpens.MatchString(strings.TrimRight(between, " ")) {
			return true
		}
		if narrationProvenCause.MatchString(j.form[from:]) && narrationNoSubject.MatchString(head) {
			return false
		}
		return !narrationSaidOf.MatchString(between) && !narrationWhoseCause.MatchString(between)
	}
	if from < d.end {
		return true // "Is not definitely the cause."
	}
	between := strings.TrimRight(j.form[d.end:from], " ")
	switch {
	case narrationThatIs.MatchString(between[narrationLastMark(between):]):
	case !d.after && narrationWhichIs.MatchString(between[narrationLastMark(between):]):
	case narrationSaysThat.MatchString(head) && !narrationSaidOf.MatchString(between):
	case d.after && narrationOnlyHelps.MatchString(strings.TrimSpace(between)):
	case narrationEnded.MatchString(tail) && !narrationHelping[between[strings.LastIndex(between, " ")+1:]] && !strings.Contains(between, narrationFormSignature):
	default:
		return false
	}
	return true
}

// narrationLastMark is where the last punctuation of a text begins, or its start.
func narrationLastMark(text string) int {
	at := 0
	for position := 0; position < len(text); {
		end := strings.IndexByte(text[position:], ' ')
		if end < 0 {
			end = len(text) - position
		}
		if end > 0 && narrationPoints(text[position:position+end]) {
			at = position
		}
		position += end + 1
	}
	return at
}

// cause holds a causal claim against the hypothesis it must cite.
func (j *narrationJudge) cause() {
	var named []narrationToken
	for _, t := range j.c.tokens {
		if t.kind == narrationName && len(t.name.signatures) > 0 {
			named = append(named, t)
		}
	}
	// A signature named beside a cited hypothesis is taken for its cause.
	for _, t := range named {
		if len(j.hypotheses) > 0 && !slices.ContainsFunc(j.hypotheses, func(h rca.Hypothesis) bool { return slices.Contains(t.name.signatures, h.Signature) }) {
			j.tokenIssue(narrationWrongSignature, t, "the hypothesis the claim cites is "+rcaSignatureTitle(j.hypotheses[0].Signature))
			return
		}
	}
	if narrationNoCause.MatchString(j.form) {
		for _, x := range j.changes {
			if j.f.a.Outcome == rca.OutcomeSupported && !slices.Contains(j.f.a.UnexplainedSymptoms, x.ID) {
				j.claimIssue(narrationWrongBinding, "the analysis supports a cause for "+rcaSeriesTitle(x.Series))
			}
		}
	}
	if len(j.changes) == 0 && len(j.series()) == 0 && j.f.a.Outcome == rca.OutcomeSupported && narrationNoneFound.MatchString(j.form) {
		j.claimIssue(narrationWrongBinding, "the analysis supports a cause")
	}
	says, at, verb := j.causal()
	if says == narrationSaysNothing {
		// A symptom may be denied of a hypothesis that is not of it.
		if len(named) > 0 && len(j.hypotheses) == 1 && !j.denies() {
			for _, x := range j.changes {
				j.explains(j.hypotheses[0], x.ID, rcaSeriesTitle(x.Series), says)
			}
		}
		return
	}
	if len(j.hypotheses) != 1 {
		if len(j.hypotheses) == 0 {
			j.claimIssue(narrationMissingCitation, "a causal claim cites the hypothesis it rests on")
		} else {
			j.claimIssue(narrationWrongBinding, "the claim cites several hypotheses; state one cause in a sentence")
		}
		return
	}
	h := j.hypotheses[0]
	if len(named) == 0 {
		j.claimIssue(narrationWrongSignature, "a causal claim names its hypothesis's cause: "+rcaCauseNoun(h.Signature))
		return
	}
	if j.f.a.Outcome != rca.OutcomeSupported {
		j.claimIssue(narrationOverstatedCause, "the analysis supports no hypothesis")
		return
	}
	// One whose disproof was observed is worded as the analysis words it.
	if worded := rcaWordedConfidence(h); says > narrationConfidenceRank(worded) {
		detail := fmt.Sprintf("the hypothesis has %s confidence, which is written %q", firstNonEmpty(h.Confidence, "low"), rcaCausedBy(worded))
		if rcaDisproved(h) {
			detail = fmt.Sprintf("what would disprove the hypothesis was observed, which is written %q", rcaCausedBy(worded))
		}
		if verb == "" {
			detail = "a sentence that names a cause and a change is read as saying that one made the other; " + detail
		}
		j.claimIssue(narrationOverstatedCause, detail)
	}
	symptoms := len(j.targets)
	for _, x := range j.changes {
		symptoms++
		j.explains(h, x.ID, rcaSeriesTitle(x.Series), says)
	}
	for _, t := range j.targets {
		if !slices.ContainsFunc(j.changes, func(x rca.Anomaly) bool {
			return slices.ContainsFunc(x.Targets, func(of rca.Target) bool { return of.ID == t.ID })
		}) {
			j.explains(h, t.ID, t.Name, says)
		}
	}
	if symptoms == 0 {
		j.claimIssue(narrationMissingCitation, "a causal claim cites the symptom it is about too")
	}
	if verb == "" {
		return
	}
	// The cause stands on its own side of the verb: a symptom causes nothing.
	for position := 0; ; {
		next := strings.Index(j.form[position:], "§")
		if next < 0 {
			break
		}
		position += next
		mark, after := j.form[position:position+len(narrationFormSeries)], position > at
		position += len(narrationFormSeries)
		// Coinciding has no direction.
		if verb == "with" && says == narrationSaysLow {
			continue
		}
		causeAfter := verb == "by" || verb == "with"
		if verb == "with" && strings.HasPrefix(strings.TrimPrefix(j.form, "the "), narrationFormSignature) {
			causeAfter = false
		}
		wrong := mark == narrationFormSignature && after != causeAfter || (mark == narrationFormSeries || mark == narrationFormOther) && after == causeAfter
		if wrong {
			j.claimIssue(narrationWrongBinding, "the claim reads as if the symptom were the cause of "+rcaCauseNoun(h.Signature)+", or names the cause on the symptom's side")
			return
		}
	}
}

// explains holds a symptom against the ones a hypothesis is about.
func (j *narrationJudge) explains(h rca.Hypothesis, id, title string, says int) {
	if !slices.Contains(h.Symptoms, id) {
		j.claimIssue(narrationWrongBinding, title+" is no symptom of the hypothesis the claim cites")
	} else if of := rcaConfidenceSymptom(h); says > narrationSaysLow && of != id {
		why := "was judged for another symptom"
		if of == "" {
			why = "is for one of its symptoms, and the analysis does not say which"
		}
		j.claimIssue(narrationOverstatedCause, "the hypothesis's confidence "+why+", so of "+title+" say only that it coincided with it")
	}
}

// states holds recovery, limits, confidence, rank and validity against what is
// cited.
func (j *narrationJudge) states() {
	x, single := j.one()
	notOver, over := j.recovery()
	if !single && (over || notOver) && (len(j.changes) > 0 || len(j.series()) > 0) {
		j.oneChange(narrationToken{start: j.c.start, end: j.c.end}, "a recovery")
	}
	if single {
		if notOver {
			if x.Recovered {
				j.claimIssue(narrationWrongBinding, rcaSeriesTitle(x.Series)+" recovered")
			}
		} else if over && !x.Recovered {
			j.claimIssue(narrationWrongBinding, rcaSeriesTitle(x.Series)+rcaUnrecoveredText(x))
		}
		if x.Recovered && j.any(narrationWordSet("ongoing persisted persists continued continues unrecovered permanent permanently")) {
			j.claimIssue(narrationWrongBinding, rcaSeriesTitle(x.Series)+" recovered")
		} else if x.Recovered && narrationStillMoved.MatchString(j.form) {
			j.claimIssue(narrationWrongBinding, rcaSeriesTitle(x.Series)+" recovered")
		}
	}
	if len(j.changes) > 1 && !narrationOrdered.MatchString(j.form) && (j.any(narrationBreach) || j.any(narrationMet)) {
		j.claimIssue(narrationWrongBinding, "the claim cites several changes, so it does not say which one it is of; state one change in a sentence")
	}
	if m := narrationInside.FindStringSubmatch(j.form); m != nil && len(j.limits()) > 0 && !narrationNegates(m[1]) {
		// Which side of a limit is the wrong one is the limit's to say.
		if slices.ContainsFunc(j.limits(), func(of rca.Target) bool {
			ceiling := of.Comparator == "lte" || of.Comparator == "lt"
			met := m[2] == "within" || m[2] == "inside" || ceiling == (m[2] == "under" || m[2] == "below")
			if m[2] == "outside" || m[2] == "beyond" || m[2] == "past" {
				met = false
			}
			return met != (of.Status == rca.TargetPass)
		}) {
			j.claimIssue(narrationWrongBinding, "the target is "+rcaTargetText(j.limits()[0]))
		}
	}
	if len(j.changes) < 2 {
		limit := j.any(narrationLimit)
		for i, t := range j.c.tokens {
			denied := t.kind == narrationWord && (narrationMet[t.text] || narrationBreach[t.text]) && j.deniedAt(i)
			switch {
			case t.kind != narrationWord || !limit && !((denied || len(j.limits()) > 0) && (strings.HasPrefix(t.text, "breach") || strings.HasPrefix(t.text, "violat"))):
			case narrationMet[t.text] && j.word(i-1) == "to" && narrationBreach[j.word(i-2)]:
				// "Failed to meet" is judged by its first word.
			case narrationMet[t.text] && denied:
				if len(j.limits()) == 0 || slices.ContainsFunc(j.limits(), func(of rca.Target) bool { return of.Status != rca.TargetFail && of.Status != rca.TargetWarning }) {
					j.tokenIssue(narrationWrongBinding, t, "the claim cites no target that was not met")
				}
			case denied:
				if len(j.limits()) == 0 || slices.ContainsFunc(j.limits(), func(of rca.Target) bool { return of.Status != rca.TargetPass }) {
					j.tokenIssue(narrationWrongBinding, t, "the claim cites no target that was not breached")
				}
			case narrationMet[t.text]:
				if slices.ContainsFunc(j.limits(), func(of rca.Target) bool { return of.Status != rca.TargetPass }) || len(j.limits()) == 0 {
					j.tokenIssue(narrationWrongBinding, t, "the claim cites no target that was met")
				}
			case narrationBreach[t.text]:
				ok := func(of rca.Target) bool {
					ceiling := of.Comparator == "lte" || of.Comparator == "lt"
					return (of.Status == rca.TargetFail || of.Status == rca.TargetWarning && !strings.HasPrefix(t.text, "fail")) && (!strings.HasPrefix(t.text, "exceed") || ceiling)
				}
				if len(j.limits()) == 0 || slices.ContainsFunc(j.limits(), func(of rca.Target) bool { return !ok(of) }) {
					j.tokenIssue(narrationWrongBinding, t, "the claim cites no target of which this is so")
				}
			}
		}
	}
	if j.certain() && !slices.ContainsFunc(j.issues, func(i RCANarrationIssue) bool { return i.Kind == narrationOverstatedCause }) {
		detail := "an analysis proves no cause"
		if len(j.hypotheses) == 1 {
			detail += "; the hypothesis has " + firstNonEmpty(j.hypotheses[0].Confidence, "no recorded") + " confidence"
		}
		j.claimIssue(narrationOverstatedCause, detail)
	}
	levels := narrationLevel.FindAllStringSubmatch(j.form, -1)
	// "Highly confident in" is a level too.
	if m := narrationConfident.FindStringSubmatch(j.form); m != nil && (len(j.hypotheses) > 0 || strings.Contains(j.form, narrationFormSignature)) {
		head := strings.TrimRight(j.form[:strings.Index(j.form, m[0])]+" "+m[1], " ")
		switch word := m[1]; {
		case narrationNegates(word) || word == "less" || word == "hardly" || narrationUnsure.MatchString(head) && !narrationNotOnly.MatchString(head):
		case slices.Contains([]string{"very", "fully", "completely", "extremely", "absolutely", "entirely", "totally"}, word):
			levels = append(levels, []string{m[0], "very ", rca.ConfidenceHigh, "", ""})
		case slices.Contains([]string{"moderately", "fairly", "somewhat", "reasonably"}, word):
			levels = append(levels, []string{m[0], "", rca.ConfidenceMedium, "", ""})
		default:
			levels = append(levels, []string{m[0], "", rca.ConfidenceHigh, "", ""})
		}
	}
	if len(j.hypotheses) > 0 || strings.Contains(j.form, narrationFormSignature) {
		levels = append(levels, narrationOtherLevels(j.form)...)
	}
	for _, m := range levels {
		qualifier, level := strings.TrimSpace(m[1]+m[3]), m[2]+m[4]
		if level == "moderate" {
			level = rca.ConfidenceMedium
		}
		switch {
		case len(j.hypotheses) != 1:
			j.claimIssue(narrationMissingCitation, "a claim about confidence cites the one hypothesis it is of")
		case slices.Contains([]string{"very", "extremely", "absolute", "full", "exceptionally"}, qualifier) || narrationConfidenceRank(level) > narrationConfidenceRank(j.hypotheses[0].Confidence):
			j.claimIssue(narrationOverstatedCause, "the hypothesis has "+firstNonEmpty(j.hypotheses[0].Confidence, "no recorded")+" confidence")
		case single && rcaConfidenceSymptom(j.hypotheses[0]) != x.ID:
			j.claimIssue(narrationOverstatedCause, "the hypothesis's confidence was not judged for "+rcaSeriesTitle(x.Series))
		case level != j.hypotheses[0].Confidence || narrationNegates(qualifier):
			j.claimIssue(narrationWrongBinding, "the hypothesis has "+firstNonEmpty(j.hypotheses[0].Confidence, "no recorded")+" confidence")
		}
	}
	if m := narrationLeading.FindStringSubmatch(j.form); m != nil {
		leads := len(j.hypotheses) == 1 && slices.Contains(j.f.leads, j.hypotheses[0].ID)
		if !leads || (m[1] == "") != (len(j.f.leads) == 1) {
			j.claimIssue(narrationOverstatedCause, "the hypothesis the claim cites does not lead alone, or at all")
		} else if single {
			// It leads for the symptom its confidence is of.
			j.explains(j.hypotheses[0], x.ID, rcaSeriesTitle(x.Series), narrationSaysMedium)
		}
	}
	for _, m := range narrationRunState.FindAllStringSubmatch(j.form, -1) {
		if says := m[1] + m[2]; says != j.f.a.Validity.Verdict || strings.Contains(m[0], " not ") {
			j.claimIssue(narrationWrongBinding, "the analysis says of the run: "+rcaValidityTitle(j.f.a.Validity.Verdict))
		} else if !j.analysis {
			j.claimIssue(narrationMissingCitation, "a claim about the run cites the analysis")
		}
	}
}

// deniedAt reports a denial of the word at token i: "did not", "has never yet", "none of
// its targets were". Two denials are none.
func (j *narrationJudge) deniedAt(i int) bool {
	denied := false
	for k := i - 1; k >= 0; k-- {
		switch word := j.word(k); {
		case j.c.tokens[k].kind == narrationName && slices.Contains([]string{"of", "for", "on"}, j.word(k-1)):
		case j.deniesNothing(k):
		case narrationNegates(word):
			denied = !denied
		case !narrationHelping[word] && !narrationLimit[word] && !narrationFiller[word] && !strings.HasSuffix(word, "ly") && !slices.Contains([]string{",", "of", "any", "yet", "ever", "once", "however", "in", "fact", "to"}, word):
			return denied
		}
	}
	return denied
}

// deniesNothing reports that the word at token i looks like a denial and is none: "not
// only breached its limit", "barely met its target".
func (j *narrationJudge) deniesNothing(i int) bool {
	switch j.word(i) {
	case "not":
		return slices.Contains([]string{"only", "merely", "just", "simply"}, j.word(i+1))
	case "barely", "scarcely":
		return narrationMet[j.word(i+1)] || narrationBreach[j.word(i+1)]
	}
	return false
}

// neverMoved reports a claim that says of a change or a move, or of the recovery,
// that it did not happen.
func (j *narrationJudge) neverMoved() bool {
	recommends, moved := narrationRecommends.MatchString(j.form+" "), false
	for i, t := range j.c.tokens {
		if t.kind != narrationWord {
			continue
		}
		move := slices.ContainsFunc([]map[string]bool{narrationUp, narrationDown, narrationSlow, narrationFast, narrationWorse, narrationBetter, narrationChanged, narrationMoveWord},
			func(set map[string]bool) bool { return set[t.text] })
		moved = moved || move
		if !move && !narrationOver[t.text] {
			continue
		}
		// What a recommendation is to prevent, or is for if it comes, is no claim. Of a
		// recovery that never came there are rules of their own (recovery).
		if by := j.unhappened(i); by != "" && !(recommends && (by == "to" || by == "if")) && (move || by != "to") {
			return true
		}
	}
	return moved && narrationAverted.MatchString(j.form)
}

// recommended reports a word for what a recommendation is to do ("reduce the pool",
// "to lower it"), which says nothing of what happened.
func (j *narrationJudge) recommended(i int) bool {
	return narrationRecommends.MatchString(j.form+" ") && narrationInfinitive[j.word(i)] && (j.word(i-1) == "to" || i == 0 && !strings.HasPrefix(j.form, j.word(i)+" §"))
}

// unhappened is what governs the change at token i and says that it did not happen,
// or not that it did: "to" ("failed to rise", "to avoid the rise"), "if" ("had it
// risen"), or another word ("instead of rising", "nearly rose", "would have risen").
// It is "" where nothing does. One rule reads them all: it goes back from the change
// over the words that only join it to what governs it, and no further.
func (j *narrationJudge) unhappened(i int) string {
	of := j.word(i)
	// "Of rising latency" describes the latency, "of rising by 300 ms" does not.
	describes := i+1 < len(j.c.tokens) && (j.c.tokens[i+1].kind == narrationName || narrationMetrics[j.word(i+1)] || narrationPercentile.MatchString(j.word(i+1)))
	gerund := strings.HasSuffix(of, "ing") && !describes
	// before is the nearest word before token k that is no name, filler or adverb.
	before := func(k int) string {
		for k--; k >= 0; k-- {
			if word := j.word(k); j.c.tokens[k].kind != narrationName && !narrationFiller[word] && !strings.HasSuffix(word, "ly") && word != "it" && word != "even" {
				return word
			}
		}
		return ""
	}
	next := of // The verb or thing right after token k.
	for k := i - 1; k >= 0; k-- {
		word := j.word(k)
		previous := j.word(k - 1)
		switch kind := j.c.tokens[k].kind; {
		case kind == narrationName || kind == narrationNumber:
			next = ""
		case word == "nearly", word == "almost", word == "practically", word == "virtually", word == "but" && previous == "all":
			return word
		case narrationAverts[word]:
			if previous == "to" {
				return "to"
			}
			return word
		case word == "if", word == "unless", word == "lest", word == "as" && next == "though":
			return "if"
		case (word == "had" || word == "were" || word == "should") && !narrationNames(previous) && k+1 < len(j.c.tokens) && (j.c.tokens[k+1].kind == narrationName || slices.Contains([]string{"it", "this", "that", "they", "the"}, j.word(k+1))):
			return "if"
		case word == "would", (word == "could" || word == "should") && j.word(k+1) == "have":
			return word
		case word == "than":
			if previous == "rather" || previous == "sooner" || gerund {
				return word
			}
			return ""
		case word == "of":
			if narrationInstead[before(k)] || gerund {
				return word
			}
			return ""
		case word == "from":
			if narrationKeeps[before(k)] || narrationAverts[before(k)] || gerund {
				return word
			}
			return ""
		case word == "to":
			if gerund || slices.Contains([]string{"close", "near", "next"}, previous) {
				return word + " "
			}
			if narrationInfinitive[next] && !narrationDidSo[before(k)] {
				return word
			}
			return ""
		case narrationBetween[word] || narrationHelping[word] || narrationFiller[word]:
			if !slices.Contains([]string{"even", "ever", "once"}, word) {
				next = word
			}
		case word == "though":
			next = word
		case strings.HasSuffix(word, "ly"):
		default:
			return ""
		}
	}
	return ""
}

// recovery is what a claim says of a recovery: that there was none ("had not
// recovered", "failed to recover"), or that there was one ("did not fail to recover").
func (j *narrationJudge) recovery() (notOver, over bool) {
	if m := narrationFailsTo.FindStringIndex(j.form); m != nil {
		denied := narrationDeniedEnd.MatchString(strings.TrimRight(j.form[:m[0]], " "))
		return !denied, denied
	}
	if narrationNotOver.MatchString(j.form) {
		return true, false
	}
	return false, j.any(narrationOver) || narrationReturned.MatchString(j.form)
}

// recoveryDenials are the tokens of the denials that belong to a recovery ("had not
// recovered", "did not fail to recover", "recovered without intervention"). Any other
// denial in the sentence is of something else, such as the change itself.
func (j *narrationJudge) recoveryDenials() map[int]bool {
	out := map[int]bool{}
	mark := func(from, to int) {
		// A match may begin with the space before its first word.
		from += len(j.form[from:to]) - len(strings.TrimLeft(j.form[from:to], " "))
		first := strings.Count(j.form[:from], " ")
		for i := range strings.Fields(j.form[from:to]) {
			out[first+i] = true
		}
	}
	for _, m := range narrationNotOver.FindAllStringIndex(j.form, -1) {
		mark(m[0], m[1])
	}
	if _, over := j.recovery(); over {
		for _, m := range narrationUnaided.FindAllStringIndex(j.form, -1) {
			mark(m[0], m[1])
		}
	}
	for _, m := range narrationFailsTo.FindAllStringIndex(j.form, -1) {
		if d := narrationDeniedEnd.FindStringIndex(j.form[:m[0]]); d != nil {
			mark(d[0], d[1])
		}
	}
	return out
}

// order holds which of two changes came first against their onsets, each with its
// uncertainty.
func (j *narrationJudge) order() {
	m := narrationOrdered.FindStringSubmatch(j.form)
	if m == nil && !(len(j.changes) > 1 && narrationOrder.MatchString(j.form)) && !(len(j.series()) > 1 && narrationOrderOf.MatchString(j.form)) {
		return
	}
	var pair []rca.Anomaly
	for _, t := range j.c.tokens {
		if t.kind == narrationName && len(t.name.signatures) == 0 {
			var of []rca.Anomaly
			for _, x := range j.changes {
				if t.name.owners[x.ID] {
					of = append(of, x)
				}
			}
			if len(of) == 1 {
				pair = append(pair, of[0])
			}
		}
	}
	if m == nil || len(pair) != 2 || len(j.changes) != 2 || pair[0].ID == pair[1].ID {
		j.claimIssue(narrationWrongBinding, "the order of two changes is written as one series began before another, each named in full and cited")
		return
	}
	for _, x := range pair {
		if x.FDRRejected {
			j.claimIssue(narrationWrongBinding, "chance explains the change of "+rcaSeriesTitle(x.Series))
			return
		}
		if rcaChangedThroughout(j.f.a, x) {
			j.claimIssue(narrationWrongBinding, rcaSeriesTitle(x.Series)+" already differed when its load level was first judged, so it is not known when it began")
			return
		}
	}
	first, second := pair[0], pair[1]
	if m[1] == "after" {
		first, second = second, first
	}
	if first.Onset.IsZero() || second.Onset.IsZero() || !first.Onset.Add(first.OnsetUncertainty).Before(second.Onset.Add(-second.OnsetUncertainty)) {
		j.claimIssue(narrationWrongBinding, "the onsets, with their uncertainty, do not show that order")
	} else if j.ofOneMeasurement(first, second) {
		j.claimIssue(narrationWrongBinding, rcaSeriesTitle(first.Series)+" may be measured on the requests of "+rcaSeriesTitle(second.Series)+", so which of the two came first is not known")
	}
}

// ofOneMeasurement reports whether a change that seems to come first may be of the
// second one's own requests. The analysis says so of those it compared.
func (j *narrationJudge) ofOneMeasurement(first, second rca.Anomaly) bool {
	for _, h := range j.f.a.Hypotheses {
		for _, step := range h.Chain {
			if step.From == first.ID && step.To == second.ID {
				return step.Relation == rca.RelationSameRequests
			}
		}
	}
	return rca.MayBeFirst([]rca.Anomaly{first, second})[1]
}

// rcaUnrecoveredText says when it was last seen that a change had not recovered.
func rcaUnrecoveredText(x rca.Anomaly) string {
	if x.Superseded {
		return " had not recovered when a larger change took over"
	}
	return " had not recovered when its load level ended"
}
