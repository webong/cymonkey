// Package adaptertest writes the unsealed manifests of fake adapters.
package adaptertest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Template describes a fake adapter whose launcher is Executable.
type Template struct {
	Name              string
	Executable        string
	Runtime           string
	Capabilities      []string
	ComputerCommands  []string
	BrowserShare      []string
	BrowserManagement []string
	// MetadataKey defaults to the current ext.adapter/v1.
	MetadataKey string
}

// Write writes the adapter's ext.json template to directory.
func Write(t testing.TB, directory string, template Template) {
	t.Helper()
	type object = map[string]any
	contracts := []object{}
	add := func(name, version string, operations []string) {
		if len(operations) == 0 {
			return
		}
		list := []object{}
		for _, operation := range operations {
			list = append(list, object{"name": operation})
		}
		contracts = append(contracts, object{"name": name, "version": version, "operations": list})
	}
	add("ext.adapter", "2.0", template.Capabilities)
	add("ext.adapter.browser.share", "1", template.BrowserShare)
	add("ext.adapter.browser.management", "1", template.BrowserManagement)
	metadata := object{"runtime": template.Runtime}
	if len(template.ComputerCommands) > 0 {
		metadata["computer_commands"] = template.ComputerCommands
	}
	key := template.MetadataKey
	if key == "" {
		key = "ext.adapter/v1"
	}
	encoded, err := json.MarshalIndent(object{
		"apiVersion": "ext.io/v1", "kind": "package",
		"identity":    object{"id": template.Name, "revision": ""},
		"contracts":   contracts,
		"artifacts":   []object{{"name": "main", "path": template.Executable, "sha256": ""}},
		"entrypoints": []object{{"name": "main", "runtime": "argv", "artifact": "main", "protocols": []string{"ext.adapter/2.0"}}},
		"metadata":    object{key: metadata},
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "ext.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}
