package api

import (
	"regexp"
	"slices"
	"strings"
)

// The rules that read a sentence by its clauses: what one after a denial says, and
// whether a sentence is an order. Each lists what is known to be harmless, so wording
// it does not know is refused, not let through.

var (
	// The words that open another clause without a mark. "Or" goes on with the denial.
	narrationJoins = narrationWordSet("so as since because whereas when where if and but yet though although while however")
	// What a later clause may call the cause or the change.
	narrationRefers = narrationWordSet("it its them they which ones rest others remainder latter " + narrationFormSeries + " " + narrationFormOther + " " + narrationFormSignature)
	// The same where they stand alone, as against "that window".
	narrationPointing = narrationWordSet("this that these those")
	// The verbs that say when or whether a thing was, and nothing of what it did.
	narrationBeing  = narrationWordSet("is are was were be been being isn't aren't wasn't weren't")
	narrationHaving = narrationWordSet("has have had can could will would may might should")
	narrationStays  = narrationWordSet("began begin begins begun started start starts came come comes ended end ends occurred occur occurs appeared appear appears happened happen happens existed exist exists followed follow follows preceded precede precedes predated predate predates stayed stay stays remained remain remains sat ran recovered recover recovers stopped rose rise rises risen fell fall falls fallen grew grow grows grown climbed increased decreased dropped declined peaked arrived")
	// What orders two things in time: "it came after them".
	narrationThanWhen = narrationWordSet("after before than until followed follow follows preceded precede precedes predated predate predates")
	// Those who tell of a denial say nothing of the cause: "the logs confirm it".
	narrationTelling = narrationWordSet("confirm confirms confirmed show shows showed say says said prove proves proved tell tells told know knows see saw seen think believe agree agrees")
	// The nouns for a part in something, and the words that open what a thing did.
	narrationShare   = narrationWordSet("factor factors contributor contributors part role effect effects influence impact hand share amplifier accelerant aggravator")
	narrationWhatDid = narrationWordSet("what why how who behind enough")
	// What may stand before a clause's verb.
	narrationAdverbs = narrationWordSet("then just merely simply later also first still even itself themselves all each both already now perhaps only")
	// Words in "ing" and "ed" that tell of no effect.
	narrationMild = narrationWordSet("during according judging starting beginning including following looking going being running missing based compared observed reported recorded measured")
	// Before an amount, these make a clause of it that says what is excepted.
	narrationExcepts = narrationWordSet("least except save not")

	// An order's verb that is a thing too, and what follows only the verb.
	narrationVerbOrThing = narrationWordSet("check profile run repeat record trace test capture measure use look rerun")
	narrationDeterminers = narrationWordSet("the a an this that these those its their our your any all each every both some another more")
	narrationPlaces      = narrationWordSet("of in into on at to from for with without by through via over under near between behind inside within across around during throughout after before since until against per using including and or than as")
	// Verbs by which a thing holds a proof: "test runs contain the data for".
	narrationHolds = narrationWordSet("contain contains hold holds show shows stand stands carry carries include includes have has reveal reveals indicate indicates sit sits lie lies remain remains give gives provide provides tell tells say says mean means")
)

// narrationPlainEnd is a last clause after a denial that says no more than it: that the
// change has no known cause, or that the denial is supported. It is read whole and to the
// end of the sentence, for "no cause but it" and "supported by the pressure" say more.
var narrationPlainEnd = regexp.MustCompile(` [^\s\p{L}\p{N}§_]+ (?:(?:which|they|these|it) (?:has|have|had) no (?:(?:supported|known|likely) )?causes?|(?:this|that|which|it) (?:is|was) supported by (?:the )?(?:logs|metrics|data|evidence))[ .]*$`)

// narrationRestates reports whether what follows a denial may say again that the cause
// did something to the change. A clause that speaks of neither is of something else. One
// that does is harmless in three ways only: it is a denial itself, it says who tells of
// the denial, or it says when or whether a thing was ("it began later", "most of which
// came earlier"). Any other verb may be one for an effect: "it prolonged them".
func narrationRestates(rest string) bool {
	var clause []string
	first := true // The rest of the denial's own clause is what it denies.
	for _, word := range append(strings.Fields(narrationNoPart.ReplaceAllString(rest, " ")), ".") {
		if !narrationPoints(word) && !narrationJoins[word] {
			clause = append(clause, word)
			continue
		}
		if !first && narrationClauseRestates(clause) {
			return true
		}
		first, clause = false, nil
	}
	return false
}

