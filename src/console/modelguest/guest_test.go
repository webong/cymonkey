package modelguest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"cymonkey/src/console/inference"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/guest/author"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/guest/stream"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/transport/jsonline"
)

// The test binary doubles as a model adapter: started with "run", it serves
// ext.intelligence.inference/v1 over stdio from the canned answers below.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "run" {
		if os.Getenv("EXT_ADAPTER_VALUE_endpoint") != fixtureEndpoint || os.Getenv("EXT_ADAPTER_VALUE_api_key") != "guest-key" {
			os.Exit(2)
		}
		if err := serveFixture(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	os.Exit(m.Run())
}

func serveFixture(ctx context.Context) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(binary)
	registry, err := fixtureRegistry(plugin.Identity{ID: "fixture", Version: "1.0.0", Revision: hex.EncodeToString(digest[:])})
	if err != nil {
		return err
	}
	guest, err := registry.Guest(author.Options{Authorize: authorize})
	if err != nil {
		return err
	}
	return jsonline.ServeStdio(ctx, guest)
}

// fixtureAudio is larger than one guest chunk, so it arrives in several.
var fixtureAudio = bytes.Repeat([]byte("ID3-audio-"), 20000)

func fixtureResponse(model string) inference.GenerationResponse {
	return inference.GenerationResponse{
		Model: model, StopReason: inference.FinishReasonStop,
		Message: inference.Message{Role: inference.RoleAssistant, Parts: []inference.Part{{Kind: inference.PartKindText, Text: "note a"}}},
		Usage:   inference.TokenUsage{Input: 3, Output: 2, Total: 5},
	}
}

func fixtureRegistry(identity plugin.Identity) (*author.Registry, error) {
	registry, err := author.New(identity)
	if err != nil {
		return nil, err
	}
	streams, err := stream.New(stream.Options{
		Capacity: 8, MaxAge: time.Minute,
		Scope: func(context.Context, plugin.Request) (string, error) { return "fixture", nil },
		Open:  openFixtureStream,
	})
	if err != nil {
		return nil, err
	}
	if err := streams.Register(registry); err != nil {
		return nil, err
	}
	err = serve(registry, inference.OperationCapabilities, func(inference.Empty) (inference.ProviderInfo, error) {
		return inference.ProviderInfo{ID: "fixture", Capabilities: []inference.Capability{
			inference.CapabilityGenerate, inference.CapabilityStream, inference.CapabilityEmbed,
			inference.CapabilityTranscribe, inference.CapabilitySynthesize,
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	// A request for the model "fail:<code>" fails with that code.
	err = serve(registry, inference.OperationGenerate, func(request inference.GenerationRequest) (inference.GenerationResponse, error) {
		if code, failing := strings.CutPrefix(request.Model, "fail:"); failing {
			return inference.GenerationResponse{}, &plugin.RemoteError{Code: code, Message: "from the adapter"}
		}
		return fixtureResponse(request.Model), nil
	})
	if err != nil {
		return nil, err
	}
	// The stream's ID is the model, so opening it knows what to answer.
	err = serve(registry, inference.OperationStream, func(request inference.GenerationRequest) (inference.StreamHandle, error) {
		return inference.StreamHandle{ID: request.Model}, nil
	})
	if err != nil {
		return nil, err
	}
	err = serve(registry, inference.OperationSynthesize, func(inference.SpeechRequest) (inference.StreamHandle, error) {
		return inference.StreamHandle{ID: "speech"}, nil
	})
	if err != nil {
		return nil, err
	}
	err = serve(registry, inference.OperationTranscribe, func(request inference.TranscriptionRequest) (inference.TranscriptionResponse, error) {
		return inference.TranscriptionResponse{Text: fmt.Sprintf("heard %d bytes", len(request.Audio))}, nil
	})
	if err != nil {
		return nil, err
	}
	err = serve(registry, inference.OperationEmbed, func(request inference.EmbeddingRequest) (inference.EmbeddingResponse, error) {
		return inference.EmbeddingResponse{Model: request.Model, Embeddings: []inference.Embedding{
			{Index: 0, Vector: []float64{0.1, 0.2}}, {Index: 1, Vector: []float64{0.3, 0.4}},
		}}, nil
	})
	return registry, err
}

func serve[Input, Output any](registry *author.Registry, operation string, handle func(Input) (Output, error)) error {
	return author.Register(registry, author.Method[inference.RequestEnvelope[Input], inference.ResponseEnvelope[Output]]{
		Contract: inferenceContract, Operation: plugin.Operation{Name: operation},
	}, func(_ context.Context, _ plugin.Request, request inference.RequestEnvelope[Input]) (inference.ResponseEnvelope[Output], error) {
		input, err := request.Open(operation)
		if err != nil {
			return inference.ResponseEnvelope[Output]{}, err
		}
		output, err := handle(input)
		return inference.NewResponse(operation, output), err
	})
}

func openFixtureStream(_ context.Context, _ plugin.Request, parameters json.RawMessage) (stream.Reader, error) {
	var open inference.StreamOpen
	if err := json.Unmarshal(parameters, &open); err != nil {
		return nil, err
	}
	var items []any
	if open.Op == inference.OperationSynthesize {
		for chunk := range slices.Chunk(fixtureAudio, 64<<10) {
			items = append(items, chunk)
		}
		return &fixtureStream{items: items}, nil
	}
	items = []any{
		inference.GenerationEvent{Kind: inference.EventKindStarted},
		inference.GenerationEvent{Kind: inference.EventKindTextDelta, Text: "note "},
		inference.GenerationEvent{Kind: inference.EventKindTextDelta, Text: "a"},
	}
	completed := inference.GenerationEvent{Kind: inference.EventKindCompleted, Response: fixtureResponse(open.ID)}
	switch open.ID {
	case "no-completed":
	case "empty-completed":
		items = append(items, inference.GenerationEvent{Kind: inference.EventKindCompleted})
	case "event-after-completed":
		items = append(items, completed, inference.GenerationEvent{Kind: inference.EventKindTextDelta, Text: "b"})
	case "fails":
		return &fixtureStream{items: items, err: &plugin.RemoteError{Code: inference.CodeRateLimit, Message: "slow down"}}, nil
	default:
		items = append(items, completed)
	}
	return &fixtureStream{items: items}, nil
}

// fixtureStream serves one item a read and then ends, with err if it is set.
type fixtureStream struct {
	items []any
	err   error
}

func (s *fixtureStream) Read(context.Context, int) ([]json.RawMessage, bool, error) {
	if len(s.items) == 0 {
		return nil, true, s.err
	}
	item, err := json.Marshal(s.items[0])
	s.items = s.items[1:]
	return []json.RawMessage{item}, false, err
}

func (s *fixtureStream) Close() error { return nil }
