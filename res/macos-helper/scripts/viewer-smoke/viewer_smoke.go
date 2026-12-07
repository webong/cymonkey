package main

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
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/gorilla/websocket"
)

const protocol = "cymonkey/v1alpha1"

func run(helperPath, dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	fixture, err := startFixture(ctx, dir)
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
		done <- exercise(&rpc{ws: ws}, fixture)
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
		"CYMONKEY_PROTOCOL="+protocol, "CYMONKEY_CONFIG="+filepath.Join(dir, "viewer-policy.json"))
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

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: viewer-smoke <signed-helper> <test-directory>")
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

type fixtureWindow struct {
	PID, WindowNumber, X, Width, Height, Clicks, Hits, PointerEvents int
	Scale, LastX, LastY                                              float64
	Focused, AppActive, WindowServerVisible                          bool
	LastPointer                                                      map[string]float64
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

type rpc struct {
	ws *websocket.Conn
	id int
}

func (r *rpc) call(method string, params map[string]any, result any) (string, error) {
	r.id++
	if params == nil {
		params = map[string]any{}
	}
	if err := r.ws.WriteJSON(map[string]any{"id": r.id, "method": method, "params": params}); err != nil {
		return "", err
	}
	var response struct {
		ID     int
		Result json.RawMessage
		Error  *struct{ Code, Message string }
	}
	if err := r.ws.ReadJSON(&response); err != nil {
		return "", err
	}
	if response.ID != r.id {
		return "", errors.New("unexpected signed helper response ID")
	}
	if response.Error != nil {
		return response.Error.Code, errors.New(response.Error.Message)
	}
	return "", json.Unmarshal(response.Result, result)
}

func (r *rpc) act(name string, input map[string]any, result any) (string, error) {
	return r.call("act", map[string]any{"name": name, "input": input}, result)
}

func captureAndFindMarker(r *rpc, target string, frame fixtureWindow) (shot, dimensions, error) {
	var capture shot
	if code, err := r.act("display.capture", map[string]any{"surfaceId": target}, &capture); err != nil {
		return capture, dimensions{}, fmt.Errorf("capture: %s: %w", code, err)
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
		artifact := filepath.Join(os.Args[2], "fixture-marker-diagnostic.png")
		if err := os.WriteFile(artifact, capture.Base64Data, 0600); err != nil {
			return capture, dimensions{}, fmt.Errorf("save missing-marker fixture image: %w", err)
		}
		fmt.Printf("Capture diagnostic: %dx%d; interior center=%v; marker colored pixels=%d\n",
			box.Dx(), box.Dy(), image.At(box.Dx()/2, box.Dy()/2), count)
		return capture, dimensions{}, errors.New("magenta click target is missing from the captured PNG")
	}
	return capture, dimensions{X: xSum / count, Y: ySum / count}, nil
}

func exercise(r *rpc, f *liveFixture) error {
	var capabilities []struct{ Name string }
	if _, err := r.call("capabilities", nil, &capabilities); err != nil {
		return err
	}
	have := map[string]bool{}
	for _, cap := range capabilities {
		have[cap.Name] = true
	}
	if !have["display.capture"] || !have["pointer.click"] {
		return errors.New("signed helper needs both Screen Recording and Accessibility grants")
	}
	a, err := f.focus("focusA", 0)
	if err != nil {
		return err
	}
	var described struct{ Surfaces []surface }
	var targets [2]string
	for attempt := 0; attempt < 16; attempt++ {
		targets = [2]string{}
		if _, err := r.call("describe", nil, &described); err != nil {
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

	capture, point, err := captureAndFindMarker(r, targets[0], a[0])
	if err != nil {
		return err
	}
	fmt.Printf("PASS: selected window A produced a %dx%d Retina image; marker at %d,%d\n",
		capture.Width, capture.Height, point.X, point.Y)
	click := func() (string, error) {
		var receipt struct{ Dispatch string }
		code, err := r.act("pointer.click", map[string]any{
			"surfaceId": targets[0], "captureId": capture.CaptureID, "x": point.X, "y": point.Y,
		}, &receipt)
		if err == nil && receipt.Dispatch != "dispatched" {
			return code, errors.New("missing dispatch receipt")
		}
		return code, err
	}
	var pointerErr error
	if code, err := click(); err != nil {
		pointerErr = fmt.Errorf("Retina click dispatch failed: %s: %w", code, err)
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
			fmt.Printf("PASS: signed helper's Retina click hit window A at %.1f,%.1f pt\n", a[0].LastX, a[0].LastY)
		}
	}
	b, err := f.focus("focusB", 1)
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if code, err := click(); err == nil || code != "denied" {
		return errors.Join(pointerErr, fmt.Errorf("wrong-window click not denied: %s %v", code, err))
	}
	afterDenied, err := f.state("state")
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if b[0].PointerEvents != afterDenied[0].PointerEvents {
		return errors.Join(pointerErr, errors.New("an unexpected fixture event arrived after the focus change"))
	}
	fmt.Println("PASS: fixture focused B and the signed helper denied input to A without posting an event")

	moved, err := f.focus("moveA", 0)
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if moved[0].X == b[0].X {
		return errors.Join(pointerErr, errors.New("fixture did not move A"))
	}
	if code, err := click(); err == nil || code != "stale_reference" {
		return errors.Join(pointerErr, fmt.Errorf("moved window did not reject the old capture: %s %v", code, err))
	}
	afterMove, err := f.state("state")
	if err != nil {
		return errors.Join(pointerErr, err)
	}
	if moved[0].PointerEvents != afterMove[0].PointerEvents {
		return errors.Join(pointerErr, errors.New("an unexpected fixture event arrived after the move"))
	}
	fmt.Println("PASS: fixture moved and refocused A; the signed helper rejected the stale capture without posting input")
	return pointerErr
}