func narrationClauseRestates(words []string) bool {
	has := func(words []string, sets ...map[string]bool) bool {
		return slices.ContainsFunc(words, func(word string) bool {
			return slices.ContainsFunc(sets, func(set map[string]bool) bool { return set[word] })
		})
	}
	if len(words) == 0 || slices.Contains([]string{"or", "nor", "none", "neither"}, words[0]) {
		return false
	}
	told := false
	if at := slices.IndexFunc(words, func(word string) bool { return narrationTelling[word] }); at >= 0 && at <= 3 && !slices.ContainsFunc(words[:at], func(word string) bool {
		return word == "it" || word == "they" || word == "them"
	}) {
		words, told = words[at+1:], true
	}
	refers := narrationReferences(words)
	acts := func(word string) bool { // "Prolonging", "amplified".
		return len(word) > 4 && (strings.HasSuffix(word, "ing") || strings.HasSuffix(word, "ed")) && !strings.HasPrefix(word, "un") && !narrationMild[word]
	}
	skip := func(at int) int {
		for at < len(words) && (narrationAdverbs[words[at]] || strings.HasSuffix(words[at], "ly")) {
			at++
		}
		return at
	}
	if len(refers) == 0 {
		// With no subject the clause goes on with the denial's: ", prolonging the outage".
		at := skip(0)
		return !told && at < len(words) && acts(words[at]) && !has(words[at:], narrationBeing, narrationStays)
	}
	of := refers[0]
	if deny := slices.IndexFunc(words, func(word string) bool {
		return narrationNegates(word) || word == "unlikely" || word == "unrelated" || word == "independent"
	}); deny > of && (len(refers) == 1 || deny < refers[len(refers)-1]) && !slices.ContainsFunc(words[deny:], func(word string) bool {
		return narrationPartly[word] || word == "merely" || word == "simply"
	}) {
		return false
	}
	if has(words, narrationShare) || has(words[of:], narrationWhatDid) {
		return true
	}
	ordered := func(at int) bool { // "They followed from it" is no order.
		return at > 0 && (narrationThanWhen[words[at-1]] || at > 1 && words[at-1] != "from" && narrationThanWhen[words[at-2]])
	}
	if slices.ContainsFunc(refers[1:], func(at int) bool { return !ordered(at) }) {
		return true
	}
	// The verb of what the clause speaks of first.
	at := skip(of + 1)
	if words[of] == "its" {
		next := slices.IndexFunc(words[at:], func(word string) bool { return narrationBeing[word] || narrationStays[word] })
		if next < 0 {
			return true
		}
		at += next
	}
	for at < len(words) && (narrationOfSeries[words[at]] || narrationOfChange[words[at]]) {
		at = skip(at + 1)
	}
	if at == len(words) {
		return of > 0 && !told && !ordered(of) && !narrationDeterminers[words[of-1]]
	}
	if ordered(of) && (!narrationNames(words[at]) || narrationHelping[words[at]]) {
		return false
	}
	if narrationHaving[words[at]] {
		if at = skip(at + 1); at == len(words) {
			return true
		}
	}
	if !narrationBeing[words[at]] && !narrationStays[words[at]] {
		return true
	}
	after := words[skip(at+1):]
	if narrationBeing[words[at]] && len(after) > 0 && after[0] == "to" {
		return true // "It was to prolong them."
	}
	return slices.ContainsFunc(after, func(word string) bool {
		return acts(word) && strings.HasSuffix(word, "ing") && !narrationUp[word] && !narrationDown[word]
	}) || slices.ContainsFunc(after, acts) && slices.Contains(after, "by")
}

// narrationReferences are the places where a clause speaks of the cause or the change.
func narrationReferences(words []string) (out []int) {
	for i, word := range words {
		last := i+1 == len(words)
		switch {
		case narrationRefers[word]:
		case narrationPointing[word] && (last || !narrationNames(words[i+1]) || narrationHelping[words[i+1]] || narrationStays[words[i+1]] || narrationOfSeries[words[i+1]] || narrationOfChange[words[i+1]]):
		case narrationOfSeries[word] && slices.Contains(words[max(0, i-2):i], "the") && (len(out) == 0 || out[len(out)-1] < i-2):
		default:
			continue
		}
		out = append(out, i)
	}
	return out
}

