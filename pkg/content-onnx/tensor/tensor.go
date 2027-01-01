// Package tensor is this plugin's side of ext's ext.intelligence.tensor/v1: the types
// generated from the contract, the rules its schema cannot say, and the call.
package tensor

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

// MaxBytes bounds the tensor data of one request and of one response.
const MaxBytes = 16 << 20

// Contract is ext.intelligence.tensor/v1.
var Contract = plugin.ContractRef{Name: ContractName, Version: ContractVersion}

// ErrInvalid reports a value the contract does not allow.
var ErrInvalid = errors.New("invalid model value")

// FromFloat32 copies values into a tensor.
func FromFloat32(shape []int, values []float32) (Tensor, error) {
	data := make([]byte, 0, 4*len(values))
	for _, value := range values {
		data = binary.LittleEndian.AppendUint32(data, math.Float32bits(value))
	}
	tensor := Tensor{Shape: shape, Data: data, Format: "float32"}
	return tensor, tensor.Validate()
}

// Float32 returns a copy of a valid tensor's values.
func (t Tensor) Float32() []float32 {
	values := make([]float32, len(t.Data)/4)
	for i := range values {
		values[i] = math.Float32frombits(binary.LittleEndian.Uint32(t.Data[4*i:]))
	}
	return values
}

// Validate checks the tensor's format and shape, and that data fills the shape.
func (t Tensor) Validate() error {
	if t.Format != "float32" {
		return fmt.Errorf("%w: tensor format %q is not supported", ErrInvalid, t.Format)
	}
	if len(t.Shape) < 1 || len(t.Shape) > 8 {
		return fmt.Errorf("%w: a tensor has 1 to 8 dimensions", ErrInvalid)
	}
	size := 4
	for _, dimension := range t.Shape {
		if dimension < 1 || dimension > MaxBytes/size {
			return fmt.Errorf("%w: tensor shape %v is out of range", ErrInvalid, t.Shape)
		}
		size *= dimension
	}
	if len(t.Data) != size {
		return fmt.Errorf("%w: tensor holds %d bytes, its shape needs %d", ErrInvalid, len(t.Data), size)
	}
	return nil
}

func validateAll(tensors []Tensor) error {
	if len(tensors) < 1 || len(tensors) > 64 {
		return fmt.Errorf("%w: expected 1 to 64 tensors", ErrInvalid)
	}
	total := 0
	for _, tensor := range tensors {
		if err := tensor.Validate(); err != nil {
			return err
		}
		if total += len(tensor.Data); total > MaxBytes {
			return fmt.Errorf("%w: tensors exceed %d bytes", ErrInvalid, MaxBytes)
		}
	}
	return nil
}

// ValidDevice reports whether the contract has the device. Empty leaves it to the provider.
func ValidDevice(device string) bool {
	return slices.Contains([]string{"", "cpu", "gpu", "npu", "neuralEngine"}, device)
}

// Validate checks the request.
func (r InferRequest) Validate() error {
	if !filepath.IsAbs(r.Root) {
		return fmt.Errorf("%w: an absolute model root is required", ErrInvalid)
	}
	provider, rest, _ := strings.Cut(r.Reference, "/")
	name, version, _ := strings.Cut(rest, "@")
	if provider == "" || name == "" || version == "" || strings.ContainsAny(name+version, `/\`) {
		return fmt.Errorf("%w: a model reference is provider/name@version", ErrInvalid)
	}
	if !ValidDevice(r.Device) {
		return fmt.Errorf("%w: unknown device %q", ErrInvalid, r.Device)
	}
	return validateAll(r.Inputs)
}

// Validate checks the response.
func (r InferResponse) Validate() error { return validateAll(r.Outputs) }

// Process is a running package that the host authorized for the contract.
type Process interface {
	Call(ctx context.Context, method string, input, output any) error
}

// Infer runs the model once.
func Infer(ctx context.Context, process Process, request InferRequest) (InferResponse, error) {
	if err := request.Validate(); err != nil {
		return InferResponse{}, err
	}
	var envelope ResponseEnvelope[InferResponse]
	if err := process.Call(ctx, ContractName+"."+OperationInfer, NewRequest(OperationInfer, rand.Text(), request), &envelope); err != nil {
		return InferResponse{}, err
	}
	response, err := envelope.Open(OperationInfer)
	if err != nil {
		return InferResponse{}, err
	}
	return response, response.Validate()
}
