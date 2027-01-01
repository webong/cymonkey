package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"cymonkey-content-plugin-onnx/tensor"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/storelayout"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"jangolova/contentkit"
)

type extProviderConfig struct {
	PackageRoot   string `json:"packageRoot"`
	PackageID     string `json:"packageID"`
	PackageDigest string `json:"packageDigest"`
	InputShape    []int  `json:"inputShape"`
	OutputShape   []int  `json:"outputShape"`
	Device        string `json:"device"`
	// Values are the adapter's own settings. It reads them as EXT_ADAPTER_VALUE_<KEY>.
	Values map[string]string `json:"values"`
}

var adapterValueKey = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)

func (c extProviderConfig) validate() error {
	// The package ID is also the provider's name in the model store and its references.
	if !filepath.IsAbs(c.PackageRoot) || strings.Contains(c.PackageID, "/") || (plugin.Identity{ID: c.PackageID, Revision: "reviewed"}).Validate() != nil ||
		!contentkit.ModelDigestPattern.MatchString(c.PackageDigest) {
		return errors.New("extProvider requires an absolute packageRoot, a packageID, and a reviewed packageDigest (lowercase SHA-256)")
	}
	if len(c.InputShape) != 4 || c.InputShape[0] != 1 || c.InputShape[1] != 3 || !boundedTensorShape(c.InputShape) {
		return errors.New("extProvider inputShape must be a bounded fixed [1,3,height,width] shape")
	}
	if !validOutputShape(c.OutputShape) {
		return errors.New("extProvider outputShape must be a bounded batch-one YOLO detection shape, with 0 for a number of boxes that varies")
	}
	if !tensor.ValidDevice(c.Device) {
		return fmt.Errorf("extProvider device %q is not cpu, gpu, npu or neuralEngine", c.Device)
	}
	keys := make(map[string]bool, len(c.Values))
	for key, value := range c.Values {
		if !adapterValueKey.MatchString(key) || keys[strings.ToUpper(key)] || strings.ContainsRune(value, 0) {
			return fmt.Errorf("extProvider values: %q is not a setting, or is repeated", key)
		}
		keys[strings.ToUpper(key)] = true
	}
	return nil
}

func (c extProviderConfig) environment() []string {
	var env []string
	for key, value := range c.Values {
		env = append(env, "EXT_ADAPTER_VALUE_"+strings.ToUpper(key)+"="+value)
	}
	slices.Sort(env)
	return env
}

func validOutputShape(shape []int) bool {
	if len(shape) != 3 || shape[0] != 1 {
		return false
	}
	boxes := slices.Index(shape, 0)
	if boxes < 0 {
		return min(shape[1], shape[2]) > 4 && boundedTensorShape(shape)
	}
	// The channels, 4 box values and the class scores, are the other dimension.
	return shape[3-boxes] > 4 && boundedTensorShape([]int{shape[3-boxes]})
}

func boundedTensorShape(shape []int) bool {
	count := 1
	for _, dim := range shape {
		if dim < 1 || dim > tensor.MaxBytes/4/count {
			return false
		}
		count *= dim
	}
	return true
}

type extTensorSession struct {
	process     *host.Process
	modelRoot   string
	reference   string
	inputShape  []int
	outputShape []int
	device      string
}

// The private store contains only the approved model, so this transport
// reference can be reused across independently scoped workers.
const (
	extModelName    = "yolo"
	extModelVersion = "1.0.0"
)

func extModelReference(packageID string) string {
	return packageID + "/" + extModelName + "@" + extModelVersion
}

