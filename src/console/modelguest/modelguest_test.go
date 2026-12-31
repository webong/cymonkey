package modelguest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/src/ctn/contract/inference"
	ginference "github.com/webong/ext/src/ctn/inference"
)

const fixtureEndpoint = "http://127.0.0.1:1/v1"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "run" {
		if os.Getenv("EXT_ADAPTER_VALUE_endpoint") != fixtureEndpoint || os.Getenv("EXT_ADAPTER_VALUE_api_key") != "guest-key" {
			os.Exit(2)
		}
		if err := ginference.ServeCurrentExecutable(context.Background(), "fixture", "1.0.0", fixtureProvider{}, authorize); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	os.Exit(m.Run())
}

type fixtureProvider struct{}

func (fixtureProvider) Info(context.Context) (inference.ProviderInfo, error) {
	return inference.ProviderInfo{ID: "fixture", Capabilities: []inference.Capability{
		inference.CapabilityGenerate, inference.CapabilityStream, inference.CapabilityEmbed,
		inference.CapabilityTranscribe, inference.CapabilitySynthesize,
	}}, nil
}

func (fixtureProvider) Close() error { return nil }

func (fixtureProvider) Generate(_ context.Context, request inference.GenerationRequest) (inference.GenerationResponse, error) {
	response := inference.GenerationResponse{
		Model: request.Model, StopReason: inference.FinishReasonStop,
		Message: inference.Message{Role: inference.RoleAssistant, Parts: []inference.Part{{Kind: inference.PartKindText, Text: "note a"}}},
		Usage:   inference.TokenUsage{Input: 3, Output: 2, Total: 5},
	}
	return response, nil
}

func (p fixtureProvider) Stream(ctx context.Context, request inference.GenerationRequest, sink inference.EventSink) (inference.GenerationResponse, error) {
	for _, event := range []inference.GenerationEvent{{Kind: inference.EventKindStarted}, {Kind: inference.EventKindTextDelta, Text: "note "}, {Kind: inference.EventKindTextDelta, Text: "a"}} {
		if err := sink.Emit(ctx, event); err != nil {
			return inference.GenerationResponse{}, err
		}
	}
	return p.Generate(ctx, request)
}

func (fixtureProvider) Transcribe(_ context.Context, request inference.TranscriptionRequest) (inference.TranscriptionResponse, error) {
	return inference.TranscriptionResponse{Text: fmt.Sprintf("heard %d bytes", len(request.Audio))}, nil
}

// fixtureAudio is larger than one guest chunk, so it arrives in several.
var fixtureAudio = bytes.Repeat([]byte("ID3-audio-"), 20000)

func (fixtureProvider) Synthesize(context.Context, inference.SpeechRequest) (inference.SpeechStream, error) {
	return io.NopCloser(bytes.NewReader(fixtureAudio)), nil
}

func (fixtureProvider) Embed(_ context.Context, request inference.EmbeddingRequest) (inference.EmbeddingResponse, error) {
	return inference.EmbeddingResponse{Model: request.Model, Embeddings: []inference.Embedding{
		{Index: 0, Vector: []float64{0.1, 0.2}}, {Index: 1, Vector: []float64{0.3, 0.4}},
	}}, nil
}

func installFixture(t *testing.T) store.Installed {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	packageDir := filepath.Join(work, "package")
	if _, err := store.SealExecutable(store.ExecutablePackage{
		Descriptor: ginference.Descriptor(plugin.Identity{ID: "fixture", Version: "1.0.0"}),
		Protocol:   ginference.ContractName + "/" + ginference.ContractVersion,
		Binary:     binary, OutputDir: packageDir,
	}); err != nil {
		t.Fatalf("package guest: %v", err)
	}
	packages, err := store.New(filepath.Join(work, "store"), store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	installed, err := packages.Install(packageDir)
	if err != nil {
		t.Fatalf("install guest: %v", err)
	}
	return installed
}

func testMessages() []inference.Message {
	return []inference.Message{{Role: inference.RoleUser, Parts: []inference.Part{{Kind: inference.PartKindText, Text: "find a"}}}}
}

func TestCTNGuestGeneratesAndEmbeds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider, err := Open(ctx, installFixture(t), Values{Endpoint: fixtureEndpoint, APIKey: "guest-key"})
	if err != nil {
		t.Fatalf("open guest: %v", err)
	}
	t.Cleanup(func() {
		if err := provider.Close(); err != nil {
			t.Errorf("close guest: %v", err)
		}
	})
	response, err := provider.Generate(ctx, inference.GenerationRequest{Model: "m1", Messages: testMessages()})
	if err != nil || response.Validate() != nil || response.Model != "m1" || response.Text() != "note a" || response.StopReason != inference.FinishReasonStop || response.Usage.Total != 5 {
		t.Fatalf("generate through guest: %+v; %v", response, err)
	}
	embeddings, err := provider.Embed(ctx, inference.EmbeddingRequest{Model: "e1", Inputs: []string{"a", "b"}})
	if err != nil || embeddings.Validate() != nil || embeddings.Model != "e1" || len(embeddings.Embeddings) != 2 || embeddings.Embeddings[1].Vector[0] != 0.3 {
		t.Fatalf("embed through guest: %+v; %v", embeddings, err)
	}
}

