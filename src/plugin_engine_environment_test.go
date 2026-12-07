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
	t.Setenv("EXT_PLUGIN_LIBRARY", path)
	input := []string{"SERVICE_TOKEN=test", "EXT_PLUGIN_LIBRARY=untrusted", "Ext_Plugin_Library=also-untrusted"}
	want := []string{"SERVICE_TOKEN=test", "EXT_PLUGIN_LIBRARY=" + path}
	if got := withPluginEngine(input); !slices.Equal(got, want) {
		t.Fatalf("unexpected nested host environment: %v", got)
	}
}
