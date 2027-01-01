// Package extguest opens an installed Ext package as a running guest for the
// Board. The package must be installed in the host's Ext home and trusted
// there; the Board never installs or approves one.
package extguest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	pledge "github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/home"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/storelayout"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/trust"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

// packageScope is the approval `ext package trust` records for a whole package,
// beside one for each contract it serves.
const packageScope = "ext.command/v1"

// Selection names one installed package and the contract the Board calls on it.
type Selection struct {
	Package  string
	Contract plugin.ContractRef
	// Protocol is the entrypoint protocol the package serves the contract over.
	Protocol string
	// Digest, when set, pins the package to one that was reviewed earlier.
	Digest string
	// Check, when set, refuses a package whose manifest the caller cannot use.
	Check func(store.Installed) error
}

// Launch is how one guest process runs.
type Launch struct {
	Environment []string
	Timeout     time.Duration
	Reverse     *plugin.ReverseOptions
	// AfterRevoke lists operations that still run once the owner revokes the
	// package's approval, so that cleanup can finish.
	AfterRevoke []string
}

// Reviewed is an installed package whose approval and digest have been checked.
type Reviewed struct {
	selection Selection
	packages  *store.Store
	installed store.Installed
	trustFile string
	digest    string
}

// Review loads the selected package from the host's Ext home and checks that
// its owner trusts exactly what is installed.
func Review(ctx context.Context, selection Selection) (*Reviewed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := filepath.Abs(filepath.Join(home.Config(), "packages"))
	if err != nil {
		return nil, err
	}
	packages, err := store.NewWithLayout(root, store.Limits{}, storelayout.Ext())
	if err != nil {
		return nil, err
	}
	installed, err := packages.Load(selection.Package)
	if err != nil {
		return nil, fmt.Errorf("load Ext package %s: %w", selection.Package, err)
	}
	digest, err := installed.Digest()
	if err != nil {
		return nil, fmt.Errorf("digest Ext package %s: %w", selection.Package, err)
	}
	if selection.Digest != "" && digest != selection.Digest {
		return nil, fmt.Errorf("%w: the reviewed Ext package %s changed", plugin.ErrDenied, selection.Package)
	}
	reviewed := &Reviewed{selection: selection, packages: packages, installed: installed,
		trustFile: filepath.Join(root, ".package-trust.json"), digest: digest}
	if err := reviewed.approved(); err != nil {
		return nil, err
	}
	return reviewed, nil
}

func (r *Reviewed) Digest() string { return r.digest }

// Resolve checks that the package serves the selected contract on this machine.
func (r *Reviewed) Resolve() error {
	_, err := r.resolve(r.packages)
	return err
}

func (r *Reviewed) approved() error {
	for _, scope := range []string{packageScope, r.selection.Contract.Name + "/" + r.selection.Contract.Version} {
		state, err := pledge.TrustStateOf(r.trustFile, scope, r.selection.Package, r.digest)
		if err != nil {
			return err
		}
		if state != trust.Trusted {
			return fmt.Errorf("%w: review %[2]s and run ext package trust %[2]s", plugin.ErrDenied, r.selection.Package)
		}
	}
	return nil
}

func (r *Reviewed) resolve(packages *store.Store) (store.Entrypoint, error) {
	contract := r.selection.Contract
	entrypoint, err := packages.ResolveEntrypoint(r.selection.Package, contract.Name, contract.Version, r.selection.Protocol, r.digest)
	if err != nil {
		return store.Entrypoint{}, fmt.Errorf("resolve Ext package %s: %w", r.selection.Package, err)
	}
	if r.selection.Check != nil {
		if err := r.selection.Check(entrypoint.Package); err != nil {
			return store.Entrypoint{}, fmt.Errorf("check Ext package %s: %w", r.selection.Package, err)
		}
	}
	return entrypoint, nil
}

// Guest is one running process of a reviewed package. Closing it, or the exit
// of this process, ends the guest and everything it holds.
type Guest struct {
	session  *pledge.Session
	contract plugin.ContractRef
	root     string
	once     sync.Once
	closeErr error
}

// Open starts the guest. Approval is checked again before every call.
func (r *Reviewed) Open(ctx context.Context, launch Launch) (*Guest, error) {
	// Start a verified private copy so a concurrent Ext install or upgrade cannot
	// replace the executable between verification and process launch.
	root, err := os.MkdirTemp("", "cymonkey-ext-guest-")
	if err != nil {
		return nil, err
	}
	guest := &Guest{contract: r.selection.Contract, root: root}
	defer func() {
		if guest.session == nil {
			_ = os.RemoveAll(root)
		}
	}()
	private, err := store.NewWithLayout(root, store.Limits{}, storelayout.Ext())
	if err != nil {
		return nil, err
	}
	if _, err := private.Install(r.installed.Directory); err != nil {
		return nil, fmt.Errorf("stage Ext package %s: %w", r.selection.Package, err)
	}
	entrypoint, err := r.resolve(private)
	if err != nil {
		return nil, err
	}
	descriptor := entrypoint.Package.Manifest.Descriptor
	lib, err := pledge.Default()
	if err != nil {
		return nil, err
	}
	session, err := lib.OpenProcess(ctx, descriptor, pledge.Launch{
		Executable:  entrypoint.Path,
		Arguments:   []string{"run"},
		Directory:   entrypoint.Package.Directory,
		Environment: append(baseEnvironment(), launch.Environment...),
	}, plugin.Options{
		Verify: func(ctx context.Context, selected plugin.Descriptor) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := plugin.MatchHandshake(descriptor, selected); err != nil {
				return err
			}
			if err := r.Resolve(); err != nil {
				return err
			}
			return r.approved()
		},
		Authorize: func(ctx context.Context, request plugin.Request) error {
			if request.Contract != r.selection.Contract {
				return plugin.ErrDenied
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if slices.Contains(launch.AfterRevoke, request.Operation) {
				return nil
			}
			return r.approved()
		},
		Reverse: launch.Reverse,
		Timeout: launch.Timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("open Ext package %s: %w", r.selection.Package, err)
	}
	guest.session = session
	return guest, nil
}

// Done is closed when the guest has ended.
func (g *Guest) Done() <-chan struct{} { return g.session.Done() }

// Call invokes one operation of the selected contract.
func (g *Guest) Call(ctx context.Context, operation string, request, result any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	value, err := g.session.Call(ctx, g.contract, operation, payload)
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(value, result)
}

func (g *Guest) Close(ctx context.Context) error {
	g.once.Do(func() {
		if err := g.session.Close(ctx); err != nil {
			g.closeErr = errors.Join(err, g.session.Abort())
		}
		g.closeErr = errors.Join(g.closeErr, os.RemoveAll(g.root))
	})
	return g.closeErr
}

// baseEnvironment is what a guest gets from the host: enough to start, and none
// of the host's own settings or credentials.
func baseEnvironment() []string {
	if runtime.GOOS != "windows" {
		return []string{"PATH=/usr/bin:/bin"}
	}
	var environment []string
	for _, name := range []string{"SystemRoot", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA"} {
		if value := os.Getenv(name); value != "" {
			environment = append(environment, name+"="+value)
		}
	}
	return environment
}
