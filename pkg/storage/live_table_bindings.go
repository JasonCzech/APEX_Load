package storage

func liveBindingHasNoSeedPool(binding ScenarioDataPoolBinding) bool {
	if binding.PoolID != "" || binding.AccessMode != "live" {
		return false
	}
	if binding.Scope == "project" {
		return binding.ProjectTableID != ""
	}
	if binding.LiveOptions == nil {
		return false
	}
	return (binding.LiveOptions.SeedPolicy == "empty" && len(binding.LiveOptions.Columns) > 0) || (binding.LiveOptions.SeedPolicy == "original_seed" && binding.LiveOptions.SeedRunID != "")
}

func nullableLiveBindingPoolID(binding ScenarioDataPoolBinding) any {
	if liveBindingHasNoSeedPool(binding) {
		return nil
	}
	return binding.PoolID
}
