package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestDisplayLaunchEnvironmentResolvesHostPaths(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the nested display plugin host is macOS only")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("worker.mjs", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXT_HOME", "owner-ext")
	t.Setenv("EXT_PLUGIN_LIBRARY", "owner-ext-plugin.dylib")
	t.Setenv("CYMONKEY_WORKER", "worker.mjs")
	t.Setenv("DISPLAY_TEST_PRIVATE_ENV", "must not be inherited")
	want := []string{
		"EXT_HOME=" + filepath.Join(dir, "owner-ext"),
		"EXT_PLUGIN_LIBRARY=" + filepath.Join(dir, "owner-ext-plugin.dylib"),
		"CYMONKEY_WORKER=" + filepath.Join(dir, "worker.mjs"),
	}
	if got := displayLaunchEnvironment(); !slices.Equal(got, want) {
		t.Fatalf("display guest environment = %q, want %q", got, want)
	}
}

func TestDisplayLaunchEnvironmentCarriesDefaultExtHome(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the nested display plugin host is macOS only")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("EXT_HOME", "")
	t.Setenv("CYMONKEY_WORKER", filepath.Join(dir, "absent.mjs"))
	if got, want := displayLaunchEnvironment(), "EXT_HOME="+filepath.Join(dir, ".config", "ext"); !slices.Contains(got, want) {
		t.Fatalf("display guest environment %q does not contain %q", got, want)
	}
}
