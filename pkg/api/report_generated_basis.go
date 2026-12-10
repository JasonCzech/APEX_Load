package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// reportGeneratedBasis says what generated text each commentary field has,
// as digests. A read of the commentary returns it; a commentary save that
// sends it back (with the form it loaded) lets the server tell generated text
// resent from the analyst's without building the archive report again: a
// field whose new sent text (trimmed) digests to its entry is generated text,
// stored empty so it keeps regenerating; any other text is the analyst's. A
// save without a basis (older or API clients) is compared against the archive
// report instead.
//
// Every field with non-empty generated text has an entry, whether the read
// shows that text or the analyst's saved text: an analyst who restores the
// generated text of a field they had edited saves it as generated again. A
// save's response carries the request's entries forward (a save with a basis
// does not build the archive report), so the client keeps the digests of the
// fields it edited.
// Each digest is the lowercase hex SHA-256 of the length-prefixed
// ("<byte length>:<bytes>" per part, concatenated) parts:
//
//	"report-generated-basis/v1", test id, normalized profile id,
//	field key, population, trimmed text
//
// where the field key is "title", "executive_narrative" or
// "section_comments/<section id>", and the population is the narrative's
// generated population ("" for every other field and for a narrative that
// states none). Binding the test, profile and population means a digest
// matches only the text generated for that field of that run and audience,
// and for the narrative only for the population it was generated for.
//
// Trust: the basis comes from the client. An editor can already save any
// commentary, so a forged basis can only make the editor's own text be
// treated as generated, that is stored empty and regenerated on reads; it
// cannot write anything the editor could not.
type reportGeneratedBasis struct {
	ExecutiveNarrative *reportGeneratedNarrativeBasis `json:"executive_narrative,omitempty"`
	Title              string                         `json:"title,omitempty"`
	SectionComments    map[string]string              `json:"section_comments,omitempty"`
}

// reportGeneratedNarrativeBasis is the basis entry of a generated narrative:
// the population it was generated for and the digest of its text.
type reportGeneratedNarrativeBasis struct {
	Population string `json:"population,omitempty"`
	Digest     string `json:"digest"`
}

const reportGeneratedBasisVersion = "report-generated-basis/v1"

const (
	reportGeneratedBasisTitleField     = "title"
	reportGeneratedBasisNarrativeField = "executive_narrative"
	reportGeneratedBasisSectionPrefix  = "section_comments/"
)

func newReportGeneratedBasis() *reportGeneratedBasis {
	return &reportGeneratedBasis{SectionComments: map[string]string{}}
}

