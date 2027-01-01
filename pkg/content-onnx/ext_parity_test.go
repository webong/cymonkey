package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"jangolova/contentkit"

	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
)

func TestExtProviderYOLOParity(t *testing.T) {
	if os.Getenv("CYMONKEY_CONTENT_EXT_PARITY") != "1" {
		t.Skip("set CYMONKEY_CONTENT_EXT_PARITY=1 with a fixed-shape YOLO model and a sealed Ext provider to compare detections")
	}
	modelPath := parityEnvPath(t, "CYMONKEY_CONTENT_ONNX_MODEL")
	imagePath := parityEnvPath(t, "CYMONKEY_CONTENT_ONNX_IMAGE")
	runtimeLibrary := parityEnvPath(t, "CYMONKEY_CONTENT_ONNX_RUNTIME_LIBRARY")
	packageRoot := parityEnvPath(t, "CYMONKEY_CONTENT_EXT_PACKAGE_ROOT")
	t.Setenv("EXT_PLEDGE_LIBRARY", parityEnvPath(t, "EXT_PLEDGE_LIBRARY"))
	packageID := os.Getenv("CYMONKEY_CONTENT_EXT_PACKAGE_ID")
	packageDigest := os.Getenv("CYMONKEY_CONTENT_EXT_PACKAGE_DIGEST")
	if packageID == "" || packageDigest == "" {
		t.Fatal("CYMONKEY_CONTENT_EXT_PACKAGE_ID and CYMONKEY_CONTENT_EXT_PACKAGE_DIGEST are required")
	}
	height, width := 480, 640
	if size := os.Getenv("CYMONKEY_CONTENT_ONNX_SIZE"); size != "" {
		if _, err := fmt.Sscanf(size, "%dx%d", &height, &width); err != nil || height%32 != 0 || width%32 != 0 {
			t.Fatalf("CYMONKEY_CONTENT_ONNX_SIZE = %q, want HEIGHTxWIDTH in multiples of 32", size)
		}
	}
	pixels, err := os.ReadFile(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := os.Open(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	defer graph.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, graph); err != nil {
		t.Fatal(err)
	}
	modelDigest := hex.EncodeToString(digest.Sum(nil))
	model := contentkit.InstalledModel{
		Directory: filepath.Dir(modelPath),
		Manifest: contentkit.ModelManifest{
			APIVersion:   contentkit.ModelManifestAPIVersion,
			Name:         "yolo-parity",
			Version:      "1.0.0",
			Provider:     "onnx",
			Capabilities: []string{contentkit.CapabilityObjectDetect},
			Artifacts:    []contentkit.ModelArtifact{{Role: "yolo", File: filepath.Base(modelPath), SHA256: modelDigest}},
		},
	}
	device := os.Getenv("CYMONKEY_CONTENT_EXT_DEVICE")
	values := map[string]string{}
	if set := os.Getenv("CYMONKEY_CONTENT_EXT_VALUES"); set != "" {
		if err := json.Unmarshal([]byte(set), &values); err != nil {
			t.Fatalf("CYMONKEY_CONTENT_EXT_VALUES: %v", err)
		}
	}
	extSettings := func(boxes int) map[string]string {
		return map[string]string{"extProvider": string(parityJSON(t, map[string]any{
			"packageRoot":   packageRoot,
			"packageID":     packageID,
			"packageDigest": packageDigest,
			"device":        device,
			"values":        values,
			"inputShape":    []int{1, 3, height, width},
			"outputShape":   []int{1, 84, boxes},
		}))}
	}

	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	request := contentkit.ProviderAdapterObserveRequest{
		APIVersion: contentkit.ProviderAdapterAPIVersion,
		Request:    contentkit.ObserveRequest{APIVersion: contentkit.APIVersion, RequestID: "yolo-parity", Image: pixels},
	}
	legacy := observeParity(t, ctx, "onnx-runtime", model, map[string]string{"runtimeLibrary": runtimeLibrary}, request)
	direct := observeParity(t, ctx, "ext-provider", model, extSettings(height*width*21/1024), request) // one box a cell at strides 8, 16 and 32
	if varying := observeParity(t, ctx, "ext-provider", model, extSettings(0), request); !slices.Equal(varying, direct) {
		t.Errorf("with a number of boxes that varies: %+v, want %+v", varying, direct)
	}

	if len(legacy) == 0 || len(direct) != len(legacy) {
		t.Fatalf("expected matching nonempty detections, got ONNX Runtime=%d Ext=%d", len(legacy), len(direct))
	}
	if direct[0].Evidence == legacy[0].Evidence {
		t.Fatalf("expected distinct inference provenance, got %q for both paths", direct[0].Evidence)
	}
	const confidenceTolerance = 1e-5
	const boxTolerancePixels = 1e-3
	var maxConfidenceDelta, maxBoxDelta float64
	for index, want := range legacy {
		got := direct[index]
		boxDelta := max(
			math.Abs(got.Region.X-want.Region.X), math.Abs(got.Region.Y-want.Region.Y),
			math.Abs(got.Region.Width-want.Region.Width), math.Abs(got.Region.Height-want.Region.Height),
		)
		confidenceDelta := math.Abs(got.Confidence - want.Confidence)
		if got.Kind != want.Kind || got.Label != want.Label || got.Mask != want.Mask ||
			!(confidenceDelta <= confidenceTolerance && boxDelta <= boxTolerancePixels) {
			t.Errorf("detection %d differs: ONNX Runtime=%+v Ext=%+v", index, want, got)
		}
		maxConfidenceDelta = max(maxConfidenceDelta, confidenceDelta)
		maxBoxDelta = max(maxBoxDelta, boxDelta)
		t.Logf("detection %d: %s (ONNX Runtime %.8f, Ext %.8f)", index+1, want.Label, want.Confidence, got.Confidence)
	}
	t.Logf("model SHA-256 %s, %d detections, maximum confidence delta %.8g, maximum box delta %.8g px",
		modelDigest, len(legacy), maxConfidenceDelta, maxBoxDelta)
}

func observeParity(t *testing.T, ctx context.Context, backend string, model contentkit.InstalledModel, settings map[string]string, request contentkit.ProviderAdapterObserveRequest) []contentkit.Observation {
	t.Helper()
	p := &provider{descriptor: plugin.Descriptor{Identity: plugin.Identity{ID: "onnx"}}}
	t.Cleanup(func() {
		if err := p.close(); err != nil {
			t.Errorf("%s cleanup: %v", backend, err)
		}
	})
	call := func(method string, params any) any {
		t.Helper()
		result, err := p.call(ctx, "content.provider."+method, parityJSON(t, params))
		if err != nil {
			t.Fatalf("%s %s: %v", backend, method, err)
		}
		return result
	}
	value := call("model.inspect", map[string]any{"model": model, "settings": settings})
	inspection, ok := value.(map[string]any)
	if !ok || inspection["compatible"] != true || inspection["apiVersion"] != contentkit.ProviderAdapterAPIVersion {
		t.Fatalf("%s model inspection: %+v", backend, value)
	}
	call("start", map[string]any{"id": backend, "model": model, "settings": settings})
	value = call("observe", map[string]any{"request": request})
	response, ok := value.(contentkit.ProviderAdapterObserveResponse)
	if !ok || response.APIVersion != contentkit.ProviderAdapterAPIVersion || response.Response.RequestID != request.Request.RequestID {
		t.Fatalf("%s observe: %+v", backend, value)
	}
	if err := contentkit.ValidateObserveResponse(response.Response); err != nil {
		t.Fatalf("%s invalid observation response: %v", backend, err)
	}
	call("close", struct{}{})
	return response.Response.Observations
}

func parityEnvPath(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s is required", name)
	}
	path, err := filepath.Abs(value)
	if err != nil {
		t.Fatalf("resolve %s: %v", name, err)
	}
	return path
}

func parityJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
