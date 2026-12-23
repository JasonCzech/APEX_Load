package appium

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// deviceText is what the script wrote to choose its device and no error may
// repeat: an Appium server quotes the udid it was asked for in its answers.
// The zero value hides nothing.
type deviceText struct {
	texts   []string
	pattern *regexp.Regexp
}

// newDeviceText hides the entry's udid, and its name where that is often a
// serial number: on any provider but a device cloud.
func newDeviceText(entry deviceprovider.DeviceEntry, provider string) deviceText {
	texts := []string{entry.UDID}
	if !deviceprovider.IsCloud(provider) {
		texts = append(texts, entry.Name)
	}
	hidden := deviceText{}
	for _, text := range texts {
		if text = strings.TrimSpace(text); text != "" {
			hidden.texts = append(hidden.texts, text)
		}
	}
	if len(hidden.texts) == 0 {
		return hidden
	}
	// The longer first: one can be part of the other.
	slices.SortFunc(hidden.texts, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	quoted := make([]string, len(hidden.texts))
	for index, text := range hidden.texts {
		quoted[index] = regexp.QuoteMeta(text)
	}
	hidden.pattern = regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
	return hidden
}

// mask puts each hidden text's tag in its place, however it is cased.
func (h deviceText) mask(text string) string {
	if h.pattern == nil {
		return text
	}
	return h.pattern.ReplaceAllStringFunc(text, func(found string) string {
		for _, hidden := range h.texts {
			if strings.EqualFold(hidden, found) {
				return deviceprovider.MaskDeviceText(hidden)
			}
		}
		return "[REDACTED]"
	})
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
