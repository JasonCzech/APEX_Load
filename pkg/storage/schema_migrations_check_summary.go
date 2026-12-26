package storage

// checkSummaryAnalysisMigration (126) adds github_check_links.summary_analysis_id:
// the root-cause analysis a completed Check's summary was last published with, or
// empty. While it is not the run's newest ended analysis, the summary, and
// nothing else of the Check, is still to be refreshed.
func checkSummaryAnalysisMigration() schemaMigration {
	statements := []string{`ALTER TABLE github_check_links ADD COLUMN summary_analysis_id TEXT NOT NULL DEFAULT ''`}
	return schemaMigration{version: 126, name: "check-summary-analysis", sqlite: statements, postgres: statements}
}
