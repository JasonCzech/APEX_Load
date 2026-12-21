package har

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MergeInput is one capture of a multi-file import: its file name, for
// reports and errors, and its HAR bytes (already unzipped and salvaged).
type MergeInput struct {
	Name string
	Data []byte
}

// MergeFile reports what one input contributed to a merged capture.
type MergeFile struct {
	Name string `json:"name"`
	// Entries is the number of entries the file held.
	Entries int `json:"entries"`
	// DuplicatesDropped counts the file's entries dropped because an earlier
	// file already held the same request.
	DuplicatesDropped int `json:"duplicates_dropped,omitempty"`
	// Skipped says why the file contributed nothing, when it did not.
	Skipped string `json:"skipped,omitempty"`
}

// MergeReport describes a merged capture: every input in upload order, the
// duplicates dropped, and warnings about the merge itself.
type MergeReport struct {
	Files             []MergeFile `json:"files"`
	DuplicatesDropped int         `json:"duplicates_dropped,omitempty"`
	Warnings          []string    `json:"warnings,omitempty"`
}

// Summary is one sentence listing every file with its entry count.
func (r MergeReport) Summary() string {
	parts := make([]string, 0, len(r.Files))
	for _, file := range r.Files {
		part := fmt.Sprintf("%s (%d %s)", file.Name, file.Entries, pluralEntries(file.Entries))
		if file.Skipped != "" {
			part = fmt.Sprintf("%s (skipped: %s)", file.Name, file.Skipped)
		}
		parts = append(parts, part)
	}
	summary := fmt.Sprintf("Merged %d HAR files into one capture, in request start order: %s.", len(r.Files), strings.Join(parts, ", "))
	if r.DuplicatesDropped > 0 {
		summary += fmt.Sprintf(" Dropped %d duplicate %s that an earlier file already held (same method, URL, start time and request body).", r.DuplicatesDropped, pluralEntries(r.DuplicatesDropped))
	}
	return summary
}

// MergeSourceName is the source file name of a merged capture: the first
// file's name, without its .har or .zip extension, plus how many more there
// were, as a .har name ("orders and 2 more.har").
func MergeSourceName(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	stem := strings.TrimSpace(names[0])
	for _, ext := range []string{".zip", ".har"} {
		if len(stem) >= len(ext) && strings.EqualFold(stem[len(stem)-len(ext):], ext) {
			stem = stem[:len(stem)-len(ext)]
		}
	}
	if stem == "" {
		stem = "capture"
	}
	return fmt.Sprintf("%s and %d more.har", stem, len(names)-1)
}

// legacyRecorderName is the creator the APEX Load Recorder writes; the
// converter reads such captures' response bodies differently, for the whole
// document (sample.ParseHARDocument), so they cannot share one with captures
// from other tools.
const legacyRecorderName = "APEX Load Recorder"

// MaxMergeFiles is how many captures one import may merge.
const MaxMergeFiles = 20

type mergeEntry struct {
	raw json.RawMessage
	at  time.Time
	// timed is set when the entry has a time to order by: its own, or the one
	// it borrowed from the entry before it. ownTimed is its own only.
	timed, ownTimed bool
}

type mergeCapture struct {
	name     string
	log      map[string]json.RawMessage
	order    []string
	pages    []json.RawMessage
	entries  []mergeEntry
	identity string
	legacy   bool
	hosts    map[string]bool
	first    time.Time
	last     time.Time
	timed    bool
}

