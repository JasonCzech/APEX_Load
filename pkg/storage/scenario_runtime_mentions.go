package storage

import (
	"strings"
)

// maxScenarioRuntimeMentionNeedles bounds the needles one query matches, so
// a long candidate list is read in a few bounded queries.
const maxScenarioRuntimeMentionNeedles = 32

// ScenarioRuntimeRowMention is one stored scenario runtime settings row (the
// scenario root or one group) as its raw JSON text.
type ScenarioRuntimeRowMention struct {
	ScenarioID      string
	RuntimeSettings string
}

// ListScenarioRuntimeRowsMentioning returns the stored scenario root and group
// runtime settings rows whose raw text contains any of needles, ignoring
// case. Rows are returned as stored, so a row this build cannot decode is
// still read. The match is only a prefilter: callers inspect each row.
func (s *SQLiteStore) ListScenarioRuntimeRowsMentioning(needles []string) ([]ScenarioRuntimeRowMention, error) {
	patterns := make([]string, 0, len(needles))
	seen := make(map[string]struct{}, len(needles))
	for _, needle := range needles {
		needle = strings.ToLower(strings.TrimSpace(needle))
		if needle == "" {
			continue
		}
		if _, dup := seen[needle]; dup {
			continue
		}
		seen[needle] = struct{}{}
		patterns = append(patterns, `%`+escapeLikePattern(needle)+`%`)
	}
	var mentions []ScenarioRuntimeRowMention
	for start := 0; start < len(patterns); start += maxScenarioRuntimeMentionNeedles {
		end := start + maxScenarioRuntimeMentionNeedles
		if end > len(patterns) {
			end = len(patterns)
		}
		chunk := patterns[start:end]
		match := strings.TrimSuffix(strings.Repeat(`LOWER(runtime_settings_json) LIKE ? ESCAPE '!' OR `, len(chunk)), ` OR `)
		query := `SELECT id, runtime_settings_json FROM scenarios WHERE runtime_settings_json IS NOT NULL AND (` + match + `)
			UNION ALL
			SELECT scenario_id, runtime_settings_json FROM scenario_scripts WHERE runtime_settings_json IS NOT NULL AND (` + match + `)`
		args := make([]any, 0, 2*len(chunk))
		for range 2 {
			for _, pattern := range chunk {
				args = append(args, pattern)
			}
		}
		rows, err := s.db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var mention ScenarioRuntimeRowMention
			if err := rows.Scan(&mention.ScenarioID, &mention.RuntimeSettings); err != nil {
				rows.Close()
				return nil, err
			}
			mentions = append(mentions, mention)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return mentions, nil
}
