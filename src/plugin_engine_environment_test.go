package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestNestedPluginHostsGetOnlyTheHostEnginePath(t *testing.T) {
	path, err := filepath.Abs("owner-selected.extlib")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXT_PLEDGE_LIBRARY", path)
	input := []string{"SERVICE_TOKEN=test", "EXT_PLEDGE_LIBRARY=untrusted", "Ext_Pledge_Library=also-untrusted"}
	want := []string{"SERVICE_TOKEN=test", "EXT_PLEDGE_LIBRARY=" + path}
	if got := withPluginEngine(input); !slices.Equal(got, want) {
		t.Fatalf("unexpected nested host environment: %v", got)
	}
}
