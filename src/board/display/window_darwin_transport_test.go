package display

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"reflect"
	"slices"
	"strings"
	"testing"

	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
	"jangolova/displaykit/ui"
)

const (
	wdTestWindow     = "window:test-selected"
	wdTestSurface    = "macos-viewer:" + wdTestWindow
	wdTestWindowUUID = "00000000-0000-4000-8000-000000000001"
	wdTestCapture    = "00000000-0000-4000-8000-000000000002"
	wdTestElement    = "00000000-0000-4000-8000-000000000003"
	wdTestPID        = 123
)

type windowDarwinTestGuest struct {
	call   func(string, json.RawMessage, any) error
	closed int
}

func (g *windowDarwinTestGuest) Call(_ context.Context, op string, payload, out any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return g.call(op, data, out)
}

func (g *windowDarwinTestGuest) Close(context.Context) error {
	g.closed++
	return nil
}

func windowDarwinTestResponse(t *testing.T, out, response any) error {
	t.Helper()
	data, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
	return nil
}

func wdTestDescription() windowDarwinDescription {
	value := windowDarwinDescription{Handle: wdTestWindowUUID, ID: wdTestWindow, PID: wdTestPID,
		Bounds: windowDarwinBounds{X: -5, Y: 0, Width: 5, Height: 4}}
	value.Features.Capture, value.Features.Pointer = "available", "available"
	value.Features.Accessibility, value.Features.Keyboard = "available", "unsupported"
	return value
}

func wdTestBind(t *testing.T, guest *windowDarwinTestGuest) *windowDarwinTransport {
	t.Helper()
	next := guest.call
	guest.call = func(op string, payload json.RawMessage, out any) error {
		switch op {
		case "discover":
			if string(payload) != `{"pid":123,"limit":256}` {
				t.Fatalf("discovery request = %s", payload)
			}
			control := wdTestDescription()
			control.Handle, control.ID = "00000000-0000-4000-8000-000000000004", "window:control"
			return windowDarwinTestResponse(t, out, map[string]any{"windows": []windowDarwinDescription{control, wdTestDescription()}})
		case "bind", "describe":
			if string(payload) != `{"window":"`+wdTestWindowUUID+`"}` {
				t.Fatalf("%s requested another window: %s", op, payload)
			}
			return windowDarwinTestResponse(t, out, wdTestDescription())
		default:
			return next(op, payload, out)
		}
	}
	transport, err := newWindowDarwinTransport(t.Context(), guest, wdTestPID, wdTestWindow)
	if err != nil {
		t.Fatal(err)
	}
	return transport
}

func wdTestAct(t *testing.T, transport *windowDarwinTransport, name string, input map[string]any, out any) error {
	t.Helper()
	data, err := json.Marshal(map[string]any{"name": name, "input": input})
	if err != nil {
		t.Fatal(err)
	}
	result, err := transport.Call(t.Context(), sdk.MethodAct, data)
	if err == nil && out != nil {
		return json.Unmarshal(result, out)
	}
	return err
}

func wdRequireError(t *testing.T, err error, want string) {
	t.Helper()
	var failure *sdk.RemoteError
	if !errors.As(err, &failure) || failure.Code != want {
		t.Fatalf("expected %s, got %v", want, err)
	}
}

func TestWindowDarwinRejectsAmbiguousOrChangedWindow(t *testing.T) {
	for _, test := range []struct {
		name      string
		duplicate bool
	}{
		{"ambiguous discovery", true},
		{"different bind result", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			guest := &windowDarwinTestGuest{call: func(op string, _ json.RawMessage, out any) error {
				description := wdTestDescription()
				switch op {
				case "discover":
					windows := []windowDarwinDescription{description}
					if test.duplicate {
						windows = append(windows, description)
					}
					return windowDarwinTestResponse(t, out, map[string]any{"windows": windows})
				case "bind":
					if test.duplicate {
						t.Fatal("ambiguous discovery reached the bind operation")
					}
					description.PID++
					return windowDarwinTestResponse(t, out, description)
				default:
					t.Fatalf("unexpected operation %s", op)
					return nil
				}
			}}
			_, err := newWindowDarwinTransport(t.Context(), guest, wdTestPID, wdTestWindow)
			wdRequireError(t, err, "stale_reference")
		})
	}
}