func startExtEngine(ctx context.Context, config engineConfig) (*onnxEngine, error) {
	selected := config.extProvider
	engine := &onnxEngine{
		id: config.id, confidence: config.confidence, iou: config.iou,
		evidence: fmt.Sprintf("onnx:%s;ext=%s", filepath.Base(config.modelPath), selected.PackageID),
	}
	if selected.Device != "" {
		engine.evidence += ";device=" + selected.Device
	}
	if err := engine.resolveTensorLayout(asInt64(selected.InputShape), asInt64(selected.OutputShape)); err != nil {
		return nil, fmt.Errorf("Ext model tensor layout: %w", err)
	}
	packages, err := store.NewWithLayout(selected.PackageRoot, store.Limits{}, storelayout.Ext())
	if err != nil {
		return nil, err
	}
	resolve := func() (store.Entrypoint, error) {
		return packages.ResolveEntrypoint(selected.PackageID, tensor.ContractName, tensor.ContractVersion, tensor.ContractName+"/"+tensor.ContractVersion, selected.PackageDigest)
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
		Launch: &host.Command{Path: entry.Path, Args: []string{"run"}, Env: selected.environment()},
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
		Authorize: authorizeModel(root, extModelReference(selected.PackageID)),
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open Ext model provider: %w", err), os.RemoveAll(root))
	}
	engine.ext = &extTensorSession{
		process: proc, modelRoot: root, reference: extModelReference(selected.PackageID),
		inputShape: selected.InputShape, outputShape: selected.OutputShape, device: selected.Device,
	}
	return engine, nil
}

func authorizeModel(root, reference string) func(context.Context, plugin.Request) error {
	return func(ctx context.Context, request plugin.Request) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if request.Contract != tensor.Contract || request.Operation != tensor.OperationInfer {
			return fmt.Errorf("%w: only Ext model inference is authorized", plugin.ErrDenied)
		}
		var envelope tensor.RequestEnvelope[tensor.InferRequest]
		if err := plugin.Decode(request.Payload, &envelope); err != nil {
			return fmt.Errorf("%w: %w", plugin.ErrDenied, err)
		}
		if scope, err := envelope.Open(tensor.OperationInfer); err != nil || scope.Root != root || scope.Reference != reference {
			return fmt.Errorf("%w: Ext inference must use the approved model", plugin.ErrDenied)
		}
		return nil
	}
}

// stageExtModel writes the approved model into root as ext's model store lays
// it out: a content.model/v1 manifest beside the artifact it names. The
// provider checks the digest again before it loads the model.
func stageExtModel(ctx context.Context, root string, config engineConfig) (err error) {
	const artifact = "model.onnx"
	directory := filepath.Join(root, config.extProvider.PackageID, extModelName, extModelVersion)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	source, err := os.Open(config.modelPath)
	if err != nil {
		return err
	}
	defer source.Close()
	staged, err := os.OpenFile(filepath.Join(directory, artifact), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	digest := sha256.New()
	_, err = io.Copy(io.MultiWriter(staged, digest), source)
	if err := errors.Join(err, staged.Close(), ctx.Err()); err != nil {
		return fmt.Errorf("stage YOLO artifact for Ext: %w", err)
	}
	if hex.EncodeToString(digest.Sum(nil)) != config.modelSHA256 {
		return errModelDigest
	}
	manifest, err := json.Marshal(map[string]any{
		"apiVersion": contentkit.ModelManifestAPIVersion, "provider": config.extProvider.PackageID, "name": extModelName, "version": extModelVersion,
		"capabilities": []string{contentkit.CapabilityObjectDetect},
		"artifacts":    []map[string]string{{"role": "model", "file": artifact, "sha256": config.modelSHA256}},
	})
	if err != nil {
		return err
	}
	// Without a manifest the model is not installed, so it is written last.
	return os.WriteFile(filepath.Join(directory, "manifest.json"), manifest, 0o600)
}

var errModelDigest = errors.New("the YOLO artifact is not the one that was approved")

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
	input, err := tensor.FromFloat32(s.inputShape, values)
	if err != nil {
		return nil, fmt.Errorf("build Ext input tensor: %w", err)
	}
	response, err := tensor.Infer(ctx, s.process, tensor.InferRequest{
		Root: s.modelRoot, Reference: s.reference, Inputs: []tensor.Tensor{input}, Device: s.device,
	})
	if err != nil {
		return nil, fmt.Errorf("run Ext model inference: %w", err)
	}
	if len(response.Outputs) != 1 {
		return nil, fmt.Errorf("Ext model returned %d tensors, want one YOLO output", len(response.Outputs))
	}
	output := response.Outputs[0]
	if !slices.EqualFunc(output.Shape, s.outputShape, func(got, want int) bool { return got == want || want == 0 }) {
		return nil, fmt.Errorf("Ext model returned shape %v, want %v", output.Shape, s.outputShape)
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
