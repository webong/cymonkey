package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestViewerIDBindsScopeAndGeometry(t *testing.T) {
	target := windowTarget{Handle: 42, PID: 20, StartID: "123", Bounds: windowBounds{10, 20, 400, 300}}
	base := target.surfaceID("windows-viewer:", 99)
	replaced := target
	replaced.StartID = "124"
	moved := target
	moved.Bounds.X++
	for _, got := range []string{
		replaced.surfaceID("windows-viewer:", 99),
		moved.surfaceID("windows-viewer:", 99),
		target.surfaceID("windows-viewer:", 100),
		target.surfaceID("windows-app:", 99),
	} {
		if got == base {
			t.Fatalf("distinct window scope reused ID %q", got)
		}
	}
	if target.surfaceID("windows-app:", 99) != moved.surfaceID("windows-app:", 99) {
		t.Fatal("a move should not change the application's activation ID")
	}
}

func TestWindowBridgeRejectsUnexpectedResponses(t *testing.T) {
	bounds := windowBounds{Width: 13, Height: 12}
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n"))
	good, err := json.Marshal(windowBridgeResponse{OK: true, Capture: &frameCapture{
		Format: "image/png", Width: bounds.Width, Height: bounds.Height, Base64Data: png,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := decodeWindowResult(good, bounds, true); err != nil || frame == nil {
		t.Fatalf("expected a scoped capture, got %v, %v", frame, err)
	}
	tests := []struct {
		name    string
		body    []byte
		bounds  windowBounds
		capture bool
		want    windowNativeError
	}{
		{"stale", []byte(`{"ok":false,"error":"stale"}`), bounds, true, "stale"},
		{"focus denied", []byte(`{"ok":false,"error":"not_focused"}`), bounds, false, "not_focused"},
		{"wrong frame dimensions", good, windowBounds{Width: 10, Height: 10}, true, "unavailable"},
		{"unexpected frame on write", good, bounds, false, "unavailable"},
		{"successful capture requires frame", []byte(`{"ok":true}`), bounds, true, "unavailable"},
		{"untrusted error detail", []byte(`{"ok":false,"error":"internal details"}`), bounds, false, "unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if frame, err := decodeWindowResult(tt.body, tt.bounds, tt.capture); frame != nil || !errors.Is(err, tt.want) {
				t.Fatalf("got %v, %v; want nil, %v", frame, err, tt.want)
			}
		})
	}
}

func TestWindowBridgeOutputAndEnvironmentAreBounded(t *testing.T) {
	output := boundedWindowOutput{limit: 4}
	if _, err := output.Write([]byte("12")); err != nil {
		t.Fatal(err)
	}
	if _, err := bytes.NewBufferString("345").WriteTo(&output); err == nil || !output.overflow || output.data.String() != "12" {
		t.Fatal("oversized response bypassed the writer limit")
	}
	values := []string{"SYSTEMROOT=C:\\Windows", "CYMONKEY_CONTROL_TOKEN=private", "Cymonkey_Control_Url=private"}
	got := withoutControlSecrets(values)
	if !reflect.DeepEqual(got, values[:1]) || strings.Contains(strings.Join(got, " "), "private") {
		t.Fatal("control launch secrets reached the child environment")
	}
}