// MergeHARs merges several captures into one HAR so a single conversion sees
// them as one journey, and correlation can span the files. Each input must be
// a HAR document (log.entries, bare entries, or a single entry). The files'
// entries are interleaved by startedDateTime, each file keeping its own order
// (as a single-file import does), and equal times keep upload order. Page ids
// and pagerefs are prefixed with the file's position so pages
// from different files cannot collide. An entry is dropped when an earlier
// file already held the same request (method, URL, start time and request
// body), up to the number of times that file held it; repeats within one file
// are kept. A file with no entries is reported and skipped. The merged log
// keeps the first contributing file's version, creator and browser (a bare
// root's own creator included). Each input's Data is released (set to nil)
// once it has been read.
func MergeHARs(inputs []MergeInput) ([]byte, MergeReport, error) {
	report := MergeReport{Files: make([]MergeFile, len(inputs))}
	if len(inputs) > MaxMergeFiles {
		return nil, report, fmt.Errorf("at most %d HAR files can be merged; %d were sent", MaxMergeFiles, len(inputs))
	}
	captures := make([]*mergeCapture, 0, len(inputs))
	for i, input := range inputs {
		report.Files[i] = MergeFile{Name: input.Name}
		capture, err := parseMergeCapture(input)
		inputs[i].Data = nil
		if err != nil {
			return nil, report, fmt.Errorf("HAR file %q: %w", input.Name, err)
		}
		report.Files[i].Entries = len(capture.entries)
		if len(capture.entries) == 0 {
			report.Files[i].Skipped = "no entries"
			report.Warnings = append(report.Warnings, fmt.Sprintf("HAR file %q has no entries and was skipped.", input.Name))
			captures = append(captures, nil)
			continue
		}
		if !capture.timed {
			report.Warnings = append(report.Warnings, fmt.Sprintf("HAR file %q has no readable request start times, so its entries were placed after the files that do, in their own order.", input.Name))
		}
		captures = append(captures, capture)
	}
	var legacy, other string
	for _, capture := range captures {
		switch {
		case capture == nil:
		case capture.legacy && legacy == "":
			legacy = capture.name
		case !capture.legacy && other == "":
			other = capture.name
		}
	}
	if legacy != "" && other != "" {
		return nil, report, fmt.Errorf("HAR file %q was written by the APEX Load Recorder, whose response bodies the converter reads differently, so it cannot be merged with %q from another tool; merge it only with other APEX Load Recorder captures, or import it on its own", legacy, other)
	}

	var merged []mergeEntry
	var pages []json.RawMessage
	var head *mergeCapture
	prior := map[string]int{}
	for i, capture := range captures {
		if capture == nil {
			continue
		}
		if head == nil {
			head = capture
		}
		prefix := strconv.Itoa(i+1) + ":"
		for _, page := range capture.pages {
			// A page that is not an object is kept as it is: pages are
			// metadata, and a single-file import ignores them.
			if renamed, err := prefixTopLevelString(page, "id", prefix); err == nil {
				page = renamed
			}
			pages = append(pages, page)
		}
		local := map[string]int{}
		var kept []mergeEntry
		for _, entry := range capture.entries {
			key := mergeDuplicateKey(entry)
			local[key]++
			if key != "" && local[key] <= prior[key] {
				report.Files[i].DuplicatesDropped++
				report.DuplicatesDropped++
				continue
			}
			renamed, err := prefixTopLevelString(entry.raw, "pageref", prefix)
			if err != nil {
				return nil, report, fmt.Errorf("HAR file %q: entry: %w", capture.name, err)
			}
			entry.raw = renamed
			kept = append(kept, entry)
		}
		merged = interleaveEntries(merged, kept)
		for key, count := range local {
			prior[key] = max(prior[key], count)
		}
	}
	if head == nil {
		return nil, report, fmt.Errorf("none of the %d HAR files has any entries", len(inputs))
	}
	report.Warnings = append(report.Warnings, mergeClockWarnings(captures)...)
	return writeMergedHAR(head, pages, merged), report, nil
}

// interleaveEntries merges a file's entries into those of the files before
// it, keeping both orders: an entry is placed before the first earlier-file
// entry that starts after it. Equal times keep the earlier file first, and
// entries without any time go after every timed one.
func interleaveEntries(earlier, file []mergeEntry) []mergeEntry {
	out := make([]mergeEntry, 0, len(earlier)+len(file))
	i, j := 0, 0
	for i < len(earlier) && j < len(file) {
		if entryNotAfter(earlier[i], file[j]) {
			out = append(out, earlier[i])
			i++
		} else {
			out = append(out, file[j])
			j++
		}
	}
	out = append(out, earlier[i:]...)
	return append(out, file[j:]...)
}

// entryNotAfter reports whether a may go before b: a timed entry goes before
// an untimed one, and between timed entries a starts no later than b.
func entryNotAfter(a, b mergeEntry) bool {
	if a.timed != b.timed {
		return a.timed
	}
	return !b.timed || !b.at.Before(a.at)
}

