package viewersmoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"jangolova/displaykit/sdk"
)

func TestSignedCooperativeViewer(t *testing.T) {
	helper := os.Getenv("CYMONKEY_VIEWER_SMOKE_HELPER")
	if helper == "" {
		t.Skip("requires the signed cooperative helper and disposable macOS fixture")
	}
	mode := os.Getenv("CYMONKEY_VIEWER_SMOKE_MODE")
	if mode != "viewer" && mode != "accessibility" {
		t.Fatalf("unknown cooperative fixture mode %q", mode)
	}
	if err := run(helper, os.Getenv("CYMONKEY_VIEWER_SMOKE_DIR"), mode); err != nil {
		t.Fatal(err)
	}
}

type testCaller func(context.Context, string, json.RawMessage) (json.RawMessage, error)

func (f testCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	return f(ctx, method, params)
}

func TestCallUsesDisplayCaller(t *testing.T) {
	ctx := t.Context()
	caller := testCaller(func(gotCtx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		if gotCtx != ctx || method != sdk.MethodCapabilities || string(params) != "{}" {
			t.Fatalf("unexpected call: %v %s %s", gotCtx, method, params)
		}
		return json.RawMessage(`[{"name":"display.capture"}]`), nil
	})
	var capabilities []struct{ Name string }
	if err := call(ctx, caller, sdk.MethodCapabilities, nil, &capabilities); err != nil {
		t.Fatal(err)
	}
	if len(capabilities) != 1 || capabilities[0].Name != "display.capture" {
		t.Fatalf("unexpected capabilities: %v", capabilities)
	}
}

func TestActPreservesRemoteCode(t *testing.T) {
	caller := testCaller(func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		var action struct {
			Name  string
			Input struct{ SurfaceID string }
		}
		if err := json.Unmarshal(params, &action); err != nil {
			t.Fatal(err)
		}
		if method != sdk.MethodAct || action.Name != "pointer.click" || action.Input.SurfaceID != "window-a" {
			t.Fatalf("unexpected action: %s %s", method, params)
		}
		return nil, fmt.Errorf("adapter call: %w", &sdk.RemoteError{Code: "stale_reference"})
	})
	var result json.RawMessage
	err := act(t.Context(), caller, "pointer.click", map[string]any{"surfaceId": "window-a"}, &result)
	if !hasRemoteCode(err, "denied", "stale_reference") {
		t.Fatalf("stale code was lost: %v", err)
	}
	if hasRemoteCode(err, "denied") || hasRemoteCode(errors.New("stale_reference"), "stale_reference") {
		t.Fatal("wrong or untyped failure matched the expected code")
	}
}