func TestWindowDarwinCaptureWithoutExactAccessibilitySupport(t *testing.T) {
	window := wdTestDescription()
	window.Features.Pointer, window.Features.Accessibility = "unsupported", "unsupported"
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 10, 8))); err != nil {
		t.Fatal(err)
	}
	guest := &windowDarwinTestGuest{call: func(op string, request json.RawMessage, out any) error {
		switch op {
		case "discover":
			return windowDarwinTestResponse(t, out, map[string]any{"windows": []windowDarwinDescription{window}})
		case "bind", "describe":
			return windowDarwinTestResponse(t, out, window)
		case "capture":
			var requested windowDarwinRequest
			if err := json.Unmarshal(request, &requested); err != nil || requested.Window != window.Handle {
				t.Fatalf("capture did not target the selected window: %s, %v", request, err)
			}
			return windowDarwinTestResponse(t, out, map[string]any{
				"window": window.Handle, "capture": wdTestCapture,
				"geometry": map[string]any{"bounds": window.Bounds, "pixel_width": 10, "pixel_height": 8},
				"image":    map[string]any{"format": "image/png", "width": 10, "height": 8, "data": imageData.Bytes()},
			})
		default:
			t.Fatalf("unexpected guest operation %s", op)
			return nil
		}
	}}
	transport, err := newWindowDarwinTransport(t.Context(), guest, wdTestPID, wdTestWindow)
	if err != nil {
		t.Fatal(err)
	}
	transport.allowedWritableAttributes = map[string]struct{}{"AXValue": {}}
	transport.openQueryGuest = func(context.Context) (windowDarwinGuest, error) {
		t.Fatal("unsupported Accessibility opened a query guest")
		return nil, nil
	}

	var capabilities []contract.Capability
	raw, err := transport.Call(t.Context(), sdk.MethodCapabilities, nil)
	if err != nil || json.Unmarshal(raw, &capabilities) != nil || contract.ValidateCapabilities(capabilities) != nil {
		t.Fatalf("invalid capabilities: %s, %v", raw, err)
	}
	if len(capabilities) != 2 || capabilities[0].Name != "display.describe" || capabilities[1].Name != "display.capture" {
		t.Fatalf("expected capture and describe only: %s", raw)
	}
	var description struct {
		contract.Description
		Consent map[string]string `json:"consent"`
	}
	raw, err = transport.Call(t.Context(), sdk.MethodDescribe, nil)
	if err != nil || json.Unmarshal(raw, &description) != nil || len(description.Surfaces) != 1 ||
		description.Surfaces[0].ID != wdTestSurface || description.Consent["screenCapture"] != "granted" ||
		description.Consent["accessibility"] != "unavailable" {
		t.Fatalf("unexpected window description: %s, %v", raw, err)
	}
	var capture struct {
		CaptureID string `json:"captureId"`
		Data      []byte `json:"base64Data"`
	}
	input := map[string]any{"surfaceId": wdTestSurface}
	if err := wdTestAct(t, transport, "display.capture", input, &capture); err != nil ||
		capture.CaptureID == "" || !bytes.Equal(capture.Data, imageData.Bytes()) {
		t.Fatalf("capture failed: %v", err)
	}
	wdRequireError(t, wdTestAct(t, transport, "ui.query", map[string]any{"surfaceId": wdTestSurface, "selector": map[string]any{}}, nil), "unavailable")
	input["captureId"], input["x"], input["y"] = capture.CaptureID, 8, 7
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "unavailable")
}