func TestOpenRefusesPackagesAndValuesOutsideTheContract(t *testing.T) {
	installed := installFixture(t)
	ctx := context.Background()
	if _, err := Open(ctx, installed, Values{Endpoint: fixtureEndpoint}); err == nil {
		t.Fatal("a missing API key must be refused")
	}
	if _, err := Open(ctx, installed, Values{Endpoint: fixtureEndpoint + "\nX: y", APIKey: "k"}); err == nil {
		t.Fatal("a multi-line value must be refused")
	}
	other := installed
	other.Manifest.Descriptor.Contracts = nil
	if _, err := Open(ctx, other, Values{Endpoint: fixtureEndpoint, APIKey: "k"}); err == nil {
		t.Fatal("a package without inference.provider/v1 must be refused")
	}
}

func openFixture(t *testing.T, ctx context.Context) *Provider {
	t.Helper()
	provider, err := Open(ctx, installFixture(t), Values{Endpoint: fixtureEndpoint, APIKey: "guest-key"})
	if err != nil {
		t.Fatalf("open guest: %v", err)
	}
	t.Cleanup(func() {
		if err := provider.Close(); err != nil {
			t.Errorf("close guest: %v", err)
		}
	})
	return provider
}

func TestCTNGuestStreamsTranscribesAndSynthesizes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider := openFixture(t, ctx)

	info, err := provider.Capabilities(ctx)
	if err != nil || len(info.Capabilities) != 5 {
		t.Fatalf("capabilities: %+v; %v", info, err)
	}

	var kinds []string
	var text string
	response, err := provider.Stream(ctx, inference.GenerationRequest{Model: "m1", Messages: testMessages()}, inference.SinkFunc(func(_ context.Context, event inference.GenerationEvent) error {
		kinds = append(kinds, event.Kind)
		text += event.Text
		return nil
	}))
	if err != nil || response.Validate() != nil || response.Text() != "note a" || response.Usage.Total != 5 {
		t.Fatalf("stream through guest: %+v; %v", response, err)
	}
	if text != "note a" || len(kinds) != 3 || kinds[0] != inference.EventKindStarted {
		t.Fatalf("streamed events %v, text %q: the completed event must not reach the sink", kinds, text)
	}

	stop := errors.New("stop")
	if _, err := provider.Stream(ctx, inference.GenerationRequest{Model: "m1", Messages: testMessages()}, inference.SinkFunc(func(context.Context, inference.GenerationEvent) error { return stop })); !errors.Is(err, stop) {
		t.Fatalf("a sink error must end the stream: %v", err)
	}

	transcript, err := provider.Transcribe(ctx, inference.TranscriptionRequest{Model: "t1", Audio: []byte("RIFF"), MediaType: "audio/wav"})
	if err != nil || transcript.Text != "heard 4 bytes" {
		t.Fatalf("transcribe through guest: %+v; %v", transcript, err)
	}

	speech, err := provider.Synthesize(ctx, inference.SpeechRequest{Model: "s1", Input: "hi", Voice: "v", Format: "mp3"})
	if err != nil {
		t.Fatalf("synthesize through guest: %v", err)
	}
	audio, err := io.ReadAll(speech)
	if err != nil || !bytes.Equal(audio, fixtureAudio) {
		t.Fatalf("synthesized %d bytes, want %d; %v", len(audio), len(fixtureAudio), err)
	}
	if err := errors.Join(speech.Close(), speech.Close()); err != nil {
		t.Fatalf("close speech: %v", err)
	}
}

func TestSpeechCloseBeforeTheEndStopsTheGuestStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider := openFixture(t, ctx)
	speech, err := provider.Synthesize(ctx, inference.SpeechRequest{Model: "s1", Input: "hi", Voice: "v", Format: "mp3"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := speech.Read(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	if err := speech.Close(); err != nil {
		t.Fatalf("close an unfinished speech stream: %v", err)
	}
	// The guest stays usable after a stream is abandoned.
	if _, err := provider.Generate(ctx, inference.GenerationRequest{Model: "m1", Messages: testMessages()}); err != nil {
		t.Fatalf("generate after closing a stream: %v", err)
	}
}
