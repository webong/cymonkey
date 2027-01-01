package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cymonkey-content-plugin-onnx/tensor"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

func TestExtModelAuthorizationBindsOperationAndModel(t *testing.T) {
	root := t.TempDir()
	authorize := authorizeModel(root)
	for _, tc := range []struct {
		name, operation, root, reference string
		want                             error
	}{
		{"approved model", "infer", root, extModelReference, nil},
		{"different operation", "load", root, extModelReference, plugin.ErrDenied},
		{"different root", "infer", root + "-other", extModelReference, plugin.ErrDenied},
		{"different reference", "infer", root, "onnxruntime/yolo@2.0.0", plugin.ErrDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(tensor.NewRequest(tensor.OperationInfer, "call-1", tensor.InferRequest{Root: tc.root, Reference: tc.reference}))
			if err != nil {
				t.Fatal(err)
			}
			request := plugin.Request{Contract: tensor.Contract, Operation: tc.operation, Payload: payload}
			if err := authorize(context.Background(), request); !errors.Is(err, tc.want) {
				t.Fatalf("authorization returned %v, want %v", err, tc.want)
			}
		})
	}
}

func TestExtProviderDevice(t *testing.T) {
	for device, valid := range map[string]bool{"": true, "cpu": true, "gpu": true, "npu": true, "neuralEngine": true, "cuda": false, "GPU": false} {
		value, err := json.Marshal(map[string]any{
			"packageRoot": t.TempDir(), "packageID": "onnxruntime", "packageDigest": strings.Repeat("a", 64),
			"inputShape": []int{1, 3, 480, 640}, "outputShape": []int{1, 84, 6300}, "device": device,
		})
		if err != nil {
			t.Fatal(err)
		}
		settings, err := parseProviderSettings(map[string]string{"extProvider": string(value)})
		if (err == nil) != valid || valid && settings.extProvider.Device != device {
			t.Errorf("device %q: %+v, %v", device, settings.extProvider, err)
		}
	}
}

func TestExtProviderOutputShape(t *testing.T) {
	for _, c := range []struct {
		shape []int
		valid bool
	}{
		{[]int{1, 84, 6300}, true},
		{[]int{1, 6300, 84}, true},
		{[]int{1, 84, 0}, true},
		{[]int{1, 0, 84}, true},
		{[]int{1, 0, 0}, false},
		{[]int{0, 84, 6300}, false},
		{[]int{0, 84, 0}, false},
		{[]int{1, 84, -1}, false},
		{[]int{1, 4, 0}, false},
		{[]int{1, 84}, false},
		{[]int{1, 84, 1 << 20}, false},
		{[]int{1, 1 << 23, 0}, false},
	} {
		if validOutputShape(c.shape) != c.valid {
			t.Errorf("%v: valid = %v", c.shape, !c.valid)
		}
	}
}

// The payload is what the provider reads, so the approved model beside another
// one, or outside the envelope, authorizes nothing.
func TestExtModelAuthorizationReadsOneModel(t *testing.T) {
	root := t.TempDir()
	approved, err := json.Marshal(tensor.InferRequest{Root: root, Reference: extModelReference})
	if err != nil {
		t.Fatal(err)
	}
	head := `"apiVersion":"ext.io/v1","kind":"request","verb":"execute","capability":"ext.intelligence.tensor/v1","claim":"call-1"`
	other := `{"root":"/other","reference":"onnxruntime/yolo@2.0.0","inputs":[]}`
	for name, payload := range map[string]string{
		"no envelope":      string(approved),
		"model outside":    `{` + head + `,"root":"` + root + `","reference":"` + extModelReference + `","data":` + other + `}`,
		"data twice":       `{` + head + `,"data":` + other + `,"data":` + string(approved) + `}`,
		"data in capitals": `{` + head + `,"data":` + string(approved) + `,"Data":` + other + `}`,
	} {
		request := plugin.Request{Contract: tensor.Contract, Operation: tensor.OperationInfer, Payload: []byte(payload)}
		if err := authorizeModel(root)(t.Context(), request); !errors.Is(err, plugin.ErrDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExtModelStagingRejectsDifferentArtifact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "changed.onnx")
	if err := os.WriteFile(path, []byte("unreviewed replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	err := stageExtModel(t.Context(), root, engineConfig{modelPath: path, modelSHA256: strings.Repeat("a", 64)})
	if !errors.Is(err, errModelDigest) {
		t.Fatalf("staging returned %v, want digest mismatch", err)
	}
	_, err = os.Stat(filepath.Join(root, extModelProvider, extModelName, extModelVersion, "manifest.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("model published after failed staging: %v", err)
	}
}

// testdata/store is ext's own model store fixture, which providers load.
func TestExtModelStagingFollowsTheStoreLayout(t *testing.T) {
	const fixture = "testdata/store/onnxruntime/example-model/1.0.0"
	source := filepath.Join(fixture, "model.onnx")
	want := readManifest(t, filepath.Join(fixture, "manifest.json"))
	digest := want["artifacts"].([]any)[0].(map[string]any)["sha256"].(string)
	root := t.TempDir()
	if err := stageExtModel(t.Context(), root, engineConfig{modelPath: source, modelSHA256: digest}); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(root, extModelProvider, extModelName, extModelVersion)
	want["name"], want["version"] = extModelName, extModelVersion
	if got := readManifest(t, filepath.Join(staged, "manifest.json")); !reflect.DeepEqual(got, want) {
		t.Errorf("manifest is %v, want %v", got, want)
	}
	model, err := os.ReadFile(filepath.Join(staged, "model.onnx"))
	if err != nil || string(model) != "example model bytes" {
		t.Errorf("staged model is %q; %v", model, err)
	}
}

func readManifest(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}
