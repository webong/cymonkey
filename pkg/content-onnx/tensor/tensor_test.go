package tensor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

func TestContractCases(t *testing.T) {
	data, err := os.ReadFile("testdata/v1/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Cases []struct {
			Name, Definition string
			Value            json.RawMessage
			Valid            bool
		}
	}
	if err := json.Unmarshal(data, &suite); err != nil || len(suite.Cases) == 0 {
		t.Fatalf("%v, %d cases", err, len(suite.Cases))
	}
	types := map[string]func() interface{ Validate() error }{
		"Tensor":        func() interface{ Validate() error } { return new(Tensor) },
		"InferRequest":  func() interface{ Validate() error } { return new(InferRequest) },
		"InferResponse": func() interface{ Validate() error } { return new(InferResponse) },
	}
	for _, c := range suite.Cases {
		t.Run(c.Definition+"/"+c.Name, func(t *testing.T) {
			value := types[c.Definition]()
			decoder := json.NewDecoder(bytes.NewReader(c.Value))
			decoder.DisallowUnknownFields()
			err := decoder.Decode(value)
			if err == nil {
				err = value.Validate()
			}
			if (err == nil) != c.Valid {
				t.Errorf("valid = %v, error = %v", c.Valid, err)
			}
		})
	}
}

type fakeProcess func(method string, request InferRequest) InferResponse

func (f fakeProcess) Call(_ context.Context, method string, input, output any) error {
	request, err := input.(RequestEnvelope[InferRequest]).Open(OperationInfer)
	if err != nil {
		return err
	}
	*output.(*ResponseEnvelope[InferResponse]) = NewResponse(OperationInfer, f(method, request))
	return nil
}

func TestInfer(t *testing.T) {
	input, err := FromFloat32([]int{1, 2}, []float32{1.5, -2})
	if err != nil || !reflect.DeepEqual(input.Float32(), []float32{1.5, -2}) {
		t.Fatalf("%v, %v", input.Float32(), err)
	}
	request := InferRequest{Root: t.TempDir(), Reference: "onnxruntime/yolo@1.0.0", Inputs: []Tensor{input}}
	response, err := Infer(t.Context(), fakeProcess(func(method string, request InferRequest) InferResponse {
		if method != "ext.intelligence.tensor.infer" {
			t.Errorf("called %s", method)
		}
		return InferResponse{Outputs: request.Inputs}
	}), request)
	if err != nil || !reflect.DeepEqual(response.Outputs, request.Inputs) {
		t.Fatalf("%+v, %v", response, err)
	}
	truncated := fakeProcess(func(string, InferRequest) InferResponse {
		return InferResponse{Outputs: []Tensor{{Shape: []int{4}, Data: []byte{0}, Format: "float32"}}}
	})
	if _, err := Infer(t.Context(), truncated, request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a tensor that does not fill its shape: %v", err)
	}
}

func TestEnvelopes(t *testing.T) {
	data, err := os.ReadFile("testdata/v1/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Envelopes []struct {
			Name, Operation, Kind string
			Envelope              json.RawMessage
			Valid                 bool
		}
	}
	if err := json.Unmarshal(data, &suite); err != nil || len(suite.Envelopes) == 0 {
		t.Fatalf("%v, %d envelopes", err, len(suite.Envelopes))
	}
	for _, c := range suite.Envelopes {
		t.Run(c.Operation+" "+c.Kind+"/"+c.Name, func(t *testing.T) {
			var err error
			if c.Kind == "request" {
				var request RequestEnvelope[json.RawMessage]
				if err = plugin.Decode(c.Envelope, &request); err == nil {
					_, err = request.Open(c.Operation)
				}
			} else {
				var response ResponseEnvelope[json.RawMessage]
				if err = plugin.Decode(c.Envelope, &response); err == nil {
					_, err = response.Open(c.Operation)
				}
			}
			if (err == nil) != c.Valid {
				t.Errorf("opened with %v", err)
			}
		})
	}
}
