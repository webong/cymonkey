package display

import (
	"context"
	"errors"

	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
)

// windowsCooperativeBackend intentionally shares the authenticated helper
// transport with macOS. It does not call Win32 or inject input from the
// provider process; those operations stay inside the owner-launched helper.
type windowsCooperativeBackend struct{}

func (windowsCooperativeBackend) Name() BackendName { return BackendWindowsCooperative }
func (windowsCooperativeBackend) Domains() []contract.Domain {
	return []contract.Domain{contract.DomainViewer}
}
func (windowsCooperativeBackend) Compatible(target sdk.EngineTarget) bool {
	return target.Kind == "windows-application"
}

func (windowsCooperativeBackend) Connect(
	_ context.Context,
	spec sdk.EngineSpec,
	target sdk.EngineTarget,
	config Options,
) (sdk.EngineInstance, error) {
	if target.Kind != "windows-application" {
		return nil, errors.New("Jangolova Windows backend requires target.kind windows-application")
	}
	return newCooperativeViewer(spec, config, "windows-app", "target.windows-cooperative", "Windows")
}
