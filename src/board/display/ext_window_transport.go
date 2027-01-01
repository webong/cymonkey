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
	"unicode/utf8"

	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/sdk"
	"jangolova/displaykit/ui"
)

const (
	extWindowMaxPixels    = 16_777_216
	extWindowMaxPNGBytes  = 2 << 20
	extWindowReceiptTTL   = 15 * time.Second
	extWindowTimeoutMS    = 3000
	extWindowMaxTextRunes = 4096
)

var extWindowHandlePattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type extWindowBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type extWindowDescription struct {
	Handle   string            `json:"window"`
	ID       string            `json:"id"`
	PID      int               `json:"pid"`
	Bounds   extWindowBounds   `json:"bounds"`
	Features extWindowFeatures `json:"features"`
	Title    string            `json:"title,omitempty"`
}

type extWindowFeatures struct {
	Capture       string   `json:"capture"`
	Pointer       string   `json:"pointer"`
	Keyboard      string   `json:"keyboard"`
	Accessibility string   `json:"accessibility"`
	InputKinds    []string `json:"input_kinds,omitempty"`
}

type extWindowRequest struct {
	Window string `json:"window"`
}

type extWindowTransport struct {
	mu                        sync.Mutex
	platform                  *extWindowPlatform
	guest                     extWindowGuest
	description               extWindowDescription
	target                    ui.TargetRef
	capture                   *extWindowCaptureReceipt
	ax                        extWindowAXSession
	queryAX                   *extWindowAXSession
	openQueryGuest            func(context.Context) (extWindowGuest, error)
	allowedWritableAttributes map[string]struct{}
	events                    []extWindowEvent
	nextEvent                 uint64
	closed                    bool
}

var _ sdk.Transport = (*extWindowTransport)(nil)

// newExtWindowTransport binds one already-approved Ext window observation.
// The caller owns guest cleanup if discovery or bind fails.
func newExtWindowTransport(ctx context.Context, platform *extWindowPlatform, guest extWindowGuest, pid int, windowID string) (*extWindowTransport, error) {
	bound, err := bindExtWindow(ctx, guest, pid, windowID)
	if err != nil {
		return nil, err
	}
	return &extWindowTransport{
		platform: platform, guest: guest, description: bound,
		ax: extWindowAXSession{guest: guest, window: bound.Handle},
		target: ui.TargetRef{
			SurfaceID: platform.surfacePrefix() + windowID, ProducerID: rand.Text(),
			// The opaque Ext observation ID already binds the process birth and window.
			ProcessGeneration: windowID, WindowID: windowID,
		},
	}, nil
}

func bindExtWindow(ctx context.Context, guest extWindowGuest, pid int, windowID string) (extWindowDescription, error) {
	if guest == nil || pid < 1 || pid > math.MaxInt32 || !strings.HasPrefix(windowID, "window:") || windowID == "window:" {
		return extWindowDescription{}, extWindowError("invalid_request", "a positive PID and an approved Ext window ID are required")
	}
	candidates, err := discoverExtWindow(ctx, guest, pid, false)
	if err != nil {
		return extWindowDescription{}, err
	}
	var selected string
	for _, candidate := range candidates {
		if candidate.ID != windowID || candidate.PID != pid {
			continue
		}
		if selected != "" || !extWindowHandlePattern.MatchString(candidate.Handle) {
			return extWindowDescription{}, extWindowError("stale_reference", "approved window discovery is ambiguous or invalid")
		}
		selected = candidate.Handle
	}
	if selected == "" {
		return extWindowDescription{}, extWindowError("stale_reference", "approved window is no longer discoverable")
	}
	var bound extWindowDescription
	if err := guest.Call(ctx, "bind", extWindowRequest{selected}, &bound); err != nil {
		return extWindowDescription{}, extWindowGuestError(err)
	}
	if err := validateExtWindowDescription(bound, pid, windowID); err != nil {
		return extWindowDescription{}, err
	}
	return bound, nil
}

// discoverExtWindow lists a process's windows. Titles are for a person choosing one:
// a guest that can't give them leaves them out.
func discoverExtWindow(ctx context.Context, guest extWindowGuest, pid int, titles bool) ([]extWindowDescription, error) {
	var result struct {
		Windows []extWindowDescription `json:"windows"`
	}
	err := guest.Call(ctx, "discover", struct {
		PID           int  `json:"pid"`
		Limit         int  `json:"limit"`
		IncludeTitles bool `json:"include_titles,omitempty"`
	}{pid, 256, titles}, &result)
	return result.Windows, extWindowGuestError(err)
}

