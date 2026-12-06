//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type windowsRuntime struct {
	config   helperConfig
	viewer   windowBridge
	mu       sync.Mutex
	sequence uint64
	events   []semanticEvent
}

type capability struct {
	Name          string          `json:"name"`
	Description   string          `json:"description"`
	Domain        string          `json:"domain"`
	Runtime       string          `json:"runtime"`
	Driver        string          `json:"driver"`
	Support       string          `json:"support"`
	Lifetime      string          `json:"lifetime"`
	Persistence   string          `json:"persistence"`
	Effect        string          `json:"effect"`
	ResourceKinds []string        `json:"resourceKinds,omitempty"`
	InputSchema   json.RawMessage `json:"inputSchema"`
}

type semanticEvent struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	OccurredAt string         `json:"occurredAt"`
	Domain     string         `json:"domain"`
	Runtime    string         `json:"runtime"`
	Driver     string         `json:"driver"`
	SurfaceID  string         `json:"surfaceId,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
}

type windowsSurface struct {
	ID         string         `json:"id"`
	Domain     string         `json:"domain"`
	Runtime    string         `json:"runtime"`
	Kind       string         `json:"kind"`
	Label      string         `json:"label,omitempty"`
	Properties map[string]any `json:"properties"`
}

func newWindowsRuntime(config helperConfig) *windowsRuntime {
	r := &windowsRuntime{config: config}
	if policy := config.Viewer; policy != nil && policy.Enabled && (policy.AllowCapture || policy.AllowInput) {
		r.viewer = findWindowBridge()
	}
	return r
}

func (r *windowsRuntime) handle(request controlRequest) controlResponse {
	var result any
	var err *controlError
	switch request.Method {
	case "hello":
		result = r.hello()
	case "capabilities":
		result = r.capabilities()
	case "describe":
		result, err = r.describe()
	case "act":
		result, err = r.act(request.Params)
	case "events":
		result, err = r.readEvents(request.Params)
	default:
		err = &controlError{Code: "invalid_request", Message: "unsupported Cymonkey method"}
	}
	if err != nil {
		return controlResponse{ID: request.ID, Error: err}
	}
	encoded, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		return controlResponse{ID: request.ID, Error: &controlError{Code: "internal", Message: "native helper operation failed"}}
	}
	return controlResponse{ID: request.ID, Result: encoded}
}

func (r *windowsRuntime) hello() map[string]any {
	runtimes := []string{"windows-app"}
	drivers := []string{"windows-win32"}
	if r.canCapture() || r.canInput() {
		runtimes = append(runtimes, "windows-viewer")
		drivers = append(drivers, "windows-viewer")
	}
	return map[string]any{
		"protocolVersion": protocolVersion,
		"implementation":  map[string]any{"name": "jangolova-cymonkey-windows-helper", "version": "0.1.0"},
		"domains":         []string{"viewer"}, "runtimes": runtimes, "drivers": drivers,
		"features": []string{"events.cursor", "owner.allowlist", "surface.scoped"},
	}
}

func (r *windowsRuntime) capabilities() []capability {
	objectSchema := func(required ...string) json.RawMessage {
		value, _ := json.Marshal(map[string]any{"type": "object", "required": required, "additionalProperties": true})
		return value
	}
	app := func(name, description, effect string, required ...string) capability {
		return capability{Name: name, Description: description, Domain: "viewer", Runtime: "windows-app", Driver: "windows-win32", Support: "mapped", Lifetime: "attachment", Persistence: "session", Effect: effect, ResourceKinds: []string{"window"}, InputSchema: objectSchema(required...)}
	}
	result := []capability{
		app("window.list", "List allowlisted top-level application windows.", "read"),
		app("window.describe", "Describe one attachment-scoped allowlisted window.", "read", "surfaceId"),
		app("window.activate", "Activate one attachment-scoped allowlisted window.", "write", "surfaceId"),
	}
	if r.canCapture() || r.canInput() {
		viewer := func(name, description, effect string, required ...string) capability {
			return capability{Name: name, Description: description, Domain: "viewer", Runtime: "windows-viewer", Driver: "windows-viewer", Support: "native", Lifetime: "attachment", Persistence: "ephemeral", Effect: effect, ResourceKinds: []string{"window", "viewport"}, InputSchema: objectSchema(required...)}
		}
		if r.canCapture() {
			result = append(result, viewer("display.describe", "Describe an allowlisted viewer surface.", "read", "surfaceId"), viewer("display.capture", "Capture an allowlisted viewer surface.", "read", "surfaceId"))
		}
		if r.canInput() {
			result = append(result,
				viewer("pointer.move", "Move the pointer inside an allowlisted viewer surface.", "write", "surfaceId", "x", "y"),
				viewer("pointer.click", "Click inside an allowlisted viewer surface.", "write", "surfaceId", "x", "y"),
				viewer("pointer.drag", "Drag inside an allowlisted viewer surface.", "write", "surfaceId", "startX", "startY", "endX", "endY"),
				viewer("pointer.scroll", "Scroll inside an allowlisted viewer surface.", "write", "surfaceId", "x", "y", "deltaY"),
				viewer("keyboard.type", "Type text into an activated allowlisted viewer surface.", "write", "surfaceId", "text"),
				viewer("keyboard.press", "Press an allowlisted key in an activated viewer surface.", "write", "surfaceId", "key"),
			)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func (r *windowsRuntime) describe() (any, *controlError) {
	windows, err := enumerateWindows(r.config)
	if err != nil {
		return nil, nativeError(err)
	}
	surfaces := make([]windowsSurface, 0, len(windows)*2)
	for _, window := range windows {
		surfaces = append(surfaces, window.appSurface())
		if r.canCapture() || r.canInput() {
			surfaces = append(surfaces, window.viewerSurface())
		}
	}
	revisionParts := make([]string, 0, len(surfaces))
	for _, surface := range surfaces {
		revisionParts = append(revisionParts, surface.ID)
	}
	return map[string]any{"revision": strings.Join(revisionParts, "|"), "surfaces": surfaces, "augmentations": []any{}}, nil
}

func (r *windowsRuntime) act(raw json.RawMessage) (any, *controlError) {
	var request struct {
		Name  string                     `json:"name"`
		Input map[string]json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(raw, &request); err != nil || request.Input == nil || strings.TrimSpace(request.Name) == "" {
		return nil, invalid("invalid Cymonkey action")
	}
	getSurface := func(prefix string) (nativeWindow, *controlError) {
		surfaceID, err := requiredString(request.Input, "surfaceId")
		if err != nil {
			return nativeWindow{}, invalid(err.Error())
		}
		window, err := resolveWindow(r.config, prefix, surfaceID)
		if errors.Is(err, errUnavailable) {
			return nativeWindow{}, nativeError(err)
		}
		if err != nil {
			return nativeWindow{}, stale(err.Error())
		}
		return window, nil
	}
	switch request.Name {
	case "window.list":
		windows, err := enumerateWindows(r.config)
		if err != nil {
			return nil, nativeError(err)
		}
		values := make([]windowsSurface, 0, len(windows))
		for _, window := range windows {
			values = append(values, window.appSurface())
		}
		return values, nil
	case "window.describe":
		window, problem := getSurface("windows-app:")
		if problem != nil {
			return nil, problem
		}
		return window.appSurface(), nil
	case "window.activate":
		window, problem := getSurface("windows-app:")
		if problem != nil {
			return nil, problem
		}
		if err := window.activate(); err != nil {
			return nil, nativeError(err)
		}
		r.publish("window.activated", "windows-app", "windows-win32", window.appSurface().ID, nil)
		return map[string]bool{"ok": true}, nil
	case "display.describe":
		if !r.canCapture() {
			return nil, denied("viewer capture is not enabled")
		}
		window, problem := getSurface("windows-viewer:")
		if problem != nil {
			return nil, problem
		}
		return window.viewerDescription(), nil
	case "display.capture":
		if !r.canCapture() {
			return nil, denied("viewer capture is not enabled")
		}
		window, problem := getSurface("windows-viewer:")
		if problem != nil {
			return nil, problem
		}
		capture, err := r.viewer.call(window.target(), windowOperation{Name: "display.capture"})
		if err != nil {
			return nil, nativeError(err)
		}
		r.publish("display.captured", "windows-viewer", "windows-viewer", window.viewerSurface().ID, nil)
		return capture, nil
	case "pointer.move", "pointer.click", "pointer.drag", "pointer.scroll", "keyboard.type", "keyboard.press":
		if !r.canInput() {
			return nil, denied("viewer input is not enabled")
		}
		window, problem := getSurface("windows-viewer:")
		if problem != nil {
			return nil, problem
		}
		return r.viewerAct(request.Name, request.Input, window)
	default:
		return nil, denied("Cymonkey capability was not advertised")
	}
}

func (r *windowsRuntime) viewerAct(name string, input map[string]json.RawMessage, window nativeWindow) (any, *controlError) {
	operation := windowOperation{Name: name}
	readInt := func(name string) (int, error) {
		var result *int
		if raw, ok := input[name]; !ok || json.Unmarshal(raw, &result) != nil || result == nil {
			return 0, fmt.Errorf("%s must be an integer", name)
		}
		return *result, nil
	}
	point := func(xKey, yKey string) (int, int, *controlError) {
		x, err := readInt(xKey)
		if err != nil {
			return 0, 0, invalid(err.Error())
		}
		y, err := readInt(yKey)
		if err != nil {
			return 0, 0, invalid(err.Error())
		}
		if x < 0 || x >= window.bounds.width() || y < 0 || y >= window.bounds.height() {
			return 0, 0, denied("coordinates exceed viewer surface bounds")
		}
		return x, y, nil
	}
	switch name {
	case "pointer.move", "pointer.click", "pointer.scroll", "pointer.drag":
		xKey, yKey := "x", "y"
		if name == "pointer.drag" {
			xKey, yKey = "startX", "startY"
		}
		var problem *controlError
		operation.X, operation.Y, problem = point(xKey, yKey)
		if problem != nil {
			return nil, problem
		}
		switch name {
		case "pointer.drag":
			operation.EndX, operation.EndY, problem = point("endX", "endY")
			if problem != nil {
				return nil, problem
			}
		case "pointer.click":
			if raw, ok := input["button"]; ok && json.Unmarshal(raw, &operation.Button) != nil {
				return nil, invalid("button must be left, right, or middle")
			}
			operation.Button = strings.ToLower(strings.TrimSpace(operation.Button))
			switch operation.Button {
			case "", "left", "right", "middle":
			default:
				return nil, invalid("button must be left, right, or middle")
			}
		case "pointer.scroll":
			delta, err := readInt("deltaY")
			if err != nil {
				return nil, invalid(err.Error())
			}
			// Ext takes wheel detents; the old Win32 viewer took raw wheel units.
			// Round a nonzero partial detent toward one step in the same direction.
			if delta < -120_000 || delta > 120_000 {
				return nil, invalid("deltaY exceeds the wheel limit")
			}
			operation.DeltaY = delta / 120
			if operation.DeltaY == 0 && delta != 0 {
				if delta < 0 {
					operation.DeltaY = -1
				} else {
					operation.DeltaY = 1
				}
			}
		}
	case "keyboard.type":
		text, err := requiredString(input, "text")
		if err != nil {
			return nil, invalid(err.Error())
		}
		operation.TextLimit = r.config.Viewer.MaxTextLength
		if operation.TextLimit == 0 {
			operation.TextLimit = 4096
		}
		if utf8.RuneCountInString(text) > operation.TextLimit {
			return nil, denied("keyboard text exceeds viewer policy")
		}
		operation.Text = text
	case "keyboard.press":
		key, err := requiredString(input, "key")
		if err != nil {
			return nil, invalid(err.Error())
		}
		operation.Key = canonicalKey(key)
		if r.blockedKey(operation.Key) {
			return nil, denied("key is blocked by viewer policy")
		}
	default:
		return nil, invalid("unsupported viewer operation")
	}
	if _, err := r.viewer.call(window.target(), operation); err != nil {
		return nil, nativeError(err)
	}
	event := name + ".invoked"
	var details map[string]any
	if name == "keyboard.type" {
		event = "keyboard.typed"
		text := operation.Text
		if r.config.Viewer.RedactTypedInput || optionalBool(input, "sensitive") {
			text = "***REDACTED***"
		}
		details = map[string]any{"text": text}
	}
	r.publish(event, "windows-viewer", "windows-viewer", window.viewerSurface().ID, details)
	return map[string]bool{"ok": true}, nil
}

func (r *windowsRuntime) canCapture() bool {
	return r.viewer.path != "" && r.config.Viewer != nil && r.config.Viewer.Enabled && r.config.Viewer.AllowCapture
}
func (r *windowsRuntime) canInput() bool {
	return r.viewer.path != "" && r.config.Viewer != nil && r.config.Viewer.Enabled && r.config.Viewer.AllowInput
}
func (r *windowsRuntime) blockedKey(key string) bool {
	for _, blocked := range r.config.Viewer.BlockedKeys {
		if key == blocked {
			return true
		}
	}
	return false
}

func (r *windowsRuntime) readEvents(raw json.RawMessage) (any, *controlError) {
	var request struct {
		After string `json:"after"`
		Limit int    `json:"limit"`
	}
	_ = json.Unmarshal(raw, &request)
	after, _ := strconv.ParseUint(request.After, 10, 64)
	limit := request.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	values := make([]semanticEvent, 0, limit)
	for _, event := range r.events {
		id, _ := strconv.ParseUint(event.ID, 10, 64)
		if id > after {
			values = append(values, event)
			if len(values) == limit {
				break
			}
		}
	}
	cursor := request.After
	if len(values) > 0 {
		cursor = values[len(values)-1].ID
	}
	if cursor == "" {
		cursor = "0"
	}
	return map[string]any{"events": values, "cursor": cursor}, nil
}

func (r *windowsRuntime) publish(kind, runtime, driver, surfaceID string, data map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sequence++
	r.events = append(r.events, semanticEvent{ID: strconv.FormatUint(r.sequence, 10), Type: kind, OccurredAt: time.Now().UTC().Format(time.RFC3339Nano), Domain: "viewer", Runtime: runtime, Driver: driver, SurfaceID: surfaceID, Data: data})
	if len(r.events) > 1000 {
		r.events = r.events[len(r.events)-1000:]
	}
}

func requiredString(input map[string]json.RawMessage, name string) (string, error) {
	var value string
	raw, ok := input[name]
	if !ok || json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return value, nil
}
func optionalString(input map[string]json.RawMessage, name string) string {
	var value string
	_ = json.Unmarshal(input[name], &value)
	return value
}
func optionalBool(input map[string]json.RawMessage, name string) bool {
	var value bool
	_ = json.Unmarshal(input[name], &value)
	return value
}
func invalid(message string) *controlError {
	return &controlError{Code: "invalid_request", Message: message}
}
func denied(message string) *controlError { return &controlError{Code: "denied", Message: message} }
func stale(message string) *controlError {
	return &controlError{Code: "stale_reference", Message: message}
}
func nativeError(err error) *controlError {
	var windowErr windowNativeError
	if errors.As(err, &windowErr) {
		switch windowErr {
		case "stale":
			return stale("selected window identity or geometry changed")
		case "denied":
			return denied("Windows refused access to the selected window")
		case "not_focused":
			return denied("selected window does not own focus or the pointer location")
		case "limit":
			return denied("window operation exceeded its limits")
		case "invalid":
			return invalid("invalid selected-window operation")
		case "busy", "unavailable":
			return &controlError{Code: "unavailable", Message: "selected-window operation unavailable"}
		}
	}
	if errors.Is(err, errUnavailable) {
		return &controlError{Code: "unavailable", Message: "native desktop operation is unavailable"}
	}
	return &controlError{Code: "native_failure", Message: "native desktop operation failed"}
}
