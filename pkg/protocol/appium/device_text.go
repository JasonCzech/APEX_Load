package appium

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// deviceText is what names the script's devices and no error may repeat: an Appium server quotes the udid it was asked for in its answers,
// and may list the other devices it has. The zero value hides nothing.
type deviceText struct {
	// texts are in the order they are tried: the longer first, since one can
	// be part of another.
	texts   []hiddenText
	pattern *regexp.Regexp
	// udidShapes also hides what looks like a real iPad's udid: a server that
	// chose the device itself may name one before any session said it.
	udidShapes bool
	// pids also hides process ids, which XCTest's texts hold ("Lost
	// connection to the application (pid 123)"): set for an iOS script.
	pids bool
	// platform is the script's platformName, which names no device.
	platform string
}

type hiddenText struct {
	text string
	// at matches the text, however it is cased, at the start of a string.
	at    *regexp.Regexp
	where hiddenWhere
}

// hiddenWhere is where a text stands for the device. A short text or a plain
// word ("phone") is part of ordinary messages too.
type hiddenWhere int

const (
	hiddenAnywhere hiddenWhere = iota
	// hiddenAsWord: with no letter or digit on either side.
	hiddenAsWord
	// hiddenInQuotes: only where the server quotes it, as it does a name.
	hiddenInQuotes
)

// minHiddenRunes is the shortest text that is no part of a word by chance.
const minHiddenRunes = 4

// newDeviceText hides the devices' udids, and their names where those are
// often serial numbers: on any provider but a device cloud.
func newDeviceText(provider, platform string, devices ...deviceprovider.DeviceSelector) deviceText {
	hidden := deviceText{platform: platform}
	for _, device := range devices {
		hidden = hidden.withUDIDs([]string{device.UDID})
		if !deviceprovider.IsCloud(provider) {
			hidden = hidden.withName(device.Name)
		}
	}
	return hidden
}

// productNames are names that scripts write as a filler, and that iPadOS
// gives instead of the owner's. They name no device, and a server's message
// can be about them.
var productNames = []string{
	"android", "android emulator", "ios", "ipados", "ipad", "iphone", "device", "emulator", "simulator",
}

// withName hides a device's name too, unless it only says what kind of device
// it is.
func (h deviceText) withName(name string) deviceText {
	name = strings.TrimSpace(name)
	if strings.EqualFold(name, h.platform) || slices.Contains(productNames, strings.ToLower(name)) {
		return h
	}
	where := hiddenAsWord
	if utf8.RuneCountInString(name) < minHiddenRunes || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsLetter(r) }) < 0 {
		where = hiddenInQuotes
	}
	return h.with(name, where)
}

// withUDIDs hides these udids too.
func (h deviceText) withUDIDs(udids []string) deviceText {
	for _, udid := range udids {
		where := hiddenAnywhere
		if udid = strings.TrimSpace(udid); utf8.RuneCountInString(udid) < minHiddenRunes {
			where = hiddenAsWord
		}
		h = h.with(udid, where)
	}
	return h
}

func (h deviceText) with(text string, where hiddenWhere) deviceText {
	if text == "" || slices.ContainsFunc(h.texts, func(known hiddenText) bool { return known.text == text && known.where <= where }) {
		return h
	}
	texts := append(slices.Clone(h.texts), hiddenText{text: text, at: regexp.MustCompile("(?i)^" + regexp.QuoteMeta(text)), where: where})
	slices.SortStableFunc(texts, func(a, b hiddenText) int {
		return cmp.Or(cmp.Compare(len(b.text), len(a.text)), cmp.Compare(a.where, b.where))
	})
	quoted := make([]string, len(texts))
	for index, hidden := range texts {
		quoted[index] = regexp.QuoteMeta(hidden.text)
	}
	return deviceText{udidShapes: h.udidShapes, pids: h.pids, platform: h.platform, texts: texts, pattern: regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))}
}

// mask puts each hidden text's tag in its place, however it is cased.
func (h deviceText) mask(text string) string {
	text = h.maskTexts(text)
	if h.udidShapes {
		text = deviceprovider.RealDeviceUDID.ReplaceAllStringFunc(text, deviceprovider.MaskDeviceText)
	}
	if h.pids {
		text = processID.ReplaceAllString(text, "${1}[hidden]")
	}
	return text
}

func (h deviceText) maskTexts(text string) string {
	if h.pattern == nil {
		return text
	}
	var out strings.Builder
	written := 0
	for next := 0; next < len(text); {
		found := h.pattern.FindStringIndex(text[next:])
		if found == nil {
			break
		}
		start := next + found[0]
		hidden, end := h.hiddenAt(text, start)
		if end == start {
			_, size := utf8.DecodeRuneInString(text[start:])
			next = start + size
			continue
		}
		out.WriteString(text[written:start])
		out.WriteString(deviceprovider.MaskDeviceText(hidden))
		next, written = end, end
	}
	out.WriteString(text[written:])
	return out.String()
}

// processID finds a process id beside the word that says it is one.
var processID = regexp.MustCompile(`(?i)(\b(?:pid|process ?identifier|process id)\b\W{0,3})\d+`)

// hiddenAt is the hidden text that stands for a device at start, and where
// it ends: at start when none does.
func (h deviceText) hiddenAt(text string, start int) (hidden string, end int) {
	for _, candidate := range h.texts {
		if found := candidate.at.FindStringIndex(text[start:]); found != nil && candidate.where.holds(text[:start], text[start+found[1]:]) {
			return candidate.text, start + found[1]
		}
	}
	return "", start
}

// holds reports whether a text between before and after stands for the
// device.
func (w hiddenWhere) holds(before, after string) bool {
	previous, _ := utf8.DecodeLastRuneInString(before)
	following, _ := utf8.DecodeRuneInString(after)
	switch w {
	case hiddenAsWord:
		inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
		return !inWord(previous) && !inWord(following)
	case hiddenInQuotes:
		return before != "" && after != "" && strings.ContainsRune("'\"`‘“", previous) && strings.ContainsRune("'\"`’”", following)
	}
	return true
}

// maskError is mask for an error, which stays the error it was.
func (h deviceText) maskError(err error) error {
	if text := h.mask(err.Error()); text != err.Error() {
		return maskedError{text: text, err: err}
	}
	return err
}

type maskedError struct {
	text string
	err  error
}

func (e maskedError) Error() string { return e.text }

func (e maskedError) Unwrap() error { return e.err }