// reportGeneratedDigest is the digest of one generated field (see
// reportGeneratedBasis for the encoding).
func reportGeneratedDigest(testID, profile, field, population, text string) string {
	h := sha256.New()
	for _, part := range []string{
		reportGeneratedBasisVersion,
		strings.TrimSpace(testID),
		normalizeReportProfileID(profile),
		field,
		population,
		strings.TrimSpace(text),
	} {
		_, _ = h.Write([]byte(strconv.Itoa(len(part)) + ":"))
		_, _ = h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (b *reportGeneratedBasis) addTitle(testID, profile, text string) {
	if b == nil || strings.TrimSpace(text) == "" {
		return
	}
	b.Title = reportGeneratedDigest(testID, profile, reportGeneratedBasisTitleField, "", text)
}

func (b *reportGeneratedBasis) addNarrative(testID, profile, population, text string) {
	if b == nil || strings.TrimSpace(text) == "" {
		return
	}
	b.ExecutiveNarrative = &reportGeneratedNarrativeBasis{
		Population: population,
		Digest:     reportGeneratedDigest(testID, profile, reportGeneratedBasisNarrativeField, population, text),
	}
}

func (b *reportGeneratedBasis) addSection(testID, profile, id, text string) {
	if b == nil || strings.TrimSpace(text) == "" {
		return
	}
	if b.SectionComments == nil {
		b.SectionComments = map[string]string{}
	}
	b.SectionComments[id] = reportGeneratedDigest(testID, profile, reportGeneratedBasisSectionPrefix+id, "", text)
}

// matchesTitle reports whether a sent title is the generated title the basis
// names, unedited.
func (b *reportGeneratedBasis) matchesTitle(testID, profile, text string) bool {
	text = strings.TrimSpace(text)
	return b != nil && text != "" && b.Title != "" &&
		reportGeneratedDigest(testID, profile, reportGeneratedBasisTitleField, "", text) == b.Title
}

// matchesSection reports whether a sent section comment is the generated
// comment the basis names for that section, unedited.
func (b *reportGeneratedBasis) matchesSection(testID, profile, id, text string) bool {
	text = strings.TrimSpace(text)
	if b == nil || text == "" {
		return false
	}
	digest := b.SectionComments[id]
	return digest != "" && reportGeneratedDigest(testID, profile, reportGeneratedBasisSectionPrefix+id, "", text) == digest
}

// matchNarrative returns the generated narrative the basis names when the
// sent narrative is it, unedited (with the population it was generated for),
// or nil.
func (b *reportGeneratedBasis) matchNarrative(testID, profile, text string) *ReportAnnotations {
	text = strings.TrimSpace(text)
	if b == nil || text == "" || b.ExecutiveNarrative == nil {
		return nil
	}
	entry := b.ExecutiveNarrative
	if reportGeneratedDigest(testID, profile, reportGeneratedBasisNarrativeField, entry.Population, text) != entry.Digest {
		return nil
	}
	return &ReportAnnotations{ExecutiveNarrative: text, NarrativePopulation: entry.Population}
}

// validateReportGeneratedBasis refuses a malformed basis: an entry for a
// section the profile does not have, more entries than the profile has
// fields, a digest that is not 64 lowercase hex digits, or an unknown
// narrative population.
func validateReportGeneratedBasis(profile string, b *reportGeneratedBasis) error {
	if b == nil {
		return nil
	}
	sections := reportCommentarySectionOrder(profile)
	if len(b.SectionComments) > len(sections) {
		return fmt.Errorf("generated_basis has more section entries than the profile has sections")
	}
	known := make(map[string]struct{}, len(sections))
	for _, section := range sections {
		known[section.ID] = struct{}{}
	}
	for id, digest := range b.SectionComments {
		if _, ok := known[id]; !ok {
			return fmt.Errorf("generated_basis: unknown report section %q for profile %q", id, normalizeReportProfileID(profile))
		}
		if !validReportGeneratedDigest(digest) {
			return fmt.Errorf("generated_basis: section %q digest must be 64 lowercase hex digits", id)
		}
	}
	if b.Title != "" && !validReportGeneratedDigest(b.Title) {
		return fmt.Errorf("generated_basis: title digest must be 64 lowercase hex digits")
	}
	if n := b.ExecutiveNarrative; n != nil {
		if !validReportGeneratedDigest(n.Digest) {
			return fmt.Errorf("generated_basis: executive_narrative digest must be 64 lowercase hex digits")
		}
		if n.Population != "" && !validReportPopulation(n.Population) {
			return fmt.Errorf("generated_basis: invalid executive_narrative population")
		}
	}
	return nil
}

func validReportGeneratedDigest(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// reportDefaultsGeneratedBasis is the basis of a read: a digest of every
// field of the generated commentary it resolved (the narrative for the
// population it was generated for), whatever the read shows.
func reportDefaultsGeneratedBasis(testID, profile string, defaults *ReportAnnotations) *reportGeneratedBasis {
	basis := newReportGeneratedBasis()
	basis.addTitle(testID, profile, defaults.Title)
	basis.addNarrative(testID, profile, defaults.NarrativePopulation, defaults.ExecutiveNarrative)
	for id, text := range defaults.SectionComments {
		basis.addSection(testID, profile, id, text)
	}
	return basis
}

// reportSavedGeneratedBasis is the basis of a save's response, which the
// client sends with its next save: the request's own (validated) entries
// carried forward, so the fields the analyst edited keep the digests of their
// generated text, overlaid with an entry for each field stored empty whose
// shown (sent) text is non-empty, the generated text sent back.
func reportSavedGeneratedBasis(testID, profile string, requested *reportGeneratedBasis, stored *ReportAnnotations, shownTitle, shownNarrative, narrativePopulation string, shownComments map[string]string) *reportGeneratedBasis {
	basis := newReportGeneratedBasis()
	if requested != nil {
		basis.Title = requested.Title
		if requested.ExecutiveNarrative != nil {
			narrative := *requested.ExecutiveNarrative
			basis.ExecutiveNarrative = &narrative
		}
		for id, digest := range requested.SectionComments {
			basis.SectionComments[id] = digest
		}
	}
	if strings.TrimSpace(stored.Title) == "" {
		basis.addTitle(testID, profile, shownTitle)
	}
	if strings.TrimSpace(stored.ExecutiveNarrative) == "" {
		basis.addNarrative(testID, profile, narrativePopulation, shownNarrative)
	}
	for id, text := range shownComments {
		if strings.TrimSpace(stored.SectionComments[id]) == "" {
			basis.addSection(testID, profile, id, text)
		}
	}
	return basis
}
