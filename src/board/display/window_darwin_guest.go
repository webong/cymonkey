package display

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"cymonkey/src/board/extguest"

	pledge "github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

const (
	windowDarwinPackageID        = "window_darwin"
	windowDarwinPackageVersion   = "1.0.0"
	windowDarwinTargetCapability = "target.macos-ext-window"
	windowDarwinContractName     = "ext.system.surface.session"
	windowDarwinContractVersion  = "v1"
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
	*extguest.Guest
	reviewedDigest string
}

func openWindowDarwinGuest(ctx context.Context) (*extWindowDarwinGuest, error) {
	return openReviewedWindowDarwinGuest(ctx, "")
}

func reviewWindowDarwin(ctx context.Context, expectedDigest string) (*extguest.Reviewed, error) {
	if runtime.GOOS != "darwin" {
		return nil, plugin.ErrUnsupported
	}
	return extguest.Review(ctx, extguest.Selection{
		Package:  windowDarwinPackageID,
		Contract: windowDarwinGuestContract.ContractRef,
		Protocol: windowDarwinProtocol,
		Digest:   expectedDigest,
		Check:    checkWindowDarwin,
	})
}

func checkWindowDarwin(installed store.Installed) error {
	descriptor := installed.Manifest.Descriptor
	if descriptor.Identity.Version != windowDarwinPackageVersion || len(installed.Manifest.Requires) != 0 {
		return fmt.Errorf("%w: unsupported Ext window adapter release", plugin.ErrUnsupported)
	}
	return plugin.MatchHandshake(plugin.Descriptor{
		APIVersion: plugin.APIVersion,
		Identity:   descriptor.Identity,
		Contracts:  []plugin.Contract{windowDarwinGuestContract},
	}, descriptor)
}

// windowDarwinAvailable checks the installed package without launching its peer.
func windowDarwinAvailable(ctx context.Context) bool {
	reviewed, err := reviewWindowDarwin(ctx, "")
	if err != nil || reviewed.Resolve() != nil {
		return false
	}
	_, err = pledge.Default()
	return err == nil
}

func openReviewedWindowDarwinGuest(ctx context.Context, expectedDigest string) (*extWindowDarwinGuest, error) {
	reviewed, err := reviewWindowDarwin(ctx, expectedDigest)
	if err != nil {
		return nil, err
	}
	guest, err := reviewed.Open(ctx, extguest.Launch{
		Timeout: windowDarwinGuestTimeout,
		// Closing only releases the selected-window handles.
		AfterRevoke: []string{"close"},
	})
	if err != nil {
		return nil, err
	}
	return &extWindowDarwinGuest{Guest: guest, reviewedDigest: reviewed.Digest()}, nil
}

func (g *extWindowDarwinGuest) OpenQueryGuest(ctx context.Context) (windowDarwinGuest, error) {
	return openReviewedWindowDarwinGuest(ctx, g.reviewedDigest)
}
