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

// extWindowBackend operates one window of a running application through the
// installed Ext package of its system.
type extWindowBackend struct{ *extWindowPlatform }

func (b extWindowBackend) Name() BackendName { return b.backend }

func (extWindowBackend) Domains() []contract.Domain {
	return []contract.Domain{contract.DomainViewer}
}

func (b extWindowBackend) Compatible(target sdk.EngineTarget) bool {
	return target.Kind == b.targetKind
}

func (b extWindowBackend) Connect(
	ctx context.Context, spec sdk.EngineSpec, target sdk.EngineTarget, config Options,
) (sdk.EngineInstance, error) {
	if !b.Compatible(target) {
		return nil, fmt.Errorf("Jangolova Ext window driver requires target.kind %s", b.targetKind)
	}
	if config.Native.WindowDiscovery != nil {
		if len(spec.RequiredCapabilities) != 0 {
			return nil, extWindowError("invalid_request", "window discovery does not negotiate action capabilities")
		}
		return b.discover(ctx, *config.Native.WindowDiscovery, config.Policy)
	}
	selection, err := b.checkedSelection(config)
	if err != nil {
		return nil, err
	}
	apps := b.allowedApps(config.Policy)
	if err := b.checkApp(selection.ProcessID, apps); err != nil {
		return nil, err
	}
	guest, err := b.open(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("open reviewed Ext window adapter: %w", err)
	}
	transport, err := newExtWindowTransport(ctx, b.extWindowPlatform, guest, selection.ProcessID, selection.WindowID)
	if err != nil {
		return nil, errors.Join(err, guest.Close(context.WithoutCancel(ctx)))
	}
	if err := b.checkApp(selection.ProcessID, apps); err != nil {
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
		runtime:          b.runtime,
		targetCapability: b.targetCapability,
		events:           make(chan sdk.EngineEvent, 8),
	}
	if _, err := session.ensureConnected(ctx); err != nil {
		return nil, errors.Join(err, session.Disconnect(context.WithoutCancel(ctx)))
	}
	return session, nil
}

func (p *extWindowPlatform) checkedSelection(config Options) (NativeWindowOptions, error) {
	if config.Native.Window == nil {
		return NativeWindowOptions{}, errors.New("Jangolova Ext window driver requires native.window")
	}
	window := *config.Native.Window
	if window.ProcessID <= 0 || window.ProcessID > math.MaxInt32 || !validExtWindowID(window.WindowID) {
		return NativeWindowOptions{}, errors.New("Jangolova Ext window driver requires a processId and an Ext windowId")
	}
	if !slices.Contains(config.Policy.AllowedViewerSurfaces, p.surfacePrefix()+window.WindowID) {
		return NativeWindowOptions{}, fmt.Errorf("Jangolova policy denied the selected %s window", p.name)
	}
	return window, nil
}

func validExtWindowID(windowID string) bool {
	id, ok := strings.CutPrefix(windowID, "window:")
	return ok && id != "" && strings.TrimSpace(id) == id
}
