package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cymonkey/src/board/extguest"
	"jangolova/devicekit"
	"jangolova/devicekit/device"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

type fakeGuest struct {
	mu     sync.Mutex
	launch extguest.Launch
	calls  []string
	reply  func(operation string, request json.RawMessage) (any, error)
	done   chan struct{}
	once   sync.Once
}

func newFakeGuest(reply func(string, json.RawMessage) (any, error)) *fakeGuest {
	return &fakeGuest{reply: reply, done: make(chan struct{})}
}

func (g *fakeGuest) open(_ context.Context, launch extguest.Launch) (extGuest, error) {
	g.launch = launch
	return g, nil
}

func (g *fakeGuest) Call(ctx context.Context, operation string, request, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.calls = append(g.calls, operation)
	g.mu.Unlock()
	value, err := g.reply(operation, raw)
	if err != nil || result == nil {
		return err
	}
	if raw, err = json.Marshal(value); err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func (g *fakeGuest) Done() <-chan struct{} { return g.done }
func (g *fakeGuest) Close(context.Context) error {
	g.once.Do(func() { close(g.done) })
	return nil
}
func (g *fakeGuest) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls)
}

func remote(code string) error { return &plugin.RemoteError{Code: code, Message: code} }

func openDevice(t *testing.T, provider *device.Provider, caps ...devicekit.Capability) devicekit.Session {
	t.Helper()
	session, err := provider.Open(t.Context(), provider.Device.ID, devicekit.Grant{Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	return session
}

var openedAudio = map[string]any{"session_id": "s", "format": map[string]any{"encoding": "pcm_s16le", "sample_rate": 48000, "channels": 2}}

func audioOptions(guest *fakeGuest) NativeAudioOptions {
	return NativeAudioOptions{ID: "sound", Package: "test.audio", SystemSource: "system-audio:1", PlaybackSource: "output:1",
		SystemCapture: true, Playback: true, open: guest.open}
}

func TestNativeAudioNeedsAPackageAndEndpoints(t *testing.T) {
	for _, o := range []NativeAudioOptions{
		{ID: "a"},
		{ID: "a", Package: "p", Microphone: true},
		{ID: "a", Package: "p", SystemCapture: true, MicrophoneSource: "microphone:1"},
	} {
		if _, err := NativeAudio(o); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
}

func TestNativeAudioCaptureRenewsSessionsAndGrantsOneEndpoint(t *testing.T) {
	reads := 0
	guest := newFakeGuest(nil)
	guest.reply = func(operation string, request json.RawMessage) (any, error) {
		switch operation {
		case "open_capture":
			if !bytes.Contains(request, []byte(`"endpoint_id":"system-audio:1"`)) {
				t.Errorf("opened another endpoint: %s", request)
			}
			return openedAudio, nil
		case "read":
			reads++
			switch reads {
			case 1:
				return map[string]any{"pcm_base64": nil}, nil // nothing captured yet
			case 2:
				return map[string]any{"pcm_base64": []byte{1, 2, 3, 4, 5, 6, 7, 8}}, nil
			case 3:
				return nil, remote("not_found") // the five-minute session ended
			case 4:
				return map[string]any{"pcm_base64": []byte{9, 10, 11, 12}}, nil
			}
			return nil, remote("denied")
		}
		return struct{}{}, nil
	}
	provider, err := NativeAudio(audioOptions(guest))
	if err != nil {
		t.Fatal(err)
	}
	session := openDevice(t, provider, devicekit.AudioCapture)
	channel, err := session.(devicekit.DuplexSession).OpenChannel(t.Context(), devicekit.Action{Capability: devicekit.AudioCapture}, devicekit.ChannelLimits{ReadBytes: 1 << 20, Duration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 12)
	if _, err := io.ReadFull(channel, got); err != nil || !bytes.Equal(got, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}) {
		t.Fatalf("captured %v: %v", got, err)
	}
	if want := []string{"open_capture", "read", "read", "read", "open_capture", "read"}; !reflect.DeepEqual(guest.seen(), want) {
		t.Fatalf("calls %v, want %v", guest.seen(), want)
	}
	if _, err := channel.Read(got); !hasCode(err, "denied") {
		t.Fatalf("a refused read returned %v", err)
	}

	asks := func(endpoint, direction string) bool {
		payload, _ := json.Marshal(map[string]string{"endpoint_id": endpoint, "direction": direction})
		request := plugin.Request{Contract: audioGrantContract, Operation: "authorize", Payload: payload}
		if err := guest.launch.Reverse.Authorize(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		raw, err := guest.launch.Reverse.Handle(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw) == `{"allowed":true}`
	}
	if !asks("system-audio:1", "capture") || asks("system-audio:1", "playback") || asks("microphone:1", "capture") {
		t.Fatal("the guest must be granted the approved endpoint and direction only")
	}
	if err := channel.Close(); err != nil {
		t.Fatal(err)
	}
	if asks("system-audio:1", "capture") || !ended(guest) {
		t.Fatal("closing the channel must withdraw its grant and end its guest")
	}
}

func TestNativeAudioPlaybackWaitsAndKeepsFramesWhole(t *testing.T) {
	var played bytes.Buffer
	writes := 0
	guest := newFakeGuest(func(operation string, request json.RawMessage) (any, error) {
		switch operation {
		case "open_playback":
			return openedAudio, nil
		case "write":
			writes++
			if writes == 1 {
				return nil, remote("busy")
			}
			var packet struct {
				PCM []byte `json:"pcm_base64"`
			}
			if err := json.Unmarshal(request, &packet); err != nil {
				return nil, err
			}
			if len(packet.PCM) == 0 || len(packet.PCM) > audioPacketBytes || len(packet.PCM)%audioFrameBytes != 0 {
				t.Errorf("wrote a packet of %d bytes", len(packet.PCM))
			}
			played.Write(packet.PCM)
		}
		return struct{}{}, nil
	})
	provider, err := NativeAudio(audioOptions(guest))
	if err != nil {
		t.Fatal(err)
	}
	session := openDevice(t, provider, devicekit.AudioPlayback)
	channel, err := session.(devicekit.DuplexSession).OpenChannel(t.Context(), devicekit.Action{Capability: devicekit.AudioPlayback, Input: json.RawMessage(`{"encoding":"pcm"}`)}, devicekit.ChannelLimits{WriteBytes: 1 << 20, Duration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	sound := make([]byte, 10_000)
	for i := range sound {
		sound[i] = byte(i * 7)
	}
	for _, part := range [][]byte{sound[:3], sound[3:5], sound[5:9_001], sound[9_001:]} {
		if n, err := channel.Write(part); err != nil || n != len(part) {
			t.Fatalf("wrote %d of %d: %v", n, len(part), err)
		}
	}
	if !bytes.Equal(played.Bytes(), sound) {
		t.Fatalf("played %d bytes that differ from the %d written", played.Len(), len(sound))
	}
}

func TestNativeAudioConvertsToPCMU(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	guest := newFakeGuest(func(operation string, _ json.RawMessage) (any, error) {
		switch operation {
		case "open_capture":
			return openedAudio, nil
		case "read":
			return map[string]any{"pcm_base64": make([]byte, audioPacketBytes)}, nil
		}
		return struct{}{}, nil
	})
	provider, err := NativeAudio(audioOptions(guest))
	if err != nil {
		t.Fatal(err)
	}
	session := openDevice(t, provider, devicekit.AudioCapture)
	channel, err := session.(devicekit.DuplexSession).OpenChannel(t.Context(), devicekit.Action{Capability: devicekit.AudioCapture, Input: json.RawMessage(`{"encoding":"pcmu"}`)}, devicekit.ChannelLimits{ReadBytes: 1 << 20, Duration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 1600)
	if _, err := io.ReadFull(channel, got); err != nil {
		t.Fatal(err)
	}
	if want := bytes.Repeat([]byte{0xff}, len(got)); !bytes.Equal(got, want) {
		t.Fatalf("silence became % x", got[:16])
	}
	if err := channel.Close(); err != nil {
		t.Fatal(err)
	}
	if !ended(guest) {
		t.Fatal("closing the channel left its guest running")
	}
}

type pointerCall struct {
	operation string
	request   map[string]any
}

func pointerGuest(t *testing.T, unit string, calls *[]pointerCall) *fakeGuest {
	return newFakeGuest(func(operation string, raw json.RawMessage) (any, error) {
		var request map[string]any
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error(err)
		}
		*calls = append(*calls, pointerCall{operation, request})
		switch operation {
		case "displays":
			return map[string]any{"scrollUnit": unit, "displays": []pointerDisplay{{ID: "other", Width: 10, Height: 10}, {ID: "main", X: -5, Width: 101, Height: 51, CoordinateSpace: "c"}}}, nil
		case "session.open":
			return map[string]any{"handle": "h"}, nil
		}
		return struct{}{}, nil
	})
}

var allPointer = []devicekit.Capability{devicekit.PointerMove, devicekit.PointerClick, devicekit.PointerScroll, devicekit.PointerDown, devicekit.PointerUp, devicekit.PointerRelease}

func invoke(t *testing.T, session devicekit.Session, cap devicekit.Capability, input string) error {
	t.Helper()
	_, err := session.Invoke(t.Context(), devicekit.Action{Capability: cap, Input: json.RawMessage(input)})
	return err
}

func TestPointerUsesOneApprovedDisplay(t *testing.T) {
	var calls []pointerCall
	guest := pointerGuest(t, "pixel", &calls)
	provider, err := NativePointer(PointerOptions{ID: "p", Package: "test.pointer", Display: "main", open: guest.open})
	if err != nil {
		t.Fatal(err)
	}
	session := openDevice(t, provider, allPointer...)
	if len(calls) != 0 {
		t.Fatal("opening a session must not start the guest")
	}
	for _, step := range []struct {
		cap   devicekit.Capability
		input string
	}{
		{devicekit.PointerUp, `{"x":0,"y":0,"button":"left"}`}, // nothing is held
		{devicekit.PointerClick, `{"x":1,"y":1,"button":"right"}`},
		{devicekit.PointerScroll, `{"x":0.5,"y":0.5,"deltaX":1,"deltaY":-3}`},
		{devicekit.PointerDown, `{"x":0,"y":0,"button":"left"}`},
		{devicekit.PointerMove, `{"x":0.25,"y":0.5}`},
		{devicekit.PointerUp, `{"x":0.5,"y":0.5,"button":"left"}`},
	} {
		if err := invoke(t, session, step.cap, step.input); err != nil {
			t.Fatalf("%s: %v", step.cap, err)
		}
	}
	if !slices.Contains(guest.launch.Environment, "EXT_POINTER_DISPLAY_ID=main") {
		t.Fatalf("guest was not limited to the approved display: %v", guest.launch.Environment)
	}
	point := func(x, y float64) map[string]any { return map[string]any{"x": x, "y": y} }
	want := []pointerCall{
		{"displays", map[string]any{}},
		{"session.open", map[string]any{"leaseMilliseconds": 60000.0, "operations": []any{"move", "down", "up", "scroll"},
			"display": map[string]any{"id": "main", "x": -5.0, "y": 0.0, "width": 101.0, "height": 51.0, "coordinateSpace": "c"}}},
		{"session.down", map[string]any{"handle": "h", "point": point(100, 50), "button": "right"}},
		{"session.up", map[string]any{"handle": "h", "point": point(100, 50), "button": "right"}},
		{"session.scroll", map[string]any{"handle": "h", "point": point(50, 25), "deltaX": 10.0, "deltaY": -30.0}},
		{"session.down", map[string]any{"handle": "h", "point": point(0, 0), "button": "left"}},
		{"session.move", map[string]any{"handle": "h", "point": point(25, 25)}},
		{"session.up", map[string]any{"handle": "h", "point": point(50, 25), "button": "left"}},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls\n%v\nwant\n%v", calls, want)
	}
}

func TestPointerHoldsEnd(t *testing.T) {
	down := `{"x":0,"y":0,"button":"left"}`
	for _, test := range []struct {
		name string
		act  func(*testing.T, devicekit.Session)
		kept bool // the guest keeps running for the next action
	}{
		{"release", func(t *testing.T, s devicekit.Session) {
			if err := invoke(t, s, devicekit.PointerRelease, `{}`); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"click while held", func(t *testing.T, s devicekit.Session) {
			if invoke(t, s, devicekit.PointerClick, down) == nil {
				t.Fatal("accepted a click during a hold")
			}
		}, false},
		{"another button", func(t *testing.T, s devicekit.Session) {
			if invoke(t, s, devicekit.PointerUp, `{"x":0,"y":0,"button":"right"}`) == nil {
				t.Fatal("released a button that is not held")
			}
		}, false},
		{"invalid input", func(t *testing.T, s devicekit.Session) {
			if invoke(t, s, devicekit.PointerMove, `{"x":2,"y":0}`) == nil {
				t.Fatal("moved outside the display")
			}
		}, false},
		{"session close", func(t *testing.T, s devicekit.Session) {
			if err := s.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls []pointerCall
			guest := pointerGuest(t, "wheel-ticks", &calls)
			provider, err := NativePointer(PointerOptions{ID: "p", Package: "test.pointer", Display: "main", open: guest.open})
			if err != nil {
				t.Fatal(err)
			}
			session := openDevice(t, provider, allPointer...)
			if err := invoke(t, session, devicekit.PointerDown, down); err != nil {
				t.Fatal(err)
			}
			test.act(t, session)
			if test.kept {
				if last := calls[len(calls)-1]; last.operation != "session.close" || ended(guest) {
					t.Fatalf("release ended with %s, guest ended %t", last.operation, ended(guest))
				}
			} else if !ended(guest) {
				t.Fatal("the guest that holds the button is still running")
			}
		})
	}
}

func TestPointerIdleHoldEnds(t *testing.T) {
	var calls []pointerCall
	guest := pointerGuest(t, "pixel", &calls)
	provider, err := NativePointer(PointerOptions{ID: "p", Package: "test.pointer", Display: "main", open: guest.open})
	if err != nil {
		t.Fatal(err)
	}
	session := openDevice(t, provider, allPointer...)
	started := time.Now()
	if err := invoke(t, session, devicekit.PointerDown, `{"x":0,"y":0,"button":"left"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-guest.Done():
		if held := time.Since(started); held < pointerHoldIdle {
			t.Fatalf("released after %v", held)
		}
	case <-time.After(pointerHoldIdle + 3*time.Second):
		t.Fatal("an idle hold was never released")
	}
}

func TestPointerRefusesAMissingDisplay(t *testing.T) {
	var calls []pointerCall
	guest := pointerGuest(t, "pixel", &calls)
	provider, err := NativePointer(PointerOptions{ID: "p", Package: "test.pointer", Display: "gone", open: guest.open})
	if err != nil {
		t.Fatal(err)
	}
	err = invoke(t, openDevice(t, provider, allPointer...), devicekit.PointerMove, `{"x":0,"y":0}`)
	if err == nil || !strings.Contains(err.Error(), `["other" "main"]`) {
		t.Fatalf("the error must list the connected displays, got %v", err)
	}
}

// TestInstalledAudioAndPointer runs the real packages from the Ext home in
// EXT_HOME. It plays silence and sends no pointer input.
func TestInstalledAudioAndPointer(t *testing.T) {
	audioPackage, pointerPackage := os.Getenv("CYMONKEY_TEST_AUDIO_PACKAGE"), os.Getenv("CYMONKEY_TEST_POINTER_PACKAGE")
	if audioPackage == "" || pointerPackage == "" {
		t.Skip("set CYMONKEY_TEST_AUDIO_PACKAGE and CYMONKEY_TEST_POINTER_PACKAGE to installed, trusted package IDs")
	}
	t.Run("audio", func(t *testing.T) {
		provider, err := NativeAudio(NativeAudioOptions{ID: "sound", Package: audioPackage})
		if err != nil {
			t.Fatal(err)
		}
		result, err := openDevice(t, provider, devicekit.AudioDescribe).Invoke(t.Context(), devicekit.Action{Capability: devicekit.AudioDescribe})
		if err != nil {
			t.Fatal(err)
		}
		var described struct {
			Endpoints []audioEndpoint `json:"endpoints"`
		}
		if err := json.Unmarshal(result.Output, &described); err != nil {
			t.Fatal(err)
		}
		t.Logf("endpoints: %+v", described.Endpoints)
		index := slices.IndexFunc(described.Endpoints, func(e audioEndpoint) bool { return e.Direction == "playback" })
		if index < 0 {
			t.Skip("this machine has no output")
		}
		for _, encoding := range []string{"pcm", "pcmu"} {
			provider, err := NativeAudio(NativeAudioOptions{ID: "sound", Package: audioPackage, Playback: true, PlaybackSource: described.Endpoints[index].ID})
			if err != nil {
				t.Fatal(err)
			}
			channel, err := openDevice(t, provider, devicekit.AudioPlayback).(devicekit.DuplexSession).OpenChannel(t.Context(), devicekit.Action{Capability: devicekit.AudioPlayback, Input: json.RawMessage(`{"encoding":"` + encoding + `"}`)}, devicekit.ChannelLimits{WriteBytes: 1 << 20, Duration: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			silence := make([]byte, 192_000) // one second of PCM
			if encoding == "pcmu" {
				silence = bytes.Repeat([]byte{0xff}, 8_000)
			}
			started := time.Now()
			if n, err := channel.Write(silence); err != nil || n != len(silence) {
				t.Fatalf("%s: played %d bytes: %v", encoding, n, err)
			}
			t.Logf("%s: one second of silence accepted in %v", encoding, time.Since(started))
			if encoding == "pcm" {
				time.Sleep(2500 * time.Millisecond) // past the session's idle limit
				if _, err := channel.Write(silence[:audioPacketBytes]); err != nil {
					t.Fatalf("write after an idle session: %v", err)
				}
			}
			if err := channel.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("pointer", func(t *testing.T) {
		provider, err := NativePointer(PointerOptions{ID: "p", Package: pointerPackage, Display: "not-a-display"})
		if err != nil {
			t.Fatal(err)
		}
		err = invoke(t, openDevice(t, provider, allPointer...), devicekit.PointerMove, `{"x":0,"y":0}`)
		if err == nil || !strings.Contains(err.Error(), "connected displays") {
			t.Fatalf("an unknown display returned %v", err)
		}
		t.Log(err)
	})
	t.Run("untrusted", func(t *testing.T) {
		if _, err := NativeAudio(NativeAudioOptions{ID: "sound", Package: "not.installed"}); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a package that is not installed returned %v", err)
		}
	})
}
