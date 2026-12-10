package display

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"time"

	contract "jangolova/displaykit/contract"
	"jangolova/displaykit/ui"
)

type windowDarwinAXSession struct {
	guest  windowDarwinGuest
	window string
	latest *windowDarwinAXReceipt
}

type windowDarwinAXReceipt struct {
	id       string
	expires  time.Time
	elements map[string]windowDarwinAXElement
}

type windowDarwinAXElement struct {
	Handle     string                         `json:"element"`
	Attributes map[string]windowDarwinAXValue `json:"attributes"`
	Actions    []string                       `json:"actions"`
	Writable   []string                       `json:"writable_attributes"`
}

// querySession keeps transient queries from retiring actionable observations.
// It binds a second session to the same approved process generation and window.
func (t *windowDarwinTransport) querySession(ctx context.Context) (*windowDarwinAXSession, error) {
	if t.queryAX != nil {
		return t.queryAX, nil
	}
	if t.openQueryGuest == nil {
		return nil, windowDarwinError("unavailable", "the Accessibility query attachment is unavailable")
	}
	guest, err := t.openQueryGuest(ctx)
	if err != nil {
		return nil, err
	}
	bound, err := bindWindowDarwin(ctx, guest, t.description.PID, t.target.WindowID)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return nil, errors.Join(err, guest.Close(cleanup))
	}
	t.queryAX = &windowDarwinAXSession{guest: guest, window: bound.Handle}
	return t.queryAX, nil
}

