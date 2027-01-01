package display

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jangolova/displaykit/sdk"
	"jangolova/displaykit/ui"
)

func TestMacOSExtWindowInspectionDoesNotCreateAnExtHome(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing-ext-home")
	t.Setenv("EXT_HOME", root)
	inspection := (Adapter{}).InspectEngine(t.Context())
	if !inspection.Available || contains(inspection.Capabilities, macOSExtWindow.targetCapability) || contains(inspection.Capabilities, windowsExtWindow.targetCapability) {
		t.Fatalf("inspection advertised the missing Ext adapter: %+v", inspection)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspection of the missing Ext home changed it: %v", err)
	}
}

func TestMacOSExtWindowDriverIsOptIn(t *testing.T) {
	target := sdk.EngineTarget{Kind: "macos-application"}
	for request, expected := range map[string]BackendName{
		"auto":                        BackendMacOSCooperative,
		string(BackendMacOSExtWindow): BackendMacOSExtWindow,
	} {
		backend, err := selectBackend(request, target)
		if err != nil || backend.Name() != expected {
			t.Fatalf("select %q = %v, %v, expected %s", request, backend, err, expected)
		}
	}
}

func TestMacOSExtWindowConnectRequiresAnExactSurfaceGrant(t *testing.T) {
	config := sdk.EngineSpec{Options: json.RawMessage(`{
		"driver":"macos-ext-window",
		"native":{"window":{"processId":1,"windowId":"window:selected"}},
		"policy":{"allowedBundleIds":["com.example.App"],"allowedViewerSurfaces":["macos-viewer:window:control"]}
	}`)}
	_, err := (Adapter{}).Connect(context.Background(), config, sdk.EngineTarget{Kind: "macos-application"})
	if err == nil || !strings.Contains(err.Error(), "policy denied the selected macOS window") {
		t.Fatalf("expected exact surface policy denial before opening Ext, got %v", err)
	}
}

func TestMacOSExtWindowRejectsRequestOwnedTrustHome(t *testing.T) {
	_, err := decodeOptions(json.RawMessage(`{
		"driver":"macos-ext-window",
		"native":{"window":{"processId":1,"windowId":"window:selected","extHome":"/test/other-home"}}
	}`))
	if err == nil || !strings.Contains(err.Error(), `unknown field "extHome"`) {
		t.Fatalf("expected request-owned trust home to be rejected, got %v", err)
	}
}

func TestMacOSWindowDiscoveryRequiresBundleApproval(t *testing.T) {
	spec := sdk.EngineSpec{Options: json.RawMessage(`{
		"driver":"macos-ext-window",
		"native":{"windowDiscovery":{"bundleId":"com.example.App"}},
		"policy":{"allowedBundleIds":["com.example.Other"]}
	}`)}
	_, err := (Adapter{}).Connect(t.Context(), spec, sdk.EngineTarget{Kind: "macos-application"})
	var failure *sdk.RemoteError
	if !errors.As(err, &failure) || failure.Code != "denied" {
		t.Fatalf("unapproved application discovery = %v", err)
	}
}

func TestMacOSWindowDiscoveryOmitsGuestHandlesAndDeniesActions(t *testing.T) {
	window := extWindowDescription{Handle: "private", ID: "window:selected", PID: 41, Bounds: extWindowBounds{Width: 10, Height: 20}}
	candidates, err := macOSExtWindow.processCandidates([]extWindowDescription{window}, 41)
	if err != nil || len(candidates) != 1 || candidates[0].WindowID != "window:selected" || candidates[0].SurfaceID != "macos-viewer:window:selected" {
		t.Fatalf("window candidates = %+v, %v", candidates, err)
	}
	description, err := json.Marshal(candidates)
	if err != nil {
		t.Fatal(err)
	}
	session := &extWindowDiscovery{description: description}
	output, err := session.Call(t.Context(), sdk.MethodDescribe, nil)
	if err != nil || strings.Contains(string(output), "private") {
		t.Fatalf("discovery describe = %s, %v", output, err)
	}
	if _, err := session.Call(t.Context(), sdk.MethodAct, nil); err == nil {
		t.Fatal("discovery accepted an action")
	}
	approval, err := session.Authorize(t.Context(), sdk.AuthorizeRequest{Action: "pointer.click"})
	if err != nil || approval.Authorized {
		t.Fatalf("discovery action authorization = %+v, %v", approval, err)
	}
	if err := session.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(t.Context(), sdk.MethodDescribe, nil); err == nil {
		t.Fatal("closed discovery returned a snapshot")
	}
	if _, err := macOSExtWindow.processCandidates([]extWindowDescription{window, window}, 41); err == nil {
		t.Fatal("duplicate window identities were accepted")
	}
	if _, err := macOSExtWindow.processCandidates([]extWindowDescription{window}, 42); err == nil {
		t.Fatal("a different process's window was accepted")
	}
}

func TestNativeViewerReportsEndedExtGuest(t *testing.T) {
	done := make(chan struct{})
	session := &nativeViewerSession{
		runtime:       "macos-app",
		connection:    nativeViewerTestTransport{},
		transportDone: done,
	}
	ctx := context.Background()
	if health := session.EngineHealth(ctx); health.Status != sdk.EngineHealthHealthy {
		t.Fatalf("health before guest exit = %s", health.Status)
	}
	close(done)
	if health := session.EngineHealth(ctx); health.Status != sdk.EngineHealthUnhealthy {
		t.Fatalf("health after guest exit = %s", health.Status)
	}
}

func TestMacOSExtWindowAuthorizationBindsTheSelectedWindow(t *testing.T) {
	transport := &extWindowTransport{
		platform:    macOSExtWindow,
		description: extWindowDescription{PID: 40},
		target:      ui.TargetRef{SurfaceID: "macos-viewer:window:selected", WindowID: "window:selected"},
	}
	session := &nativeViewerSession{
		policy: PolicyLimits{
			AllowedCapabilities:   []string{"pointer.click"},
			AllowedViewerSurfaces: []string{"macos-viewer:window:selected", "macos-viewer:window:control"},
		},
		capabilityNames: []string{"pointer.click"},
		authorizeInput:  transport.authorizeInput,
	}
	for _, test := range []struct {
		input string
		want  bool
	}{
		{`{"surfaceId":"macos-viewer:window:selected","processId":40}`, true},
		{`{"surfaceId":"macos-viewer:window:control","processId":40}`, false},
		{`{"surfaceId":"macos-viewer:window:selected","processId":41}`, false},
		{`{"surfaceId":"macos-viewer:window:selected","windowId":"window:control"}`, false},
	} {
		decision, err := session.Authorize(t.Context(), sdk.AuthorizeRequest{Action: "pointer.click", Input: json.RawMessage(test.input)})
		if err != nil || decision.Authorized != test.want {
			t.Fatalf("authorize %s = %+v, %v, want permitted %t", test.input, decision, err, test.want)
		}
	}
}
