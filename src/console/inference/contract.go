// Package inference is the Console's model contract: ext's
// ext.intelligence.inference/v1, which model adapters serve, and the interfaces every
// model client in the Console implements.
//
// contract_gen.go is generated from ext's contract and rules.go checks what its
// schema cannot say; testdata holds both to ext's own cases. The package calls no
// model, and it chooses no provider, endpoint or credential.
package inference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	// ErrInvalidRequest reports a malformed request.
	ErrInvalidRequest = errors.New("invalid request")
	// ErrInvalidResponse reports a malformed provider response.
	ErrInvalidResponse = errors.New("invalid provider response")
)

// Generator performs one generation.
type Generator interface {
	Generate(context.Context, GenerationRequest) (GenerationResponse, error)
}

// Streamer performs one generation and sends its events to the sink.
type Streamer interface {
	Stream(context.Context, GenerationRequest, EventSink) (GenerationResponse, error)
}

// Embedder embeds inputs.
type Embedder interface {
	Embed(context.Context, EmbeddingRequest) (EmbeddingResponse, error)
}

// Transcriber transcribes audio.
type Transcriber interface {
	Transcribe(context.Context, TranscriptionRequest) (TranscriptionResponse, error)
}

// Synthesizer turns text into audio.
type Synthesizer interface {
	Synthesize(context.Context, SpeechRequest) (SpeechStream, error)
}

// SpeechStream is synthesized audio. Close may be called more than once.
type SpeechStream interface{ io.ReadCloser }

// EventSink receives streaming events. An error from Emit ends the stream.
type EventSink interface {
	Emit(ctx context.Context, event GenerationEvent) error
}

// SinkFunc adapts a function to EventSink.
type SinkFunc func(context.Context, GenerationEvent) error

func (f SinkFunc) Emit(ctx context.Context, event GenerationEvent) error { return f(ctx, event) }

// Present reports whether the part has a reference.
func (r MediaReference) Present() bool { return r != MediaReference{} }

// Text returns the response's text parts, joined.
func (r GenerationResponse) Text() string {
	var text strings.Builder
	for _, part := range r.Message.Parts {
		if part.Kind == PartKindText {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}

// HasToolCalls reports whether the response proposes tool calls.
func (r GenerationResponse) HasToolCalls() bool { return len(r.Message.ToolCalls) > 0 }

// IsRefusal reports whether the model refused.
func (r GenerationResponse) IsRefusal() bool {
	for _, part := range r.Message.Parts {
		if part.Kind == PartKindRefusal {
			return true
		}
	}
	return r.StopReason == FinishReasonRefusal
}

// ValidateStructuredOutput checks that a completed response is a JSON object
// that validate accepts for the schema. A refusal, a truncated response and a
// tool proposal are never structured output.
func ValidateStructuredOutput(response GenerationResponse, schema json.RawMessage, validate func(schema, value json.RawMessage) error) error {
	if validate == nil || len(schema) == 0 || len(schema) > 1<<20 || !json.Valid(schema) {
		return fmt.Errorf("%w: schema validator and valid schema are required", ErrInvalidRequest)
	}
	if err := response.Validate(); err != nil {
		return err
	}
	if response.StopReason != "" && response.StopReason != FinishReasonStop || response.IsRefusal() || response.HasToolCalls() {
		return fmt.Errorf("%w: response is not completed structured output", ErrInvalidResponse)
	}
	value := json.RawMessage(response.Text())
	if !jsonObject(value) {
		return fmt.Errorf("%w: structured output must be a JSON object", ErrInvalidResponse)
	}
	if err := validate(schema, value); err != nil {
		return fmt.Errorf("%w: output does not match schema: %v", ErrInvalidResponse, err)
	}
	return nil
}

// Valid reports whether the contract names the capability.
func (c Capability) Valid() bool {
	switch c {
	case CapabilityGenerate, CapabilityStream, CapabilityEmbed, CapabilityTranscribe, CapabilitySynthesize,
		CapabilityStructuredOutput, CapabilityToolProposal, CapabilityModelListing:
		return true
	}
	return false
}
