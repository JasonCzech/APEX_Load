package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

type allocationParityVector struct {
	Name         string           `json:"name"`
	Parameter    dsl.Parameter    `json:"parameter"`
	DataSources  []dsl.DataSource `json:"data_sources"`
	VUsers       int              `json:"vusers"`
	Iterations   int              `json:"iterations"`
	VUserOrdinal int              `json:"vuser_ordinal"`
	WantOK       bool             `json:"want_ok"`
	WantRows     *int             `json:"want_rows,omitempty"`
	WantBlock    int              `json:"want_block_size,omitempty"`
	WantRange    *struct {
		Start int `json:"start"`
		End   int `json:"end"`
	} `json:"want_range,omitempty"`
}

func TestParameterAllocationPreviewParityVectors(t *testing.T) {
	path := filepath.Join("..", "..", "dashboard", "src", "components", "parameterAllocationVectors.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read parity vectors: %v", err)
	}
	var vectors []allocationParityVector
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("unmarshal parity vectors: %v", err)
	}
	if len(vectors) < 15 {
		t.Fatalf("expected at least 15 parity vectors, got %d", len(vectors))
	}

	for _, vec := range vectors {
		t.Run(vec.Name, func(t *testing.T) {
			var provider *DataProvider
			if len(vec.DataSources) > 0 {
				var err error
				provider, err = NewDataProvider(vec.DataSources)
				if err != nil {
					t.Fatalf("NewDataProvider: %v", err)
				}
			}
			compiled, preview, err := CompileParameterAllocation(
				[]dsl.Parameter{vec.Parameter},
				provider,
				ParameterAllocation{Population: vec.VUsers, Iterations: vec.Iterations},
			)
			if !vec.WantOK {
				if err == nil {
					t.Fatalf("expected CompileParameterAllocation error, got preview=%+v", preview)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected CompileParameterAllocation error: %v", err)
			}
			if len(preview) != 1 {
				t.Fatalf("expected 1 preview entry, got %d", len(preview))
			}
			if preview[0].BlockSize != vec.WantBlock {
				t.Fatalf("block_size = %d, want %d", preview[0].BlockSize, vec.WantBlock)
			}
			if vec.WantRows != nil && preview[0].Rows != *vec.WantRows {
				t.Fatalf("rows = %d, want %d", preview[0].Rows, *vec.WantRows)
			}
			if vec.WantRange != nil {
				ordinal := vec.VUserOrdinal - 1
				if dsl.CanonicalParameterType(vec.Parameter.Type) == "counter" {
					start, err := uniqueCounterBlockStart(compiled[0], ordinal)
					if err != nil {
						t.Fatalf("uniqueCounterBlockStart: %v", err)
					}
					end := start + compiled[0].BlockSize - 1
					if start != vec.WantRange.Start || end != vec.WantRange.End {
						t.Fatalf("counter range = %d..%d, want %d..%d", start, end, vec.WantRange.Start, vec.WantRange.End)
					}
				} else {
					startRow := compiled[0].StartRow
					if startRow < 1 {
						startRow = 1
					}
					start := startRow + ordinal*compiled[0].BlockSize
					end := start + compiled[0].BlockSize - 1
					if start != vec.WantRange.Start || end != vec.WantRange.End {
						t.Fatalf("row range = %d..%d, want %d..%d", start, end, vec.WantRange.Start, vec.WantRange.End)
					}
				}
			}
		})
	}
}
