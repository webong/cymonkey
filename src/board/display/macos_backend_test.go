package display

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
)

type nativeViewerTestTransport struct {
	sdk.Caller
}

func (nativeViewerTestTransport) Close() error { return nil }

type nativeViewerTestCaller func(context.Context, string, json.RawMessage) (json.RawMessage, error)

func (c nativeViewerTestCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	return c(ctx, method, params)
}

func TestNativeViewerSessionAppliesPolicyWithoutCooperativeListener(t *testing.T) {
	const selected = "macos-viewer:selected"
	var opens, actions, closes int
	transport := nativeViewerTestTransport{Caller: nativeViewerTestCaller(func(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, error) {
		switch method {
		case sdk.MethodHello:
			return json.Marshal(contract.Hello{
				ProtocolVersion: contract.ProtocolVersion,
				Implementation:  contract.Implementation{Name: "test-viewer"},
				Domains:         []contract.Domain{contract.DomainViewer},
				Runtimes:        []string{"macos-app", "macos-viewer"},
				Drivers:         []contract.Driver{"macos-viewer"},
			})
		case sdk.MethodCapabilities:
			return json.Marshal([]contract.Capability{{
				Name: "pointer.click", Domain: contract.DomainViewer, Runtime: "macos-viewer", Driver: "macos-viewer",
				Support: contract.SupportMapped, Lifetime: contract.LifetimeAttachment,
				Persistence: contract.PersistenceSession, Effect: sdk.EffectWrite,
				InputSchema: objectSchema("surfaceId", "captureId", "x", "y"),
			}})
		case sdk.MethodAct:
			actions++
			return nil, &sdk.RemoteError{Code: "stale_reference", Message: "capture expired"}
		default:
			t.Fatalf("unexpected viewer method: %s", method)
			return nil, nil
		}
	})}
	session := &nativeViewerSession{
		openTransport:   func(context.Context) (sdk.Transport, error) { opens++; return transport, nil },
		closeAttachment: func(context.Context) error { closes++; return nil },
		policy:          PolicyLimits{AllowedViewerSurfaces: []string{selected}},
		required:        []string{"pointer.click"},
		runtime:         "macos-app", targetCapability: "target.macos-cooperative",
		events: make(chan sdk.EngineEvent, 8),
	}
	ctx := context.Background()
	if _, err := session.Call(ctx, sdk.MethodAct, json.RawMessage(`{"name":"pointer.click","input":{"surfaceId":"macos-viewer:control","captureId":"expired","x":1,"y":1}}`)); err == nil {
		t.Fatal("viewer allowed the control window")
	}
	_, err := session.Call(ctx, sdk.MethodAct, json.RawMessage(`{"name":"pointer.click","input":{"surfaceId":"`+selected+`","captureId":"expired","x":1,"y":1}}`))
	var remote *sdk.RemoteError
	if !errors.As(err, &remote) || remote.Code != "stale_reference" {
		t.Fatalf("viewer lost the adapter's stale reference error: %v", err)
	}
	if err := session.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ctx, sdk.MethodCapabilities, nil); err == nil {
		t.Fatal("viewer reopened a disconnected attachment")
	}
	if opens != 1 || actions != 1 || closes != 1 {
		t.Fatalf("viewer calls: opens=%d actions=%d closes=%d, want one each", opens, actions, closes)
	}
}

