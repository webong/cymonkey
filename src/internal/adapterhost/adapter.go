// Package adapterhost runs installed ext adapters: packages that serve the
// ext.adapter contract, one process per operation. The package store, digests,
// trust record and the contract's arguments and environment are the ext
// engine's (cengine/pledge). This package reads only the metadata Cymonkey
// gives meaning to and decides nothing about an adapter's native behavior.
package adapterhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/home"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/storelayout"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/trust"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

const (
	contractName              = "ext.adapter"
	apiVersion                = "2.0"
	protocol                  = contractName + "/" + apiVersion
	browserShareContract      = "ext.adapter.browser.share"
	browserManagementContract = "ext.adapter.browser.management"
	browserContractVersion    = "1"

	// trustScope is the scope "ext package trust" records an adapter under, so
	// one review serves every ext host.
	trustScope = protocol

	metadataKey = "ext.adapter/v1"
	// legacyMetadataKey is the name the metadata object had before ext renamed
	// it. Adapters that have not been republished since still carry it.
	legacyMetadataKey = "ctx.adapter/v1"
)

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Manifest is what Cymonkey reads from an adapter's package manifest.
type Manifest struct {
	Name              string
	Runtime           string
	Capabilities      []string
	ComputerCommands  []string
	BrowserShare      []string
	BrowserManagement []string
}

// Adapter is one installed adapter.
type Adapter struct {
	Directory string
	Manifest  Manifest
	installed store.Installed
}

func (a *Adapter) HasCapability(name string) bool {
	return slices.Contains(a.Manifest.Capabilities, name)
}
func (a *Adapter) HasComputerCommand(name string) bool {
	return slices.Contains(a.Manifest.ComputerCommands, name)
}
func (a *Adapter) HasBrowserShare(operation string) bool {
	return slices.Contains(a.Manifest.BrowserShare, operation)
}
func (a *Adapter) HasBrowserManagement(operation string) bool {
	return slices.Contains(a.Manifest.BrowserManagement, operation)
}
func (a *Adapter) IsRuntime(name string) bool { return a.Manifest.Runtime == name }

func fromInstalled(installed store.Installed) (*Adapter, error) {
	manifest := Manifest{Name: installed.Name()}
	if !validName.MatchString(manifest.Name) {
		return nil, fmt.Errorf("invalid adapter name %s", manifest.Name)
	}
	declared := false
	for _, contract := range installed.Manifest.Descriptor.Contracts {
		var operations []string
		for _, operation := range contract.Operations {
			operations = append(operations, operation.Name)
		}
		switch {
		case contract.Name == contractName && contract.Version == apiVersion:
			declared = true
			manifest.Capabilities = operations
		case contract.Name == browserShareContract && contract.Version == browserContractVersion:
			manifest.BrowserShare = operations
		case contract.Name == browserManagementContract && contract.Version == browserContractVersion:
			manifest.BrowserManagement = operations
		}
	}
	if !declared {
		return nil, fmt.Errorf("package %s does not serve %s", manifest.Name, protocol)
	}
	raw, ok := installed.Manifest.Metadata[metadataKey]
	if !ok {
		raw = installed.Manifest.Metadata[legacyMetadataKey]
	}
	if len(raw) > 0 {
		var metadata struct {
			Runtime          string   `json:"runtime"`
			ComputerCommands []string `json:"computer_commands"`
		}
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, fmt.Errorf("adapter %s metadata: %w", manifest.Name, err)
		}
		manifest.Runtime, manifest.ComputerCommands = metadata.Runtime, metadata.ComputerCommands
	}
	if len(manifest.BrowserShare)+len(manifest.BrowserManagement) > 0 &&
		(manifest.Runtime != "browser" || !slices.Contains(manifest.Capabilities, "share")) {
		return nil, fmt.Errorf("adapter %s declares browser operations without the browser runtime and share operation", manifest.Name)
	}
	return &Adapter{Directory: installed.Directory, Manifest: manifest, installed: installed}, nil
}

// Home is ext's shared adapter directory. EXT_ADAPTER_HOME, then EXT_HOME,
// override it.
func Home() string { return home.Adapters() }

// Store is one directory of installed adapters and the trust record beside it.
type Store struct {
	home      string
	trustFile string
}

func NewStore(root string) *Store {
	name := "package-trust.json"
	if filepath.Clean(root) == filepath.Clean(Home()) && os.Getenv("EXT_ADAPTER_HOME") == "" {
		name = ".package-trust.json" // the record ext itself keeps for its package root
	}
	return &Store{home: root, trustFile: filepath.Join(root, name)}
}

func (s *Store) packages() (*store.Store, error) {
	return store.NewWithLayout(s.home, store.Limits{}, storelayout.Ext())
}

// unverified lists every package with a readable manifest, whether or not its
// content still matches. Content is checked when an adapter is trusted and
// before it runs. A directory that was never created holds no adapters.
func (s *Store) unverified() ([]store.Installed, error) {
	if _, err := os.Stat(s.home); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	packages, err := s.packages()
	if err != nil {
		return nil, err
	}
	installed, _, err := packages.ListUnverified()
	return installed, err
}

