package display

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
)

const windowsTestSurface = "windows-viewer:" + wdTestWindow

func TestWindowsExtWindowDriverIsOptIn(t *testing.T) {
	target := sdk.EngineTarget{Kind: "windows-application"}
	for request, expected := range map[string]BackendName{
		"auto": BackendWindowsCooperative, string(BackendWindowsExtWindow): BackendWindowsExtWindow,
	} {
		backend, err := selectBackend(request, target)
		if err != nil || backend.Name() != expected {
			t.Fatalf("select %q = %v, %v, expected %s", request, backend, err, expected)
		}
	}
	if _, err := selectBackend(string(BackendWindowsExtWindow), sdk.EngineTarget{Kind: "macos-application"}); err == nil {
		t.Fatal("the Windows driver took a macOS target")
	}
}

func TestWindowsExtWindowRequiresTheSurfaceAndTheExecutable(t *testing.T) {
	for _, test := range []struct{ options, want string }{
		{`"native":{"window":{"processId":1,"windowId":"window:selected"}},"policy":{"allowedExecutableNames":["notepad.exe"],"allowedViewerSurfaces":["windows-viewer:window:control"]}`,
			"policy denied the selected Windows window"},
		{`"native":{"window":{"processId":1,"windowId":"window:selected"}},"policy":{"allowedViewerSurfaces":["windows-viewer:window:selected"]}`,
			"requires an allowed Windows executable"},
		{`"native":{"windowDiscovery":{"executable":"notepad.exe"}},"policy":{"allowedExecutableNames":["calc.exe"]}`, "requires approval"},
		{`"native":{"windowDiscovery":{"bundleId":"com.example.App"}},"policy":{"allowedBundleIds":["com.example.App"]}`, "requires a Windows executable"},
		{`"policy":{"allowedExecutableNames":["C:\\Windows\\notepad.exe"]}`, "invalid Jangolova allowed executable name"},
	} {
		_, err := (Adapter{}).Connect(t.Context(), sdk.EngineSpec{Options: json.RawMessage(`{"driver":"windows-ext-window",` + test.options + `}`)},
			sdk.EngineTarget{Kind: "windows-application"})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("connect with %s = %v, want %q", test.options, err, test.want)
		}
	}
	options, err := decodeOptions(json.RawMessage(`{"driver":"windows-ext-window","native":{"windowDiscovery":{"executable":"Notepad.EXE"}},
		"policy":{"allowedExecutableNames":["NOTEPAD.exe"]}}`))
	if err != nil || options.Native.WindowDiscovery.Executable != "notepad.exe" || !slices.Equal(options.Policy.AllowedExecutableNames, []string{"notepad.exe"}) {
		t.Fatalf("executable names keep their case: %+v, %v", options, err)
	}
}

func TestWindowsSurfacePackageMustActivateWindows(t *testing.T) {
	installed := func(operations ...plugin.Operation) store.Installed {
		var value store.Installed
		value.Manifest.Descriptor.Identity.Version = "1.4.0"
		value.Manifest.Descriptor.Contracts = []plugin.Contract{
			{ContractRef: plugin.ContractRef{Name: "ext.system.surface", Version: "v1"}},
			{ContractRef: extWindowContract, Operations: append(operations, plugin.Operation{Name: "ax-observe", Surface: "observation"})},
		}
		return value
	}
	if err := checkWindowsSurface(installed(windowsWindowOperations...)); err != nil {
		t.Fatalf("a package with more contracts and operations was refused: %v", err)
	}
	older := slices.DeleteFunc(slices.Clone(windowsWindowOperations), func(o plugin.Operation) bool { return o.Name == "activate" })
	if err := checkWindowsSurface(installed(older...)); !errors.Is(err, plugin.ErrUnsupported) || !strings.Contains(err.Error(), "activate") {
		t.Fatalf("a package without activate = %v", err)
	}
	if err := checkWindowsSurface(store.Installed{}); !errors.Is(err, plugin.ErrUnsupported) {
		t.Fatalf("a package without the contract = %v", err)
	}
}