func TestMacOSCooperativeBackendHandshakesAndEnforcesBundlePolicy(t *testing.T) {
	spec := sdk.EngineSpec{Options: json.RawMessage(`{
		"domain":"viewer",
		"policy":{"allowedBundleIds":["com.example.Allowed"]}
	}`)}
	connected, err := (Adapter{Host: testHost()}).Connect(context.Background(), spec, sdk.EngineTarget{Kind: "macos-application"})
	if err != nil {
		t.Fatal(err)
	}
	defer connected.Disconnect(context.Background())
	launch := connected.(sdk.EngineCallerLaunchProvider).EngineCallerLaunch().Environment
	var actions atomic.Int32
	serveFakeMacOSHelper(t, launch, &actions)

	caller := connected.(sdk.Caller)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := caller.Call(ctx, "capabilities", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var capabilities []contract.Capability
	if err := json.Unmarshal(raw, &capabilities); err != nil || len(capabilities) != 1 || capabilities[0].Name != "app.command.invoke" {
		t.Fatalf("capabilities = %s, %v", raw, err)
	}
	if _, err := caller.Call(ctx, "act", json.RawMessage(`{
		"name":"app.command.invoke",
		"input":{"surfaceId":"macos:com.example.Denied:7","command":"play"}
	}`)); err == nil {
		t.Fatal("unallowlisted bundle action was accepted")
	}
	if _, err := caller.Call(ctx, "act", json.RawMessage(`{
		"name":"app.command.invoke",
		"input":{"surfaceId":"macos:com.example.Allowed:42","command":"play"}
	}`)); err != nil {
		t.Fatal(err)
	}
	if actions.Load() != 1 {
		t.Fatalf("native helper actions = %d", actions.Load())
	}
}

func TestMacOSSwiftHelperLive(t *testing.T) {
	executable := os.Getenv("CYMONKEY_MACOS_HELPER")
	if executable == "" {
		t.Skip("set CYMONKEY_MACOS_HELPER to the test-built Swift helper")
	}
	connected, err := (Adapter{Host: testHost()}).Connect(context.Background(), sdk.EngineSpec{Options: json.RawMessage(`{"domain":"viewer"}`)}, sdk.EngineTarget{Kind: "macos-application"})
	if err != nil {
		t.Fatal(err)
	}
	launch := connected.(sdk.EngineCallerLaunchProvider).EngineCallerLaunch().Environment
	configPath := filepath.Join(t.TempDir(), "helper.json")
	if err := os.WriteFile(configPath, []byte(`{
		"allowedBundleIds":["com.example.UnavailableFixture"],
		"appleEventCommands":[],
		"accessibility":{
			"allowedBundleIds":["com.example.UnavailableFixture"],
			"allowedWritableAttributes":[],"maxDepth":2,"maxResults":4,
			"promptForAccessibilityConsent":false
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable)
	command.Env = append(os.Environ(),
		"CYMONKEY_CONTROL_URL="+launch["JANGOLOVA_CONTROL_URL"],
		"CYMONKEY_CONTROL_TOKEN="+launch["JANGOLOVA_CONTROL_TOKEN"],
		"CYMONKEY_PROTOCOL="+launch["JANGOLOVA_CONTROL_PROTOCOL"],
		"CYMONKEY_CONFIG="+configPath,
	)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = connected.Disconnect(context.Background())
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := connected.(sdk.Caller).Call(ctx, "hello", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var hello contract.Hello
	if err := json.Unmarshal(raw, &hello); err != nil || hello.ProtocolVersion != contract.ProtocolVersion || !containsDomain(hello.Domains, contract.DomainViewer) {
		t.Fatalf("hello = %s, %v", raw, err)
	}
}

func serveFakeMacOSHelper(t *testing.T, environment map[string]string, actions *atomic.Int32) {
	t.Helper()
	header := http.Header{"Authorization": []string{"Bearer " + environment["JANGOLOVA_CONTROL_TOKEN"]}}
	connection, _, err := websocket.DefaultDialer.Dial(environment["JANGOLOVA_CONTROL_URL"], header)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	go func() {
		for {
			var request struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := connection.ReadJSON(&request); err != nil {
				return
			}
			var result any
			switch request.Method {
			case "hello":
				result = contract.Hello{
					ProtocolVersion: contract.ProtocolVersion,
					Implementation:  contract.Implementation{Name: "fake-macos-helper"},
					Domains:         []contract.Domain{contract.DomainViewer},
					Runtimes:        []string{"macos-app"},
					Drivers:         []contract.Driver{contract.DriverMacOSAppleEvents},
				}
			case "capabilities":
				result = []contract.Capability{{
					Name: "app.command.invoke", Domain: contract.DomainViewer, Runtime: "macos-app",
					Driver: contract.DriverMacOSAppleEvents, Support: contract.SupportMapped,
					Lifetime: contract.LifetimeAttachment, Persistence: contract.PersistenceSession,
					Effect: "external", InputSchema: objectSchema("surfaceId", "command"),
				}}
			case "act":
				actions.Add(1)
				result = map[string]any{"ok": true}
			case "describe":
				result = map[string]any{"revision": "1", "surfaces": []any{}, "augmentations": []any{}}
			case "events":
				result = map[string]any{"events": []any{}, "cursor": "0"}
			}
			if err := connection.WriteJSON(map[string]any{"id": request.ID, "result": result}); err != nil {
				return
			}
		}
	}()
}
