package inference

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"cymonkey/src/console/internal/contracttest"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

func TestContract(t *testing.T) {
	contracttest.Check(t, "testdata/v1", map[string]contracttest.Type{
		"ProviderInfo":          reflect.TypeFor[ProviderInfo](),
		"ModelInfo":             reflect.TypeFor[ModelInfo](),
		"ModelList":             reflect.TypeFor[ModelList](),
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
