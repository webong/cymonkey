package inference

import (
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net/url"
	"strings"
)

func invalidRequest(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidRequest}, args...)...)
}

func invalidResponse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidResponse}, args...)...)
}

func jsonObject(raw json.RawMessage) bool {
	var value map[string]json.RawMessage
	return json.Unmarshal(raw, &value) == nil && value != nil
}

// validateCommon checks what every request has.
func validateCommon(model string, options json.RawMessage, limits Limits) error {
	if strings.TrimSpace(model) == "" {
		return invalidRequest("model is required")
	}
	if len(options) != 0 && !jsonObject(options) {
		return invalidRequest("adapter options must be a JSON object")
	}
	if limits.MaxOutputTokens < 0 || limits.MaxInputTokens < 0 || limits.MaxBytes < 0 {
		return invalidRequest("limits must not be negative")
	}
	return nil
}

func (u TokenUsage) validate() error {
	if u.Input < 0 || u.Output < 0 || u.Total < 0 || u.CachedInput < 0 || u.Reasoning < 0 {
		return invalidResponse("usage must not be negative")
	}
	return nil
}

func (r MediaReference) validate() error {
	switch r.Kind {
	case "url":
		u, err := url.Parse(r.URI)
		if err != nil || u.Host == "" || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
			return invalidRequest("media URL must use HTTPS without user or fragment")
		}
	case "file":
		if r.URI == "" || len(r.URI) > 8192 {
			return invalidRequest("media file reference is required and must be at most 8192 bytes")
		}
	default:
		return invalidRequest("media reference kind must be url or file")
	}
	return nil
}

func (p Part) validate(role Role) error {
	if len(p.ProviderData) > 0 && !json.Valid(p.ProviderData) {
		return invalidRequest("provider context must be valid JSON")
	}
	media := p.MediaType != "" || len(p.Data) != 0 || p.Reference.Present()
	switch p.Kind {
	case PartKindContext:
		if role != RoleAssistant || len(p.ProviderData) == 0 || p.Text != "" || media {
			return invalidRequest("opaque model context is assistant-only with providerData")
		}
	case PartKindText, PartKindReasoning, PartKindRefusal:
		if media {
			return invalidRequest("text/reasoning/refusal parts must not carry media")
		}
		if p.Kind != PartKindText && role != RoleAssistant {
			return invalidRequest("%s parts are assistant-only", p.Kind)
		}
	case PartKindImage, PartKindAudio, PartKindVideo, PartKindFile:
		if _, _, err := mime.ParseMediaType(p.MediaType); err != nil || !strings.Contains(p.MediaType, "/") {
			return invalidRequest("binary part needs a valid media type")
		}
		if p.Text != "" {
			return invalidRequest("binary part must not carry text")
		}
		if (len(p.Data) == 0) == !p.Reference.Present() {
			return invalidRequest("binary part needs exactly one of data or reference")
		}
		if p.Reference.Present() {
			return p.Reference.validate()
		}
	default:
		return invalidRequest("unknown part kind %q", p.Kind)
	}
	return nil
}

func (c ToolCall) validate() error {
	if c.ID == "" || strings.TrimSpace(c.Name) == "" {
		return invalidRequest("tool call id and name are required")
	}
	if !jsonObject(c.Arguments) {
		return invalidRequest("tool call arguments must be a JSON object")
	}
	if len(c.ProviderData) > 0 && !json.Valid(c.ProviderData) {
		return invalidRequest("tool call providerData must be valid JSON")
	}
	return nil
}

