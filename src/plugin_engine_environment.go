package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// withPluginEngine is only for installed Cymonkey services that are themselves
// plugin hosts. Their executable may be in the plugin store, away from the
// operator's ext-lib directory. Pass a trusted absolute path, never a path
// nominated through a plugin request or service argument.
func withPluginEngine(environment []string) []string {
	const key = "EXT_PLUGIN_LIBRARY="
	out := make([]string, 0, len(environment)+1)
	for _, value := range environment {
		if len(value) < len(key) || !strings.EqualFold(value[:len(key)], key) {
			out = append(out, value)
		}
	}
	if path := os.Getenv("EXT_PLUGIN_LIBRARY"); path != "" {
		if absolute, err := filepath.Abs(path); err == nil {
			out = append(out, key+absolute)
		}
		return out
	}
	executable, err := os.Executable()
	if err != nil {
		return out
	}
	file := "libext_plugin_host.so"
	switch runtime.GOOS {
	case "darwin":
		file = "libext_plugin_host.dylib"
	case "windows":
		file = "ext_plugin_host.dll"
	}
	path := filepath.Join(filepath.Dir(executable), "ext-lib", file)
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		out = append(out, key+path)
	}
	return out
}
