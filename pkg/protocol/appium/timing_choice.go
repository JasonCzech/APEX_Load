package appium

import (
	"strings"
	"unicode/utf8"
)

// TimingChoiceSpace is the space trimmed around config.appium.timing.settle
// and .probe: the ASCII space, tab, line feed, form feed and carriage
// return, exactly what the DSL schema's pattern for those fields allows.
const TimingChoiceSpace = " \t\n\f\r"

// NormalizeTimingChoice trims TimingChoiceSpace and folds ASCII case, the
// same reading the schema gives a settle or probe value. A value with any
// other character is left unfolded, so it matches no choice, as the schema
// refuses it: Unicode folding would map "İ" (U+0130) to an ASCII letter.
func NormalizeTimingChoice(value string) string {
	trimmed := strings.Trim(value, TimingChoiceSpace)
	for index := 0; index < len(trimmed); index++ {
		if trimmed[index] >= utf8.RuneSelf {
			return trimmed
		}
	}
	return strings.ToLower(trimmed)
}
