package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"cymonkey/src/internal/displayplugin"
	"cymonkey/src/internal/manifest"
	"cymonkey/src/internal/orchestrator"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/storelayout"
	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
)

func TestExtDisplayPackagesNeedTrustAndNeverReplaceAnEngine(t *testing.T) {
	extHome := t.TempDir()
	t.Setenv("EXT_HOME", extHome)
	t.Setenv("CYMONKEY_PLUGIN_DIR", t.TempDir())
	root := filepath.Join(extHome, "packages")
	packages, err := store.NewWithLayout(root, store.Limits{}, storelayout.Ext())
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "guest")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	install := func(id string) store.Installed {
		t.Helper()
		output := filepath.Join(t.TempDir(), "package")
		if _, err := store.SealExecutable(store.ExecutablePackage{
			Descriptor: plugin.Descriptor{
				APIVersion: plugin.APIVersion, Identity: plugin.Identity{ID: id, Version: "1.0.0"},
				Contracts: []plugin.Contract{pluginContract(displayPluginContract)},
			},
			Protocol: displayPluginContract + "/" + pluginContractVersion, Binary: binary, OutputDir: output,
			ManifestPath: storelayout.ExtManifest,
		}); err != nil {
			t.Fatal(err)
		}
		installed, err := packages.Install(output)
		if err != nil {
			t.Fatal(err)
		}
		return installed
	}
	trust := func(item store.Installed) {
		t.Helper()
		digest, err := item.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if err := pledge.TrustRecord(filepath.Join(root, ".package-trust.json"), displayPluginContract+"/"+pluginContractVersion, item.Name(), digest); err != nil {
			t.Fatal(err)
		}
	}
	engine := func(id string) (orchestrator.EngineAdapter, bool) {
		t.Helper()
		registry, err := engineRegistry()
		if err != nil {
			t.Fatal(err)
		}
		return registry.Engine(id)
	}

	item := install("safari-mcp")
	builtin := install("webdriver-classic")
	trust(builtin)
	if _, ok := engine("safari-mcp"); ok {
		t.Fatal("an untrusted package was registered")
	}
	trust(item)
	adapter, ok := engine("safari-mcp")
	if !ok {
		t.Fatal("a trusted package was not registered")
	}
	if existing, _ := engine("webdriver-classic"); existing == nil {
		t.Fatal("the built-in engine is missing")
	} else if _, replaced := existing.(displayplugin.Adapter); replaced {
		t.Fatal("a package replaced a built-in engine")
	}
	if err := pledge.TrustRevoke(filepath.Join(root, ".package-trust.json"), displayPluginContract+"/"+pluginContractVersion, "safari-mcp"); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Connect(t.Context(), manifest.EngineSpec{}, orchestrator.EngineTarget{}); !errors.Is(err, plugin.ErrDenied) {
		t.Fatalf("a package whose trust was revoked was launched: %v", err)
	}
}
