package engine

import (
	"errors"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// The controller replaces a data_pool link with the pool's rows. A link that
// reaches the engine must fail, even when it still carries rows: running that
// stale copy as CSV would read data the data pool no longer holds.
func TestNewDataProviderRefusesAnUnresolvedDataPoolLink(t *testing.T) {
	for _, source := range []dsl.DataSource{
		{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1"},
		{Name: "users", Type: " Data_Pool ", PoolID: "pool-1", InlineData: "id\n1\n", FirstRowHeader: true},
	} {
		if _, err := NewDataProvider([]dsl.DataSource{source}); !errors.Is(err, ErrUnresolvedDataPoolLink) {
			t.Fatalf("source %#v: err = %v, want ErrUnresolvedDataPoolLink", source, err)
		}
	}
}

// A live table declaration that reaches the engine was not provisioned by a
// controller; it must fail before any content is read, never run as CSV.
func TestDataProviderRefusesLiveTableSource(t *testing.T) {
	for _, source := range []dsl.DataSource{
		{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "pool-1", LiveTable: &dsl.LiveTableLink{}},
		{Name: "work", Type: " Live_Table ", Columns: []string{"id"}, InlineData: "id\n1\n", FirstRowHeader: true},
	} {
		if _, err := NewDataProvider([]dsl.DataSource{source}); !errors.Is(err, ErrUnstrippedLiveTableSource) {
			t.Fatalf("source %#v: err = %v, want ErrUnstrippedLiveTableSource", source, err)
		}
		if _, _, measured, err := MeasureInlineDataSource(source); measured || err != nil {
			t.Fatalf("MeasureInlineDataSource(%#v) = measured %v, err %v; a declaration holds no rows", source, measured, err)
		}
	}
}