func TestWindowDarwinCaptureAndPointerReceipts(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 10, 8))); err != nil {
		t.Fatal(err)
	}
	var posted []windowDarwinPointerInput
	var closed int
	var inputErr error
	guest := &windowDarwinTestGuest{call: func(op string, request json.RawMessage, out any) error {
		switch op {
		case "capture":
			return windowDarwinTestResponse(t, out, map[string]any{
				"window": wdTestWindowUUID, "capture": wdTestCapture,
				"geometry": map[string]any{"bounds": wdTestDescription().Bounds, "pixel_width": 10, "pixel_height": 8},
				"image":    map[string]any{"format": "image/png", "width": 10, "height": 8, "data": encoded.Bytes()},
			})
		case "input":
			var input struct {
				Window  string                   `json:"window"`
				Capture string                   `json:"capture"`
				Input   windowDarwinPointerInput `json:"input"`
			}
			if err := json.Unmarshal(request, &input); err != nil {
				t.Fatal(err)
			}
			if input.Window != wdTestWindowUUID || input.Capture != wdTestCapture {
				t.Fatalf("misbound pointer event %+v", input)
			}
			posted = append(posted, input.Input)
			return inputErr
		case "close":
			closed++
			return nil
		default:
			t.Fatalf("unexpected guest operation %s", op)
			return nil
		}
	}}
	transport := wdTestBind(t, guest)
	var capabilities []contract.Capability
	raw, err := transport.Call(t.Context(), sdk.MethodCapabilities, nil)
	if err != nil || json.Unmarshal(raw, &capabilities) != nil || contract.ValidateCapabilities(capabilities) != nil || slices.ContainsFunc(capabilities, func(capability contract.Capability) bool {
		return strings.HasPrefix(capability.Name, "keyboard.") || capability.Name == "pointer.move" || capability.Name == "ui.attribute.set"
	}) {
		t.Fatalf("unexpected capabilities %s: %v", raw, err)
	}
	for _, name := range []string{"pointer.click", "pointer.drag", "pointer.scroll"} {
		if !slices.ContainsFunc(capabilities, func(capability contract.Capability) bool { return capability.Name == name }) {
			t.Fatalf("missing capability %s: %s", name, raw)
		}
	}
	var capture struct {
		CaptureID       string       `json:"captureId"`
		Target          ui.TargetRef `json:"target"`
		Data            []byte       `json:"base64Data"`
		CoordinateSpace string       `json:"coordinateSpace"`
	}
	if err := wdTestAct(t, transport, "display.capture", map[string]any{"surfaceId": wdTestSurface}, &capture); err != nil {
		t.Fatal(err)
	}
	if capture.Target != transport.target || capture.CaptureID == wdTestCapture || capture.CaptureID == "" ||
		capture.CoordinateSpace != "window-local-pixels" || !bytes.Equal(capture.Data, encoded.Bytes()) {
		t.Fatalf("capture did not preserve the public receipt: %+v", capture)
	}
	input := map[string]any{"surfaceId": wdTestSurface, "captureId": capture.CaptureID, "x": 8, "y": 7}
	wdRequireError(t, wdTestAct(t, transport, "pointer.move", input, nil), "unavailable")
	if len(posted) != 0 {
		t.Fatalf("standalone move reached the Ext guest: %+v", posted)
	}
	for _, action := range []struct {
		name  string
		input map[string]any
	}{
		{"pointer.click", input},
		{"pointer.drag", map[string]any{"startX": 1, "startY": 6, "endX": 9, "endY": 0}},
		{"pointer.scroll", map[string]any{"x": 7, "y": 2, "deltaY": -17}},
	} {
		action.input["surfaceId"], action.input["captureId"] = wdTestSurface, capture.CaptureID
		var receipt ui.ActionReceipt
		if err := wdTestAct(t, transport, action.name, action.input, &receipt); err != nil ||
			receipt.Target != transport.target || receipt.ObservationID != capture.CaptureID || receipt.Dispatch != "dispatched" {
			t.Fatalf("%s dispatch receipt = %+v: %v", action.name, receipt, err)
		}
	}
	input["pid"] = wdTestPID + 1
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "denied")
	delete(input, "pid")
	input["window"] = "window:control"
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "denied")
	delete(input, "window")
	wdRequireError(t, wdTestAct(t, transport, "keyboard.type", input, nil), "unavailable")
	if err := wdTestAct(t, transport, "display.capture", map[string]any{"surfaceId": wdTestSurface}, &capture); err != nil {
		t.Fatal(err)
	}
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "stale_reference")
	input["captureId"] = capture.CaptureID
	inputErr = &plugin.RemoteError{Code: "not_focused"}
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "denied")
	inputErr = &plugin.RemoteError{Code: "stale"}
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "stale_reference")
	wdRequireError(t, wdTestAct(t, transport, "pointer.click", input, nil), "stale_reference")
	click := windowDarwinPointerInput{Kind: "pointer-click", Point: windowDarwinPoint{8, 7}}
	scrollDelta := -17
	want := []windowDarwinPointerInput{
		click,
		{Kind: "pointer-drag", Point: windowDarwinPoint{1, 6}, End: &windowDarwinPoint{9, 0}},
		{Kind: "pointer-scroll", Point: windowDarwinPoint{7, 2}, DeltaY: &scrollDelta},
		click,
		click,
	}
	if !reflect.DeepEqual(posted, want) {
		t.Fatalf("unexpected pointer operations: got %+v, want %+v", posted, want)
	}
	if err := transport.Close(); err != nil {
		t.Fatal(err)
	}
	if err := transport.Close(); err != nil || closed != 1 || guest.closed != 1 {
		t.Fatalf("guest closure = %d protocol, %d transport: %v", closed, guest.closed, err)
	}
}

