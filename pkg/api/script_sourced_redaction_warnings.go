package api

// recordScriptSourcedRedactionDropped marks groups of a live run whose
// script-sourced run-evidence redaction the engine (local) or a generator
// (distributed) dropped on a matcher bound, so the run's status and Command
// Center say so while it runs. The slice is replaced, never mutated, so clones
// taken under tr.mu stay stable. Group names only, never values.
func (tr *TestRunner) recordScriptSourcedRedactionDropped(test *ManagedTest, groups ...string) {
	if tr == nil || test == nil || len(groups) == 0 {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test.ScriptSourcedRedactionDroppedGroups = sortedUniqueStrings(append(append([]string(nil), test.ScriptSourcedRedactionDroppedGroups...), groups...))
}
