// Package macoswindow checks Cymonkey's selected-window viewer against a
// disposable two-window macOS app.
package macoswindow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"jangolova/displaykit/sdk"
)

const fixtureBundleID = "com.cymonkey.signed-viewer-fixture"

// The fixture supplies its own process generation and CGWindowNumber.
// Reproduce the Ext ID in this test so overlapping windows never require
// matching by window size, position, title, or focus.
func approvedFixtureWindow(window fixtureWindow) string {
	components := fmt.Sprintf("window\x00%d\x00%s\x00%d", window.PID, window.ProcessGeneration, window.WindowNumber)
	digest := sha256.Sum256([]byte(components))
	return fmt.Sprintf("window:%x", digest[:12])
}

// Attachment is the fixture's client connection to a running viewer.
type Attachment interface {
	sdk.Caller
	CallAfterApproval(context.Context, json.RawMessage, func() error) (json.RawMessage, error)
	Disconnect(context.Context) error
}

// RunExtWindow checks an attachment against a disposable signed AppKit fixture.
func RunExtWindow(dir string, attach func(context.Context, json.RawMessage, []string) (Attachment, error)) (result error) {
	extHome := filepath.Join(dir, "ext")
	if filepath.Clean(os.Getenv("EXT_HOME")) != extHome {
		return errors.New("the Ext viewer test requires its fixture's temporary Ext home")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	fixture, err := startFixture(ctx, dir)
	if err != nil {
		return err
	}
	defer fixture.Close()
	windows, err := fixture.focus("focusA", 0)
	if err != nil {
		return err
	}
	a, b := windows[0], windows[1]
	if a.PID <= 0 || a.PID != b.PID || a.ProcessGeneration == "" || a.ProcessGeneration != b.ProcessGeneration ||
		a.WindowNumber <= 0 || b.WindowNumber <= 0 || a.WindowNumber == b.WindowNumber ||
		a.X != b.X || a.Y != b.Y || a.Width != b.Width || a.Height != b.Height {
		return fmt.Errorf("fixture did not supply two exact identities with overlapping bounds: %+v", windows)
	}

	windowID := approvedFixtureWindow(a)
	surfaceID := "macos-viewer:" + windowID
	actions := []string{"display.capture", "pointer.click", "ui.observe", "ui.query", "ui.attribute.set", "ui.action.invoke"}
	// Permit these actions in policy to exercise the native capability boundary.
	allowed := append(slices.Clone(actions), "keyboard.type", "keyboard.press", "pointer.move")
	options, err := json.Marshal(map[string]any{
		"domain": "viewer", "driver": "macos-ext-window",
		"native": map[string]any{"window": map[string]any{
			"processId": a.PID, "windowId": windowID,
		}},
		"policy": map[string]any{
			"allowedCapabilities":       allowed,
			"allowedBundleIds":          []string{fixtureBundleID},
			"allowedViewerSurfaces":     []string{surfaceID},
			"allowedWritableAttributes": []string{"AXValue"},
		},
	})
	if err != nil {
		return err
	}
	instance, err := attach(ctx, options, actions)
	if err != nil {
		return fmt.Errorf("attach through the installed Ext adapter: %w", err)
	}
	defer func() {
		if instance != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			result = errors.Join(result, instance.Disconnect(cleanup))
		}
	}()
	caller := instance
	var described struct{ Surfaces []surface }
	if err := call(ctx, caller, sdk.MethodDescribe, nil, &described); err != nil {
		return fmt.Errorf("describe the attached viewer: %w", err)
	}
	if len(described.Surfaces) != 1 || described.Surfaces[0].ID != surfaceID {
		return fmt.Errorf("viewer described a surface outside the approved exact selection: %+v", described.Surfaces)
	}
	var capabilities []struct{ Name string }
	if err := call(ctx, caller, sdk.MethodCapabilities, nil, &capabilities); err != nil {
		return err
	}
	if slices.ContainsFunc(capabilities, func(capability struct{ Name string }) bool {
		return capability.Name == "keyboard.type" || capability.Name == "keyboard.press" || capability.Name == "pointer.move"
	}) {
		return errors.New("selected-window backend advertised raw keyboard or standalone pointer move delivery")
	}

	if err := exerciseExtAccessibility(ctx, caller, fixture, surfaceID); err != nil {
		return err
	}
	focused, err := fixture.focus("focusA", 0)
	if err != nil {
		return err
	}
	if err := exerciseExtPointer(ctx, caller, fixture, surfaceID, focused, dir); err != nil {
		return err
	}
	ext := os.Getenv("EXT")
	if ext == "" {
		ext = "ext"
	}
	command := exec.CommandContext(ctx, ext, "package", "untrust", "window_darwin")
	command.Env = append(command.Environ(), "EXT_HOME="+extHome)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("revoke the temporary adapter approval: %w: %s", err, output)
	}
	if _, err := caller.Call(ctx, sdk.MethodDescribe, json.RawMessage(`{}`)); !hasRemoteCode(err, "denied") {
		return fmt.Errorf("open viewer did not reject its revoked adapter approval: %v", err)
	}
	fmt.Println("PASS: revoking package trust denied further use of the open Ext attachment")
	if err := instance.Disconnect(ctx); err != nil {
		return fmt.Errorf("disconnect the selected-window viewer: %w", err)
	}
	instance = nil
	state, err := fixture.state("state")
	if err != nil {
		return fmt.Errorf("read fixture after disconnect: %w", err)
	}
	if state[0].PID != a.PID || state[1].PID != a.PID ||
		state[0].WindowNumber != a.WindowNumber || state[1].WindowNumber != b.WindowNumber {
		return fmt.Errorf("fixture did not survive viewer disconnect with both windows: %+v", state)
	}
	fmt.Println("PASS: Cymonkey disconnected its Ext attachment and both target windows stayed open")
	return nil
}