func parseMergeCapture(input MergeInput) (*mergeCapture, error) {
	data := bytes.TrimPrefix(input.Data, []byte("\uFEFF"))
	decoder := json.NewDecoder(bytes.NewReader(data))
	var root map[string]json.RawMessage
	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("failed to parse HAR JSON: %w", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("failed to parse HAR JSON: more than one JSON value")
	}
	if root == nil {
		return nil, errors.New("HAR content must be a JSON object")
	}
	capture := &mergeCapture{name: input.Name, hosts: map[string]bool{}}
	var rawEntries []json.RawMessage
	logRaw, hasLog := root["log"]
	switch {
	case hasLog:
		order, log, err := orderedObject(logRaw)
		if err != nil {
			return nil, fmt.Errorf("HAR log must be an object: %w", err)
		}
		capture.log, capture.order = log, order
		if raw, ok := log["entries"]; ok {
			if err := json.Unmarshal(raw, &rawEntries); err != nil {
				return nil, fmt.Errorf("HAR log.entries must be an array: %w", err)
			}
		}
		// Pages are kept as metadata only; like a single-file import, a
		// malformed pages list is ignored rather than refused.
		if raw, ok := log["pages"]; ok && json.Unmarshal(raw, &capture.pages) != nil {
			capture.pages = nil
		}
		// The entries and pages now live in their own copies.
		delete(log, "entries")
		delete(log, "pages")
	case root["entries"] != nil:
		if err := json.Unmarshal(root["entries"], &rawEntries); err != nil {
			return nil, fmt.Errorf("HAR entries must be an array: %w", err)
		}
	case root["request"] != nil:
		rawEntries = []json.RawMessage{json.RawMessage(data)}
	default:
		return nil, errors.New("HAR content must include log.entries or a single entry with request/response")
	}
	capture.identity = captureIdentity(capture.log)
	var creator struct {
		Name string `json:"name"`
	}
	// As the converter does, a bare {"entries": ...} root carries its own
	// creator.
	creatorRaw := capture.log["creator"]
	if !hasLog {
		creatorRaw = root["creator"]
	}
	capture.legacy = json.Unmarshal(creatorRaw, &creator) == nil && creator.Name == legacyRecorderName
	if !hasLog && len(creatorRaw) > 0 && !isJSONNull(creatorRaw) {
		// The merged output is always {"log": ...}, so a bare root's creator
		// moves into its log; without it the converter would read a
		// recorder capture's bodies as another tool's.
		capture.log = map[string]json.RawMessage{"creator": creatorRaw}
		capture.order = []string{"version", "creator"}
	}
	for _, raw := range rawEntries {
		entry, host, err := readMergeEntry(raw)
		if err != nil {
			return nil, err
		}
		if host != "" {
			capture.hosts[host] = true
		}
		if entry.timed {
			if !capture.timed || entry.at.Before(capture.first) {
				capture.first = entry.at
			}
			if !capture.timed || entry.at.After(capture.last) {
				capture.last = entry.at
			}
			capture.timed = true
		}
		capture.entries = append(capture.entries, entry)
	}
	// An entry with no readable time keeps its place in its file: it takes
	// the time of the entry before it (or, at the start, the first timed one).
	var carried time.Time
	haveCarried := false
	for i := range capture.entries {
		if capture.entries[i].timed {
			carried, haveCarried = capture.entries[i].at, true
			continue
		}
		if haveCarried {
			capture.entries[i].at, capture.entries[i].timed = carried, true
		} else if capture.timed {
			capture.entries[i].at, capture.entries[i].timed = capture.first, true
		}
	}
	return capture, nil
}

func readMergeEntry(raw json.RawMessage) (mergeEntry, string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return mergeEntry{}, "", errors.New("HAR entries must be objects")
	}
	entry := mergeEntry{raw: raw}
	var started string
	if json.Unmarshal(fields["startedDateTime"], &started) == nil {
		if at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(started)); err == nil {
			entry.at, entry.timed, entry.ownTimed = at, true, true
		}
	}
	var request struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(fields["request"], &request)
	host := ""
	if parsed, err := url.Parse(strings.TrimSpace(request.URL)); err == nil {
		host = strings.ToLower(parsed.Hostname())
	}
	return entry, host, nil
}

// mergeDuplicateKey identifies a request across captures: method, URL, start
// time and a hash of the request body.
func mergeDuplicateKey(entry mergeEntry) string {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(entry.raw, &fields)
	var request struct {
		Method   string          `json:"method"`
		URL      string          `json:"url"`
		PostData json.RawMessage `json:"postData"`
	}
	_ = json.Unmarshal(fields["request"], &request)
	// Without a start time of its own a request cannot be matched to one in
	// another capture, so it is never a duplicate (an empty key).
	if !entry.ownTimed {
		return ""
	}
	started := entry.at.UTC().Format(time.RFC3339Nano)
	var body bytes.Buffer
	if len(request.PostData) > 0 && !isJSONNull(request.PostData) {
		_ = json.Compact(&body, request.PostData)
	}
	sum := sha256.Sum256(body.Bytes())
	return strings.ToUpper(strings.TrimSpace(request.Method)) + "\x00" + strings.TrimSpace(request.URL) + "\x00" + started + "\x00" + string(sum[:])
}

