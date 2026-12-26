package api

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// This file reads a narrative into claims for version 2 of the narration check
// (rca_narration_rules.go judges them): sentences or list items, with what each
// cites and with its numbers, moments and names told from its words.

// narrationTokenKind is what a piece of a claim is.
type narrationTokenKind int

const (
	narrationWord narrationTokenKind = iota
	narrationNumber
	narrationMoment
	narrationName
	narrationMark
	// narrationPlace is a name that says where a cause is.
	narrationPlace
)

type narrationToken struct {
	kind narrationTokenKind
	// text is the piece, a word in lower case.
	text       string
	start, end int
	// bad says why the check cannot read it, and badKind what issue that is.
	bad, badKind string

	value    float64
	decimals int
	signed   bool
	unit     string

	at narrationClock

	name *narrationNamed
}

// narrationNamed is something a phrase names: the changes, targets, states and
// graph nodes it may mean, or the signatures.
type narrationNamed struct {
	owners     map[string]bool
	signatures []string
	// whole says it names one series entirely, not only what the series is of.
	whole bool
	// everyday says it is a single word, which prose may hold with its own meaning.
	everyday bool
}

// narrationClaim is one sentence or list item.
type narrationClaim struct {
	start, end int
	tokens     []narrationToken
	cites      []narrationCite
	// quote is the claim of the deterministic narrative it repeats word for word.
	quote *narrationQuote
}

type narrationCite struct {
	id    string
	start int
}

// narrationQuote is a text of the deterministic narrative, which may be repeated
// when all that it rests on is cited.
type narrationQuote struct {
	text string
	refs []string
	// title is its claim's; the headline has none.
	title string
}

// narrationFacts are what a bundle says, by what a narrative may cite.
type narrationFacts struct {
	a       *rca.Assessment
	ids     map[string]bool
	changes map[string]rca.Anomaly
	// evidence are the changes a reference is of, and points its excerpt's.
	evidence   map[string][]string
	points     map[string][]RCAExcerptPoint
	targets    map[string]rca.Target
	states     map[string]rca.StateEvidence
	hypotheses map[string]rca.Hypothesis
	leads      []string
	names      map[string]*narrationNamed
	// phrases are the names by their first byte, the longest first.
	phrases map[byte][]string
	units   []string
	quotes  []narrationQuote
	// underscored are the names with an underscore at the edge of a word.
	underscored []string
	// numbers are all of the bundle's, to tell a number bound to the wrong thing
	// from one that is nowhere.
	numbers []float64
}

// narrationNodeOwner is a graph node as the owner of a name.
func narrationNodeOwner(id string) string { return "node:" + id }

func newNarrationFacts(bundle RCABundle) *narrationFacts {
	a := bundle.Assessment
	a.AnalysisID = firstNonEmpty(bundle.AnalysisID, a.AnalysisID)
	ids, numbers, _ := rcaBundleFacts(bundle)
	f := &narrationFacts{a: &a, ids: ids, numbers: numbers, changes: map[string]rca.Anomaly{}, evidence: map[string][]string{}, points: map[string][]RCAExcerptPoint{}, targets: map[string]rca.Target{},
		states: map[string]rca.StateEvidence{}, hypotheses: map[string]rca.Hypothesis{}, names: map[string]*narrationNamed{}, phrases: map[byte][]string{}}
	unit := func(text string) {
		if text = narrationLower(text); text != "" && !slices.Contains(f.units, text) {
			f.units = append(f.units, text)
		}
	}
	for _, x := range a.Anomalies {
		f.changes[x.ID] = x
		unit(x.Unit)
		for _, ref := range x.Evidence {
			f.evidence[ref.ID] = append(f.evidence[ref.ID], x.ID)
		}
		f.nameSeries(x.Series, x.ID)
		for _, t := range x.Targets {
			f.targets[t.ID] = t
		}
	}
	for _, e := range bundle.Excerpts {
		f.points[e.RefID+"\x00"+e.AnomalyID] = append(f.points[e.RefID+"\x00"+e.AnomalyID], e.Points...)
	}
	for _, s := range a.StateSymptoms {
		f.targets[s.Target.ID] = s.Target
	}
	for id, t := range f.targets {
		f.ids[id] = true
		unit(t.Unit)
		f.name(t.Name, id, "", false)
	}
	delete(f.ids, "")
	for _, e := range a.StateEvidence {
		f.states[e.ID] = e
		f.nameSeries(e.Series, e.ID)
	}
	// A symptom cut from the list still has its name.
	for _, v := range a.Verdicts {
		if v.Series != "" {
			f.nameSeries(v.Series, v.Symptom)
		}
	}
	for _, node := range a.Graph.Nodes {
		f.name(node.Label, narrationNodeOwner(node.ID), "", false)
	}
	for _, h := range a.Hypotheses {
		f.hypotheses[h.ID] = h
	}
	if len(a.Hypotheses) > 0 {
		for _, h := range (&rcaNarrator{a: &a}).leads() {
			f.leads = append(f.leads, h.ID)
		}
	}
	for _, s := range signatures.All() {
		for _, phrase := range []string{s.Name, strings.ReplaceAll(s.Name, "_", " "), s.Title, rcaCauseNoun(s.Name)} {
			f.name(narrationArticle.ReplaceAllString(phrase, ""), "", s.Name, false)
		}
	}
	for phrase := range f.names {
		f.phrases[phrase[0]] = append(f.phrases[phrase[0]], phrase)
	}
	for _, list := range f.phrases {
		slices.SortFunc(list, func(x, y string) int {
			if len(x) != len(y) {
				return len(y) - len(x)
			}
			return strings.Compare(x, y)
		})
	}
	slices.SortFunc(f.units, func(x, y string) int { return len(y) - len(x) })
	f.quote(newRCANarrative(&a, newRCASeriesWords(&a)))
	return f
}