func TestWindowDarwinAXReceiptsAndTypedReadback(t *testing.T) {
	var operations []string
	var mutationErr error
	guest := &windowDarwinTestGuest{call: func(op string, request json.RawMessage, out any) error {
		operations = append(operations, op)
		if !bytes.Contains(request, []byte(`"window":"`+wdTestWindowUUID+`"`)) {
			t.Fatalf("%s did not bind the approved window: %s", op, request)
		}
		switch op {
		case "ax-observe":
			var limits struct {
				Depth     int `json:"max_depth"`
				Elements  int `json:"max_elements"`
				TimeoutMS int `json:"timeout_ms"`
			}
			if err := json.Unmarshal(request, &limits); err != nil || limits.Depth != 16 || limits.Elements != 512 || limits.TimeoutMS != 2000 {
				t.Fatalf("unexpected browser-capable AX traversal limits: %s, %v", request, err)
			}
			return json.Unmarshal([]byte(`{"status":{"state":"complete"},"elements":[{"element":"`+wdTestElement+`","attributes":{
				"AXRole":{"kind":"string","value":"AXTextField"}, "AXIdentifier":{"kind":"string","value":"selected-field"},
				"AXValue":{"kind":"string","value":"initial"}, "AXPosition":{"kind":"point","x":0,"y":1},
				"AXSize":{"kind":"size","width":25,"height":5}},"actions":["AXPress"],"writable_attributes":["AXValue","AXPosition"]}]}`), out)
		case "ax-set", "ax-perform":
			if !bytes.Contains(request, []byte(`"element":"`+wdTestElement+`"`)) {
				t.Fatalf("%s used a foreign element: %s", op, request)
			}
			if op == "ax-set" && !bytes.Contains(request, []byte(`"value":{"kind":"boolean","value":false}`)) {
				t.Fatalf("false was not passed through as a typed value: %s", request)
			}
			return mutationErr
		case "ax-read":
			return json.Unmarshal([]byte(`{"value":{"kind":"boolean","value":false}}`), out)
		default:
			t.Fatalf("unexpected operation %s", op)
			return nil
		}
	}}
	transport := wdTestBind(t, guest)
	transport.allowedWritableAttributes = map[string]struct{}{"AXValue": {}}
	selection := map[string]any{"surfaceId": wdTestSurface, "selector": map[string]any{"windowId": wdTestWindow}}
	var observed ui.Observation
	if err := wdTestAct(t, transport, "ui.observe", selection, &observed); err != nil || len(observed.Elements) != 1 {
		t.Fatalf("observation = %+v: %v", observed, err)
	}
	element := observed.Elements[0]
	if element.ID == wdTestElement || element.Identifier != "selected-field" || element.Bounds == nil || element.Bounds.Width != 25 ||
		!reflect.DeepEqual(element.SettableAttributes, []string{"AXValue"}) || observed.Target != transport.target {
		t.Fatalf("observation did not preserve the selected element and policy: %+v", observed)
	}
	input := map[string]any{"surfaceId": wdTestSurface, "target": observed.Target, "observationId": observed.ID,
		"elementId": element.ID, "attribute": "AXValue", "value": false}
	var receipt ui.ActionReceipt
	if err := wdTestAct(t, transport, "ui.attribute.set", input, &receipt); err != nil ||
		string(receipt.Output) != `{"ok":true,"readback":false,"readbackState":"matches"}` {
		t.Fatalf("attribute receipt = %+v: %v", receipt, err)
	}
	input["attribute"] = "AXPosition"
	wdRequireError(t, wdTestAct(t, transport, "ui.attribute.set", input, nil), "denied")
	input["action"] = "AXPress"
	mutationErr = &plugin.RemoteError{Code: "stale"}
	wdRequireError(t, wdTestAct(t, transport, "ui.action.invoke", input, nil), "stale_reference")
	var replacement ui.Observation
	if err := wdTestAct(t, transport, "ui.observe", selection, &replacement); err != nil || len(replacement.Elements) != 1 || replacement.Elements[0].ID == element.ID {
		t.Fatalf("replacement observation = %+v: %v", replacement, err)
	}
	wdRequireError(t, wdTestAct(t, transport, "ui.action.invoke", input, nil), "stale_reference")
	if !slices.Equal(operations, []string{"ax-observe", "ax-set", "ax-read", "ax-perform", "ax-observe"}) {
		t.Fatalf("unexpected calls %v", operations)
	}
	events, err := transport.Call(t.Context(), sdk.MethodEvents, nil)
	if err != nil || !bytes.Contains(events, []byte(`"type":"ui.attribute.updated"`)) || bytes.Contains(events, []byte(`"value"`)) {
		t.Fatalf("missing or excessive Accessibility audit data: %s %v", events, err)
	}
}