func (t *windowDarwinTransport) observeAX(ctx context.Context, action string, input map[string]json.RawMessage) (any, error) {
	if t.description.Features.Accessibility != "available" {
		return nil, windowDarwinError("unavailable", "Accessibility is unavailable for this attachment")
	}
	var selector *ui.Selector
	decoder := json.NewDecoder(bytes.NewReader(input["selector"]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&selector); err != nil || selector == nil || selector.Limit < 0 || selector.Limit > 500 {
		return nil, windowDarwinError("invalid_request", "Accessibility selector or limit is invalid")
	}
	if selector.WindowID != "" && selector.WindowID != t.target.WindowID {
		return nil, windowDarwinError("denied", "Accessibility selector differs from the approved window")
	}
	session := &t.ax
	if action == "ui.query" {
		query, err := t.querySession(ctx)
		if err != nil {
			return nil, err
		}
		session = query
	}
	limit := selector.Limit
	if limit == 0 {
		limit = 50
	}
	request := struct {
		windowDarwinRequest
		MaxElements int  `json:"max_elements"`
		MaxDepth    int  `json:"max_depth"`
		IncludeText bool `json:"include_text"`
		TimeoutMS   int  `json:"timeout_ms"`
	}{
		windowDarwinRequest: windowDarwinRequest{session.window},
		MaxElements:         512,
		// Browser document controls sit below several window-level AX containers.
		MaxDepth:    16,
		IncludeText: true,
		TimeoutMS:   2000,
	}
	var snapshot struct {
		Status struct {
			State      string    `json:"state"`
			Detail     string    `json:"detail"`
			ObservedAt time.Time `json:"observed_at"`
		} `json:"status"`
		Elements []windowDarwinAXElement `json:"elements"`
	}
	if err := session.guest.Call(ctx, "ax-observe", request, &snapshot); err != nil {
		return nil, windowDarwinGuestError(err)
	}
	session.latest = nil
	if (snapshot.Status.State != "complete" && snapshot.Status.State != "partial") ||
		len(snapshot.Elements) < 1 || len(snapshot.Elements) > request.MaxElements {
		return nil, windowDarwinError("native_failure", "Ext returned an invalid Accessibility observation")
	}
	now := time.Now()
	observedAt := snapshot.Status.ObservedAt
	if observedAt.IsZero() {
		observedAt = now.UTC()
	}
	receipt := &windowDarwinAXReceipt{
		id: rand.Text(), expires: now.Add(windowDarwinReceiptTTL), elements: make(map[string]windowDarwinAXElement),
	}
	observation := ui.Observation{
		ID: receipt.id, Target: t.target, ObservedAt: observedAt, ExpiresAt: receipt.expires.UTC(),
		CoordinateSpace: "screen-points", Completeness: snapshot.Status.State, Reason: snapshot.Status.Detail,
		Visited: len(snapshot.Elements), Elements: []ui.Element{},
	}
	seen := make(map[string]bool, len(snapshot.Elements))
	for _, element := range snapshot.Elements {
		if !windowDarwinHandlePattern.MatchString(element.Handle) || seen[element.Handle] {
			return nil, windowDarwinError("native_failure", "Ext returned an invalid Accessibility element handle")
		}
		seen[element.Handle] = true
		role := element.Attributes["AXRole"].text()
		title := element.Attributes["AXTitle"].text()
		identifier := element.Attributes["AXIdentifier"].text()
		if selector.Role != "" && selector.Role != role || selector.Title != "" && selector.Title != title ||
			selector.Identifier != "" && selector.Identifier != identifier {
			continue
		}
		if len(observation.Elements) == limit {
			observation.Completeness, observation.Reason = "partial", "result limit reached"
			continue
		}
		id := rand.Text()
		projected := t.projectAXElement(id, element, role, title, identifier)
		element.Writable = projected.SettableAttributes
		receipt.elements[id] = element
		observation.Elements = append(observation.Elements, projected)
	}
	session.latest = receipt
	if action == "ui.query" {
		return observation.Elements, nil
	}
	return observation, nil
}

func (t *windowDarwinTransport) projectAXElement(id string, element windowDarwinAXElement, role, title, identifier string) ui.Element {
	result := ui.Element{
		ID: id, SurfaceID: t.target.SurfaceID, Role: role, Title: title, Identifier: identifier,
		Actions: append([]string{}, element.Actions...), SettableAttributes: []string{},
		Attributes: make(map[string]json.RawMessage),
	}
	for _, attribute := range element.Writable {
		if _, allowed := t.allowedWritableAttributes[attribute]; allowed {
			result.SettableAttributes = append(result.SettableAttributes, attribute)
		}
	}
	position, size := element.Attributes["AXPosition"], element.Attributes["AXSize"]
	if position.Kind == "point" && size.Kind == "size" &&
		windowDarwinFinite(position.X, position.Y, size.Width, size.Height) {
		result.Bounds = &ui.Bounds{X: *position.X, Y: *position.Y, Width: *size.Width, Height: *size.Height}
	}
	for _, attribute := range []string{"AXValue", "AXEnabled", "AXFocused", "AXSelected", "AXPosition", "AXSize", "AXSelectedTextRange"} {
		if value := element.Attributes[attribute].publicJSON(); value != nil {
			result.Attributes[attribute] = value
		}
	}
	return result
}

func (t *windowDarwinTransport) mutateAX(ctx context.Context, action string, input map[string]json.RawMessage) (any, error) {
	if t.description.Features.Accessibility != "available" {
		return nil, windowDarwinError("unavailable", "Accessibility is unavailable for this attachment")
	}
	observationID, bound := input["observationId"]
	_, hasTarget := input["target"]
	if bound != hasTarget {
		return nil, windowDarwinError("invalid_request", "Accessibility receipt requires both observationId and target")
	}
	id := readWindowDarwinString(input["elementId"])
	if id == "" {
		return nil, windowDarwinError("invalid_request", "Accessibility elementId is required")
	}
	session := &t.ax
	if !bound && t.queryAX != nil && (session.latest == nil || session.latest.elements[id].Handle == "") {
		session = t.queryAX
	}
	current := session.latest
	if current == nil || !time.Now().Before(current.expires) || bound && readWindowDarwinString(observationID) != current.id {
		return nil, windowDarwinError("stale_reference", "Accessibility observation is expired, foreign, or superseded")
	}
	element, found := current.elements[id]
	if !found {
		return nil, windowDarwinError("stale_reference", "Accessibility element is outside the latest observation")
	}
	request := windowDarwinAXElementRequest{windowDarwinRequest{session.window}, element.Handle}
	output := json.RawMessage(`{"ok":true}`)
	if action == "ui.action.invoke" {
		actionName := readWindowDarwinString(input["action"])
		if actionName == "" {
			return nil, windowDarwinError("invalid_request", "Accessibility action is required")
		}
		if !slices.Contains(element.Actions, actionName) {
			return nil, windowDarwinError("denied", "Accessibility action was not reported for the observed element")
		}
		if err := session.guest.Call(ctx, "ax-perform", struct {
			windowDarwinAXElementRequest
			Action string `json:"action"`
		}{request, actionName}, nil); err != nil {
			return nil, windowDarwinGuestError(err)
		}
		t.publish("ui.action.invoked", "macos-app", contract.DriverMacOSAccessibility,
			map[string]any{"surfaceId": t.target.SurfaceID, "elementId": id, "action": actionName})
	} else {
		attribute := readWindowDarwinString(input["attribute"])
		if attribute == "" {
			return nil, windowDarwinError("invalid_request", "Accessibility attribute is required")
		}
		if !slices.Contains(element.Writable, attribute) {
			return nil, windowDarwinError("denied", "Accessibility attribute is outside policy or is not writable on this element")
		}
		result, err := session.setAX(ctx, request, attribute, input["value"])
		if err != nil {
			return nil, err
		}
		output = result
		t.publish("ui.attribute.updated", "macos-app", contract.DriverMacOSAccessibility,
			map[string]any{"surfaceId": t.target.SurfaceID, "elementId": id, "attribute": attribute})
	}
	if bound {
		return t.receipt(action, current.id, output), nil
	}
	return output, nil
}

type windowDarwinAXElementRequest struct {
	windowDarwinRequest
	Element string `json:"element"`
}

func (session *windowDarwinAXSession) setAX(ctx context.Context, request windowDarwinAXElementRequest, attribute string, raw json.RawMessage) (json.RawMessage, error) {
	value, err := makeWindowDarwinAXValue(attribute, raw)
	if err != nil {
		return nil, err
	}
	attributeRequest := struct {
		windowDarwinAXElementRequest
		Attribute string `json:"attribute"`
	}{request, attribute}
	if err := session.guest.Call(ctx, "ax-set", struct {
		windowDarwinAXElementRequest
		Attribute string              `json:"attribute"`
		Value     windowDarwinAXValue `json:"value"`
	}{request, attribute, value}, nil); err != nil {
		return nil, windowDarwinGuestError(err)
	}

	// A successful write retains its dispatch status when readback is unavailable.
	var result struct {
		Value *windowDarwinAXValue `json:"value"`
	}
	readback := json.RawMessage("null")
	state := "unknown"
	if err := session.guest.Call(ctx, "ax-read", attributeRequest, &result); err == nil && result.Value != nil {
		if value := result.Value.publicJSON(); value != nil {
			readback, state = value, "differs"
			var before, after any
			if json.Unmarshal(raw, &before) == nil && json.Unmarshal(readback, &after) == nil && reflect.DeepEqual(before, after) {
				state = "matches"
			}
		}
	}
	return json.Marshal(struct {
		OK            bool            `json:"ok"`
		Readback      json.RawMessage `json:"readback"`
		ReadbackState string          `json:"readbackState"`
	}{true, readback, state})
}

type windowDarwinAXValue struct {
	Kind     string          `json:"kind"`
	Value    json.RawMessage `json:"value,omitempty"`
	X        *float64        `json:"x,omitempty"`
	Y        *float64        `json:"y,omitempty"`
	Width    *float64        `json:"width,omitempty"`
	Height   *float64        `json:"height,omitempty"`
	Location *int            `json:"location,omitempty"`
	Length   *int            `json:"length,omitempty"`
}

func makeWindowDarwinAXValue(attribute string, raw json.RawMessage) (windowDarwinAXValue, error) {
	var value windowDarwinAXValue
	var decoded any
	if json.Unmarshal(raw, &decoded) == nil {
		switch v := decoded.(type) {
		case string:
			if len(v) <= 1<<20 {
				return windowDarwinAXValue{Kind: "string", Value: raw}, nil
			}
		case bool:
			return windowDarwinAXValue{Kind: "boolean", Value: raw}, nil
		case float64:
			return windowDarwinAXValue{Kind: "number", Value: raw}, nil
		case map[string]any:
			if len(v) != 2 {
				break
			}
			switch attribute {
			case "AXPosition":
				x, xOK := v["x"].(float64)
				y, yOK := v["y"].(float64)
				if xOK && yOK {
					value = windowDarwinAXValue{Kind: "point", X: &x, Y: &y}
				}
			case "AXSize":
				width, widthOK := v["width"].(float64)
				height, heightOK := v["height"].(float64)
				if widthOK && heightOK {
					value = windowDarwinAXValue{Kind: "size", Width: &width, Height: &height}
				}
			case "AXSelectedTextRange":
				location, locationOK := v["location"].(float64)
				length, lengthOK := v["length"].(float64)
				if locationOK && lengthOK && math.Trunc(location) == location && math.Trunc(length) == length &&
					location >= 0 && length >= 0 && location+length <= 1_000_000 {
					start, count := int(location), int(length)
					value = windowDarwinAXValue{Kind: "range", Location: &start, Length: &count}
				}
			}
			if value.publicJSON() != nil {
				return value, nil
			}
		}
	}
	return windowDarwinAXValue{}, windowDarwinError("invalid_request", "unsupported Accessibility attribute value")
}

func (v windowDarwinAXValue) text() string {
	if v.Kind == "string" {
		return readWindowDarwinString(v.publicJSON())
	}
	return ""
}

func (v windowDarwinAXValue) publicJSON() json.RawMessage {
	var fields map[string]any
	switch v.Kind {
	case "string", "boolean", "number":
		var scalar any
		if json.Unmarshal(v.Value, &scalar) != nil {
			return nil
		}
		switch value := scalar.(type) {
		case string:
			if v.Kind == "string" && len(value) <= 16_384 {
				return v.Value
			}
		case bool:
			if v.Kind == "boolean" {
				return v.Value
			}
		case float64:
			if v.Kind == "number" {
				return v.Value
			}
		}
	case "point":
		if windowDarwinFinite(v.X, v.Y) {
			fields = map[string]any{"x": *v.X, "y": *v.Y}
		}
	case "size":
		if windowDarwinFinite(v.Width, v.Height) {
			fields = map[string]any{"width": *v.Width, "height": *v.Height}
		}
	case "range":
		if v.Location != nil && v.Length != nil && *v.Location >= 0 && *v.Length >= 0 {
			fields = map[string]any{"location": *v.Location, "length": *v.Length}
		}
	}
	if fields == nil {
		return nil
	}
	data, _ := json.Marshal(fields)
	return data
}

func windowDarwinFinite(values ...*float64) bool {
	for _, value := range values {
		if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
			return false
		}
	}
	return true
}