// quote lists the texts a narrative may repeat.
func (f *narrationFacts) quote(n *RCANarrative) {
	headline := []string{f.a.AnalysisID}
	if n.Template == rcaNarrativeSupported {
		headline = f.leads
	}
	f.quotes = append(f.quotes, narrationQuote{text: n.Headline, refs: headline})
	if told, suspect := strings.CutSuffix(n.Headline, " "+rcaSuspectText); suspect {
		f.quotes = append(f.quotes, narrationQuote{text: told, refs: headline})
	}
	for _, c := range n.Claims {
		refs := c.References
		if len(refs) == 0 {
			refs = []string{f.a.AnalysisID}
		}
		f.quotes = append(f.quotes, narrationQuote{text: c.Text, refs: refs, title: rcaClaimTitle(c.Kind)})
	}
	slices.SortStableFunc(f.quotes, func(x, y narrationQuote) int { return len(y.text) - len(x.text) })
}

// nameSeries lets a series be named by its ID, by its title and by what it is of.
func (f *narrationFacts) nameSeries(series, owner string) {
	title := rcaSeriesTitle(series)
	f.name(series, owner, "", true)
	f.name(title, owner, "", true)
	subject, metric, ok := strings.Cut(title, " · ")
	if !ok {
		return
	}
	f.name(subject, owner, "", false)
	for _, of := range []string{subject + " ", subject + "'s "} {
		f.name(of+metric, owner, "", true)
		if metric == "p95 latency" {
			for _, written := range []string{"p95", "95th percentile", "95th percentile latency"} {
				f.name(of+written, owner, "", true)
			}
		}
	}
}

// name records a phrase. One made only of words the check reads is not a name:
// a transaction called "not" would hide what a sentence says.
func (f *narrationFacts) name(phrase, owner, signature string, whole bool) {
	phrase = narrationLower(strings.TrimSpace(narrationSpaces(phrase)))
	if len(phrase) < 2 || narrationReferencePattern.MatchString(phrase) || signature == "" && narrationOnlyReserved(phrase) {
		return
	}
	n := f.names[phrase]
	if n == nil {
		n = &narrationNamed{owners: map[string]bool{}, whole: whole}
		f.names[phrase] = n
	}
	n.whole = n.whole && whole
	n.everyday = signature == "" && len(n.signatures) == 0 && !whole && narrationPlainWord.MatchString(phrase)
	if owner != "" {
		n.owners[owner] = true
	}
	if narrationUnderscoreEdge.MatchString(phrase) && !slices.Contains(f.underscored, phrase) {
		f.underscored = append(f.underscored, phrase)
	}
	if signature != "" && !slices.Contains(n.signatures, signature) {
		n.signatures = append(n.signatures, signature)
	}
}

// narrationLower lowers ASCII letters alone, so that offsets stay the
// narrative's.
func narrationLower(text string) string {
	out := []byte(text)
	for i, b := range out {
		if b >= 'A' && b <= 'Z' {
			out[i] = b + 'a' - 'A'
		}
	}
	return string(out)
}