// Validate checks one message.
func (m Message) Validate() error {
	switch m.Role {
	case RoleSystem, RoleUser, RoleAssistant, RoleTool:
	default:
		return invalidRequest("unknown message role %q", m.Role)
	}
	if m.Role == RoleTool && m.ToolCallID == "" {
		return invalidRequest("tool result needs a call ID")
	}
	if m.ToolError && m.Role != RoleTool {
		return invalidRequest("failure flag belongs to a tool result")
	}
	if len(m.ToolCalls) > 0 && m.Role != RoleAssistant {
		return invalidRequest("only assistant messages contain tool calls")
	}
	if len(m.Parts) == 0 && len(m.ToolCalls) == 0 {
		return invalidRequest("empty message")
	}
	for _, part := range m.Parts {
		if err := part.validate(m.Role); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, call := range m.ToolCalls {
		if err := call.validate(); err != nil {
			return err
		}
		if seen[call.ID] {
			return invalidRequest("duplicate tool call id")
		}
		seen[call.ID] = true
	}
	return nil
}

// Validate checks the request. The selected provider enforces its own modality,
// option and model restrictions.
func (r GenerationRequest) Validate() error {
	if err := validateCommon(r.Model, r.Options, r.Limits); err != nil {
		return err
	}
	if len(r.Messages) == 0 || len(r.Messages) > 4096 {
		return invalidRequest("messages must be between 1 and 4096")
	}
	seen := map[string]bool{}
	for _, tool := range r.Tools {
		if strings.TrimSpace(tool.Name) == "" || seen[tool.Name] {
			return invalidRequest("duplicate or empty tool name")
		}
		if !jsonObject(tool.InputSchema) {
			return invalidRequest("tool inputSchema must be a JSON object")
		}
		seen[tool.Name] = true
	}
	if len(r.OutputSchema) != 0 && !jsonObject(r.OutputSchema) {
		return invalidRequest("output schema must be a JSON object")
	}
	for _, message := range r.Messages {
		if err := message.Validate(); err != nil {
			return err
		}
	}
	if encoded, err := json.Marshal(r); err != nil || len(encoded) > 32<<20 {
		return invalidRequest("request exceeds 32 MiB or cannot be encoded")
	}
	return nil
}

// Validate checks the response.
func (r GenerationResponse) Validate() error {
	if r.Model == "" || r.Message.Role != RoleAssistant {
		return invalidResponse("response needs a model and assistant message")
	}
	if err := r.Message.Validate(); err != nil {
		return err
	}
	switch r.StopReason {
	case "", FinishReasonStop, FinishReasonLength, FinishReasonToolCalls, FinishReasonContentFilter, FinishReasonRefusal, FinishReasonPaused:
	case FinishReasonOther:
		if r.ProviderStopReason == "" {
			return invalidResponse("finish reason other needs the provider's stop reason")
		}
	default:
		return invalidResponse("unknown finish reason %q", r.StopReason)
	}
	if len(r.ProviderStopReason) > 256 {
		return invalidResponse("provider stop reason too long")
	}
	if len(r.ReasoningContext) > 0 && !json.Valid(r.ReasoningContext) {
		return invalidResponse("reasoning context must be valid JSON")
	}
	return r.Usage.validate()
}

// Validate checks the request.
func (r EmbeddingRequest) Validate() error {
	if err := validateCommon(r.Model, r.Options, r.Limits); err != nil {
		return err
	}
	if (len(r.Inputs) == 0) == (len(r.TokenInputs) == 0) {
		return invalidRequest("exactly one of inputs or tokenInputs is required")
	}
	if len(r.Inputs)+len(r.TokenInputs) > 4096 {
		return invalidRequest("inputs must be between 1 and 4096")
	}
	size := 0
	for _, input := range r.Inputs {
		if size += len(input); size > 32<<20 {
			return invalidRequest("inputs exceed 32 MiB")
		}
	}
	tokens := 0
	for _, input := range r.TokenInputs {
		if len(input) == 0 {
			return invalidRequest("a token input must not be empty")
		}
		if tokens += len(input); tokens > 4<<20 {
			return invalidRequest("token inputs exceed 4 Mi tokens")
		}
		for _, token := range input {
			if token < 0 {
				return invalidRequest("token IDs must not be negative")
			}
		}
	}
	return nil
}

// Validate checks the response.
func (r EmbeddingResponse) Validate() error {
	if r.Model == "" || len(r.Embeddings) == 0 {
		return invalidResponse("response needs a model and at least one embedding")
	}
	seen := map[int64]bool{}
	for _, embedding := range r.Embeddings {
		if embedding.Index < 0 || seen[embedding.Index] {
			return invalidResponse("negative or duplicate embedding index %d", embedding.Index)
		}
		if len(embedding.Vector) == 0 {
			return invalidResponse("embedding %d has an empty vector", embedding.Index)
		}
		seen[embedding.Index] = true
	}
	return r.Usage.validate()
}

// Validate checks the request.
func (r TranscriptionRequest) Validate() error {
	if err := validateCommon(r.Model, r.Options, r.Limits); err != nil {
		return err
	}
	media, _, err := mime.ParseMediaType(r.MediaType)
	if err != nil || !strings.HasPrefix(media, "audio/") {
		return invalidRequest("media type must be audio/*")
	}
	if len(r.Audio) == 0 || len(r.Audio) > 64<<20 {
		return invalidRequest("audio must be between 1 byte and 64 MiB")
	}
	if len(r.Prompt) > 1<<20 || len(r.Language) > 128 {
		return invalidRequest("prompt or language too long")
	}
	seen := map[string]bool{}
	for _, kind := range r.Timestamps {
		if kind != "word" && kind != "segment" || seen[kind] {
			return invalidRequest("invalid timestamp selection %q", kind)
		}
		seen[kind] = true
	}
	return nil
}

// Validate checks the response.
func (r TranscriptionResponse) Validate() error {
	time := func(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 }
	span := func(start, end float64) bool { return time(start) && time(end) && end >= start }
	if len(r.Text) > 32<<20 || len(r.Language) > 128 {
		return invalidResponse("transcription metadata too long")
	}
	if r.DurationSeconds != nil && !time(*r.DurationSeconds) {
		return invalidResponse("duration must be non-negative")
	}
	if len(r.Segments) > 100000 || len(r.Words) > 100000 {
		return invalidResponse("too many segments or words")
	}
	size := 0
	for _, segment := range r.Segments {
		size += len(segment.Text)
		if segment.ID < 0 || !span(segment.Start, segment.End) {
			return invalidResponse("invalid segment timing")
		}
	}
	for _, word := range r.Words {
		size += len(word.Word)
		if !span(word.Start, word.End) {
			return invalidResponse("invalid word timing")
		}
	}
	if size > 32<<20 {
		return invalidResponse("transcription metadata exceeds byte ceiling")
	}
	return nil
}

// Validate checks the request.
func (r SpeechRequest) Validate() error {
	if err := validateCommon(r.Model, r.Options, r.Limits); err != nil {
		return err
	}
	if strings.TrimSpace(r.Input) == "" || len(r.Input) > 32<<20 {
		return invalidRequest("input must be between 1 byte and 32 MiB")
	}
	if r.Format != "" {
		if _, _, err := mime.ParseMediaType("audio/" + r.Format); err != nil {
			return invalidRequest("unsupported audio format %q", r.Format)
		}
	}
	return nil
}
