package display

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
)

type macOSExtWindowBackend struct{}

func (macOSExtWindowBackend) Name() BackendName { return BackendMacOSExtWindow }

func (macOSExtWindowBackend) Domains() []contract.Domain {
	return []contract.Domain{contract.DomainViewer}
}

func (macOSExtWindowBackend) Compatible(target sdk.EngineTarget) bool {
	return target.Kind == "macos-application"
}

func (backend macOSExtWindowBackend) Connect(
	ctx context.Context, spec sdk.EngineSpec, target sdk.EngineTarget, config Options,
) (sdk.EngineInstance, error) {
	if !backend.Compatible(target) {
		return nil, errors.New("Jangolova Ext window driver requires target.kind macos-application")
	}
	if config.Native.WindowDiscovery != nil {
		if len(spec.RequiredCapabilities) != 0 {
			return nil, windowDarwinError("invalid_request", "window discovery does not negotiate action capabilities")
		}
		return discoverMacOSWindows(ctx, *config.Native.WindowDiscovery, config.Policy)
	}
	selection, err := checkedMacOSWindowSelection(config)
	if err != nil {
		return nil, err
	}
	if err := checkMacOSWindowBundle(selection.ProcessID, config.Policy); err != nil {
		return nil, err
	}
	guest, err := openWindowDarwinGuest(ctx)
	if err != nil {
		return nil, fmt.Errorf("open reviewed Ext window adapter: %w", err)
	}
	transport, err := newWindowDarwinTransport(ctx, guest, selection.ProcessID, selection.WindowID)
	if err != nil {
		return nil, errors.Join(err, guest.Close(context.WithoutCancel(ctx)))
	}
	if err := checkMacOSWindowBundle(selection.ProcessID, config.Policy); err != nil {
		return nil, errors.Join(err, transport.CloseContext(context.WithoutCancel(ctx)))
	}
	transport.allowedWritableAttributes = make(map[string]struct{}, len(config.Policy.AllowedWritableAttributes))
	for _, name := range config.Policy.AllowedWritableAttributes {
		transport.allowedWritableAttributes[name] = struct{}{}
	}
	transport.openQueryGuest = guest.OpenQueryGuest
	session := &nativeViewerSession{
		openTransport:    func(context.Context) (sdk.Transport, error) { return transport, nil },
		closeAttachment:  transport.CloseContext,
		authorizeInput:   transport.authorizeInput,
		transportDone:    guest.Done(),
		policy:           config.Policy,
		required:         stableStrings(spec.RequiredCapabilities),
		runtime:          "macos-app",
		targetCapability: windowDarwinTargetCapability,
		events:           make(chan sdk.EngineEvent, 8),
	}
	if _, err := session.ensureConnected(ctx); err != nil {
		return nil, errors.Join(err, session.Disconnect(context.WithoutCancel(ctx)))
	}
	return session, nil
}

func checkedMacOSWindowSelection(config Options) (NativeWindowOptions, error) {
	if config.Native.Window == nil {
		return NativeWindowOptions{}, errors.New("Jangolova Ext window driver requires native.window")
	}
	window := *config.Native.Window
	if window.ProcessID <= 0 || window.ProcessID > math.MaxInt32 || !validMacOSWindowID(window.WindowID) {
		return NativeWindowOptions{}, errors.New("Jangolova Ext window driver requires a processId and an Ext windowId")
	}
	if !slices.Contains(config.Policy.AllowedViewerSurfaces, "macos-viewer:"+window.WindowID) {
		return NativeWindowOptions{}, errors.New("Jangolova policy denied the selected macOS window")
	}
	return window, nil
}

func validMacOSWindowID(windowID string) bool {
	id, ok := strings.CutPrefix(windowID, "window:")
	return ok && id != "" && strings.TrimSpace(id) == id
}

func checkMacOSWindowBundle(pid int, policy PolicyLimits) error {
	if len(policy.AllowedBundleIDs) == 0 {
		return errors.New("Jangolova Ext window driver requires an allowed macOS application bundle")
	}
	bundle, err := macOSRunningBundleID(pid)
	if err != nil {
		return err
	}
	if !slices.Contains(policy.AllowedBundleIDs, bundle) {
		return errors.New("Jangolova policy denied the selected macOS application bundle")
	}
	return nil
}
