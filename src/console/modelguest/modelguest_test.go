package modelguest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cymonkey/src/console/inference"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"jangolova/contentkit"
)

const fixtureEndpoint = "http://127.0.0.1:1/v1"

func installFixture(t *testing.T) store.Installed {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	registry, err := fixtureRegistry(plugin.Identity{ID: "fixture", Version: "1.0.0", Revision: strings.Repeat("0", 64)})
	if err != nil {
		t.Fatal(err)
	}
	descriptor := registry.Descriptor()
	descriptor.Identity.Revision = "" // sealing sets it to the executable's digest
	work := t.TempDir()
	packageDir := filepath.Join(work, "package")
	if _, err := store.SealExecutable(store.ExecutablePackage{
		Descriptor: descriptor,
		Protocol:   inference.ContractName + "/" + inference.ContractVersion,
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

func TestGuestGeneratesAndEmbeds(t *testing.T) {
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
		t.Fatal("a package without ext.intelligence.inference/v1 must be refused")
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

func TestGuestStreamsTranscribesAndSynthesizes(t *testing.T) {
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
		kinds = append(kinds, string(event.Kind))
		text += event.Text
		return nil
	}))
	if err != nil || response.Validate() != nil || response.Text() != "note a" || response.Usage.Total != 5 {
		t.Fatalf("stream through guest: %+v; %v", response, err)
	}
	if text != "note a" || len(kinds) != 3 || kinds[0] != string(inference.EventKindStarted) {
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

func TestStreamThatDoesNotEndWithOneResponseIsRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider := openFixture(t, ctx)
	ignore := inference.SinkFunc(func(context.Context, inference.GenerationEvent) error { return nil })
	for _, model := range []string{"no-completed", "empty-completed", "event-after-completed"} {
		if _, err := provider.Stream(ctx, inference.GenerationRequest{Model: model, Messages: testMessages()}, ignore); !errors.Is(err, inference.ErrInvalidResponse) {
			t.Errorf("%s: %v", model, err)
		}
	}
	if _, err := provider.Stream(ctx, inference.GenerationRequest{Model: "fails", Messages: testMessages()}, ignore); contentkit.ClassifyModelError(err) != contentkit.ErrorRateLimit {
		t.Errorf("a stream that fails: %v", err)
	}
}

func TestAdapterErrorsKeepTheirKind(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider := openFixture(t, ctx)
	for code, want := range map[string]contentkit.ErrorKind{
		inference.CodeAuthentication:    contentkit.ErrorAuthentication,
		inference.CodeAuthorization:     contentkit.ErrorAuthentication,
		inference.CodeRateLimit:         contentkit.ErrorRateLimit,
		inference.CodeTimeout:           contentkit.ErrorDeadline,
		inference.CodeCanceled:          contentkit.ErrorCanceled,
		inference.CodeUnavailable:       contentkit.ErrorUnavailable,
		inference.CodeUnsupported:       contentkit.ErrorUnsupported,
		inference.CodeInvalidRequest:    contentkit.ErrorInvalidInput,
		inference.CodeInvalidResponse:   contentkit.ErrorInvalidResponse,
		inference.CodeResourceExhausted: contentkit.ErrorUnavailable,
		inference.CodeIncompatibleModel: contentkit.ErrorInvalidInput,
		inference.CodeTransientNative:   contentkit.ErrorUnavailable,
		"operation_failed":              contentkit.ErrorTransport,
	} {
		_, err := provider.Generate(ctx, inference.GenerationRequest{Model: "fail:" + code, Messages: testMessages()})
		var remote *plugin.RemoteError
		if kind := contentkit.ClassifyModelError(err); kind != want || !errors.As(err, &remote) || remote.Code != code {
			t.Errorf("%s: kind %q, want %q; %v", code, kind, want, err)
		}
	}
}

func TestEveryContractErrorHasAKind(t *testing.T) {
	data, err := os.ReadFile("../inference/testdata/v1/contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct{ Errors []string }
	if err := json.Unmarshal(data, &contract); err != nil || len(contract.Errors) == 0 {
		t.Fatalf("%v, %d codes", err, len(contract.Errors))
	}
	for _, code := range contract.Errors {
		var failure *contentkit.ModelError
		if err := modelError("generate", &plugin.RemoteError{Code: code}); !errors.As(err, &failure) {
			t.Errorf("%s has no kind", code)
		}
	}
}
