package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	windowBridgeMode     = "window-surface-v1"
	windowCapturePixels  = 16_777_216
	windowCaptureBytes   = 2 << 20 // Leave room for base64 and JSON in a 4 MiB control message.
	windowOperationLimit = 5 * time.Second
)

type windowTarget struct {
	Handle  uint64       `json:"handle"`
	PID     uint32       `json:"pid"`
	StartID string       `json:"processStartId"`
	Bounds  windowBounds `json:"bounds"`
}

type windowBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (target windowTarget) surfaceID(prefix string, threadID uintptr) string {
	material := fmt.Sprintf("%d/%d/%d/%s", target.Handle, threadID, target.PID, target.StartID)
	if prefix == "windows-viewer:" {
		b := target.Bounds
		material += fmt.Sprintf("/%d/%d/%d/%d", b.X, b.Y, b.Width, b.Height)
	}
	digest := sha256.Sum256([]byte(material))
	return prefix + fmt.Sprintf("%x", digest[:16])
}

type windowOperation struct {
	Name      string `json:"name"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	EndX      int    `json:"endX"`
	EndY      int    `json:"endY"`
	DeltaY    int    `json:"deltaY"`
	Button    string `json:"button,omitempty"`
	Text      string `json:"text,omitempty"`
	Key       string `json:"key,omitempty"`
	TextLimit int    `json:"textLimit,omitempty"`
}

type windowBridgeRequest struct {
	Target    windowTarget    `json:"target"`
	Operation windowOperation `json:"operation"`
	MaxPixels int             `json:"maxPixels"`
	MaxBytes  int             `json:"maxBytes"`
	TimeoutMS int64           `json:"timeoutMs"`
}

type windowBridgeResponse struct {
	OK      bool          `json:"ok"`
	Error   string        `json:"error"`
	Capture *frameCapture `json:"capture"`
}

type frameCapture struct {
	Format     string `json:"format"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Base64Data string `json:"base64Data"`
}

type windowNativeError string

func (e windowNativeError) Error() string { return string(e) }

// windowBridge uses the existing, locally installed media executable. Neither
// its path nor the native HWND comes from a control-plane request.
type windowBridge struct{ path string }

func findWindowBridge() windowBridge {
	self, err := os.Executable()
	if err != nil || !filepath.IsAbs(self) {
		return windowBridge{}
	}
	path := filepath.Join(filepath.Dir(self), "cymonkey-device-audio.exe")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return windowBridge{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), windowOperationLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, windowBridgeMode, "probe")
	cmd.Dir = filepath.Dir(path)
	cmd.WaitDelay = time.Second
	cmd.Env = withoutControlSecrets(cmd.Environ())
	output := &boundedWindowOutput{limit: 64}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil || output.overflow || output.data.String() != windowBridgeMode {
		return windowBridge{}
	}
	return windowBridge{path: path}
}

func (b windowBridge) call(target windowTarget, operation windowOperation) (*frameCapture, error) {
	if b.path == "" {
		return nil, windowNativeError("unavailable")
	}
	request, err := json.Marshal(windowBridgeRequest{
		Target: target, Operation: operation, MaxPixels: windowCapturePixels,
		MaxBytes: windowCaptureBytes, TimeoutMS: windowOperationLimit.Milliseconds(),
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), windowOperationLimit+2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.path, windowBridgeMode)
	cmd.Dir = filepath.Dir(b.path)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(request)
	cmd.Env = withoutControlSecrets(cmd.Environ())
	output := &boundedWindowOutput{limit: base64.StdEncoding.EncodedLen(windowCaptureBytes) + 4096}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil || output.overflow {
		return nil, windowNativeError("unavailable")
	}
	return decodeWindowResult(output.data.Bytes(), target.Bounds, operation.Name == "display.capture")
}

func withoutControlSecrets(env []string) []string {
	safe := make([]string, 0, len(env))
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "CYMONKEY_") {
			safe = append(safe, item)
		}
	}
	return safe
}

type boundedWindowOutput struct {
	data     bytes.Buffer
	limit    int
	overflow bool
}

func (w *boundedWindowOutput) Write(data []byte) (int, error) {
	if len(data) > w.limit-w.data.Len() {
		w.overflow = true
		return 0, errors.New("window bridge response exceeds limit")
	}
	return w.data.Write(data)
}

func decodeWindowResult(data []byte, bounds windowBounds, capture bool) (*frameCapture, error) {
	var response windowBridgeResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, windowNativeError("unavailable")
	}
	if !response.OK {
		switch response.Error {
		case "stale", "denied", "not_focused", "limit", "busy", "invalid", "unavailable":
			return nil, windowNativeError(response.Error)
		default:
			return nil, windowNativeError("unavailable")
		}
	}
	frame := response.Capture
	if !capture && frame == nil {
		return nil, nil
	}
	if !capture || frame == nil || frame.Format != "image/png" || frame.Width != bounds.Width || frame.Height != bounds.Height {
		return nil, windowNativeError("unavailable")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(frame.Base64Data)
	if err != nil || len(decoded) > windowCaptureBytes || !bytes.HasPrefix(decoded, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, windowNativeError("unavailable")
	}
	return frame, nil
}
