package main

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestScriptDataPoolNoteNamesLinkedDatasets(t *testing.T) {
	link := func(name string) dsl.DataSource {
		return dsl.DataSource{Name: name, Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1"}
	}
	if note := scriptDataPoolNote(&dsl.Script{DataSources: []dsl.DataSource{{Name: "rows", Type: "csv"}}}, nil); note != "" {
		t.Fatalf("no links: %q", note)
	}
	if note := scriptDataPoolNote(&dsl.Script{DataSources: []dsl.DataSource{link("users")}}, nil); !strings.HasPrefix(note, "users links a data pool, whose rows only a controller can read") {
		t.Fatalf("one link: %q", note)
	}
	if note := scriptDataPoolNote(&dsl.Script{DataSources: []dsl.DataSource{link("users"), link("orders")}}, nil); !strings.HasPrefix(note, "users, orders link data pools, whose rows only a controller can read") {
		t.Fatalf("two links: %q", note)
	}
}