// List returns the installed adapters by name. Packages in the shared
// directory that are not adapters are skipped.
func (s *Store) List() ([]*Adapter, error) {
	installed, err := s.unverified()
	if err != nil {
		return nil, err
	}
	adapters := make([]*Adapter, 0, len(installed))
	for _, item := range installed {
		if loaded, err := fromInstalled(item); err == nil {
			adapters = append(adapters, loaded)
		}
	}
	sort.Slice(adapters, func(i, j int) bool { return adapters[i].Manifest.Name < adapters[j].Manifest.Name })
	return adapters, nil
}

// Load returns one installed adapter. An adapter whose content changed still
// loads, so the caller can report that it needs another review.
func (s *Store) Load(name string) (*Adapter, error) {
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid adapter name %s", name)
	}
	installed, err := s.unverified()
	if err != nil {
		return nil, err
	}
	for _, item := range installed {
		if item.Name() == name {
			return fromInstalled(item)
		}
	}
	return nil, fmt.Errorf("adapter %s: %w", name, store.ErrNotFound)
}

// Remove uninstalls an adapter and forgets its trust record.
func (s *Store) Remove(name string) error {
	if _, err := s.Load(name); err != nil {
		return err
	}
	packages, err := s.packages()
	if err != nil {
		return err
	}
	if err := packages.Remove(name); err != nil {
		return err
	}
	return s.RemoveTrust(name)
}

// IsTrusted reports whether the adapter's current content is what was reviewed.
func (s *Store) IsTrusted(a *Adapter) (bool, error) {
	digest, err := a.installed.Digest()
	if err != nil {
		return false, err
	}
	state, err := pledge.TrustStateOf(s.trustFile, trustScope, a.Manifest.Name, digest)
	return state == trust.Trusted, err
}

// AssertTrusted fails unless the adapter is trusted and its executable is the
// one its reviewed manifest seals.
func (s *Store) AssertTrusted(a *Adapter) error {
	trusted, err := s.IsTrusted(a)
	if err != nil {
		return err
	}
	if !trusted {
		return fmt.Errorf("%w: adapter %s is not trusted or has changed", plugin.ErrDenied, a.Manifest.Name)
	}
	_, _, err = s.entrypoint(a)
	return err
}

// Trust records the adapter's current content as reviewed.
func (s *Store) Trust(a *Adapter) error {
	_, digest, err := s.entrypoint(a)
	if err != nil {
		return err
	}
	return pledge.TrustRecord(s.trustFile, trustScope, a.Manifest.Name, digest)
}

// RemoveTrust forgets the adapter's trust record.
func (s *Store) RemoveTrust(name string) error {
	return pledge.TrustRevoke(s.trustFile, trustScope, name)
}

// entrypoint verifies the package and returns its executable for this platform
// and the digest it was resolved at.
func (s *Store) entrypoint(a *Adapter) (path, digest string, err error) {
	digest, err = a.installed.Digest()
	if err != nil {
		return "", "", err
	}
	packages, err := s.packages()
	if err != nil {
		return "", "", err
	}
	selected, err := packages.ResolveEntrypoint(a.Manifest.Name, contractName, apiVersion, protocol, digest)
	if err != nil {
		return "", "", fmt.Errorf("adapter %s: %w", a.Manifest.Name, err)
	}
	return selected.Path, digest, nil
}

// Invocation is one operation to run.
type Invocation struct {
	Operation   string
	Selection   string
	Arguments   []string
	RealCommand string
}

// CommandContext prepares a trusted adapter's process for one operation. It
// checks trust itself, so no caller can start an unreviewed adapter. Canceling
// ctx ends the adapter and the helpers it started.
func (s *Store) CommandContext(ctx context.Context, a *Adapter, invocation Invocation) (*exec.Cmd, error) {
	if !a.HasCapability(invocation.Operation) {
		return nil, fmt.Errorf("adapter %s does not support %s", a.Manifest.Name, invocation.Operation)
	}
	if err := s.AssertTrusted(a); err != nil {
		return nil, err
	}
	executable, _, err := s.entrypoint(a)
	if err != nil {
		return nil, err
	}
	engine, err := pledge.Default()
	if err != nil {
		return nil, err
	}
	// A computer adapter is addressed without a selection; any other is given
	// one, empty or not.
	var selection *string
	if invocation.Selection != "" || len(a.Manifest.ComputerCommands) == 0 {
		selection = &invocation.Selection
	}
	prepared, err := engine.AdapterCommand(pledge.AdapterCall{
		Executable: executable, ID: a.Manifest.Name, Version: apiVersion,
		Operation: invocation.Operation, Environment: environment(),
		Adapter: pledge.AdapterRequest{
			Selection: selection, Arguments: invocation.Arguments, RealCommand: invocation.RealCommand,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("adapter %s: %w", a.Manifest.Name, err)
	}
	return commandContext(ctx, prepared.Program, prepared.Arguments, prepared.Environment), nil
}

// environment is this process's, without the "=C:=C:\..." entries Windows keeps
// for per-drive directories, which are not variables.
func environment() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "=") })
}
