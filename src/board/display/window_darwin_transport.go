package display

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
	"jangolova/displaykit/ui"
)

const (
	windowDarwinSurfacePrefix = "macos-viewer:"
	windowDarwinMaxPixels     = 16_777_216
	windowDarwinMaxPNGBytes   = 2 << 20
	windowDarwinReceiptTTL    = 15 * time.Second
	windowDarwinTimeoutMS     = 3000
	windowDarwinViewerDriver  = contract.Driver("macos-viewer")
)

var windowDarwinHandlePattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type windowDarwinBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type windowDarwinDescription struct {
	Handle   string             `json:"window"`
	ID       string             `json:"id"`
	PID      int                `json:"pid"`
	Bounds   windowDarwinBounds `json:"bounds"`
	Features struct {
		Capture       string `json:"capture"`
		Pointer       string `json:"pointer"`
		Keyboard      string `json:"keyboard"`
		Accessibility string `json:"accessibility"`
	} `json:"features"`
}

type windowDarwinRequest struct {
	Window string `json:"window"`
}

type windowDarwinTransport struct {
	mu                        sync.Mutex
	guest                     windowDarwinGuest
	description               windowDarwinDescription
	target                    ui.TargetRef
	capture                   *windowDarwinCaptureReceipt
	ax                        windowDarwinAXSession
	queryAX                   *windowDarwinAXSession
	openQueryGuest            func(context.Context) (windowDarwinGuest, error)
	allowedWritableAttributes map[string]struct{}
	events                    []windowDarwinEvent
	nextEvent                 uint64
	closed                    bool
}

var _ sdk.Transport = (*windowDarwinTransport)(nil)

// newWindowDarwinTransport binds one already-approved Ext window observation.
// The caller owns guest cleanup if discovery or bind fails.
func newWindowDarwinTransport(ctx context.Context, guest windowDarwinGuest, pid int, windowID string) (*windowDarwinTransport, error) {
	bound, err := bindWindowDarwin(ctx, guest, pid, windowID)
	if err != nil {
		return nil, err
	}
	return &windowDarwinTransport{
		guest: guest, description: bound,
		ax: windowDarwinAXSession{guest: guest, window: bound.Handle},
		target: ui.TargetRef{
			SurfaceID: windowDarwinSurfacePrefix + windowID, ProducerID: rand.Text(),
			// The opaque Ext observation ID already binds the process birth and window.
			ProcessGeneration: windowID, WindowID: windowID,
		},
	}, nil
}

func bindWindowDarwin(ctx context.Context, guest windowDarwinGuest, pid int, windowID string) (windowDarwinDescription, error) {
	if guest == nil || pid < 1 || pid > math.MaxInt32 || !strings.HasPrefix(windowID, "window:") || windowID == "window:" {
		return windowDarwinDescription{}, windowDarwinError("invalid_request", "a positive PID and an approved Ext window ID are required")
	}
	candidates, err := discoverWindowDarwin(ctx, guest, pid)
	if err != nil {
		return windowDarwinDescription{}, err
	}
	var selected string
	for _, candidate := range candidates {
		if candidate.ID != windowID || candidate.PID != pid {
			continue
		}
		if selected != "" || !windowDarwinHandlePattern.MatchString(candidate.Handle) {
			return windowDarwinDescription{}, windowDarwinError("stale_reference", "approved window discovery is ambiguous or invalid")
		}
		selected = candidate.Handle
	}
	if selected == "" {
		return windowDarwinDescription{}, windowDarwinError("stale_reference", "approved window is no longer discoverable")
	}
	var bound windowDarwinDescription
	if err := guest.Call(ctx, "bind", windowDarwinRequest{selected}, &bound); err != nil {
		return windowDarwinDescription{}, windowDarwinGuestError(err)
	}
	if err := validateWindowDarwinDescription(bound, pid, windowID); err != nil {
		return windowDarwinDescription{}, err
	}
	return bound, nil
}

