package display

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	native "github.com/webong/ext/pkg/ext-go/cengine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/home"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/storelayout"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/trust"
)

const (
	windowDarwinPackageID        = "window_darwin"
	windowDarwinPackageVersion   = "1.0.0"
	windowDarwinTargetCapability = "target.macos-ext-window"
	windowDarwinContractName     = "ext.system.surface.session"
	windowDarwinContractVersion  = "v1"
	windowDarwinContractScope    = windowDarwinContractName + "/" + windowDarwinContractVersion
	windowDarwinPackageScope     = "ext.command/v1"
	windowDarwinProtocol         = "ext.io.pc/v1"
	windowDarwinGuestTimeout     = 30 * time.Second
)

var windowDarwinGuestContract = plugin.Contract{
	ContractRef: plugin.ContractRef{Name: windowDarwinContractName, Version: windowDarwinContractVersion},
	Operations: []plugin.Operation{
		{Name: "discover", Surface: "observation"},
		{Name: "bind", Surface: "action"},
		{Name: "describe", Surface: "observation"},
		{Name: "capture", Surface: "observation"},
		{Name: "input", Surface: "action"},
		{Name: "ax-observe", Surface: "observation"},
		{Name: "ax-read", Surface: "observation"},
		{Name: "ax-set", Surface: "action"},
		{Name: "ax-perform", Surface: "action"},
		{Name: "close", Surface: "action"},
	},
}

type windowDarwinGuest interface {
	Call(context.Context, string, any, any) error
	Close(context.Context) error
}

type extWindowDarwinGuest struct {
	session        *native.Session
	root           string
	reviewedDigest string
	once           sync.Once
	closeErr       error
}

func openWindowDarwinGuest(ctx context.Context) (*extWindowDarwinGuest, error) {
	return openReviewedWindowDarwinGuest(ctx, "")
}

type reviewedWindowDarwin struct {
	packages  *store.Store
	installed store.Installed
	approval  *trust.File
	digest    string
}