// narrationTakesBack reports whether what follows a denial's own clause says that only
// a part was denied. It does where a clause of it begins with a limit ("at least not by
// itself"), or with an amount and has no verb of its own, so that the amount is of what
// was denied: "at least not all the errors", as against "all of the pods were idle" and
// "most of which came earlier".
func narrationTakesBack(later string) bool {
	if narrationTakenBack.MatchString(later) {
		return true
	}
	words := strings.Fields(narrationNoPart.ReplaceAllString(later, " "))
	for i, word := range words {
		if !narrationPoints(word) && word != "and" && word != "but" && word != "or" {
			continue
		}
		amount, excepts := false, false
		next := i + 1
		for ; next < len(words) && (narrationLimits[words[next]] || narrationAmounts[words[next]] || narrationLimitLead[words[next]]); next++ {
			if narrationLimits[words[next]] {
				return true
			}
			amount = amount || narrationAmounts[words[next]]
			excepts = excepts || narrationExcepts[words[next]]
		}
		if !amount {
			continue
		}
		of := words[next:]
		if end := slices.IndexFunc(of, func(word string) bool {
			return narrationPoints(word) || narrationAsideGoes[word] && word != "which" || word == "that" || word == "we"
		}); end >= 0 {
			of = of[:end]
		}
		if slices.ContainsFunc(of, func(word string) bool {
			return narrationBeing[word] || narrationStays[word] || narrationHelping[word] || narrationTelling[word]
		}) {
			continue
		}
		if excepts || len(of) == 0 || narrationGoesOn[of[0]] || slices.ContainsFunc(of[:min(2, len(of))], func(word string) bool {
			return narrationRefers[word] || narrationSpokenOf[word] || narrationOfSeries[word] || narrationOfChange[word] || word == "one"
		}) {
			return true
		}
	}
	return false
}

// narrationObtained reports that a sentence that begins like an order tells what was
// done, or what holds the proof. An order's first word is a verb. Where that word can be
// a thing too ("test runs contain"), it is one unless a determiner follows ("check the
// metrics collected"), and then any other verb is the sentence's own: a listed one, one
// in "ed" that is not of the word after it, or whatever stands right before "the".
func narrationObtained(head string) bool {
	words := strings.Fields(head)
	for len(words) > 0 && (narrationPoints(words[0]) || slices.Contains([]string{"next", "then", "first", "please", "also"}, words[0])) {
		words = words[1:]
	}
	if len(words) < 2 {
		return false
	}
	verb := !narrationVerbOrThing[words[0]] || narrationDeterminers[words[1]] ||
		words[0] == "look" && len(words) > 2 && narrationDeterminers[words[2]]
	for i, word := range words {
		if narrationDone[word] && !(verb && word == "found") || verb && word == "used" {
			return true
		}
		if verb || i < 2 {
			continue
		}
		if narrationHolds[word] || narrationDeterminers[word] && !narrationPlaces[words[i-1]] && !narrationDeterminers[words[i-1]] {
			return true
		}
		if strings.HasSuffix(word, "ed") && len(word) > 4 && (i+1 == len(words) || !narrationNames(words[i+1]) || narrationSpokenOf[words[i+1]] || narrationFiller[words[i+1]] || words[i+1] == "up" || words[i+1] == "out") {
			return true
		}
	}
	return !verb && narrationThing.MatchString(strings.Join(words, " "))
}

// "Not even some of it" and "in whole or in part" leave nothing of what is denied.
var narrationNoPart = regexp.MustCompile(`(?:^| )(?:at all|most (?:likely|probably)|full stop|in whole or (?:in )?part|wholly or partly` +
	`|not even (?:in part|partly|partially|(?:(?:a|the) )?(?:(?:small|tiny|little|smallest|slightest) )?(?:some|part|one|bit|fraction)(?: of (?:it|them|this|that|these|those|(?:the )?§[no]))?))(?: |$)`)