func discoverWindowDarwin(ctx context.Context, guest windowDarwinGuest, pid int) ([]windowDarwinDescription, error) {
	var result struct {
		Windows []windowDarwinDescription `json:"windows"`
	}
	err := guest.Call(ctx, "discover", struct {
		PID   int `json:"pid"`
		Limit int `json:"limit"`
	}{pid, 256}, &result)
	return result.Windows, windowDarwinGuestError(err)
}

func validateWindowDarwinDescription(description windowDarwinDescription, pid int, id string) error {
	if description.PID != pid || description.ID != id || !windowDarwinHandlePattern.MatchString(description.Handle) {
		return windowDarwinError("stale_reference", "Ext window description does not match the approved target")
	}
	if description.Bounds.Width < 1 || description.Bounds.Height < 1 {
		return windowDarwinError("native_failure", "Ext returned invalid window dimensions")
	}
	for _, status := range []string{description.Features.Capture, description.Features.Pointer, description.Features.Keyboard, description.Features.Accessibility} {
		switch status {
		case "available", "denied", "unsupported":
		default:
			return windowDarwinError("native_failure", "Ext returned an invalid window capability status")
		}
	}
	return nil
}

func (t *windowDarwinTransport) Call(ctx context.Context, method string, raw json.RawMessage) (json.RawMessage, error) {
	// The guest shares one active capture and AX snapshot across calls.
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.closed {
		return nil, windowDarwinError("stale_reference", "viewer attachment is closed")
	}
	var result any
	var err error
	switch method {
	case sdk.MethodHello:
		result = contract.Hello{
			ProtocolVersion: contract.ProtocolVersion,
			Implementation:  contract.Implementation{Name: "cymonkey-window-darwin"},
			Domains:         []contract.Domain{contract.DomainViewer},
			Runtimes:        []string{"macos-app", "macos-viewer"},
			Drivers:         []contract.Driver{windowDarwinViewerDriver, contract.DriverMacOSAccessibility},
			Features:        []string{"events.cursor", "consent.negotiated"},
		}
	case sdk.MethodCapabilities:
		result = t.capabilities()
	case sdk.MethodDescribe:
		result, err = t.describe(ctx)
	case sdk.MethodEvents:
		result = t.readEvents(raw)
	case sdk.MethodAct:
		result, err = t.act(ctx, raw)
	default:
		return nil, windowDarwinError("invalid_request", "unknown viewer method")
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func (t *windowDarwinTransport) capabilities() []contract.Capability {
	features := t.description.Features
	viewer := func(name, effect string, required ...string) contract.Capability {
		capability := macOSCapability(name, windowDarwinViewerDriver, effect, objectSchema(required...))
		capability.Runtime = "macos-viewer"
		return capability
	}
	capabilities := []contract.Capability{viewer("display.describe", "read", "surfaceId")}
	if features.Capture == "available" {
		capabilities = append(capabilities, viewer("display.capture", "read", "surfaceId"))
		if features.Pointer == "available" {
			for _, action := range []string{"pointer.click", "pointer.drag", "pointer.scroll"} {
				capabilities = append(capabilities, viewer(action, "write", "surfaceId", "captureId"))
			}
		}
	}
	if features.Accessibility == "available" {
		ax := func(name, effect string, required ...string) contract.Capability {
			return macOSCapability(name, contract.DriverMacOSAccessibility, effect, objectSchema(required...))
		}
		capabilities = append(capabilities,
			ax("ui.observe", "read", "surfaceId", "selector"),
			ax("ui.action.invoke", "write", "surfaceId", "elementId", "action"),
		)
		if t.openQueryGuest != nil {
			capabilities = append(capabilities, ax("ui.query", "read", "surfaceId", "selector"))
		}
		if len(t.allowedWritableAttributes) > 0 {
			capabilities = append(capabilities, ax("ui.attribute.set", "write", "surfaceId", "elementId", "attribute", "value"))
		}
	}
	return capabilities
}

func (t *windowDarwinTransport) refresh(ctx context.Context) error {
	var current windowDarwinDescription
	if err := t.guest.Call(ctx, "describe", windowDarwinRequest{t.description.Handle}, &current); err != nil {
		return windowDarwinGuestError(err)
	}
	if err := validateWindowDarwinDescription(current, t.description.PID, t.target.WindowID); err != nil {
		return err
	}
	if current.Handle != t.description.Handle {
		return windowDarwinError("stale_reference", "Ext window handle changed")
	}
	if current.Bounds != t.description.Bounds {
		t.capture = nil
	}
	t.description = current
	return nil
}

func (t *windowDarwinTransport) describe(ctx context.Context) (any, error) {
	if err := t.refresh(ctx); err != nil {
		return nil, err
	}
	properties, err := json.Marshal(struct {
		ProcessID int    `json:"processId"`
		WindowID  string `json:"windowId"`
		windowDarwinBounds
	}{t.description.PID, t.description.ID, t.description.Bounds})
	if err != nil {
		return nil, err
	}
	consent := func(value string) string {
		if value == "available" {
			return "granted"
		}
		return "unavailable"
	}
	return struct {
		contract.Description
		Consent map[string]string `json:"consent"`
	}{
		Description: contract.Description{
			Revision: t.target.ProducerID, Augmentations: []contract.AugmentationSummary{},
			Surfaces: []contract.Surface{{
				ID: t.target.SurfaceID, Domain: contract.DomainViewer, Runtime: "macos-viewer",
				Kind: "viewport", Properties: properties,
			}},
		},
		Consent: map[string]string{
			"accessibility": consent(t.description.Features.Accessibility), "screenCapture": consent(t.description.Features.Capture),
		},
	}, nil
}

func (t *windowDarwinTransport) act(ctx context.Context, raw json.RawMessage) (any, error) {
	var action contract.Action
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &action) != nil || json.Unmarshal(action.Input, &input) != nil || input == nil {
		return nil, windowDarwinError("invalid_request", "viewer action requires an input object")
	}
	if err := t.checkTarget(input); err != nil {
		return nil, err
	}
	switch action.Name {
	case "display.describe":
		if err := t.refresh(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"surfaceId": t.target.SurfaceID, "width": t.description.Bounds.Width,
			"height": t.description.Bounds.Height, "coordinateSpace": "window-local"}, nil
	case "display.capture":
		return t.captureWindow(ctx)
	case "pointer.click", "pointer.drag", "pointer.scroll":
		return t.pointInput(ctx, action.Name, input)
	case "pointer.move":
		return nil, windowDarwinError("unavailable", "macOS can deliver standalone pointer moves to more than one window")
	case "keyboard.type", "keyboard.press":
		return nil, windowDarwinError("unavailable", "macOS cannot guarantee keyboard delivery to the selected window")
	case "ui.observe", "ui.query":
		return t.observeAX(ctx, action.Name, input)
	case "ui.action.invoke", "ui.attribute.set":
		return t.mutateAX(ctx, action.Name, input)
	default:
		return nil, windowDarwinError("denied", "viewer capability is unavailable for this attachment")
	}
}

// authorizeInput verifies the selected window before a host can approve an
// action. Dispatch repeats the check while it holds the transport lock.
func (t *windowDarwinTransport) authorizeInput(raw json.RawMessage) error {
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return windowDarwinError("invalid_request", "viewer action requires an input object")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.checkTarget(input)
}

func (t *windowDarwinTransport) checkTarget(input map[string]json.RawMessage) error {
	if readWindowDarwinString(input["surfaceId"]) != t.target.SurfaceID {
		return windowDarwinError("denied", "action surface differs from the approved window")
	}
	for _, key := range []string{"pid", "processId"} {
		if raw, supplied := input[key]; supplied {
			var pid int
			if json.Unmarshal(raw, &pid) != nil || pid != t.description.PID {
				return windowDarwinError("denied", "action process differs from the approved window")
			}
		}
	}
	for _, key := range []string{"windowId", "window"} {
		if raw, supplied := input[key]; supplied && readWindowDarwinString(raw) != t.target.WindowID {
			return windowDarwinError("denied", "action window differs from the approved window")
		}
	}
	if raw, supplied := input["target"]; supplied {
		var target ui.TargetRef
		if json.Unmarshal(raw, &target) != nil || target != t.target {
			return windowDarwinError("denied", "receipt target differs from the approved window attachment")
		}
	}
	return nil
}

type windowDarwinCaptureReceipt struct {
	publicID string
	guestID  string
	expires  time.Time
	width    int
	height   int
}

func (t *windowDarwinTransport) captureWindow(ctx context.Context) (any, error) {
	if t.description.Features.Capture != "available" {
		return nil, windowDarwinError("unavailable", "Screen Recording is unavailable for this attachment")
	}
	var capture struct {
		Window   string `json:"window"`
		Capture  string `json:"capture"`
		Geometry struct {
			Bounds      windowDarwinBounds `json:"bounds"`
			PixelWidth  int                `json:"pixel_width"`
			PixelHeight int                `json:"pixel_height"`
		} `json:"geometry"`
		Image struct {
			Format string `json:"format"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			Data   []byte `json:"data"`
		} `json:"image"`
	}
	request := struct {
		windowDarwinRequest
		MaxPixels int `json:"max_pixels"`
		MaxBytes  int `json:"max_bytes"`
		TimeoutMS int `json:"timeout_ms"`
	}{windowDarwinRequest{t.description.Handle}, windowDarwinMaxPixels, windowDarwinMaxPNGBytes, windowDarwinTimeoutMS}
	if err := t.guest.Call(ctx, "capture", request, &capture); err != nil {
		return nil, windowDarwinGuestError(err)
	}
	t.capture = nil
	if capture.Window != t.description.Handle || !windowDarwinHandlePattern.MatchString(capture.Capture) {
		return nil, windowDarwinError("stale_reference", "Ext capture does not belong to this window attachment")
	}
	image := capture.Image
	if image.Format != "image/png" || image.Width < 1 || image.Height < 1 ||
		image.Width > windowDarwinMaxPixels/image.Height || len(image.Data) > windowDarwinMaxPNGBytes ||
		image.Width != capture.Geometry.PixelWidth || image.Height != capture.Geometry.PixelHeight ||
		capture.Geometry.Bounds.Width < 1 || capture.Geometry.Bounds.Height < 1 {
		return nil, windowDarwinError("native_failure", "Ext returned invalid capture geometry or image bounds")
	}
	config, err := png.DecodeConfig(bytes.NewReader(image.Data))
	if err != nil || config.Width != image.Width || config.Height != image.Height {
		return nil, windowDarwinError("native_failure", "Ext returned a PNG that differs from its declared geometry")
	}
	now := time.Now()
	receipt := &windowDarwinCaptureReceipt{rand.Text(), capture.Capture, now.Add(windowDarwinReceiptTTL), image.Width, image.Height}
	t.description.Bounds = capture.Geometry.Bounds
	t.capture = receipt
	return struct {
		Format          string       `json:"format"`
		Width           int          `json:"width"`
		Height          int          `json:"height"`
		Data            []byte       `json:"base64Data"`
		CaptureID       string       `json:"captureId"`
		Target          ui.TargetRef `json:"target"`
		ObservedAt      time.Time    `json:"observedAt"`
		ExpiresAt       time.Time    `json:"expiresAt"`
		SHA256          string       `json:"sha256"`
		CoordinateSpace string       `json:"coordinateSpace"`
	}{image.Format, image.Width, image.Height, image.Data, receipt.publicID, t.target,
		now.UTC(), receipt.expires.UTC(), fmt.Sprintf("%x", sha256.Sum256(image.Data)), "window-local-pixels"}, nil
}

type windowDarwinPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type windowDarwinPointerInput struct {
	Kind   string             `json:"kind"`
	Point  windowDarwinPoint  `json:"point"`
	End    *windowDarwinPoint `json:"end,omitempty"`
	Button string             `json:"button,omitempty"`
	DeltaY *int               `json:"delta_y,omitempty"`
}

func (t *windowDarwinTransport) pointInput(ctx context.Context, action string, input map[string]json.RawMessage) (any, error) {
	if t.description.Features.Pointer != "available" || t.description.Features.Capture != "available" {
		return nil, windowDarwinError("unavailable", "native pointer input requires Screen Recording and Accessibility access")
	}
	capture := t.capture
	if capture == nil || capture.publicID != readWindowDarwinString(input["captureId"]) || !time.Now().Before(capture.expires) {
		return nil, windowDarwinError("stale_reference", "capture receipt is expired, foreign, or superseded")
	}
	xKey, yKey := "x", "y"
	if action == "pointer.drag" {
		xKey, yKey = "startX", "startY"
	}
	point, err := capture.point(input, xKey, yKey)
	if err != nil {
		return nil, err
	}
	pointer := windowDarwinPointerInput{Kind: strings.Replace(action, ".", "-", 1), Point: point}
	switch action {
	case "pointer.drag":
		end, err := capture.point(input, "endX", "endY")
		if err != nil {
			return nil, err
		}
		pointer.End = &end
	case "pointer.click":
		if raw, supplied := input["button"]; supplied {
			var button *string
			if json.Unmarshal(raw, &button) != nil || button == nil {
				return nil, windowDarwinError("invalid_request", "pointer button must be a string")
			}
			pointer.Button = *button
		}
	case "pointer.scroll":
		delta, ok := readWindowDarwinInt(input["deltaY"])
		if !ok {
			return nil, windowDarwinError("invalid_request", "pointer scroll delta must be an integer")
		}
		pointer.DeltaY = &delta
	}
	request := struct {
		windowDarwinRequest
		Capture      string                   `json:"capture"`
		Input        windowDarwinPointerInput `json:"input"`
		MaxTextRunes int                      `json:"max_text_runes"`
		TimeoutMS    int                      `json:"timeout_ms"`
	}{windowDarwinRequest{t.description.Handle}, capture.guestID, pointer, 1, windowDarwinTimeoutMS}
	if err := t.guest.Call(ctx, "input", request, nil); err != nil {
		var remote *plugin.RemoteError
		if errors.As(err, &remote) && remote.Code == "stale" {
			t.capture = nil
		}
		return nil, windowDarwinGuestError(err)
	}
	t.publish("display.input.dispatched", "macos-viewer", windowDarwinViewerDriver,
		map[string]any{"surfaceId": t.target.SurfaceID, "captureId": capture.publicID, "action": action})
	return t.receipt(action, capture.publicID, json.RawMessage(`{"ok":true}`)), nil
}

func (capture windowDarwinCaptureReceipt) point(input map[string]json.RawMessage, xKey, yKey string) (windowDarwinPoint, error) {
	x, xOK := readWindowDarwinInt(input[xKey])
	y, yOK := readWindowDarwinInt(input[yKey])
	if !xOK || !yOK {
		return windowDarwinPoint{}, windowDarwinError("invalid_request", "pointer coordinates must be integers")
	}
	if x < 0 || x >= capture.width || y < 0 || y >= capture.height {
		return windowDarwinPoint{}, windowDarwinError("denied", "coordinates exceed the captured image")
	}
	return windowDarwinPoint{x, y}, nil
}

func (t *windowDarwinTransport) receipt(action, observation string, output json.RawMessage) ui.ActionReceipt {
	return ui.ActionReceipt{ID: rand.Text(), Action: action, Target: t.target, ObservationID: observation,
		Dispatch: "dispatched", Verification: "unknown", OccurredAt: time.Now().UTC(), Output: output}
}

func (t *windowDarwinTransport) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return t.CloseContext(ctx)
}

func (t *windowDarwinTransport) CloseContext(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed, t.capture, t.ax.latest = true, nil, nil
	var queryErr error
	if t.queryAX != nil {
		queryErr = closeWindowDarwinGuest(ctx, t.queryAX.guest, t.queryAX.window)
		t.queryAX = nil
	}
	return errors.Join(queryErr, closeWindowDarwinGuest(ctx, t.guest, t.description.Handle))
}

func closeWindowDarwinGuest(ctx context.Context, guest windowDarwinGuest, window string) error {
	err := guest.Call(ctx, "close", windowDarwinRequest{window}, nil)
	var remote *plugin.RemoteError
	if errors.As(err, &remote) && remote.Code == "stale" {
		err = nil
	}
	return errors.Join(windowDarwinGuestError(err), guest.Close(ctx))
}

type windowDarwinEvent struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	OccurredAt time.Time       `json:"occurredAt"`
	Domain     contract.Domain `json:"domain"`
	Runtime    string          `json:"runtime"`
	Driver     contract.Driver `json:"driver"`
	Data       map[string]any  `json:"data"`
}

func (t *windowDarwinTransport) publish(kind, runtime string, driver contract.Driver, attributes map[string]any) {
	t.nextEvent++
	if len(t.events) == 1000 {
		t.events = t.events[1:]
	}
	t.events = append(t.events, windowDarwinEvent{strconv.FormatUint(t.nextEvent, 10), kind, time.Now().UTC(),
		contract.DomainViewer, runtime, driver, attributes})
}

func (t *windowDarwinTransport) readEvents(raw json.RawMessage) any {
	var params struct {
		After string `json:"after"`
		Limit int    `json:"limit"`
	}
	_ = json.Unmarshal(raw, &params)
	after, _ := strconv.ParseUint(params.After, 10, 64)
	limit := 100
	if params.Limit != 0 {
		limit = max(1, min(500, params.Limit))
	}
	result := struct {
		Events []windowDarwinEvent `json:"events"`
		Cursor string              `json:"cursor"`
	}{[]windowDarwinEvent{}, strconv.FormatUint(after, 10)}
	for _, event := range t.events {
		id, _ := strconv.ParseUint(event.ID, 10, 64)
		if id > after {
			result.Events = append(result.Events, event)
			result.Cursor = event.ID
			if len(result.Events) == limit {
				break
			}
		}
	}
	return result
}

func readWindowDarwinString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func readWindowDarwinInt(raw json.RawMessage) (int, bool) {
	var exact *int
	if json.Unmarshal(raw, &exact) == nil && exact != nil {
		return *exact, true
	}
	var number *float64
	if json.Unmarshal(raw, &number) != nil || number == nil || math.Trunc(*number) != *number ||
		*number < float64(math.MinInt) || *number >= float64(math.MaxInt) {
		return 0, false
	}
	return int(*number), true
}

func windowDarwinError(code, message string) error {
	return &sdk.RemoteError{Code: code, Message: message}
}

func windowDarwinGuestError(err error) error {
	var remote *plugin.RemoteError
	if !errors.As(err, &remote) {
		return err
	}
	switch remote.Code {
	case "invalid":
		return windowDarwinError("invalid_request", "Ext rejected the viewer request")
	case "stale":
		return windowDarwinError("stale_reference", "Ext window, capture, or element reference is stale")
	case "not_focused", "limit":
		return windowDarwinError("denied", "Ext refused viewer focus or result bounds")
	case "denied", "unsupported":
		return windowDarwinError("unavailable", "Ext window permissions or capability are unavailable")
	case "timeout", "unavailable", "canceled":
		return windowDarwinError("native_failure", "Ext window operation did not complete")
	default:
		return windowDarwinError("native_failure", "Ext window operation failed")
	}
}