func TestWindowsDiscoveryCoversEveryProcessOfTheExecutable(t *testing.T) {
	platform := *windowsExtWindow
	platform.runningApp = func(pid int) (string, error) {
		switch pid {
		case 41, 43:
			return "app.exe", nil
		case 44:
			return "other.exe", nil // the process ended and Windows used its ID again
		}
		return "", errors.New("gone")
	}
	title := "Notes — résumé.txt"
	guest := &extWindowTestGuest{call: func(op string, payload json.RawMessage, out any) error {
		var request struct {
			PID           int  `json:"pid"`
			IncludeTitles bool `json:"include_titles"`
		}
		if op != "discover" || json.Unmarshal(payload, &request) != nil || !request.IncludeTitles {
			t.Fatalf("unexpected %s %s", op, payload)
		}
		windows := []extWindowDescription{}
		if request.PID != 42 {
			window := wdTestDescription()
			window.PID, window.ID = request.PID, "window:"+string(rune('a'+request.PID-41))
			if request.PID == 41 {
				window.Title = title
			}
			windows = append(windows, window)
		}
		return extWindowTestResponse(t, out, map[string]any{"windows": windows})
	}}
	found, err := platform.candidates(t.Context(), guest, "app.exe", []int{41, 42, 43, 44})
	if err != nil || len(found) != 2 || found[0].ProcessID != 41 || found[1].ProcessID != 43 ||
		found[0].SurfaceID != "windows-viewer:window:a" || found[1].WindowID != "window:c" ||
		found[0].Title != title || found[1].Title != "" {
		t.Fatalf("candidates = %+v, %v", found, err)
	}
	if _, err := platform.candidates(t.Context(), guest, "app.exe", []int{44}); err == nil {
		t.Fatal("another program's windows were listed for the chosen process")
	}
	for _, title = range []string{"two\nlines", strings.Repeat("a", 1025)} {
		if _, err := platform.candidates(t.Context(), guest, "app.exe", []int{41}); err == nil {
			t.Fatalf("accepted the title %.20q", title)
		}
	}
}