func exerciseExtPointer(ctx context.Context, caller sdk.Caller, fixture *liveFixture, target string, initial [2]fixtureWindow, dir string) error {
	a := initial[0]
	makeClick := func(frame fixtureWindow) (map[string]any, error) {
		capture, point, err := captureAndFindMarker(ctx, caller, target, frame, dir)
		if err != nil {
			return nil, err
		}
		// Both windows have the same frame, with different marker positions.
		localX := float64(point.X) * float64(frame.Width) / float64(capture.Width)
		if math.Abs(localX-62) > 7 {
			return nil, fmt.Errorf("capture shows the wrong marker at %.1f window-local points", localX)
		}
		fmt.Printf("PASS: approved window produced a %dx%d Retina capture and selected marker at %d,%d\n",
			capture.Width, capture.Height, point.X, point.Y)
		return map[string]any{"surfaceId": target, "captureId": capture.CaptureID, "x": point.X, "y": point.Y}, nil
	}
	click := func(input map[string]any) error {
		var receipt struct{ Dispatch string }
		if err := act(ctx, caller, "pointer.click", input, &receipt); err != nil {
			return err
		}
		if receipt.Dispatch != "dispatched" {
			return fmt.Errorf("unexpected pointer dispatch receipt %q", receipt.Dispatch)
		}
		return nil
	}
	waitForHit := func(count int) error {
		for attempt := 0; attempt < 25; attempt++ {
			state, err := fixture.state("state")
			if err != nil {
				return err
			}
			if state[0].Hits == count {
				if state[0].Clicks != count || state[1].Clicks != 0 {
					return fmt.Errorf("unexpected native pointer delivery: %+v", state)
				}
				return nil
			}
			time.Sleep(40 * time.Millisecond)
		}
		return fmt.Errorf("window A did not receive marker hit %d", count)
	}
	first, err := makeClick(a)
	if err != nil {
		return err
	}
	tryKeyboard := func(name, field, value string) error {
		var receipt struct{ Dispatch string }
		err := act(ctx, caller, name, map[string]any{
			"surfaceId": target, "captureId": first["captureId"], field: value,
		}, &receipt)
		if err == nil || receipt.Dispatch != "" {
			return fmt.Errorf("unsupported %s returned a dispatch receipt: %+v %v", name, receipt, err)
		}
		return nil
	}
	if err := tryKeyboard("keyboard.type", "text", "Unexpected keyboard delivery"); err != nil {
		return err
	}
	if _, err := fixture.focus("focusA", 0); err != nil {
		return err
	}
	if err := requireExtMoveRefusal(ctx, caller, fixture, first); err != nil {
		return err
	}
	if err := click(first); err != nil {
		return fmt.Errorf("deliver pointer to the focused window: %w", err)
	}
	if err := waitForHit(1); err != nil {
		return err
	}

	before, err := fixture.focus("focusB", 1)
	if err != nil {
		return err
	}
	if err := click(first); !hasRemoteCode(err, "denied") {
		return fmt.Errorf("pointer targeting an unfocused window was not denied: %v", err)
	}
	if err := tryKeyboard("keyboard.press", "key", "space"); err != nil {
		return err
	}
	time.Sleep(100 * time.Millisecond)
	after, err := fixture.state("state")
	if err != nil {
		return err
	}
	for i := range after {
		if before[i].Clicks != after[i].Clicks || before[i].PointerEvents != after[i].PointerEvents ||
			initial[i].KeyboardEvents != after[i].KeyboardEvents || initial[i].ProcessKeyboardEvents != after[i].ProcessKeyboardEvents {
			return fmt.Errorf("rejected input reached the fixture: window %d, before %+v, after %+v", i, before[i], after[i])
		}
	}
	fmt.Println("PASS: focus changed to control window B; pointer was denied and unsupported keyboard produced no event")

	moved, err := fixture.focus("moveA", 0)
	if err != nil {
		return err
	}
	if !a.ServerObserved || moved[0].X == a.X || moved[0].WindowNumber != a.WindowNumber {
		return errors.New("fixture did not move the same observed window")
	}
	// NSWindow.frame changes ahead of WindowServer's window list. Wait for
	// the independently observed native geometry that Ext reads to update.
	for attempt := 0; attempt < 25; attempt++ {
		if moved[0].ServerObserved && moved[0].ServerX == moved[0].X && moved[0].ServerY != a.ServerY {
			break
		}
		moved, err = fixture.state("state")
		if err != nil {
			return err
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !moved[0].ServerObserved || moved[0].ServerX == a.ServerX || moved[0].ServerX != moved[0].X || moved[0].ServerY == a.ServerY {
		return fmt.Errorf("WindowServer did not report the fixture move: before %+v after %+v", a, moved[0])
	}
	if err := click(first); !hasRemoteCode(err, "stale_reference") {
		return fmt.Errorf("old capture survived a window move: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	afterStale, err := fixture.state("state")
	if err != nil {
		return err
	}
	if moved[0].PointerEvents != afterStale[0].PointerEvents {
		return errors.New("input with a stale capture reached the fixture")
	}
	second, err := makeClick(moved[0])
	if err != nil {
		return err
	}
	if second["captureId"] == first["captureId"] {
		return errors.New("fresh geometry reused the previous capture receipt")
	}
	if err := click(second); err != nil {
		return fmt.Errorf("deliver pointer with refreshed geometry: %w", err)
	}
	if err := waitForHit(2); err != nil {
		return err
	}
	fmt.Println("PASS: stale capture was rejected; the refreshed Retina coordinates reached only A")
	return nil
}

func requireExtMoveRefusal(ctx context.Context, caller sdk.Caller, fixture *liveFixture, input map[string]any) error {
	const observationTime = 100 * time.Millisecond
	idleStart, err := fixture.state("state")
	if err != nil {
		return err
	}
	time.Sleep(observationTime)
	before, err := fixture.state("state")
	if err != nil {
		return err
	}
	var receipt struct{ Dispatch string }
	refusal := act(ctx, caller, "pointer.move", input, &receipt)
	if refusal == nil || receipt.Dispatch != "" {
		return fmt.Errorf("unsupported standalone move returned a dispatch receipt: %+v %v", receipt, refusal)
	}
	time.Sleep(observationTime)
	after, err := fixture.state("state")
	if err != nil {
		return err
	}
	for i := range after {
		if before[i].ProcessPointerMoves != after[i].ProcessPointerMoves || before[i].PointerMoves != after[i].PointerMoves {
			return fmt.Errorf("fixture observed native movement during standalone move refusal (host PID %d, fixture PID %d, requested pixel %v,%v, refusal %v): request interval %s; idle interval %s",
				os.Getpid(), before[0].PID, input["x"], input["y"], refusal,
				fixtureMoveInterval(before, after), fixtureMoveInterval(idleStart, before))
		}
	}
	fmt.Println("PASS: unsupported standalone move produced no native move event in either window")
	return nil
}

func fixtureMoveInterval(before, after [2]fixtureWindow) string {
	return fmt.Sprintf("process +%d %+v, window %d +%d %+v, window %d +%d %+v",
		after[0].ProcessPointerMoves-before[0].ProcessPointerMoves,
		fixtureMovesSince(after[0].RecentProcessPointerMoves, before[0].ProcessPointerMoves),
		after[0].WindowNumber, after[0].PointerMoves-before[0].PointerMoves,
		fixtureMovesSince(after[0].RecentPointerMoves, before[0].PointerMoves),
		after[1].WindowNumber, after[1].PointerMoves-before[1].PointerMoves,
		fixtureMovesSince(after[1].RecentPointerMoves, before[1].PointerMoves))
}

func fixtureMovesSince(recent []fixtureMove, count int) []fixtureMove {
	for i, move := range recent {
		if move.Sequence > count {
			return recent[i:]
		}
	}
	return nil
}

func exerciseExtAccessibility(ctx context.Context, caller Attachment, fixture *liveFixture, surfaceID string) error {
	// The windows overlapped exactly during attachment. Keep part of A
	// exposed while B has focus so WindowServer keeps both windows visible.
	if _, err := fixture.focus("nudgeB", 1); err != nil {
		return err
	}
	observe := func() (accessibilityObservation, error) {
		var observation accessibilityObservation
		err := act(ctx, caller, "ui.observe", map[string]any{"surfaceId": surfaceID, "selector": map[string]any{}}, &observation)
		if err != nil {
			return observation, err
		}
		if observation.ID == "" || observation.Target["surfaceId"] != surfaceID {
			return observation, errors.New("Accessibility observation did not bind the selected viewer")
		}
		if slices.ContainsFunc(observation.Elements, func(element accessibilityElement) bool {
			return element.Identifier == "fixture.button.B" || element.Identifier == "fixture.field.B"
		}) {
			return observation, errors.New("Accessibility observation escaped to the focused control window")
		}
		return observation, nil
	}
	operate := func(obs accessibilityObservation, element accessibilityElement, name string, attributes map[string]any) (accessibilityReceipt, error) {
		input := map[string]any{
			"surfaceId": surfaceID, "observationId": obs.ID, "target": obs.Target, "elementId": element.ID,
		}
		for key, value := range attributes {
			input[key] = value
		}
		var receipt accessibilityReceipt
		err := act(ctx, caller, name, input, &receipt)
		return receipt, err
	}
	press := func(obs accessibilityObservation, button accessibilityElement) (accessibilityReceipt, error) {
		return operate(obs, button, "ui.action.invoke", map[string]any{"action": "AXPress"})
	}

	original, err := observe()
	if err != nil {
		return fmt.Errorf("observe selected A while B is focused: %w", err)
	}
	var queried []accessibilityElement
	if err := act(ctx, caller, "ui.query", map[string]any{
		"surfaceId": surfaceID, "selector": map[string]any{"identifier": "fixture.button.A"},
	}, &queried); err != nil {
		return fmt.Errorf("query overlapping A while the control window is focused: %w", err)
	}
	if len(queried) != 1 || queried[0].Identifier != "fixture.button.A" {
		return fmt.Errorf("exact selected-window query returned unexpected elements: %+v", queried)
	}
	button, err := findAccessibilityElement(original.Elements, "fixture.button.A")
	if err != nil {
		return err
	}
	field, err := findAccessibilityElement(original.Elements, "fixture.field.A")
	if err != nil {
		return err
	}
	const updated = "Updated A through the packaged Ext adapter"
	params, err := json.Marshal(map[string]any{
		"name": "ui.attribute.set",
		"input": map[string]any{
			"surfaceId": surfaceID, "observationId": original.ID, "target": original.Target, "elementId": field.ID,
			"attribute": "AXValue", "value": updated,
		},
	})
	if err != nil {
		return err
	}
	readBeforeApproval := func() error {
		state, err := fixture.state("state")
		if err != nil {
			return err
		}
		if state[0].AccessibilityText != "Initial A" || state[1].AccessibilityText != "Initial B" {
			return errors.New("an Accessibility write reached a native field before approval")
		}
		return nil
	}
	result, err := caller.CallAfterApproval(ctx, params, readBeforeApproval)
	if err != nil {
		return fmt.Errorf("verify owner approval and audit for the scoped Accessibility write: %w", err)
	}
	var receipt accessibilityReceipt
	err = json.Unmarshal(result, &receipt)
	if err != nil || receipt.Dispatch != "dispatched" || !receipt.Output.OK ||
		receipt.Output.Readback != updated || receipt.Output.ReadbackState != "matches" {
		return fmt.Errorf("write and read back A while B is focused: %+v %v", receipt, err)
	}
	receipt, err = press(original, button)
	if err != nil || receipt.Dispatch != "dispatched" || !receipt.Output.OK {
		return fmt.Errorf("press the observed A button while B is focused: %+v %v", receipt, err)
	}
	state, err := fixture.waitForPresses(1)
	if err != nil {
		return err
	}
	if state[0].AccessibilityPresses != 1 || state[1].AccessibilityPresses != 0 ||
		state[0].AccessibilityText != updated || state[1].AccessibilityText != "Initial B" {
		return fmt.Errorf("Accessibility action or write escaped the selected scope: %+v", state)
	}
	fmt.Println("PASS: the original scoped AX observation remained actionable after a query, and native write/readback/press reached only A")

	if _, err := fixture.state("replaceButtonA"); err != nil {
		return err
	}
	if _, err := press(original, button); !hasRemoteCode(err, "stale_reference") {
		return fmt.Errorf("in-place Accessibility replacement accepted the prior element: %v", err)
	}
	fresh, err := observe()
	if err != nil {
		return err
	}
	replacement, err := findAccessibilityElement(fresh.Elements, button.Identifier)
	if err != nil {
		return err
	}
	if replacement.ID == button.ID || replacement.Title != button.Title ||
		replacement.Role != button.Role || replacement.Bounds != button.Bounds {
		return errors.New("fixture did not supply a new element with identical window-local attributes")
	}
	receipt, err = press(fresh, replacement)
	if err != nil || receipt.Dispatch != "dispatched" || !receipt.Output.OK {
		return fmt.Errorf("press the fresh scoped replacement: %+v %v", receipt, err)
	}
	state, err = fixture.waitForPresses(2)
	if err != nil {
		return err
	}
	if state[0].AccessibilityPresses != 2 || state[1].AccessibilityPresses != 0 {
		return fmt.Errorf("stale rejection or replacement dispatch reached the wrong element: %+v", state)
	}
	fmt.Println("PASS: stale Accessibility element was rejected; the fresh replacement received its own press")
	return nil
}
