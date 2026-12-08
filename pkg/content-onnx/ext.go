package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/webong/ext/pkg/ext-go/cengine/plugin/host"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/process"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/storelayout"
	model "github.com/webong/ext/src/ctn/contract/model"
	bridge "github.com/webong/ext/src/ctn/model"
	"jangolova/contentkit"
)

type extProviderConfig struct {
	PackageRoot   string `json:"packageRoot"`
	PackageID     string `json:"packageID"`
	PackageDigest string `json:"packageDigest"`
	InputShape    []int  `json:"inputShape"`
	OutputShape   []int  `json:"outputShape"`
}

func (c extProviderConfig) validate() error {
	if !filepath.IsAbs(c.PackageRoot) || (plugin.Identity{ID: c.PackageID, Revision: "reviewed"}).Validate() != nil ||
		!contentkit.ModelDigestPattern.MatchString(c.PackageDigest) {
		return errors.New("extProvider requires an absolute packageRoot, a packageID, and a reviewed packageDigest (lowercase SHA-256)")
	}
	if len(c.InputShape) != 4 || c.InputShape[0] != 1 || c.InputShape[1] != 3 || !boundedTensorShape(c.InputShape) {
		return errors.New("extProvider inputShape must be a bounded fixed [1,3,height,width] shape")
	}
	if len(c.OutputShape) != 3 || c.OutputShape[0] != 1 || min(c.OutputShape[1], c.OutputShape[2]) <= 4 || !boundedTensorShape(c.OutputShape) {
		return errors.New("extProvider outputShape must be a bounded fixed batch-one YOLO detection shape")
	}
	return nil
}

func boundedTensorShape(shape []int) bool {
	count := 1
	for _, dim := range shape {
		if dim < 1 || dim > bridge.MaxWireTensorBytes/4/count {
			return false
		}
		count *= dim
	}
	return true
}

type extTensorSession struct {
	process     *host.Process
	client      *bridge.Client
	modelRoot   string
	inputShape  []int
	outputShape []int
}

// The private store contains only the approved model, so this transport
// reference can be reused across independently scoped workers.
const (
	extModelProvider  = "onnxruntime"
	extModelName      = "yolo"
	extModelVersion   = "1.0.0"
	extModelReference = extModelProvider + "/" + extModelName + "@" + extModelVersion
)

func startExtEngine(ctx context.Context, config engineConfig) (*onnxEngine, error) {
	selected := config.extProvider
	engine := &onnxEngine{
		id: config.id, confidence: config.confidence, iou: config.iou,
		evidence: fmt.Sprintf("onnx:%s;ext=%s", filepath.Base(config.modelPath), selected.PackageID),
	}
	if err := engine.resolveTensorLayout(asInt64(selected.InputShape), asInt64(selected.OutputShape)); err != nil {
		return nil, fmt.Errorf("Ext model tensor layout: %w", err)
	}
	packages, err := store.NewWithLayout(selected.PackageRoot, store.Limits{}, storelayout.Ext())
	if err != nil {
		return nil, err
	}
	resolve := func() (store.Entrypoint, error) {
		return packages.ResolveEntrypoint(selected.PackageID, bridge.ContractName, bridge.ContractVersion, bridge.Protocol, selected.PackageDigest)
	}
	entry, err := resolve()
	if err != nil {
		return nil, fmt.Errorf("resolve reviewed Ext model provider: %w", err)
	}
	root, err := os.MkdirTemp("", "cymonkey-ext-yolo-")
	if err != nil {
		return nil, fmt.Errorf("create private Ext model store: %w", err)
	}
	if err := stageExtModel(ctx, root, config); err != nil {
		return nil, errors.Join(err, os.RemoveAll(root))
	}
	proc, err := host.Open(ctx, entry.Package, host.Options{
		Launch: &process.Command{Path: entry.Path, Args: []string{"run"}},
		Verify: func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			current, err := resolve()
			if err != nil {
				return err
			}
			if current.Path != entry.Path || current.Name != entry.Name || current.Artifact != entry.Artifact {
				return fmt.Errorf("%w: reviewed Ext model entrypoint changed", plugin.ErrDenied)
			}
			return nil
		},
		Authorize: authorizeModel(root),
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open Ext model provider: %w", err), os.RemoveAll(root))
	}
	engine.ext = &extTensorSession{
		process: proc, client: bridge.NewProcessClient(proc), modelRoot: root,
		inputShape: selected.InputShape, outputShape: selected.OutputShape,
	}
	return engine, nil
}

func authorizeModel(root string) func(context.Context, plugin.Request) error {
	return func(ctx context.Context, request plugin.Request) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if request.Contract != bridge.ContractRef || request.Operation != "infer" {
			return fmt.Errorf("%w: only Ext model inference is authorized", plugin.ErrDenied)
		}
		var scope struct{ Root, Reference string }
		if err := json.Unmarshal(request.Payload, &scope); err != nil || scope.Root != root || scope.Reference != extModelReference {
			return fmt.Errorf("%w: Ext inference must use the approved model", plugin.ErrDenied)
		}
		return nil
	}
}

func stageExtModel(ctx context.Context, root string, config engineConfig) (err error) {
	models, err := model.OpenStore(root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, models.Close()) }()
	const artifactName = "model.onnx"
	_, err = models.Install(ctx, model.Manifest{
		APIVersion: model.ManifestAPIVersion,
		Provider:   extModelProvider, Name: extModelName, Version: extModelVersion,
		Capabilities: []string{contentkit.CapabilityObjectDetect},
		Artifacts:    []model.Artifact{{Role: "model", File: artifactName, SHA256: config.modelSHA256}},
	}, map[string]model.ArtifactSource{artifactName: onnxArtifactSource(config.modelPath)})
	if err != nil {
		return fmt.Errorf("stage verified YOLO artifact for Ext: %w", err)
	}
	return nil
}

type onnxArtifactSource string

func (p onnxArtifactSource) Size() int64 { return -1 }

func (p onnxArtifactSource) Open(ctx context.Context) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Open(string(p))
}

func inspectExtModel(ctx context.Context, config engineConfig) (err error) {
	engine, err := startExtEngine(ctx, config)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	_, err = engine.ext.infer(ctx, make([]float32, 3*engine.inputWidth*engine.inputHeight))
	return err
}

func (s *extTensorSession) infer(ctx context.Context, values []float32) ([]float32, error) {
	input, err := model.FromFloat32(s.inputShape, values)
	if err != nil {
		return nil, fmt.Errorf("build Ext input tensor: %w", err)
	}
	response, err := s.client.Infer(ctx, bridge.InferRequest{
		Root: s.modelRoot, Reference: extModelReference, Inputs: []model.Tensor{input},
	})
	if err != nil {
		return nil, fmt.Errorf("run Ext model inference: %w", err)
	}
	if len(response.Outputs) != 1 {
		return nil, fmt.Errorf("Ext model returned %d tensors, want one YOLO output", len(response.Outputs))
	}
	output := response.Outputs[0]
	if output.Format != "float32" || !slices.Equal(output.Shape, s.outputShape) {
		return nil, fmt.Errorf("Ext model returned %s shape %v, want float32 %v", output.Format, output.Shape, s.outputShape)
	}
	return output.Float32(), nil
}

func (s *extTensorSession) close() error {
	return errors.Join(s.process.Close(), os.RemoveAll(s.modelRoot))
}

func asInt64(shape []int) []int64 {
	dims := make([]int64, len(shape))
	for i, dim := range shape {
		dims[i] = int64(dim)
	}
	return dims
}
