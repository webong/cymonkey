package display

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"time"

	"cymonkey/src/board/extguest"

	pledge "github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

const (
	extWindowProtocol     = "ext.io.pc/v1"
	extWindowGuestTimeout = 30 * time.Second
)

var extWindowContract = plugin.ContractRef{Name: "ext.system.surface.session", Version: "v1"}

// windowDarwinContract is all that the macOS package serves.
var windowDarwinContract = plugin.Contract{
	ContractRef: extWindowContract,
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

// windowsWindowOperations are what the driver calls. The package came to take
// every input kind on a person's desktop in the release that added activate.
var windowsWindowOperations = []plugin.Operation{
	{Name: "discover", Surface: "observation"},
	{Name: "bind", Surface: "observation"},
	{Name: "describe", Surface: "observation"},
	{Name: "capture", Surface: "observation"},
	{Name: "input", Surface: "action"},
	{Name: "activate", Surface: "action"},
	{Name: "close", Surface: "action"},
}

type extWindowGuest interface {
	Call(context.Context, string, any, any) error
	Close(context.Context) error
}

type openedExtWindowGuest struct {
	*extguest.Guest
	platform       *extWindowPlatform
	reviewedDigest string
}

func (p *extWindowPlatform) review(ctx context.Context, expectedDigest string) (*extguest.Reviewed, error) {
	if runtime.GOOS != p.goos {
		return nil, plugin.ErrUnsupported
	}
	return extguest.Review(ctx, extguest.Selection{
		Package:  p.packageID,
		Contract: extWindowContract,
		Protocol: extWindowProtocol,
		Digest:   expectedDigest,
		Check:    p.checkPackage,
	})
}

func checkWindowDarwin(installed store.Installed) error {
	descriptor := installed.Manifest.Descriptor
	if descriptor.Identity.Version != "1.0.0" || len(installed.Manifest.Requires) != 0 {
		return fmt.Errorf("%w: unsupported Ext window adapter release", plugin.ErrUnsupported)
	}
	return plugin.MatchHandshake(plugin.Descriptor{
		APIVersion: plugin.APIVersion,
		Identity:   descriptor.Identity,
		Contracts:  []plugin.Contract{windowDarwinContract},
	}, descriptor)
}

// checkWindowsSurface lets the package serve other contracts and operations too.
func checkWindowsSurface(installed store.Installed) error {
	for _, contract := range installed.Manifest.Descriptor.Contracts {
		if contract.ContractRef != extWindowContract {
			continue
		}
		for _, operation := range windowsWindowOperations {
			if !slices.ContainsFunc(contract.Operations, func(served plugin.Operation) bool {
				return served.Name == operation.Name && served.Surface == operation.Surface
			}) {
				return fmt.Errorf("%w: this Ext window package has no %s operation; install system.surface.windows 1.3.0 or later", plugin.ErrUnsupported, operation.Name)
			}
		}
		return nil
	}
	return fmt.Errorf("%w: the Ext package does not serve selected windows", plugin.ErrUnsupported)
}

// available checks the installed package without launching its peer.
func (p *extWindowPlatform) available(ctx context.Context) bool {
	reviewed, err := p.review(ctx, "")
	if err != nil || reviewed.Resolve() != nil {
		return false
	}
	_, err = pledge.Default()
	return err == nil
}

func (p *extWindowPlatform) open(ctx context.Context, expectedDigest string) (*openedExtWindowGuest, error) {
	reviewed, err := p.review(ctx, expectedDigest)
	if err != nil {
		return nil, err
	}
	guest, err := reviewed.Open(ctx, extguest.Launch{
		Timeout: extWindowGuestTimeout,
		// Closing only releases the selected-window handles.
		AfterRevoke: []string{"close"},
	})
	if err != nil {
		return nil, err
	}
	return &openedExtWindowGuest{Guest: guest, platform: p, reviewedDigest: reviewed.Digest()}, nil
}

func (g *openedExtWindowGuest) OpenQueryGuest(ctx context.Context) (extWindowGuest, error) {
	return g.platform.open(ctx, g.reviewedDigest)
}