func TestWindowDarwinQueryKeepsPrimaryObservationLive(t *testing.T) {
	const queryWindow = "00000000-0000-4000-8000-000000000040"
	const queryElement = "00000000-0000-4000-8000-000000000041"
	var primaryCalls, queryCalls []string
	observation := func(element string, out any) error {
		return json.Unmarshal([]byte(`{"status":{"state":"complete"},"elements":[{"element":"`+element+
			`","attributes":{"AXRole":{"kind":"string","value":"AXButton"}},"actions":["AXPress"],"writable_attributes":[]}]}`), out)
	}
	primary := &windowDarwinTestGuest{call: func(op string, request json.RawMessage, out any) error {
		primaryCalls = append(primaryCalls, op)
		switch op {
		case "ax-observe":
			return observation(wdTestElement, out)
		case "ax-perform":
			if !bytes.Contains(request, []byte(wdTestWindowUUID)) || !bytes.Contains(request, []byte(wdTestElement)) {
				t.Fatalf("perform did not use primary target and element: %s", request)
			}
		case "close":
		default:
			t.Fatalf("unknown primary operation %s", op)
		}
		return nil
	}}
	queryGuest := &windowDarwinTestGuest{call: func(op string, request json.RawMessage, out any) error {
		queryCalls = append(queryCalls, op)
		description := wdTestDescription()
		description.Handle = queryWindow
		if op != "discover" && !bytes.Contains(request, []byte(queryWindow)) {
			t.Fatalf("query guest used another window handle: %s", request)
		}
		switch op {
		case "discover":
			return windowDarwinTestResponse(t, out, map[string]any{"windows": []windowDarwinDescription{description}})
		case "bind":
			return windowDarwinTestResponse(t, out, description)
		case "ax-observe":
			return observation(queryElement, out)
		case "ax-perform":
			if !bytes.Contains(request, []byte(queryElement)) {
				t.Fatalf("perform did not use query element: %s", request)
			}
		case "close":
		default:
			t.Fatalf("unknown query operation %s", op)
		}
		return nil
	}}
	transport := wdTestBind(t, primary)
	opened := 0
	transport.openQueryGuest = func(context.Context) (windowDarwinGuest, error) {
		opened++
		return queryGuest, nil
	}
	selection := map[string]any{"surfaceId": wdTestSurface, "selector": map[string]any{"windowId": wdTestWindow}}
	var observed ui.Observation
	if err := wdTestAct(t, transport, "ui.observe", selection, &observed); err != nil || len(observed.Elements) != 1 {
		t.Fatalf("observe failed: %+v %v", observed, err)
	}
	var firstQuery, latestQuery []ui.Element
	if err := wdTestAct(t, transport, "ui.query", selection, &firstQuery); err != nil || len(firstQuery) != 1 {
		t.Fatalf("first query failed: %v %v", firstQuery, err)
	}
	if err := wdTestAct(t, transport, "ui.query", selection, &latestQuery); err != nil || len(latestQuery) != 1 || firstQuery[0].ID == latestQuery[0].ID {
		t.Fatalf("latest query failed: %v %v", latestQuery, err)
	}
	bound := map[string]any{"surfaceId": wdTestSurface, "target": observed.Target, "observationId": observed.ID,
		"elementId": observed.Elements[0].ID, "action": "AXPress"}
	wdRequireError(t, wdTestAct(t, transport, "ui.action.invoke", map[string]any{"surfaceId": wdTestSurface,
		"elementId": firstQuery[0].ID, "action": "AXPress"}, nil), "stale_reference")
	if err := wdTestAct(t, transport, "ui.action.invoke", bound, nil); err != nil {
		t.Fatalf("query superseded primary observation: %v", err)
	}
	if err := wdTestAct(t, transport, "ui.action.invoke", map[string]any{"surfaceId": wdTestSurface,
		"elementId": latestQuery[0].ID, "action": "AXPress"}, nil); err != nil {
		t.Fatalf("legacy query element could not perform its action: %v", err)
	}
	bound["elementId"] = latestQuery[0].ID
	wdRequireError(t, wdTestAct(t, transport, "ui.action.invoke", bound, nil), "stale_reference")
	if err := transport.Close(); err != nil || opened != 1 || primary.closed != 1 || queryGuest.closed != 1 {
		t.Fatalf("sessions were not cleaned up exactly once: query opened %d, primary closed %d, query closed %d: %v", opened, primary.closed, queryGuest.closed, err)
	}
	if !slices.Equal(primaryCalls, []string{"ax-observe", "ax-perform", "close"}) ||
		!slices.Equal(queryCalls, []string{"discover", "bind", "ax-observe", "ax-observe", "ax-perform", "close"}) {
		t.Fatalf("wrong guest routing: primary %v query %v", primaryCalls, queryCalls)
	}
}
