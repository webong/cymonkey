// Package modelguest runs an installed ext model adapter (an
// inference.provider/v1 package) as a guest of the Console and exposes it as
// ext inference interfaces.
//
// Every inference.provider/v1 operation is exposed. Streams travel over
// ext.stream: a generation stream ends with a completed event carrying the
// final response, and a synthesis stream carries base64 audio chunks.
// Capabilities reports what the adapter declares, so callers can leave out
// operations it does not serve.
package modelguest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/webong/ext/pkg/ext-go/cengine/plugin/host"
	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/guest/stream"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/process"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/store"
	"github.com/webong/ext/src/ctn/contract/inference"
	ginference "github.com/webong/ext/src/ctn/inference"
)

// Values are the adapter's configuration, passed as the EXT_ADAPTER_VALUE_*
// environment ext's adapters read. Both are required by ext's adapters.
type Values struct {
	Endpoint string
	APIKey   string
}

// Provider is one running adapter guest.
type Provider struct {
	process *host.Process
	client  *ginference.Client
}

var (
	_ inference.Generator   = (*Provider)(nil)
	_ inference.Streamer    = (*Provider)(nil)
	_ inference.Embedder    = (*Provider)(nil)
	_ inference.Transcriber = (*Provider)(nil)
	_ inference.Synthesizer = (*Provider)(nil)
)

// streamBatch is how many stream items one ext.stream read asks for.
const streamBatch = 64

// closeTimeout bounds closing a guest stream after its caller's context ended.
const closeTimeout = 5 * time.Second

// Open verifies and starts an installed inference.provider/v1 package. The
// package runs as `<executable> run` with only the given values added to its
// environment. Every call is limited to the operations the reviewed
// descriptor declares for the inference contract and ext.stream.
func Open(ctx context.Context, installed store.Installed, values Values) (*Provider, error) {
	if !declares(installed.Manifest.Descriptor, ginference.ContractName, ginference.ContractVersion) {
		return nil, fmt.Errorf("package %q does not declare %s/%s", installed.Manifest.Descriptor.Identity.ID, ginference.ContractName, ginference.ContractVersion)
	}
	if strings.TrimSpace(values.Endpoint) == "" || values.APIKey == "" {
		return nil, errors.New("model adapter needs an endpoint and an API key")
	}
	if strings.ContainsAny(values.Endpoint, "\x00\n") || strings.ContainsAny(values.APIKey, "\x00\n") {
		return nil, errors.New("model adapter values must be single-line")
	}
	executable, err := installed.Executable()
	if err != nil {
		return nil, err
	}
	proc, err := host.Open(ctx, installed, host.Options{
		Authorize: authorize,
		Launch: &process.Command{
			Path: executable,
			Args: []string{"run"},
			Env:  []string{"EXT_ADAPTER_VALUE_endpoint=" + values.Endpoint, "EXT_ADAPTER_VALUE_api_key=" + values.APIKey},
		},
	})
	if err != nil {
		return nil, err
	}
	return &Provider{process: proc, client: ginference.NewClient(caller{proc})}, nil
}

// Generate runs one non-streaming generation in the guest.
func (p *Provider) Generate(ctx context.Context, request inference.GenerationRequest) (inference.GenerationResponse, error) {
	return p.client.Generate(ctx, request)
}

// Stream runs one streaming generation in the guest. Events go to sink as
// they arrive; the final response comes from the stream's completed event,
// which is not forwarded. A stream that ends without one is invalid.
func (p *Provider) Stream(ctx context.Context, request inference.GenerationRequest, sink inference.EventSink) (inference.GenerationResponse, error) {
	if sink == nil {
		return inference.GenerationResponse{}, errors.New("stream sink is required")
	}
	events, err := p.client.Stream(ctx, request)
	if err != nil {
		return inference.GenerationResponse{}, err
	}
	defer closeStream(ctx, events)
	var final *inference.GenerationResponse
	for {
		batch, err := events.Read(ctx, streamBatch)
		if err != nil {
			return inference.GenerationResponse{}, err
		}
		for _, item := range batch.Items {
			event, err := ginference.DecodeEvent(item)
			if err != nil {
				return inference.GenerationResponse{}, err
			}
			if final != nil {
				return inference.GenerationResponse{}, fmt.Errorf("%w: event after the completed event", inference.ErrInvalidResponse)
			}
			if event.Kind == inference.EventKindCompleted {
				if event.Response == nil {
					return inference.GenerationResponse{}, fmt.Errorf("%w: completed event without a response", inference.ErrInvalidResponse)
				}
				final = event.Response
				continue
			}
			if err := sink.Emit(ctx, event); err != nil {
				return inference.GenerationResponse{}, err
			}
		}
		if batch.Done {
			break
		}
	}
	if final == nil {
		return inference.GenerationResponse{}, fmt.Errorf("%w: stream ended without a completed event", inference.ErrInvalidResponse)
	}
	return *final, nil
}