func TestWindowsWindowTakesEveryInputKindAndActivates(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 10, 8))); err != nil {
		t.Fatal(err)
	}
	// Another window is in front, so Windows reports the input as denied for now.
	window := wdTestDescription()
	window.Features = extWindowFeatures{Capture: "available", Pointer: "denied", Keyboard: "denied", Accessibility: "unsupported",
		InputKinds: []string{"pointer-move", "pointer-click", "pointer-drag", "pointer-scroll", "keyboard-text", "keyboard-key"}}
	var posted []map[string]any
	var activateErr, inputErr error
	guest := &extWindowTestGuest{call: func(op string, request json.RawMessage, out any) error {
		switch op {
		case "discover":
			return extWindowTestResponse(t, out, map[string]any{"windows": []extWindowDescription{window}})
		case "bind", "describe":
			return extWindowTestResponse(t, out, window)
		case "capture":
			return extWindowTestResponse(t, out, map[string]any{
				"window": window.Handle, "capture": wdTestCapture,
				"geometry": map[string]any{"bounds": window.Bounds, "pixel_width": 10, "pixel_height": 8},
				"image":    map[string]any{"format": "image/png", "width": 10, "height": 8, "data": encoded.Bytes()},
			})
		case "input":
			var sent struct {
				Window, Capture string
				Input           map[string]any
			}
			if err := json.Unmarshal(request, &sent); err != nil || sent.Window != window.Handle || sent.Capture != wdTestCapture {
				t.Fatalf("input went elsewhere: %s, %v", request, err)
			}
			posted = append(posted, sent.Input)
			return inputErr
		case "activate":
			if string(request) != `{"window":"`+window.Handle+`"}` {
				t.Fatalf("activate asked for another window: %s", request)
			}
			return activateErr
		default:
			t.Fatalf("unexpected operation %s", op)
			return nil
		}
	}}
	transport, err := newExtWindowTransport(t.Context(), windowsExtWindow, guest, wdTestPID, wdTestWindow)
	if err != nil {
		t.Fatal(err)
	}
	// The session checks the hello and the capabilities as it does a cooperative app's.
	session := &nativeViewerSession{runtime: windowsExtWindow.runtime}
	capabilities, err := session.handshake(t.Context(), transport)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, capability := range capabilities {
		names = append(names, capability.Name)
		if capability.Runtime != "windows-viewer" || capability.Driver != contract.Driver("windows-viewer") {
			t.Fatalf("capability of another system: %+v", capability)
		}
	}
	if want := []string{"display.capture", "display.describe", "keyboard.press", "keyboard.type", "pointer.click",
		"pointer.drag", "pointer.move", "pointer.scroll", "window.activate"}; !slices.Equal(names, want) {
		t.Fatalf("capabilities = %v, want %v", names, want)
	}

	on := func(input map[string]any) map[string]any {
		input["surfaceId"] = windowsTestSurface
		return input
	}
	var described struct {
		Focused *bool `json:"focused"`
	}
	if err := wdTestAct(t, transport, "display.describe", on(map[string]any{}), &described); err != nil || described.Focused == nil || *described.Focused {
		t.Fatalf("describe = %+v, %v", described, err)
	}
	activateErr = &plugin.RemoteError{Code: "denied"}
	wdRequireError(t, wdTestAct(t, transport, "window.activate", on(map[string]any{}), nil), "denied")
	activateErr = nil
	if err := wdTestAct(t, transport, "window.activate", on(map[string]any{}), nil); err != nil {
		t.Fatal(err)
	}
	wdRequireError(t, wdTestAct(t, transport, "keyboard.type", on(map[string]any{"text": "a"}), nil), "stale_reference")
	var capture struct {
		CaptureID string `json:"captureId"`
	}
	if err := wdTestAct(t, transport, "display.capture", on(map[string]any{}), &capture); err != nil {
		t.Fatal(err)
	}
	captured := func(input map[string]any) map[string]any {
		input["captureId"] = capture.CaptureID
		return on(input)
	}
	for _, action := range []struct {
		name  string
		input map[string]any
	}{
		{"pointer.move", map[string]any{"x": 1, "y": 2}},
		{"pointer.click", map[string]any{"x": 1, "y": 2, "button": "right"}},
		{"pointer.drag", map[string]any{"startX": 1, "startY": 2, "endX": 3, "endY": 4}},
		{"pointer.scroll", map[string]any{"x": 1, "y": 2, "deltaY": -3}},
		{"keyboard.type", map[string]any{"text": "private né"}},
		{"keyboard.press", map[string]any{"key": "enter"}},
	} {
		if err := wdTestAct(t, transport, action.name, captured(action.input), nil); err != nil {
			t.Fatalf("%s: %v", action.name, err)
		}
	}
	point := map[string]any{"x": 1.0, "y": 2.0}
	if want := []map[string]any{
		{"kind": "pointer-move", "point": point},
		{"kind": "pointer-click", "point": point, "button": "right"},
		{"kind": "pointer-drag", "point": point, "end": map[string]any{"x": 3.0, "y": 4.0}},
		{"kind": "pointer-scroll", "point": point, "delta_y": -3.0},
		{"kind": "keyboard-text", "text": "private né"},
		{"kind": "keyboard-key", "key": "enter"},
	}; !reflect.DeepEqual(posted, want) {
		t.Fatalf("sent %v, want %v", posted, want)
	}
	for _, refused := range []struct {
		name  string
		input map[string]any
		code  string
	}{
		{"pointer.move", map[string]any{"x": 10, "y": 2}, "denied"},
		{"keyboard.type", map[string]any{"text": ""}, "invalid_request"},
		{"keyboard.type", map[string]any{"text": strings.Repeat("é", extWindowMaxTextRunes+1)}, "denied"},
		{"keyboard.press", map[string]any{"key": "a", "modifiers": []string{"control"}}, "unavailable"},
		{"ui.observe", map[string]any{"selector": map[string]any{}}, "unavailable"},
	} {
		wdRequireError(t, wdTestAct(t, transport, refused.name, captured(refused.input), nil), refused.code)
	}
	if len(posted) != 6 {
		t.Fatalf("refused input reached the guest: %v", posted[6:])
	}
	inputErr = &plugin.RemoteError{Code: "not_focused"}
	wdRequireError(t, wdTestAct(t, transport, "keyboard.type", captured(map[string]any{"text": "a"}), nil), "denied")

	events, err := transport.Call(t.Context(), sdk.MethodEvents, nil)
	if err != nil || !bytes.Contains(events, []byte(`"window.activated"`)) || !bytes.Contains(events, []byte(`"keyboard.type"`)) ||
		bytes.Contains(events, []byte("private")) {
		t.Fatalf("events lack an action or hold typed text: %s, %v", events, err)
	}
}
