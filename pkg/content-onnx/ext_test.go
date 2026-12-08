package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	model "github.com/webong/ext/src/ctn/contract/model"
	bridge "github.com/webong/ext/src/ctn/model"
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
			payload, err := json.Marshal(bridge.InferRequest{Root: tc.root, Reference: tc.reference})
			if err != nil {
				t.Fatal(err)
			}
			request := plugin.Request{Contract: bridge.ContractRef, Operation: tc.operation, Payload: payload}
			if err := authorize(context.Background(), request); !errors.Is(err, tc.want) {
				t.Fatalf("authorization returned %v, want %v", err, tc.want)
			}
		})
	}
}

func TestExtModelStagingRejectsDifferentArtifact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "changed.onnx")
	if err := os.WriteFile(path, []byte("unreviewed replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	err := stageExtModel(t.Context(), root, engineConfig{modelPath: path, modelSHA256: strings.Repeat("a", 64)})
	if !errors.Is(err, model.ErrDigest) {
		t.Fatalf("staging returned %v, want digest mismatch", err)
	}
	_, err = os.Stat(filepath.Join(root, extModelProvider, extModelName, extModelVersion))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("model published after failed staging: %v", err)
	}
}
