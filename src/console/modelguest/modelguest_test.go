package modelguest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/store"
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
		inference.CapabilityGenerate, inference.CapabilityEmbed,
	}}, nil
}

func (fixtureProvider) Close() error { return nil }

func (fixtureProvider) Generate(_ context.Context, request inference.GenerationRequest) (inference.GenerationResponse, error) {
	response := inference.GenerationResponse{
		Model: request.Model, StopReason: inference.FinishReasonStop,
		Message: inference.Message{Role: inference.RoleAssistant, Parts: []inference.Part{{Kind: inference.PartKindText, Text: "note a"}}},
		Usage:   inference.TokenUsage{Input: 3, Output: 2, Total: 5},
	}
	if len(request.Tools) > 0 {
		response.StopReason = inference.FinishReasonToolCalls
		response.Message.Parts = nil
		response.Message.ToolCalls = []inference.ToolCall{{ID: "call-1", Name: "lookup"}}
	}
	return response, nil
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
	if _, err := ginference.PackageExecutable(ginference.ExecutablePackage{
		ID: "fixture", Version: "1.0.0", Binary: binary, OutputDir: packageDir,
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

func TestAdapterToolCallsWithoutArgumentsAreRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider, err := Open(ctx, installFixture(t), Values{Endpoint: fixtureEndpoint, APIKey: "guest-key"})
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()
	definitions := []inference.ToolDefinition{{Name: "lookup", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	response, err := provider.Generate(ctx, inference.GenerationRequest{Model: "m1", Messages: testMessages(), Tools: definitions})
	if err == nil && response.Validate() == nil {
		t.Fatalf("a tool call without its arguments passed validation: %+v", response)
	}
}
