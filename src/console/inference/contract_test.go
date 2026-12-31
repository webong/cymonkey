package inference

import (
	"reflect"
	"testing"

	"cymonkey/src/console/internal/contracttest"
)

func TestContract(t *testing.T) {
	contracttest.Check(t, "testdata/v1", map[string]contracttest.Type{
		"ProviderInfo":          reflect.TypeFor[ProviderInfo](),
		"ModelInfo":             reflect.TypeFor[ModelInfo](),
		"MediaReference":        reflect.TypeFor[MediaReference](),
		"Part":                  reflect.TypeFor[Part](),
		"ToolDefinition":        reflect.TypeFor[ToolDefinition](),
		"ToolCall":              reflect.TypeFor[ToolCall](),
		"TokenUsage":            reflect.TypeFor[TokenUsage](),
		"Limits":                reflect.TypeFor[Limits](),
		"GenerationRequest":     reflect.TypeFor[GenerationRequest](),
		"GenerationResponse":    reflect.TypeFor[GenerationResponse](),
		"GenerationEvent":       reflect.TypeFor[GenerationEvent](),
		"EmbeddingRequest":      reflect.TypeFor[EmbeddingRequest](),
		"EmbeddingResponse":     reflect.TypeFor[EmbeddingResponse](),
		"TranscriptionRequest":  reflect.TypeFor[TranscriptionRequest](),
		"TranscriptionResponse": reflect.TypeFor[TranscriptionResponse](),
		"SpeechRequest":         reflect.TypeFor[SpeechRequest](),
		"StreamHandle":          reflect.TypeFor[StreamHandle](),
		"StreamOpen":            reflect.TypeFor[StreamOpen](),
	})
}