// narrationSpaces writes every kind of space as plain spaces, as many as
// they have bytes, so that offsets stay the narrative's.
func narrationSpaces(text string) string {
	if !strings.ContainsFunc(text, func(r rune) bool { return r > ' ' && unicode.Is(unicode.Zs, r) }) {
		return text
	}
	var out strings.Builder
	for i, r := range text {
		if r > ' ' && unicode.Is(unicode.Zs, r) {
			out.WriteString(strings.Repeat(" ", utf8.RuneLen(r)))
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		out.WriteString(text[i : i+size])
	}
	return out.String()
}

var (
	narrationUnderscores    = regexp.MustCompile(`_+`)
	narrationUnderscoreEdge = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_])_|_(?:[^\p{L}\p{N}_]|$)`)
)

// emphasis writes the underscores at the edge of a word as asterisks, which the reader
// takes for emphasis, so that offsets stay the narrative's. Those within a word, or in
// a name of the bundle's, are part of it.
func (f *narrationFacts) emphasis(text string) string {
	if !strings.Contains(text, "_") {
		return text
	}
	lower, out := narrationLower(text), []byte(text)
	for _, m := range narrationUnderscores.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
		after, _ := utf8.DecodeRuneInString(text[m[1]:])
		inside := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
		if inside(before) == inside(after) || slices.ContainsFunc(f.underscored, func(name string) bool {
			from := max(0, m[0]-len(name))
			at := strings.Index(lower[from:min(len(lower), m[1]+len(name))], name)
			return at >= 0 && from+at < m[1] && from+at+len(name) > m[0]
		}) {
			continue
		}
		for i := m[0]; i < m[1]; i++ {
			out[i] = '*'
		}
	}
	return string(out)
}

var (
	narrationPlainWord    = regexp.MustCompile(`^\p{L}+$`)
	narrationReservedWord = regexp.MustCompile(`[\p{L}\p{N}_']+`)
	narrationArticle      = regexp.MustCompile(`^(?:an?|the) `)
)

// narrationOnlyReserved reports a phrase in which every word is one the check
// gives a meaning, or a number.
func narrationOnlyReserved(phrase string) bool {
	if strings.Contains(phrase, " · ") || strings.Contains(phrase, "/") {
		return false
	}
	for _, word := range narrationReservedWord.FindAllString(phrase, -1) {
		if word[0] >= '0' && word[0] <= '9' || narrationPercentile.MatchString(word) || narrationReserved[word] {
			continue
		}
		return false
	}
	return true
}

// narrationReader splits a narrative into claims.
type narrationReader struct {
	f     *narrationFacts
	text  string
	lower string
	pos   int
	line  bool
	open  narrationClaim
	out   []narrationClaim
	// closed is the claim that ended last on this line, which a citation after its
	// full stop belongs to.
	closed int
}