func captureIdentity(log map[string]json.RawMessage) string {
	var parts []string
	for _, key := range []string{"creator", "browser"} {
		var named struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if json.Unmarshal(log[key], &named) == nil && strings.TrimSpace(named.Name) != "" {
			parts = append(parts, strings.TrimSpace(named.Name+" "+named.Version))
		}
	}
	return strings.Join(parts, " / ")
}

// mergeClockWarnings warns when files whose time ranges overlap came from
// different recorders or devices, or reached different hosts: their clocks may
// differ, so ordering by start time may interleave them wrongly.
func mergeClockWarnings(captures []*mergeCapture) []string {
	var warnings []string
	for i, a := range captures {
		if a == nil || !a.timed {
			continue
		}
		for _, b := range captures[i+1:] {
			if b == nil || !b.timed {
				continue
			}
			if a.last.Before(b.first) || b.last.Before(a.first) {
				continue
			}
			differentSource := a.identity != "" && b.identity != "" && a.identity != b.identity
			if !differentSource && !disjointHosts(a.hosts, b.hosts) {
				continue
			}
			warnings = append(warnings, fmt.Sprintf("HAR files %q and %q overlap in time but come from different devices, recorders or hosts. If their clocks differ, ordering by start time may interleave their requests wrongly; check the merged order.", a.name, b.name))
		}
	}
	return warnings
}

func disjointHosts(a, b map[string]bool) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for host := range a {
		if b[host] {
			return false
		}
	}
	return true
}

// writeMergedHAR writes {"log": {...}} with the head capture's log fields in
// their order (pages and entries replaced) and the merged pages and entries.
func writeMergedHAR(head *mergeCapture, pages []json.RawMessage, entries []mergeEntry) []byte {
	var out bytes.Buffer
	out.WriteString(`{"log":{`)
	wrote := false
	field := func(key string, value func()) {
		if wrote {
			out.WriteByte(',')
		}
		wrote = true
		name, _ := json.Marshal(key)
		out.Write(name)
		out.WriteByte(':')
		value()
	}
	order := head.order
	if len(order) == 0 {
		order = []string{"version"}
	}
	seen := map[string]bool{}
	for _, key := range order {
		if seen[key] {
			continue
		}
		seen[key] = true
		switch key {
		case "pages", "entries":
			continue
		case "version":
			if raw, ok := head.log[key]; ok {
				field(key, func() { out.Write(raw) })
			} else {
				field(key, func() { out.WriteString(`"1.2"`) })
			}
		default:
			raw := head.log[key]
			field(key, func() { out.Write(raw) })
		}
	}
	field("pages", func() { writeRawArray(&out, pages) })
	field("entries", func() {
		out.WriteByte('[')
		for i, entry := range entries {
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(entry.raw)
		}
		out.WriteByte(']')
	})
	out.WriteString(`}}`)
	return out.Bytes()
}

func writeRawArray(out *bytes.Buffer, values []json.RawMessage) {
	out.WriteByte('[')
	for i, value := range values {
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(value)
	}
	out.WriteByte(']')
}

// orderedObject decodes a JSON object into its values and its key order (a
// repeated key keeps its last value, as encoding/json does).
func orderedObject(raw json.RawMessage) ([]string, map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, nil, err
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil, nil, errors.New("not an object")
	}
	values := map[string]json.RawMessage{}
	var order []string
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, nil, err
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, nil, err
		}
		if _, ok := values[key]; !ok {
			order = append(order, key)
		}
		values[key] = value
	}
	return order, values, nil
}

// prefixTopLevelString rewrites an object's string field key to prefix+value,
// keeping every other field's bytes, order and repeats. An object without the
// field, or whose field is not a string, is returned unchanged.
func prefixTopLevelString(raw json.RawMessage, key, prefix string) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("not an object")
	}
	type member struct {
		key   string
		value json.RawMessage
	}
	var members []member
	changed := false
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if name == key {
			var text string
			if json.Unmarshal(value, &text) == nil {
				value, _ = json.Marshal(prefix + text)
				changed = true
			}
		}
		members = append(members, member{key: name, value: value})
	}
	if !changed {
		return raw, nil
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			out.WriteByte(',')
		}
		name, _ := json.Marshal(m.key)
		out.Write(name)
		out.WriteByte(':')
		out.Write(m.value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}
