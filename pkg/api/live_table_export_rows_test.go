package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/livetable"
)

// The export reader shrinks a page that does not fit the result budget, or a
// wide table's scan bound, and grows it back after pages that fit. Every row
// still comes back once, in order.
func TestLiveTableExportRowsShrinksAndGrowsPages(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits livetable.Limits
		large  func(index int) bool
	}{
		// Only 30 rows of two columns fit one scan.
		{name: "scan bound", limits: livetable.Limits{MaxScanCells: 60}, large: func(int) bool { return false }},
		// A run of large cells early on fits only a few rows per page.
		{name: "result budget", limits: livetable.Limits{MaxResultBytes: 64 << 10, MaxFieldBytes: 16 << 10}, large: func(index int) bool { return index >= 10 && index < 20 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := make([]livetable.Row, 0, 250)
			for index := range 250 {
				value := fmt.Sprintf("v%d", index)
				if tc.large(index) {
					value = strings.Repeat("x", 15<<10)
				}
				rows = append(rows, livetable.Row{ID: fmt.Sprintf("row-%03d", index), Values: map[string]string{"id": fmt.Sprint(index), "value": value}})
			}
			table, err := livetable.New(livetable.Config{ID: "export-pages", RunID: "export-pages", Profile: livetable.ProfileNative, Columns: []string{"id", "value"}, Rows: rows, Limits: tc.limits})
			if err != nil {
				t.Fatal(err)
			}
			got, columns, err := liveTableExportRows(context.Background(), table, table.Stats().Revision)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(rows) || strings.Join(columns, ",") != "id,value" {
				t.Fatalf("read %d rows, columns %v; want %d rows", len(got), columns, len(rows))
			}
			for index, row := range got {
				if row.ID != rows[index].ID {
					t.Fatalf("row %d = %s, want %s", index, row.ID, rows[index].ID)
				}
			}
		})
	}
}