var (
	narrationListMarker = regexp.MustCompile(`^(?:[ \t]+|>|(?:[-*•+]|#{1,6})[ \t]+)*`)
	narrationListNumber = regexp.MustCompile(`^(?:\*\*|__)?(?:\d{1,2}[.)]|\(\d{1,2}\))(?:\*\*|__)?[ \t]+`)
	narrationNewLine    = regexp.MustCompile(`^\r?\n[ \t]*(\S)`)
	narrationEmphasis   = regexp.MustCompile(`^\*{1,3}`)
	narrationNth        = regexp.MustCompile(`^(\d{2})(?:th|st|nd|rd)[ -]percentile(?:[^\p{L}\p{N}_]|$)`)
	narrationCiteGroup  = regexp.MustCompile(`^(?:\[[^\[\]()\n]+\]|\([^\[\]()\n]+\))`)
	// Only here: looking through the rest at every word takes the square of its length.
	narrationReferenceHere = regexp.MustCompile(`^(?:` + narrationReferencePattern.String() + `)`)
	narrationWordStart     = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*(?:['’][\p{L}]+)*`)
	narrationQuantity      = regexp.MustCompile(`^[-+−]?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?`)
	narrationRange         = regexp.MustCompile(`^ ?[-–—/×^:] ?\d|^[,.]?\d`)
	narrationUnit          = regexp.MustCompile(`^ {0,3}(milliseconds?|msecs?|ms|seconds?|secs?|s|minutes?|mins?|hours?|hrs?|h|percentage points?|points?|pts?|pp|percent|per second)(?:[^\p{L}\p{N}_]|$)|^ {0,3}(%|/s)`)
)

// narrationUnitNames are the units as the bundle writes them.
var narrationUnitNames = map[string]string{
	"ms": "ms", "msec": "ms", "msecs": "ms", "millisecond": "ms", "milliseconds": "ms",
	"s": "s", "sec": "s", "secs": "s", "second": "s", "seconds": "s", "min": "min", "mins": "min", "minute": "min", "minutes": "min",
	"h": "h", "hr": "h", "hrs": "h", "hour": "h", "hours": "h",
	"point": "pts", "points": "pts", "pt": "pts", "pts": "pts", "pp": "pts", "percentage point": "pts", "percentage points": "pts",
	"percent": "%", "%": "%", "/s": "1/s", "per second": "1/s",
}

func (f *narrationFacts) claims(narrative string) []narrationClaim {
	narrative = f.emphasis(narrationSpaces(narrative))
	r := &narrationReader{f: f, text: narrative, lower: narrationLower(narrative), line: true, closed: -1}
	for r.pos < len(r.text) {
		r.next()
	}
	r.end(false)
	for i := range r.out {
		r.out[i].settle(narrative)
	}
	return r.out
}

// end closes the open claim.
func (r *narrationReader) end(sentence bool) {
	if len(r.open.tokens) > 0 || len(r.open.cites) > 0 {
		r.open.end = r.pos
		r.out = append(r.out, r.open)
		if sentence {
			r.closed = len(r.out) - 1
		}
	}
	r.open = narrationClaim{}
}

func (r *narrationReader) add(t narrationToken, length int) {
	t.start, t.end = r.pos, r.pos+length
	if len(r.open.tokens) == 0 && len(r.open.cites) == 0 {
		r.open.start = r.pos
	}
	r.open.tokens = append(r.open.tokens, t)
	r.pos += length
}

func (r *narrationReader) before() byte {
	if r.pos == 0 {
		return ' '
	}
	return r.text[r.pos-1]
}

func (r *narrationReader) next() {
	if r.line {
		r.line = false
		r.pos += len(narrationListMarker.FindString(r.text[r.pos:]))
		// A number may be how a name begins, and then it is no list's.
		if number := narrationListNumber.FindString(r.text[r.pos:]); number != "" && len(r.nameHere()) <= len(number) {
			r.pos += len(number)
		}
		if r.pos >= len(r.text) {
			return
		}
	}
	if len(r.open.tokens) == 0 && len(r.open.cites) == 0 && r.quoted() {
		return
	}
	rest := r.text[r.pos:]
	switch rest[0] {
	case '\n', '\r':
		if r.wrapped() {
			r.pos++
			return
		}
		r.end(false)
		r.pos++
		r.line, r.closed = true, -1
		return
	case ' ', '\t':
		r.pos++
		return
	case '!', '?', ';':
		// What is asked is not said, and the check does not tell the two apart.
		if rest[0] == '?' {
			r.add(narrationToken{kind: narrationMark, text: "?"}, 1)
		} else {
			r.pos++
		}
		r.end(true)
		return
	case '.':
		if len(rest) == 1 || strings.ContainsRune(" \t\r\n[(\"*", rune(rest[1])) || len(r.open.tokens) > 0 && r.open.tokens[len(r.open.tokens)-1].kind != narrationWord {
			r.pos++
			r.end(true)
			return
		}
		r.add(narrationToken{kind: narrationMark, text: "."}, 1)
		return
	case '-':
		// A hyphen joins words that are read apart.
		if isNarrationWordByte(r.before()) && len(rest) > 1 && isNarrationWordByte(rest[1]) {
			r.pos++
			return
		}
	case '*':
		// Emphasis is not said.
		marks := len(narrationEmphasis.FindString(rest))
		before, after := isNarrationWordByte(r.before()), len(rest) > marks && isNarrationWordByte(rest[marks])
		if apart := strings.ContainsRune(" \t", rune(r.before())) && (len(rest) == marks || strings.ContainsRune(" \t", rune(rest[marks]))); !apart && !(before && after) {
			r.pos += marks
			return
		}
	}
	if r.cited() || r.named() || r.moment() || r.percentile() || r.number() {
		return
	}
	if word := narrationWordStart.FindString(rest); word != "" {
		t := narrationToken{kind: narrationWord, text: strings.ReplaceAll(strings.ToLower(word), "’", "'")}
		if narrationMixedScript(word) {
			t.bad, t.badKind = "the word mixes letters of several alphabets", narrationUncheckedWording
		}
		if norm.NFKC.String(word) != norm.NFC.String(word) || strings.ContainsFunc(word, narrationLookalike) {
			t.bad, t.badKind = "the word is written in letters that look like others", narrationUncheckedWording
		}
		// "May" is a month only before a day, which moment reads.
		if narrationMonthNames[t.text] && word[0] < 'a' && t.text != "may" && t.text != "march" {
			t.bad, t.badKind = "a date is written as 2006-01-02 or Jan 2, 2006", narrationUnsupportedTime
		}
		r.add(t, len(word))
		return
	}
	letter, size := utf8.DecodeRuneInString(rest)
	t := narrationToken{kind: narrationMark, text: string(letter)}
	switch {
	case unicode.IsNumber(letter):
		t.bad, t.badKind = "numbers are written in the digits 0 to 9", narrationUnsupportedNumber
	case unicode.Is(unicode.Cf, letter) || unicode.IsControl(letter) || letter == utf8.RuneError || unicode.Is(unicode.Mn, letter) || unicode.In(letter, unicode.Zl, unicode.Zp):
		t.bad, t.badKind = "the narrative holds a character that does not show", narrationUncheckedWording
	}
	r.add(t, size)
}

// narrationLookalike reports a Latin letter of no language's everyday spelling: small
// capitals and phonetic letters, which read as the plain ones.
func narrationLookalike(letter rune) bool {
	return unicode.Is(unicode.Latin, letter) && letter >= 0x250 && (letter < 0x1e00 || letter > 0x1eff)
}

// narrationMixedScript reports a word written to look like another one.
func narrationMixedScript(word string) bool {
	latin, other := false, false
	for _, letter := range word {
		if unicode.Is(unicode.Latin, letter) {
			latin = true
		} else if unicode.IsLetter(letter) {
			other = true
		}
	}
	return latin && other
}

// nameHere is the longest name, or name that opens a text of the analysis, that
// begins at the reader's place.
func (r *narrationReader) nameHere() string {
	rest := r.lower[r.pos:]
	for _, phrase := range r.f.phrases[rest[0]] {
		if strings.HasPrefix(rest, phrase) {
			return phrase
		}
	}
	return ""
}

// wrapped reports a line break within a sentence: the line before it has neither
// ended nor cited anything, and the next goes on as a sentence does.
func (r *narrationReader) wrapped() bool {
	if len(r.open.tokens) == 0 || len(r.open.cites) > 0 {
		return false
	}
	line := r.text[strings.LastIndexByte(r.text[:r.pos], '\n')+1 : r.pos]
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "#") || strings.HasSuffix(line, ":") || narrationTitle(line) {
		return false
	}
	next := narrationNewLine.FindStringSubmatchIndex(r.text[r.pos:])
	if next == nil {
		return false
	}
	at := r.pos + next[2]
	first, _ := utf8.DecodeRuneInString(r.text[at:])
	return narrationListNumber.FindString(r.text[at:]) == "" && (unicode.IsLower(first) || unicode.IsDigit(first) || strings.ContainsRune("[(+-−±", first) && narrationListMarker.FindString(r.text[at:]) == "")
}

// narrationTitle reports a title of the narrative's own.
func narrationTitle(line string) bool {
	line = strings.Trim(line, ":.")
	for _, title := range rcaClaimTitles {
		if line == title {
			return true
		}
	}
	return false
}

// percentile takes "95th percentile" as p95.
func (r *narrationReader) percentile() bool {
	m := narrationNth.FindStringSubmatch(r.lower[r.pos:])
	if m == nil || narrationWordRune(rune(r.before())) {
		return false
	}
	r.add(narrationToken{kind: narrationWord, text: "p" + m[1]}, len("95th percentile"))
	return true
}

// quoted takes a text of the deterministic narrative, with the citations after
// it, that is a claim of its own.
func (r *narrationReader) quoted() bool {
	for i := range r.f.quotes {
		quote := &r.f.quotes[i]
		// Under another title it would say something else.
		rest := strings.TrimPrefix(r.text[r.pos:], quote.title+": ")
		body := strings.TrimSuffix(r.f.emphasis(narrationSpaces(quote.text)), ".")
		if body == "" || !strings.HasPrefix(rest, body) {
			continue
		}
		tail := rest[len(body):]
		full := len(tail)
		tail, stopped := strings.CutPrefix(tail, ".")
		var cites []narrationCite
		for {
			trimmed := strings.TrimLeft(tail, " \t")
			group := narrationCiteGroup.FindString(trimmed)
			ids := r.f.citesIn(group)
			if group == "" || ids == nil {
				break
			}
			at := len(r.text) - len(trimmed)
			for _, id := range ids {
				cites = append(cites, narrationCite{id, at + strings.Index(group, id)})
			}
			tail = trimmed[len(group):]
		}
		if len(tail) < full && strings.HasPrefix(tail, ".") {
			tail, stopped = tail[1:], true
		}
		// It ends there, or it is another sentence that begins the same way.
		following := strings.TrimLeft(tail, " \t")
		if letter, _ := utf8.DecodeRuneInString(following); following != "" && letter != '\n' && letter != '\r' && !(following != tail && (stopped || unicode.IsUpper(letter) || letter == '§')) {
			continue
		}
		// Two hypotheses of one cause may be told in the same words.
		for k := i; k < len(r.f.quotes); k++ {
			other := &r.f.quotes[k]
			if other.text == quote.text && other.title == quote.title && !slices.ContainsFunc(other.refs, func(ref string) bool {
				return !slices.ContainsFunc(cites, func(c narrationCite) bool { return c.id == ref })
			}) {
				quote = other
				break
			}
		}
		end := len(r.text) - len(tail)
		r.out = append(r.out, narrationClaim{start: r.pos, end: end, cites: cites, quote: quote})
		r.pos, r.closed = end, -1
		return true
	}
	return false
}

// citesIn are the IDs of a group in brackets that holds nothing else; nil for
// any other group.
func (f *narrationFacts) citesIn(group string) []string {
	if len(group) < 3 {
		return nil
	}
	var ids []string
	for _, id := range strings.FieldsFunc(group[1:len(group)-1], func(r rune) bool { return r == ' ' || r == ',' || r == ';' || r == '\t' }) {
		if !f.ids[id] && narrationReferencePattern.FindString(id) != id {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

// cited takes a reference, or a group of them, for the open claim, or for the one
// that ended just before it.
func (r *narrationReader) cited() bool {
	rest := r.text[r.pos:]
	group := narrationCiteGroup.FindString(rest)
	ids := r.f.citesIn(group)
	if ids == nil {
		at := narrationReferenceHere.FindStringIndex(rest)
		if at == nil || isNarrationWordByte(r.before()) {
			return false
		}
		group = rest[:at[1]]
		ids = []string{group}
	}
	claim := &r.open
	if len(r.open.tokens) == 0 && len(r.open.cites) == 0 {
		if r.closed >= 0 && group[0] != ids[0][0] {
			claim = &r.out[r.closed]
		} else {
			claim.start = r.pos
		}
	}
	for _, id := range ids {
		claim.cites = append(claim.cites, narrationCite{id, r.pos + strings.Index(group, id)})
	}
	r.pos += len(group)
	return true
}

// named takes the longest name that begins here.
func (r *narrationReader) named() bool {
	rest := r.lower[r.pos:]
	for _, phrase := range r.f.phrases[rest[0]] {
		if !strings.HasPrefix(rest, phrase) {
			continue
		}
		after, _ := utf8.DecodeRuneInString(rest[len(phrase):])
		last, _ := utf8.DecodeLastRuneInString(phrase)
		if len(rest) > len(phrase) && narrationWordRune(after) && narrationWordRune(last) {
			continue
		}
		r.add(narrationToken{kind: narrationName, text: phrase, name: r.f.names[phrase]}, len(phrase))
		for _, possessive := range []string{"'s", "’s"} {
			if tail := r.lower[r.pos:]; strings.HasPrefix(tail, possessive+" ") {
				r.pos += len(possessive)
			}
		}
		return true
	}
	return false
}

var (
	// narrationMeasured are the nouns for what is measured of a transaction, beside
	// the metrics.
	narrationMeasured = narrationWordSet("response responses request requests time times duration durations performance percentile")
	// narrationObjects open what follows a word that is a verb: "Order the checks".
	narrationObjects = narrationWordSet("the a an your our these those this that any all each every both more for to through in at on by with up out into attention")
)

// settle tells the names of one everyday word from the word itself, now that the
// whole claim is read. It is one rule: the word is the name, but for "in order to",
// and but for a claim that measures nothing where the word is in lower case, or
// opens the sentence as a verb does or without a citation. What could be either in
// a claim that does measure something is the name, for a change put on the wrong
// transaction is worse than a sentence that must be written again.
func (c *narrationClaim) settle(text string) {
	measures := false
	for i, t := range c.tokens {
		if t.kind == narrationName && t.name.everyday {
			measures = c.measures()
			break
		}
		if i == len(c.tokens)-1 {
			return
		}
	}
	for i := range c.tokens {
		t := &c.tokens[i]
		if t.kind != narrationName || !t.name.everyday {
			continue
		}
		lower := text[t.start:t.end] == t.text
		if next := c.word(i + 1); lower && t.text == "order" && c.word(i-1) == "in" && next == "to" && c.word(i+2) != "" ||
			!measures && !c.measuresOf(i) && (lower || i == 0 && (len(c.cites) == 0 || next == "" || narrationObjects[next])) {
			t.kind, t.name = narrationWord, nil
		}
	}
}

func (c *narrationClaim) word(i int) string {
	if i < 0 || i >= len(c.tokens) || c.tokens[i].kind != narrationWord {
		return ""
	}
	return c.tokens[i].text
}

// measures reports whether a claim says how something moved, how much or when, or
// ties a cited thing to a cause.
func (c *narrationClaim) measures() bool {
	return slices.ContainsFunc(c.tokens, func(t narrationToken) bool {
		switch t.kind {
		case narrationNumber, narrationMoment:
			return true
		case narrationName:
			return len(t.name.signatures) > 0 && len(c.cites) > 0
		}
		return t.kind == narrationWord && slices.ContainsFunc([]map[string]bool{narrationUp, narrationDown, narrationSlow, narrationFast, narrationWorse, narrationBetter, narrationCalm, narrationChanged, narrationBreach, narrationMet, narrationAmount, narrationFold},
			func(set map[string]bool) bool { return set[t.text] })
	})
}

// measuresOf reports whether the words beside a name are of what is measured of it,
// or of its state, or say that a cause is on it.
func (c *narrationClaim) measuresOf(i int) bool {
	said := func(word string) bool {
		return narrationMetrics[word] || narrationState[word] || narrationMeasured[word] || narrationPercentile.MatchString(word)
	}
	before := c.word(i - 1)
	return said(c.word(i+1)) || slices.Contains([]string{"in", "of", "for", "on"}, before) && said(c.word(i-2)) ||
		before == "on" && i > 1 && c.tokens[i-2].kind == narrationName
}

func narrationWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// number takes a number with its unit.
func (r *narrationReader) number() bool {
	rest := r.text[r.pos:]
	raw := narrationQuantity.FindString(rest)
	if raw == "" {
		return false
	}
	t := narrationToken{kind: narrationNumber, text: raw}
	digits := strings.TrimLeft(raw, "+-−")
	// After a letter or a digit a sign is a dash.
	if t.signed = digits != raw; t.signed && narrationWordRune(rune(r.before())) {
		t.bad, t.badKind = "a range is written as from one number to another", narrationUnsupportedNumber
	}
	value, decimals, ok := parseNarrationNumber(raw)
	t.value, t.decimals = value, decimals
	if !ok {
		t.bad, t.badKind = "the number cannot be read", narrationUnsupportedNumber
	}
	length := len(raw)
	tail := r.lower[r.pos+length:]
	// "**300** ms".
	if marks := len(narrationEmphasis.FindString(tail)); marks > 0 && strings.HasPrefix(tail[marks:], " ") {
		length, tail = length+marks, tail[marks:]
	}
	if narrationRange.MatchString(tail) {
		t.bad, t.badKind = "a number is written whole, and a range as from one number to another", narrationUnsupportedNumber
	}
	if unit := narrationUnit.FindStringSubmatchIndex(tail); unit != nil {
		group := 2
		if unit[2] < 0 {
			group = 4
		}
		t.unit = narrationUnitNames[tail[unit[group]:unit[group+1]]]
		length += unit[group+1]
	} else {
		for _, known := range r.f.units {
			trimmed := strings.TrimLeft(tail, " ")
			after, _ := utf8.DecodeRuneInString(strings.TrimPrefix(trimmed, known))
			if strings.HasPrefix(trimmed, known) && (len(trimmed) == len(known) || !narrationWordRune(after)) {
				t.unit = known
				length += len(tail) - len(trimmed) + len(known)
				break
			}
		}
		if letter, _ := utf8.DecodeRuneInString(tail); t.unit == "" && tail != "" && narrationWordRune(letter) {
			t.bad, t.badKind = "the check does not know what is written against the number", narrationUnsupportedNumber
		}
	}
	r.add(t, length)
	return true
}

// narrationClock is a moment as far as it is written: -1 is a part that is not.
type narrationClock struct {
	year, month, day, hour, minute, second int
	// fraction is the digits after the second.
	fraction string
}

// is reports whether a time is that moment, at the precision written, in UTC.
func (c narrationClock) is(t time.Time) bool {
	t = t.UTC()
	for _, part := range [][2]int{{c.year, t.Year()}, {c.month, int(t.Month())}, {c.day, t.Day()}, {c.hour, t.Hour()}, {c.minute, t.Minute()}, {c.second, t.Second()}} {
		if part[0] >= 0 && part[0] != part[1] {
			return false
		}
	}
	return strings.HasPrefix(fmt.Sprintf("%09d", t.Nanosecond()), c.fraction)
}

var (
	narrationISOTime    = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?)?`)
	narrationNamedTime  = regexp.MustCompile(`^([A-Z][a-z]{2,8}) (\d{1,2})(?:, (\d{4})\b)?(?:,? (?:at )?(\d{1,2}):(\d{2})(?::(\d{2}))?)?`)
	narrationClockTime  = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?`)
	narrationHalfDay    = regexp.MustCompile(`^ ?([AaPp])\.?[Mm]\b\.?`)
	narrationUTC        = regexp.MustCompile(`^ ?(?:Z|UTC|GMT)\b`)
	narrationOtherZone  = regexp.MustCompile(`^(?:[:.]?\d|[ \t]?[-+−]\d|[ \t]?\(?(?:[A-Z]{1,4}T|UT|local)\b)`)
	narrationMonths     = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}
	narrationMonthNames = func() map[string]bool {
		out := map[string]bool{}
		for _, month := range narrationMonths {
			out[month] = true
		}
		return out
	}()
)

// moment takes a date, a time or both.
func (r *narrationReader) moment() bool {
	rest := r.text[r.pos:]
	if narrationWordRune(rune(r.before())) {
		return false
	}
	part := func(text string) int {
		if text == "" {
			return -1
		}
		value, _ := strconv.Atoi(text)
		return value
	}
	t := narrationToken{kind: narrationMoment, at: narrationClock{-1, -1, -1, -1, -1, -1, ""}}
	length := 0
	if m := narrationISOTime.FindStringSubmatch(rest); m != nil {
		length = len(m[0])
		t.at = narrationClock{part(m[1]), part(m[2]), part(m[3]), part(m[4]), part(m[5]), part(m[6]), m[7]}
	} else if m := narrationNamedTime.FindStringSubmatch(rest); m != nil {
		month := slices.IndexFunc(narrationMonths, func(name string) bool {
			written := strings.ToLower(m[1])
			return written == name || written == name[:3] || written == "sept" && name == "september"
		}) + 1
		if month == 0 {
			return false
		}
		length = len(m[0])
		t.at = narrationClock{part(m[3]), month, part(m[2]), part(m[4]), part(m[5]), part(m[6]), ""}
	} else if m := narrationClockTime.FindStringSubmatch(rest); m != nil {
		length = len(m[0])
		t.at.hour, t.at.minute, t.at.second, t.at.fraction = part(m[1]), part(m[2]), part(m[3]), m[4]
	} else {
		return false
	}
	if half := narrationHalfDay.FindStringSubmatch(rest[length:]); half != nil && t.at.hour >= 0 {
		length += len(half[0])
		if t.at.hour < 1 || t.at.hour > 12 {
			t.bad = "the time cannot be read"
		}
		t.at.hour %= 12
		if strings.EqualFold(half[1], "p") {
			t.at.hour += 12
		}
	}
	if zone := narrationUTC.FindString(rest[length:]); zone != "" {
		length += len(zone)
	}
	if narrationOtherZone.MatchString(rest[length:]) {
		t.bad = "times are written in UTC"
	}
	if t.bad != "" {
		t.badKind = narrationUnsupportedTime
	}
	t.text = rest[:length]
	r.add(t, length)
	return true
}