func loadReviewedWindowDarwin(ctx context.Context, expectedDigest string) (*reviewedWindowDarwin, error) {
	if runtime.GOOS != "darwin" {
		return nil, plugin.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Resolve approvals from the Cymonkey host's Ext home.
	packageRoot, err := filepath.Abs(filepath.Join(home.Config(), "packages"))
	if err != nil {
		return nil, err
	}
	packages, err := store.NewWithLayout(packageRoot, store.Limits{}, storelayout.Ext())
	if err != nil {
		return nil, err
	}
	installed, err := packages.Load(windowDarwinPackageID)
	if err != nil {
		return nil, fmt.Errorf("load Ext window adapter: %w", err)
	}
	reviewedDigest, err := installed.Digest()
	if err != nil {
		return nil, fmt.Errorf("digest Ext window adapter: %w", err)
	}
	if expectedDigest != "" && reviewedDigest != expectedDigest {
		return nil, fmt.Errorf("%w: the reviewed Ext window adapter changed during attachment", plugin.ErrDenied)
	}
	approval, err := trust.New(filepath.Join(packageRoot, ".package-trust.json"))
	if err != nil {
		return nil, err
	}
	reviewed := &reviewedWindowDarwin{packages: packages, installed: installed, approval: approval, digest: reviewedDigest}
	if err := reviewed.checkApproval(); err != nil {
		return nil, err
	}
	return reviewed, nil
}

func (p *reviewedWindowDarwin) checkApproval() error {
	for _, scope := range []string{windowDarwinPackageScope, windowDarwinContractScope} {
		state, err := p.approval.StateOf(scope, windowDarwinPackageID, p.digest)
		if err != nil {
			return err
		}
		if state != trust.Trusted {
			return fmt.Errorf("%w: review window_darwin and run ext package trust window_darwin", plugin.ErrDenied)
		}
	}
	return nil
}

func (p *reviewedWindowDarwin) resolve(packages *store.Store) (store.Entrypoint, error) {
	selection, err := packages.ResolveEntrypoint(windowDarwinPackageID, windowDarwinContractName, windowDarwinContractVersion, windowDarwinProtocol, p.digest)
	if err != nil {
		return store.Entrypoint{}, fmt.Errorf("resolve Ext window adapter: %w", err)
	}
	descriptor := selection.Package.Manifest.Descriptor
	if descriptor.Identity.Version != windowDarwinPackageVersion || len(selection.Package.Manifest.Requires) != 0 {
		return store.Entrypoint{}, fmt.Errorf("%w: unsupported Ext window adapter release", plugin.ErrUnsupported)
	}
	expected := plugin.Descriptor{
		APIVersion: plugin.APIVersion,
		Identity:   descriptor.Identity,
		Contracts:  []plugin.Contract{windowDarwinGuestContract},
	}
	if err := plugin.MatchHandshake(expected, descriptor); err != nil {
		return store.Entrypoint{}, fmt.Errorf("validate Ext window adapter contract: %w", err)
	}
	return selection, nil
}

// windowDarwinAvailable checks the installed package without launching its peer.
func windowDarwinAvailable(ctx context.Context) bool {
	reviewed, err := loadReviewedWindowDarwin(ctx, "")
	if err != nil {
		return false
	}
	if _, err := reviewed.resolve(reviewed.packages); err != nil {
		return false
	}
	_, err = native.Default()
	return err == nil
}

func openReviewedWindowDarwinGuest(ctx context.Context, expectedDigest string) (*extWindowDarwinGuest, error) {
	reviewed, err := loadReviewedWindowDarwin(ctx, expectedDigest)
	if err != nil {
		return nil, err
	}

	// Start a verified private copy so a concurrent Ext install or upgrade cannot
	// replace the executable between verification and process launch.
	root, err := os.MkdirTemp("", "cymonkey-window-darwin-")
	if err != nil {
		return nil, err
	}
	var session *native.Session
	defer func() {
		if session == nil {
			_ = os.RemoveAll(root)
		}
	}()
	privateStore, err := store.NewWithLayout(root, store.Limits{}, storelayout.Ext())
	if err != nil {
		return nil, err
	}
	if _, err := privateStore.Install(reviewed.installed.Directory); err != nil {
		return nil, fmt.Errorf("stage Ext window adapter: %w", err)
	}
	selection, err := reviewed.resolve(privateStore)
	if err != nil {
		return nil, err
	}
	descriptor := selection.Package.Manifest.Descriptor

	lib, err := native.Default()
	if err != nil {
		return nil, err
	}
	session, err = lib.OpenProcess(ctx, descriptor, native.Launch{
		Executable:  selection.Path,
		Arguments:   []string{"run"},
		Directory:   selection.Package.Directory,
		Environment: []string{"PATH=/usr/bin:/bin"},
	}, plugin.Options{
		Verify: func(ctx context.Context, selected plugin.Descriptor) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := plugin.MatchHandshake(descriptor, selected); err != nil {
				return err
			}
			if _, err := reviewed.resolve(reviewed.packages); err != nil {
				return err
			}
			return reviewed.checkApproval()
		},
		Authorize: func(ctx context.Context, request plugin.Request) error {
			if request.Contract != windowDarwinGuestContract.ContractRef {
				return plugin.ErrDenied
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// Closing only releases the selected-window handles. Keep cleanup
			// available when an operator revokes the package's approval.
			if request.Operation == "close" {
				return nil
			}
			return reviewed.checkApproval()
		},
		Timeout: windowDarwinGuestTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("open Ext window adapter: %w", err)
	}
	return &extWindowDarwinGuest{session: session, root: root, reviewedDigest: reviewed.digest}, nil
}

func (g *extWindowDarwinGuest) Done() <-chan struct{} { return g.session.Done() }

func (g *extWindowDarwinGuest) OpenQueryGuest(ctx context.Context) (windowDarwinGuest, error) {
	return openReviewedWindowDarwinGuest(ctx, g.reviewedDigest)
}

func (g *extWindowDarwinGuest) Call(ctx context.Context, operation string, request any, result any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	value, err := g.session.Call(ctx, windowDarwinGuestContract.ContractRef, operation, payload)
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(value, result)
}

func (g *extWindowDarwinGuest) Close(ctx context.Context) error {
	g.once.Do(func() {
		if err := g.session.Close(ctx); err != nil {
			g.closeErr = errors.Join(err, g.session.Abort())
		}
		g.closeErr = errors.Join(g.closeErr, os.RemoveAll(g.root))
	})
	return g.closeErr
}