func validateExtWindowDescription(description extWindowDescription, pid int, id string) error {
	if description.PID != pid || description.ID != id || !extWindowHandlePattern.MatchString(description.Handle) {
		return extWindowError("stale_reference", "Ext window description does not match the approved target")
	}
	if description.Bounds.Width < 1 || description.Bounds.Height < 1 {
		return extWindowError("native_failure", "Ext returned invalid window dimensions")
	}
	for _, status := range []string{description.Features.Capture, description.Features.Pointer, description.Features.Keyboard, description.Features.Accessibility} {
		switch status {
		case "available", "denied", "unsupported":
		default:
			return extWindowError("native_failure", "Ext returned an invalid window capability status")
		}
	}
	return nil
}

func (t *extWindowTransport) Call(ctx context.Context, method string, raw json.RawMessage) (json.RawMessage, error) {
	// The guest shares one active capture and AX snapshot across calls.
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.closed {
		return nil, extWindowError("stale_reference", "viewer attachment is closed")
	}
	var result any
	var err error
	switch method {
	case sdk.MethodHello:
		result = contract.Hello{
			ProtocolVersion: contract.ProtocolVersion,
			Implementation:  contract.Implementation{Name: "cymonkey-ext-window"},
			Domains:         []contract.Domain{contract.DomainViewer},
			Runtimes:        []string{t.platform.runtime, t.platform.viewerRuntime},
			Drivers:         t.platform.drivers(),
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
		return nil, extWindowError("invalid_request", "unknown viewer method")
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func (t *extWindowTransport) capabilities() []contract.Capability {
	features := t.description.Features
	viewer := func(name, effect string, required ...string) contract.Capability {
		capability := macOSCapability(name, t.platform.driver, effect, objectSchema(required...))
		capability.Runtime = t.platform.viewerRuntime
		return capability
	}
	capabilities := []contract.Capability{viewer("display.describe", "read", "surfaceId")}
	if features.Capture == "available" {
		capabilities = append(capabilities, viewer("display.capture", "read", "surfaceId"))
		for _, input := range t.platform.inputs {
			if t.platform.takes(features, input) {
				capabilities = append(capabilities, viewer(input.action, "write", append([]string{"surfaceId", "captureId"}, input.required...)...))
			}
		}
	}
	if t.platform.activates {
		capabilities = append(capabilities, viewer("window.activate", "write", "surfaceId"))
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

func (t *extWindowTransport) refresh(ctx context.Context) error {
	var current extWindowDescription
	if err := t.guest.Call(ctx, "describe", extWindowRequest{t.description.Handle}, &current); err != nil {
		return extWindowGuestError(err)
	}
	if err := validateExtWindowDescription(current, t.description.PID, t.target.WindowID); err != nil {
		return err
	}
	if current.Handle != t.description.Handle {
		return extWindowError("stale_reference", "Ext window handle changed")
	}
	if current.Bounds != t.description.Bounds {
		t.capture = nil
	}
	t.description = current
	return nil
}

func (t *extWindowTransport) describe(ctx context.Context) (any, error) {
	if err := t.refresh(ctx); err != nil {
		return nil, err
	}
	properties, err := json.Marshal(struct {
		ProcessID int    `json:"processId"`
		WindowID  string `json:"windowId"`
		extWindowBounds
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
				ID: t.target.SurfaceID, Domain: contract.DomainViewer, Runtime: t.platform.viewerRuntime,
				Kind: "viewport", Properties: properties,
			}},
		},
		Consent: map[string]string{
			"accessibility": consent(t.description.Features.Accessibility), "screenCapture": consent(t.description.Features.Capture),
		},
	}, nil
}

func (t *extWindowTransport) act(ctx context.Context, raw json.RawMessage) (any, error) {
	var action contract.Action
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &action) != nil || json.Unmarshal(action.Input, &input) != nil || input == nil {
		return nil, extWindowError("invalid_request", "viewer action requires an input object")
	}
	if err := t.checkTarget(input); err != nil {
		return nil, err
	}
	switch action.Name {
	case "display.describe":
		if err := t.refresh(ctx); err != nil {
			return nil, err
		}
		description := map[string]any{"surfaceId": t.target.SurfaceID, "width": t.description.Bounds.Width,
			"height": t.description.Bounds.Height, "coordinateSpace": "window-local"}
		if t.platform.frontOnly {
			description["focused"] = t.description.Features.Pointer == "available"
		}
		return description, nil
	case "display.capture":
		return t.captureWindow(ctx)
	case "pointer.click", "pointer.drag", "pointer.scroll", "pointer.move", "keyboard.type", "keyboard.press":
		return t.sendInput(ctx, action.Name, input)
	case "window.activate":
		return t.activate(ctx)
	case "ui.observe", "ui.query":
		return t.observeAX(ctx, action.Name, input)
	case "ui.action.invoke", "ui.attribute.set":
		return t.mutateAX(ctx, action.Name, input)
	default:
		return nil, extWindowError("denied", "viewer capability is unavailable for this attachment")
	}
}

// authorizeInput verifies the selected window before a host can approve an
// action. Dispatch repeats the check while it holds the transport lock.
func (t *extWindowTransport) authorizeInput(raw json.RawMessage) error {
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return extWindowError("invalid_request", "viewer action requires an input object")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.checkTarget(input)
}

func (t *extWindowTransport) checkTarget(input map[string]json.RawMessage) error {
	if readExtWindowString(input["surfaceId"]) != t.target.SurfaceID {
		return extWindowError("denied", "action surface differs from the approved window")
	}
	for _, key := range []string{"pid", "processId"} {
		if raw, supplied := input[key]; supplied {
			var pid int
			if json.Unmarshal(raw, &pid) != nil || pid != t.description.PID {
				return extWindowError("denied", "action process differs from the approved window")
			}
		}
	}
	for _, key := range []string{"windowId", "window"} {
		if raw, supplied := input[key]; supplied && readExtWindowString(raw) != t.target.WindowID {
			return extWindowError("denied", "action window differs from the approved window")
		}
	}
	if raw, supplied := input["target"]; supplied {
		var target ui.TargetRef
		if json.Unmarshal(raw, &target) != nil || target != t.target {
			return extWindowError("denied", "receipt target differs from the approved window attachment")
		}
	}
	return nil
}

type extWindowCaptureReceipt struct {
	publicID string
	guestID  string
	expires  time.Time
	width    int
	height   int
}

func (t *extWindowTransport) captureWindow(ctx context.Context) (any, error) {
	if t.description.Features.Capture != "available" {
		return nil, extWindowError("unavailable", "capture of the selected window is unavailable for this attachment")
	}
	var capture struct {
		Window   string `json:"window"`
		Capture  string `json:"capture"`
		Geometry struct {
			Bounds      extWindowBounds `json:"bounds"`
			PixelWidth  int             `json:"pixel_width"`
			PixelHeight int             `json:"pixel_height"`
		} `json:"geometry"`
		Image struct {
			Format string `json:"format"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			Data   []byte `json:"data"`
		} `json:"image"`
	}
	request := struct {
		extWindowRequest
		MaxPixels int `json:"max_pixels"`
		MaxBytes  int `json:"max_bytes"`
		TimeoutMS int `json:"timeout_ms"`
	}{extWindowRequest{t.description.Handle}, extWindowMaxPixels, extWindowMaxPNGBytes, extWindowTimeoutMS}
	if err := t.guest.Call(ctx, "capture", request, &capture); err != nil {
		return nil, extWindowGuestError(err)
	}
	t.capture = nil
	if capture.Window != t.description.Handle || !extWindowHandlePattern.MatchString(capture.Capture) {
		return nil, extWindowError("stale_reference", "Ext capture does not belong to this window attachment")
	}
	image := capture.Image
	if image.Format != "image/png" || image.Width < 1 || image.Height < 1 ||
		image.Width > extWindowMaxPixels/image.Height || len(image.Data) > extWindowMaxPNGBytes ||
		image.Width != capture.Geometry.PixelWidth || image.Height != capture.Geometry.PixelHeight ||
		capture.Geometry.Bounds.Width < 1 || capture.Geometry.Bounds.Height < 1 {
		return nil, extWindowError("native_failure", "Ext returned invalid capture geometry or image bounds")
	}
	config, err := png.DecodeConfig(bytes.NewReader(image.Data))
	if err != nil || config.Width != image.Width || config.Height != image.Height {
		return nil, extWindowError("native_failure", "Ext returned a PNG that differs from its declared geometry")
	}
	now := time.Now()
	receipt := &extWindowCaptureReceipt{rand.Text(), capture.Capture, now.Add(extWindowReceiptTTL), image.Width, image.Height}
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

type extWindowPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type extWindowInputEvent struct {
	Kind   string          `json:"kind"`
	Point  *extWindowPoint `json:"point,omitempty"`
	End    *extWindowPoint `json:"end,omitempty"`
	Button string          `json:"button,omitempty"`
	DeltaY *int            `json:"delta_y,omitempty"`
	Text   string          `json:"text,omitempty"`
	Key    string          `json:"key,omitempty"`
}

func (t *extWindowTransport) sendInput(ctx context.Context, action string, input map[string]json.RawMessage) (any, error) {
	if reason, refused := t.platform.refused[action]; refused {
		return nil, extWindowError("unavailable", reason)
	}
	supported, ok := t.platform.input(action)
	if !ok || t.description.Features.Capture != "available" || !t.platform.takes(t.description.Features, supported) {
		return nil, extWindowError("unavailable", "the selected window takes no such input from this attachment")
	}
	capture := t.capture
	if capture == nil || capture.publicID != readExtWindowString(input["captureId"]) || !time.Now().Before(capture.expires) {
		return nil, extWindowError("stale_reference", "capture receipt is expired, foreign, or superseded")
	}
	event, err := capture.event(supported, input)
	if err != nil {
		return nil, err
	}
	request := struct {
		extWindowRequest
		Capture      string              `json:"capture"`
		Input        extWindowInputEvent `json:"input"`
		MaxTextRunes int                 `json:"max_text_runes"`
		TimeoutMS    int                 `json:"timeout_ms"`
	}{extWindowRequest{t.description.Handle}, capture.guestID, event, extWindowMaxTextRunes, extWindowTimeoutMS}
	if err := t.guest.Call(ctx, "input", request, nil); err != nil {
		var remote *plugin.RemoteError
		if errors.As(err, &remote) && remote.Code == "stale" {
			t.capture = nil
		}
		return nil, extWindowGuestError(err)
	}
	// The event names the action only: typed text stays out of the record.
	t.publish("display.input.dispatched", t.platform.viewerRuntime, t.platform.driver,
		map[string]any{"surfaceId": t.target.SurfaceID, "captureId": capture.publicID, "action": action})
	return t.receipt(action, capture.publicID, json.RawMessage(`{"ok":true}`)), nil
}

// activate asks the system to put the window in front, which Windows may refuse
// a program that the person isn't using.
func (t *extWindowTransport) activate(ctx context.Context) (any, error) {
	if !t.platform.activates {
		return nil, extWindowError("denied", "viewer capability is unavailable for this attachment")
	}
	if err := t.guest.Call(ctx, "activate", extWindowRequest{t.description.Handle}, nil); err != nil {
		var remote *plugin.RemoteError
		if errors.As(err, &remote) && remote.Code == "denied" {
			return nil, extWindowError("denied", t.platform.name+" kept another window in front; the person has to choose this one")
		}
		return nil, extWindowGuestError(err)
	}
	t.publish("window.activated", t.platform.viewerRuntime, t.platform.driver, map[string]any{"surfaceId": t.target.SurfaceID})
	return map[string]bool{"ok": true}, nil
}

// event reads the arguments of an action on this capture.
func (capture extWindowCaptureReceipt) event(supported extWindowInput, input map[string]json.RawMessage) (extWindowInputEvent, error) {
	event := extWindowInputEvent{Kind: supported.kind}
	switch supported.action {
	case "keyboard.type":
		event.Text = readExtWindowString(input["text"])
		if event.Text == "" {
			return event, extWindowError("invalid_request", "keyboard text must be a non-empty string")
		}
		if utf8.RuneCountInString(event.Text) > extWindowMaxTextRunes {
			return event, extWindowError("denied", fmt.Sprintf("keyboard text exceeds %d characters", extWindowMaxTextRunes))
		}
		return event, nil
	case "keyboard.press":
		event.Key = strings.TrimSpace(readExtWindowString(input["key"]))
		if event.Key == "" {
			return event, extWindowError("invalid_request", "a key name is required")
		}
		if _, supplied := input["modifiers"]; supplied {
			return event, extWindowError("unavailable", "keys with modifiers cannot be addressed to one window")
		}
		return event, nil
	}
	xKey, yKey := "x", "y"
	if supported.action == "pointer.drag" {
		xKey, yKey = "startX", "startY"
	}
	point, err := capture.point(input, xKey, yKey)
	if err != nil {
		return event, err
	}
	event.Point = &point
	switch supported.action {
	case "pointer.drag":
		end, err := capture.point(input, "endX", "endY")
		if err != nil {
			return event, err
		}
		event.End = &end
	case "pointer.click":
		if raw, supplied := input["button"]; supplied {
			var button *string
			if json.Unmarshal(raw, &button) != nil || button == nil {
				return event, extWindowError("invalid_request", "pointer button must be a string")
			}
			event.Button = *button
		}
	case "pointer.scroll":
		delta, ok := readExtWindowInt(input["deltaY"])
		if !ok {
			return event, extWindowError("invalid_request", "pointer scroll delta must be an integer")
		}
		event.DeltaY = &delta
	}
	return event, nil
}

func (capture extWindowCaptureReceipt) point(input map[string]json.RawMessage, xKey, yKey string) (extWindowPoint, error) {
	x, xOK := readExtWindowInt(input[xKey])
	y, yOK := readExtWindowInt(input[yKey])
	if !xOK || !yOK {
		return extWindowPoint{}, extWindowError("invalid_request", "pointer coordinates must be integers")
	}
	if x < 0 || x >= capture.width || y < 0 || y >= capture.height {
		return extWindowPoint{}, extWindowError("denied", "coordinates exceed the captured image")
	}
	return extWindowPoint{x, y}, nil
}

func (t *extWindowTransport) receipt(action, observation string, output json.RawMessage) ui.ActionReceipt {
	return ui.ActionReceipt{ID: rand.Text(), Action: action, Target: t.target, ObservationID: observation,
		Dispatch: "dispatched", Verification: "unknown", OccurredAt: time.Now().UTC(), Output: output}
}

func (t *extWindowTransport) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return t.CloseContext(ctx)
}

func (t *extWindowTransport) CloseContext(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed, t.capture, t.ax.latest = true, nil, nil
	var queryErr error
	if t.queryAX != nil {
		queryErr = closeExtWindowGuest(ctx, t.queryAX.guest, t.queryAX.window)
		t.queryAX = nil
	}
	return errors.Join(queryErr, closeExtWindowGuest(ctx, t.guest, t.description.Handle))
}

func closeExtWindowGuest(ctx context.Context, guest extWindowGuest, window string) error {
	err := guest.Call(ctx, "close", extWindowRequest{window}, nil)
	var remote *plugin.RemoteError
	if errors.As(err, &remote) && remote.Code == "stale" {
		err = nil
	}
	return errors.Join(extWindowGuestError(err), guest.Close(ctx))
}

type extWindowEvent struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	OccurredAt time.Time       `json:"occurredAt"`
	Domain     contract.Domain `json:"domain"`
	Runtime    string          `json:"runtime"`
	Driver     contract.Driver `json:"driver"`
	Data       map[string]any  `json:"data"`
}

func (t *extWindowTransport) publish(kind, runtime string, driver contract.Driver, attributes map[string]any) {
	t.nextEvent++
	if len(t.events) == 1000 {
		t.events = t.events[1:]
	}
	t.events = append(t.events, extWindowEvent{strconv.FormatUint(t.nextEvent, 10), kind, time.Now().UTC(),
		contract.DomainViewer, runtime, driver, attributes})
}

func (t *extWindowTransport) readEvents(raw json.RawMessage) any {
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
		Events []extWindowEvent `json:"events"`
		Cursor string           `json:"cursor"`
	}{[]extWindowEvent{}, strconv.FormatUint(after, 10)}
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

func readExtWindowString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func readExtWindowInt(raw json.RawMessage) (int, bool) {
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

func extWindowError(code, message string) error {
	return &sdk.RemoteError{Code: code, Message: message}
}

func extWindowGuestError(err error) error {
	var remote *plugin.RemoteError
	if !errors.As(err, &remote) {
		return err
	}
	switch remote.Code {
	case "invalid":
		return extWindowError("invalid_request", "Ext rejected the viewer request")
	case "stale":
		return extWindowError("stale_reference", "Ext window, capture, or element reference is stale")
	case "not_focused":
		return extWindowError("denied", "the selected window is not in front, or another window covers the point")
	case "limit":
		return extWindowError("denied", "Ext refused the size of the result")
	case "denied", "unsupported":
		return extWindowError("unavailable", "Ext window permissions or capability are unavailable")
	case "timeout", "unavailable", "canceled":
		return extWindowError("native_failure", "Ext window operation did not complete")
	default:
		return extWindowError("native_failure", "Ext window operation failed")
	}
}
