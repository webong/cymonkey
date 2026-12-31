package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"cymonkey/src/internal/displayplugin"
	"cymonkey/src/internal/orchestrator"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/home"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/storelayout"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/trust"
	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
)

// registerExtDisplayPackages registers the display engines that ext installed
// and the user trusted with "ext package trust", under their package IDs. ext
// owns their installation and trust; Cymonkey only consumes them. A package
// never replaces an engine that is already registered.
func registerExtDisplayPackages(registry *orchestrator.Registry) error {
	root, err := filepath.Abs(home.Packages())
	if err != nil {
		return err
	}
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	packages, err := store.NewWithLayout(root, store.Limits{}, storelayout.Ext())
	if err != nil {
		return err
	}
	installed, _, err := packages.ListUnverified()
	if err != nil {
		return err
	}
	for _, item := range installed {
		if _, taken := registry.Engine(item.Name()); taken || !item.Supports(displayPluginContract, pluginContractVersion) {
			continue
		}
		verify := func(context.Context) error { return extDisplayTrusted(root, item) }
		if verify(context.Background()) != nil {
			continue
		}
		if err := registry.RegisterEngine(item.Name(), displayplugin.Adapter{Installed: item, Policy: displayPolicy{}, Verify: verify}); err != nil {
			return err
		}
	}
	return nil
}

// extDisplayTrusted checks the package's current content against the approval
// ext recorded for the display contract. It runs again before every launch.
func extDisplayTrusted(root string, item store.Installed) error {
	digest, err := item.Digest()
	if err != nil {
		return err
	}
	state, err := pledge.TrustStateOf(filepath.Join(root, ".package-trust.json"), displayPluginContract+"/"+pluginContractVersion, item.Name(), digest)
	if err != nil {
		return err
	}
	if state != trust.Trusted {
		return fmt.Errorf("%w: display package %s is %s; review it, then run: ext package trust %s", plugin.ErrDenied, item.Name(), state, item.Name())
	}
	return nil
}
