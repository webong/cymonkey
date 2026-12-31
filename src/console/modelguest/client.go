package modelguest

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"

	"cymonkey/src/console/inference"
	"jangolova/contentkit"

	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/guest/author"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/guest/stream"
)

var inferenceContract = plugin.ContractRef{Name: inference.ContractName, Version: inference.ContractVersion}

// call runs one ext.intelligence.inference/v1 operation. Its claim is an ID of the
// call; the Console keeps no record of it.
func call[Output any](ctx context.Context, caller author.Caller, operation string, input any) (Output, error) {
	response, err := author.Call(ctx, caller, author.Method[inference.RequestEnvelope[any], inference.ResponseEnvelope[Output]]{
		Contract: inferenceContract, Operation: plugin.Operation{Name: operation},
	}, inference.NewRequest(operation, rand.Text(), input))
	if err != nil {
		var none Output
		return none, modelError(operation, err)
	}
	output, err := response.Open(operation)
	if err != nil {
		return output, fmt.Errorf("%w: %w", inference.ErrInvalidResponse, err)
	}
	return output, nil
}

// openStream runs an operation that returns a stream handle and opens the stream.
func openStream(ctx context.Context, caller author.Caller, operation string, input any) (*stream.Client, error) {
	handle, err := call[inference.StreamHandle](ctx, caller, operation, input)
	if err != nil {
		return nil, err
	}
	parameters, err := json.Marshal(inference.StreamOpen{Op: operation, ID: handle.ID})
	if err != nil {
		return nil, err
	}
	opened, err := stream.Open(ctx, caller, parameters)
	return opened, modelError(operation, err)
}

func decodeItem[Item any](raw json.RawMessage) (Item, error) {
	var item Item
	if err := json.Unmarshal(raw, &item); err != nil {
		return item, fmt.Errorf("%w: stream item: %v", inference.ErrInvalidResponse, err)
	}
	return item, nil
}

// modelError gives an adapter's error code the kind the Console's HTTP model
// clients report. A code the contract does not name is returned unchanged.
func modelError(operation string, err error) error {
	var remote *plugin.RemoteError
	if !errors.As(err, &remote) {
		return err
	}
	failure := &contentkit.ModelError{Operation: operation, Cause: err}
	switch remote.Code {
	case inference.CodeAuthentication, inference.CodeAuthorization:
		failure.Kind = contentkit.ErrorAuthentication
	case inference.CodeRateLimit:
		failure.Kind, failure.Retryable = contentkit.ErrorRateLimit, true
	case inference.CodeTimeout:
		failure.Kind, failure.Retryable = contentkit.ErrorDeadline, true
	case inference.CodeCanceled:
		failure.Kind = contentkit.ErrorCanceled
	case inference.CodeUnavailable, inference.CodeTransientNative:
		failure.Kind, failure.Retryable = contentkit.ErrorUnavailable, true
	case inference.CodeResourceExhausted:
		failure.Kind = contentkit.ErrorUnavailable
	case inference.CodeUnsupported:
		failure.Kind = contentkit.ErrorUnsupported
	case inference.CodeInvalidRequest, inference.CodeIncompatibleModel:
		failure.Kind = contentkit.ErrorInvalidInput
	case inference.CodeInvalidResponse:
		failure.Kind = contentkit.ErrorInvalidResponse
	default:
		return err
	}
	return fmt.Errorf("%w: %s", failure, remote.Message)
}
