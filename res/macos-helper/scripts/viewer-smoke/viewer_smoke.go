package viewersmoke

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/gorilla/websocket"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"jangolova/displaykit/sdk"
)

const protocol = "cymonkey/v1alpha1"

func run(helperPath, dir, mode string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	fixture, err := startFixture(ctx, dir, mode)
	if err != nil {
		return err
	}
	defer fixture.Close()

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen on loopback: %w", err)
	}
	token := rand.Text()
	done := make(chan error, 1)
	mux := http.NewServeMux()
	upgrader := websocket.Upgrader{}
	mux.HandleFunc("GET /control", func(w http.ResponseWriter, request *http.Request) {
		if subtle.ConstantTimeCompare([]byte(request.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 ||
			request.Header.Get("X-Jangolova-Protocol") != protocol {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ws, err := upgrader.Upgrade(w, request, nil)
		if err != nil {
			done <- err
			return
		}
		defer ws.Close()
		ws.SetReadLimit(4 * 1024 * 1024)
		deadline, _ := ctx.Deadline()
		if err := ws.SetReadDeadline(deadline); err != nil {
			done <- err
			return
		}
		if err := ws.SetWriteDeadline(deadline); err != nil {
			done <- err
			return
		}
		control := &legacyRPC{ws: ws}
		if mode == "accessibility" {
			done <- exerciseAccessibility(ctx, control, fixture)
		} else {
			done <- exerciseViewer(ctx, control, fixture, dir)
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	defer server.Close()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			done <- err
		}
	}()
	helper := exec.CommandContext(ctx, helperPath)
	helper.Stderr = os.Stderr
	helper.Env = append(os.Environ(),
		"CYMONKEY_CONTROL_TOKEN="+token, "CYMONKEY_CONTROL_URL=ws://"+listener.Addr().String()+"/control",
		"CYMONKEY_PROTOCOL="+protocol, "CYMONKEY_CONFIG="+filepath.Join(dir, "fixture-policy.json"))
	if err := helper.Start(); err != nil {
		return fmt.Errorf("launch signed helper: %w", err)
	}
	helperExit := make(chan error, 1)
	go func() { helperExit <- helper.Wait() }()
	select {
	case err := <-done:
		cancel()
		<-helperExit
		return err
	case err := <-helperExit:
		select {
		case result := <-done:
			return result
		default:
			return fmt.Errorf("signed helper exited before test result: %v", err)
		}
	case <-ctx.Done():
		<-helperExit
		return ctx.Err()
	}
}

type fixtureWindow struct {
	ProcessKeyboardEvents                                               int
	ProcessPointerMoves, PointerMoves                                   int
	ServerX, ServerY                                                    int
	ServerObserved                                                      bool
	PID, WindowNumber, X, Y, Width, Height, Clicks, Hits, PointerEvents int
	Scale, LastX, LastY                                                 float64
	Focused, AppActive, WindowServerVisible                             bool
	LastPointer                                                         map[string]float64
	RecentProcessPointerMoves, RecentPointerMoves                       []fixtureMove
	AccessibilityPresses, KeyboardEvents                                int
	AccessibilityText, ProcessGeneration                                string
}

type fixtureMove struct {
	Sequence, WindowNumber           int
	HasCGEvent                       bool
	SourcePID                        int64
	Timestamp                        float64
	LocalX, LocalY, ScreenX, ScreenY float64
}

type liveFixture struct {
	*net.UnixConn
	out *bufio.Scanner
}

func startFixture(ctx context.Context, dir, mode string) (*liveFixture, error) {
	socket := filepath.Join(dir, "fixture.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		return nil, err
	}
	binary := filepath.Join(dir, "Cymonkey Viewer Fixture.app/Contents/MacOS/ViewerFixture")
	args := []string{"--launch-owned-fixture"}
	if mode != "viewer" {
		args = append(args, "--"+mode)
	}
	if output, err := exec.CommandContext(ctx, binary, args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("launch fixture: %w: %s", err, output)
	}
	conn, err := listener.AcceptUnix()
	if err != nil {
		return nil, fmt.Errorf("await fixture: %w", err)
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &liveFixture{conn, bufio.NewScanner(conn)}, nil
}

type accessibilityElement struct {
	ID, Identifier, Role, Title string
	Actions, SettableAttributes []string
	Bounds                      struct{ X, Y, Width, Height float64 }
}

type accessibilityObservation struct {
	ID       string
	Target   map[string]any
	Elements []accessibilityElement
}

type accessibilityReceipt struct {
	Dispatch string
	Output   struct {
		OK                      bool
		Readback, ReadbackState string
	}
}

func findAccessibilityElement(elements []accessibilityElement, identifier string) (accessibilityElement, error) {
	var match accessibilityElement
	for _, element := range elements {
		if element.Identifier == identifier {
			if match.ID != "" {
				return accessibilityElement{}, fmt.Errorf("duplicate fixture identifier %s", identifier)
			}
			match = element
		}
	}
	if match.ID == "" {
		return accessibilityElement{}, fmt.Errorf("fixture element %s missing", identifier)
	}
	return match, nil
}

func exerciseAccessibility(ctx context.Context, caller sdk.Caller, f *liveFixture) error {
	var capabilities []struct{ Name string }
	if err := call(ctx, caller, sdk.MethodCapabilities, nil, &capabilities); err != nil {
		return err
	}
	for _, name := range []string{"ui.observe", "ui.query", "ui.action.invoke", "ui.attribute.set"} {
		if !slices.ContainsFunc(capabilities, func(cap struct{ Name string }) bool { return cap.Name == name }) {
			return fmt.Errorf("signed runtime did not advertise %s; an Accessibility grant is required", name)
		}
	}
	windows, err := f.focus("focusA", 0)
	if err != nil {
		return err
	}
	a, b := windows[0], windows[1]
	if a.PID != b.PID || a.WindowNumber == b.WindowNumber ||
		a.X != b.X || a.Y != b.Y || a.Width != b.Width || a.Height != b.Height {
		return errors.New("fixture did not provide two distinct overlapping windows in the same app")
	}
	appSurface := fmt.Sprintf("macos:com.cymonkey.signed-viewer-fixture:%d", a.PID)
	var described struct{ Surfaces []surface }
	if err := call(ctx, caller, sdk.MethodDescribe, nil, &described); err != nil {
		return err
	}
	if !slices.ContainsFunc(described.Surfaces, func(item surface) bool {
		return item.ID == appSurface && item.Runtime == "macos-app" && item.Properties.ProcessID == a.PID
	}) {
		return errors.New("allowlisted fixture app is missing from describe")
	}
	selector := func(window fixtureWindow) map[string]any {
		return map[string]any{"windowId": fmt.Sprint(window.WindowNumber)}
	}
	observe := func(window fixtureWindow) (accessibilityObservation, error) {
		var observation accessibilityObservation
		err := act(ctx, caller, "ui.observe", map[string]any{"surfaceId": appSurface, "selector": selector(window)}, &observation)
		if err != nil {
			return observation, err
		}
		producerID, _ := observation.Target["producerId"].(string)
		processGeneration, _ := observation.Target["processGeneration"].(string)
		if observation.ID == "" || observation.Target["surfaceId"] != appSurface ||
			observation.Target["windowId"] != fmt.Sprint(window.WindowNumber) || producerID == "" || processGeneration == "" {
			return observation, errors.New("scoped observation did not bind its exact fixture window")
		}
		return observation, nil
	}
	observationA, err := observe(a)
	if err != nil {
		return fmt.Errorf("observe window A: %w", err)
	}
	buttonA, err := findAccessibilityElement(observationA.Elements, "fixture.button.A")
	if err != nil {
		return err
	}
	fieldA, err := findAccessibilityElement(observationA.Elements, "fixture.field.A")
	if err != nil {
		return err
	}
	if !slices.Contains(buttonA.Actions, "AXPress") || !slices.Contains(fieldA.SettableAttributes, "AXValue") {
		return errors.New("fixture did not expose the press action and writable text attribute")
	}
	if buttonA.Bounds.Width <= 0 || buttonA.Bounds.Height <= 0 {
		return errors.New("fixture button geometry is unavailable")
	}
	if _, err := f.focus("focusB", 1); err != nil {
		return err
	}
	var queryA []accessibilityElement
	if err := act(ctx, caller, "ui.query", map[string]any{"surfaceId": appSurface, "selector": selector(a)}, &queryA); err != nil {
		return fmt.Errorf("query window A with B focused: %w", err)
	}
	if _, err := findAccessibilityElement(queryA, "fixture.button.A"); err != nil {
		return err
	}
	if slices.ContainsFunc(queryA, func(element accessibilityElement) bool {
		return element.Identifier == "fixture.button.B" || element.Identifier == "fixture.field.B"
	}) {
		return errors.New("window A query escaped to focused window B")
	}
	observationB, err := observe(b)
	if err != nil {
		return fmt.Errorf("observe window B: %w", err)
	}
	buttonB, err := findAccessibilityElement(observationB.Elements, "fixture.button.B")
	if err != nil {
		return err
	}
	if slices.ContainsFunc(observationB.Elements, func(element accessibilityElement) bool {
		return element.Identifier == "fixture.button.A" || element.Identifier == "fixture.field.A"
	}) {
		return errors.New("window B observation escaped to window A")
	}
	fmt.Println("PASS: ui.observe and ui.query stayed within their selected overlapping windows after focus changed")

	press := func(observation accessibilityObservation, element accessibilityElement) (accessibilityReceipt, error) {
		var receipt accessibilityReceipt
		err := act(ctx, caller, "ui.action.invoke", map[string]any{
			"surfaceId": appSurface, "observationId": observation.ID, "target": observation.Target,
			"elementId": element.ID, "action": "AXPress",
		}, &receipt)
		return receipt, err
	}
	if _, err := press(observationA, buttonB); !hasRemoteCode(err, "stale_reference", "denied") {
		return fmt.Errorf("foreign window element was not rejected: %v", err)
	}
	forged := accessibilityObservation{ID: observationA.ID, Target: observationB.Target}
	if _, err := press(forged, buttonA); !hasRemoteCode(err, "stale_reference", "denied") {
		return fmt.Errorf("forged window target was not rejected: %v", err)
	}
	if err := act(ctx, caller, "ui.query", map[string]any{
		"surfaceId": fmt.Sprintf("macos:com.cymonkey.unapproved-fixture:%d", a.PID), "selector": selector(a),
	}, &queryA); err == nil {
		return errors.New("application surface outside the allowlist was accepted")
	}
	fmt.Println("PASS: the signed runtime rejected a foreign element, a mismatched window target, and an unapproved app surface")

	receipt, err := press(observationA, buttonA)
	if err != nil || receipt.Dispatch != "dispatched" || !receipt.Output.OK {
		return fmt.Errorf("press window A from its original observation: %+v %v", receipt, err)
	}
	if _, err := f.waitForPresses(1); err != nil {
		return err
	}
	if _, err := f.focus("focusB", 1); err != nil {
		return err
	}
	const updated = "Updated A through Cymonkey"
	err = act(ctx, caller, "ui.attribute.set", map[string]any{
		"surfaceId": appSurface, "observationId": observationA.ID, "target": observationA.Target,
		"elementId": fieldA.ID, "attribute": "AXValue", "value": updated,
	}, &receipt)
	if err != nil || receipt.Dispatch != "dispatched" || !receipt.Output.OK ||
		receipt.Output.Readback != updated || receipt.Output.ReadbackState != "matches" {
		return fmt.Errorf("write/read back window A: %+v %v", receipt, err)
	}
	state, err := f.waitForPresses(1)
	if err != nil {
		return err
	}
	if state[0].AccessibilityPresses != 1 || state[1].AccessibilityPresses != 0 ||
		state[0].AccessibilityText != updated || state[1].AccessibilityText != "Initial B" {
		return fmt.Errorf("verified action or write landed outside window A: %+v", state)
	}
	fmt.Println("PASS: an observation-bound press and attribute write/readback reached only window A with window B focused")

	if _, err := f.state("replaceButtonA"); err != nil {
		return err
	}
	if _, err := press(observationA, buttonA); !hasRemoteCode(err, "stale_reference") {
		return fmt.Errorf("replaced element was not rejected as stale: %v", err)
	}
	replacementObservation, err := observe(a)
	if err != nil {
		return err
	}
	replacement, err := findAccessibilityElement(replacementObservation.Elements, buttonA.Identifier)
	if err != nil {
		return err
	}
	if replacement.ID == buttonA.ID || replacement.Title != buttonA.Title ||
		replacement.Role != buttonA.Role || replacement.Bounds != buttonA.Bounds {
		return errors.New("fixture did not replace the element in place with the same selector attributes")
	}
	receipt, err = press(replacementObservation, replacement)
	if err != nil || receipt.Dispatch != "dispatched" || !receipt.Output.OK {
		return fmt.Errorf("press fresh replacement: %+v %v", receipt, err)
	}
	state, err = f.waitForPresses(2)
	if err != nil {
		return err
	}
	if state[0].AccessibilityPresses != 2 || state[1].AccessibilityPresses != 0 {
		return fmt.Errorf("replacement identity check dispatched to the wrong element: %+v", state)
	}
	fmt.Println("PASS: identical in-place replacement rejected the old element; a fresh observation allowed the new element")
	return nil
}

func (f *liveFixture) waitForPresses(count int) ([2]fixtureWindow, error) {
	state, err := f.state("state")
	for attempt := 0; err == nil && state[0].AccessibilityPresses < count && attempt < 25; attempt++ {
		time.Sleep(40 * time.Millisecond)
		state, err = f.state("state")
	}
	return state, err
}

func (f *liveFixture) state(command string) ([2]fixtureWindow, error) {
	var windows [2]fixtureWindow
	if _, err := fmt.Fprintln(f, command); err != nil {
		return windows, err
	}
	if !f.out.Scan() {
		return windows, fmt.Errorf("fixture did not return state: %v", f.out.Err())
	}
	return windows, json.Unmarshal(f.out.Bytes(), &windows)
}

func (f *liveFixture) focus(command string, index int) ([2]fixtureWindow, error) {
	windows, err := f.state(command)
	for attempt := 0; err == nil && attempt < 25; attempt++ {
		if windows[index].Focused && windows[index].AppActive &&
			!windows[1-index].Focused && windows[index].WindowServerVisible {
			return windows, nil
		}
		time.Sleep(40 * time.Millisecond)
		windows, err = f.state("state")
	}
	if err != nil {
		return windows, err
	}
	return windows, fmt.Errorf("fixture focus could not be proved: %+v", windows)
}

type surface struct {
	ID, Kind, Runtime string
	Properties        struct{ ProcessID, X, Width, Height int }
}

type dimensions struct{ X, Y int }

type shot struct {
	Width, Height     int
	Base64Data        []byte
	CaptureID, SHA256 string
	CoordinateSpace   string
	Target            struct{ SurfaceID string }
}

type legacyRPC struct {
	ws *websocket.Conn
	id int
}

func (r *legacyRPC) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.id++
	if err := r.ws.WriteJSON(map[string]any{"id": r.id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	var response struct {
		ID     int
		Result json.RawMessage
		Error  *sdk.RemoteError
	}
	if err := r.ws.ReadJSON(&response); err != nil {
		return nil, err
	}
	if response.ID != r.id {
		return nil, errors.New("unexpected signed helper response ID")
	}
	if response.Error != nil {
		return nil, response.Error
	}
	return response.Result, nil
}

func call(ctx context.Context, caller sdk.Caller, method string, params map[string]any, result any) error {
	if params == nil {
		params = map[string]any{}
	}
	request, err := json.Marshal(params)
	if err != nil {
		return err
	}
	response, err := caller.Call(ctx, method, request)
	if err != nil {
		return err
	}
	return json.Unmarshal(response, result)
}

func act(ctx context.Context, caller sdk.Caller, name string, input map[string]any, result any) error {
	return call(ctx, caller, sdk.MethodAct, map[string]any{"name": name, "input": input}, result)
}

func hasRemoteCode(err error, codes ...string) bool {
	var wire *plugin.RemoteError
	if errors.As(err, &wire) && wire != nil {
		return slices.Contains(codes, wire.Code)
	}
	var remote *sdk.RemoteError
	return errors.As(err, &remote) && remote != nil && slices.Contains(codes, remote.Code)
}

func captureAndFindMarker(ctx context.Context, caller sdk.Caller, target string, frame fixtureWindow, diagnosticDir string) (shot, dimensions, error) {
	var capture shot
	if err := act(ctx, caller, "display.capture", map[string]any{"surfaceId": target}, &capture); err != nil {
		return capture, dimensions{}, fmt.Errorf("capture: %w", err)
	}
	if capture.Target.SurfaceID != target || capture.CaptureID == "" ||
		capture.CoordinateSpace != "window-local-pixels" ||
		fmt.Sprintf("%x", sha256.Sum256(capture.Base64Data)) != capture.SHA256 {
		return capture, dimensions{}, errors.New("capture receipt, selected window, or content hash mismatch")
	}
	image, err := png.Decode(bytes.NewReader(capture.Base64Data))
	if err != nil {
		return capture, dimensions{}, err
	}
	box := image.Bounds()
	if box.Dx() != capture.Width || box.Dy() != capture.Height || frame.Scale < 1.5 ||
		float64(box.Dx())/float64(frame.Width) < 1.5 {
		return capture, dimensions{}, fmt.Errorf("Retina capture required: backing scale %.1f; image %dx%d; window %dx%d pt",
			frame.Scale, box.Dx(), box.Dy(), frame.Width, frame.Height)
	}
	var xSum, ySum, count int
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			red, green, blue, alpha := image.At(x, y).RGBA()
			// Color management changes the absolute RGB channels on Retina
			// displays. Select the magenta hue, not a particular ICC value.
			if red > 40000 && blue > 40000 && red > green+24000 && blue > green+24000 && alpha > 50000 {
				xSum += x
				ySum += y
				count++
			}
		}
	}
	if count < 50 {
		artifact := filepath.Join(diagnosticDir, "fixture-marker-diagnostic.png")
		if err := os.WriteFile(artifact, capture.Base64Data, 0600); err != nil {
			return capture, dimensions{}, fmt.Errorf("save missing-marker fixture image: %w", err)
		}
		fmt.Printf("Capture diagnostic: %dx%d; interior center=%v; marker colored pixels=%d\n",
			box.Dx(), box.Dy(), image.At(box.Dx()/2, box.Dy()/2), count)
		return capture, dimensions{}, errors.New("magenta click target is missing from the captured PNG")
	}
	return capture, dimensions{X: xSum / count, Y: ySum / count}, nil
}

func exerciseViewer(ctx context.Context, caller sdk.Caller, f *liveFixture, diagnosticDir string) error {
	var capabilities []struct{ Name string }
	if err := call(ctx, caller, sdk.MethodCapabilities, nil, &capabilities); err != nil {
		return err
	}
	have := map[string]bool{}
	for _, cap := range capabilities {
		have[cap.Name] = true
	}
	if !have["display.capture"] || !have["pointer.click"] {
		return errors.New("signed runtime needs both Screen Recording and Accessibility grants")
	}
	a, err := f.focus("focusA", 0)
	if err != nil {
		return err
	}
	var described struct{ Surfaces []surface }
	var targets [2]string
	for attempt := 0; attempt < 16; attempt++ {
		targets = [2]string{}
		if err := call(ctx, caller, sdk.MethodDescribe, nil, &described); err != nil {
			return err
		}
		for i, expected := range a {
			for _, item := range described.Surfaces {
				p := item.Properties
				if item.Runtime == "macos-viewer" && item.Kind == "viewport" &&
					p.ProcessID == expected.PID && p.X == expected.X && p.Width == expected.Width && p.Height == expected.Height {
					if targets[i] != "" {
						return errors.New("ambiguous viewer surface")
					}
					targets[i] = item.ID
				}
			}
		}
		if targets[0] != "" && targets[1] != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if targets[0] == "" || targets[1] == "" || targets[0] == targets[1] {
		return errors.New("could not bind both fixture windows to distinct viewer surfaces")
	}
	fmt.Println("PASS: fixture launched automatically and window A took focus")

	capture, point, err := captureAndFindMarker(ctx, caller, targets[0], a[0], diagnosticDir)
	if err != nil {
		return err
	}
	fmt.Printf("PASS: selected window A produced a %dx%d Retina image; marker at %d,%d\n",
		capture.Width, capture.Height, point.X, point.Y)
	click := func() error {
		var receipt struct{ Dispatch string }
		err := act(ctx, caller, "pointer.click", map[string]any{
			"surfaceId": targets[0], "captureId": capture.CaptureID, "x": point.X, "y": point.Y,
		}, &receipt)
		if err == nil && receipt.Dispatch != "dispatched" {
			return errors.New("missing dispatch receipt")
		}
		return err
	}
	var pointerErr error
	if err := click(); err != nil {
		pointerErr = fmt.Errorf("Retina click dispatch failed: %w", err)
	} else {
		time.Sleep(100 * time.Millisecond)
		for attempt := 0; attempt < 16; attempt++ {
			a, err = f.state("state")
			if err != nil {
				return err
			}
			if a[0].Clicks != 0 {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		if a[0].Hits != 1 || a[0].Clicks != 1 || a[1].Clicks != 0 {
			pointerErr = fmt.Errorf("Retina click reported dispatched but did not hit window A: clicks=%d/%d, last process event=%v",
				a[0].Clicks, a[1].Clicks, a[0].LastPointer)
		} else {
			fmt.Printf("PASS: the signed runtime's Retina click hit window A at %.1f,%.1f pt\n", a[0].LastX, a[0].LastY)
		}
	}
	b, err := f.focus("focusB", 1)
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if err := click(); !hasRemoteCode(err, "denied") {
		return errors.Join(pointerErr, fmt.Errorf("wrong-window click not denied: %v", err))
	}
	afterDenied, err := f.state("state")
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if b[0].PointerEvents != afterDenied[0].PointerEvents {
		return errors.Join(pointerErr, errors.New("an unexpected fixture event arrived after the focus change"))
	}
	fmt.Println("PASS: fixture focused B and the signed runtime denied input to A without posting an event")

	moved, err := f.focus("moveA", 0)
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if moved[0].X == b[0].X {
		return errors.Join(pointerErr, errors.New("fixture did not move A"))
	}
	if err := click(); !hasRemoteCode(err, "stale_reference") {
		return errors.Join(pointerErr, fmt.Errorf("moved window did not reject the old capture: %v", err))
	}
	afterMove, err := f.state("state")
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if moved[0].PointerEvents != afterMove[0].PointerEvents {
		return errors.Join(pointerErr, errors.New("an unexpected fixture event arrived after the move"))
	}
	fmt.Println("PASS: fixture moved and refocused A; the signed runtime rejected the stale capture without posting input")
	return pointerErr
}
