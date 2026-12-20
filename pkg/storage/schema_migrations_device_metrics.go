package storage

// intervalDeviceMetricsMigration (123) adds device_json to
// test_interval_summaries: each live interval's device observer summary
// (protocol.DeviceSummary, per device label), so a run's device series
// survives a controller restart like its browser series. A row written
// before it has none, which reads back as unknown, never as zero.
func intervalDeviceMetricsMigration() schemaMigration {
	return schemaMigration{
		version: 123,
		name:    "interval-device-metrics",
		sqlite: []string{
			`ALTER TABLE test_interval_summaries ADD COLUMN device_json TEXT`,
		},
		postgres: []string{
			`ALTER TABLE test_interval_summaries ADD COLUMN device_json TEXT`,
		},
	}
}