// Transcribe runs one transcription in the guest.
func (p *Provider) Transcribe(ctx context.Context, request inference.TranscriptionRequest) (inference.TranscriptionResponse, error) {
	return p.client.Transcribe(ctx, request)
}

// Synthesize opens a speech stream in the guest. The returned stream reads
// audio under ctx; Close ends it in the guest too.
func (p *Provider) Synthesize(ctx context.Context, request inference.SpeechRequest) (inference.SpeechStream, error) {
	audio, err := p.client.Synthesize(ctx, request)
	if err != nil {
		return nil, err
	}
	return &speechStream{ctx: ctx, stream: audio}, nil
}

// Capabilities reports what the adapter declares it serves.
func (p *Provider) Capabilities(ctx context.Context) (inference.ProviderInfo, error) {
	return p.client.Capabilities(ctx)
}

// Embed runs one embedding request in the guest.
func (p *Provider) Embed(ctx context.Context, request inference.EmbeddingRequest) (inference.EmbeddingResponse, error) {
	return p.client.Embed(ctx, request)
}

// Models lists the models the adapter reports.
func (p *Provider) Models(ctx context.Context) ([]inference.ModelInfo, error) {
	return p.client.Models(ctx)
}

// Close ends the guest process.
func (p *Provider) Close() error {
	if p == nil || p.process == nil {
		return nil
	}
	return p.process.Close()
}

// speechStream reads base64 audio chunks off an ext.stream as bytes.
type speechStream struct {
	ctx     context.Context
	stream  *stream.Client
	mu      sync.Mutex
	pending []byte
	items   [][]byte
	done    bool
	err     error
	once    sync.Once
	closed  error
}

func (s *speechStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.pending) == 0 {
		if len(s.items) > 0 {
			s.pending, s.items = s.items[0], s.items[1:]
			continue
		}
		if s.err != nil {
			return 0, s.err
		}
		if s.done {
			return 0, io.EOF
		}
		batch, err := s.stream.Read(s.ctx, streamBatch)
		if err != nil {
			s.err = err
			continue
		}
		for _, item := range batch.Items {
			chunk, err := ginference.DecodeAudio(item)
			if err != nil {
				s.err = err
				break
			}
			s.items = append(s.items, chunk)
		}
		s.done = batch.Done
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

// Close ends the stream in the guest. It is safe to call more than once.
func (s *speechStream) Close() error {
	s.once.Do(func() { s.closed = closeStream(s.ctx, s.stream) })
	return s.closed
}

// closeStream closes a guest stream even when ctx has already ended.
func closeStream(ctx context.Context, client *stream.Client) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	return client.Close(ctx)
}

// caller adapts a host process to the contract-level caller ext's typed
// inference client uses.
type caller struct{ process *host.Process }

func (c caller) Call(ctx context.Context, contract plugin.ContractRef, operation string, payload json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	if err := c.process.Call(ctx, contract.Name+"."+operation, payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// authorize admits only the inference contract and ext.stream, which the
// inference contract's stream operations open.
func authorize(ctx context.Context, request plugin.Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch request.Contract.Name {
	case ginference.ContractName, "ext.stream":
		return nil
	}
	return fmt.Errorf("%w: model adapter contract %q", plugin.ErrDenied, request.Contract.Name)
}

func declares(descriptor plugin.Descriptor, name, version string) bool {
	for _, contract := range descriptor.Contracts {
		if contract.Name == name && contract.Version == version {
			return true
		}
	}
	return false
}
