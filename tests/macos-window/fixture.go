package macoswindow

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"jangolova/displaykit/sdk"
)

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

func startFixture(ctx context.Context, dir string) (*liveFixture, error) {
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
	if output, err := exec.CommandContext(ctx, binary, "--launch-owned-fixture").CombinedOutput(); err != nil {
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
