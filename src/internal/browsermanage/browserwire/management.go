// Package browserwire is Cymonkey's own binding of ext's browser adapter wire:
// the management protocol (version 1.0) and the cookie protocol (version 2).
// ext's fixtures define both, and testdata holds the copies this package is
// tested against. It holds only what a host needs, and imports no ext product.
package browserwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
)

// ManagementVersion is the version of Request and Response.
const ManagementVersion = "1.0"

const (
	maxRequestInputBytes   = 8 << 20
	maxResultBytes         = 16 << 20
	maxEndpointBytes       = 2048
	maxEndpointResultBytes = 4096
	maxStatusBytes         = 64
)

// StatusInstalled is the only status that proves a persistent installation.
// Adapters may report statuses this package does not name.
const (
	StatusInstalled = "installed"
	StatusActivated = "activated"
)

var operations = map[string][]string{
	"extension":   {"activate", "capabilities", "convert", "install", "package", "policy", "prepare", "sign", "stage", "store_install", "store_remove", "targets", "update_manifest"},
	"userscript":  {"activate", "describe", "disable", "enable", "install", "list", "prepare", "uninstall", "update"},
	"session":     {"connect", "endpoint", "inject", "navigate", "replay", "targets"},
	"bookmarklet": {"decode", "encode", "install_page"},
}

// Request is one profile-scoped operation. Input may hold paths or source text,
// so callers should not log it.
type Request struct {
	Version string          `json:"version"`
	Kind    string          `json:"kind"`
	Action  string          `json:"action"`
	Input   json.RawMessage `json:"input,omitempty"`
}

// Response is the result of one operation.
type Response struct {
	Version string          `json:"version"`
	Kind    string          `json:"kind"`
	Action  string          `json:"action"`
	Status  string          `json:"status"`
	Result  json.RawMessage `json:"result,omitempty"`
}

// NewRequest builds and checks a request. A nil input is left out.
func NewRequest(kind, action string, input any) (Request, error) {
	request := Request{Version: ManagementVersion, Kind: kind, Action: action}
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return Request{}, err
		}
		request.Input = data
	}
	return request, ValidateRequest(request)
}

// ValidateRequest checks the version, the operation and the input's bounds.
func ValidateRequest(request Request) error {
	if request.Version != ManagementVersion {
		return fmt.Errorf("unsupported browser management version %q", request.Version)
	}
	if !slices.Contains(operations[request.Kind], request.Action) {
		return fmt.Errorf("unsupported browser management operation %q %q", request.Kind, request.Action)
	}
	if len(request.Input) == 0 {
		return nil
	}
	if len(request.Input) > maxRequestInputBytes {
		return errors.New("browser management input exceeds the request bound")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(request.Input, &object) != nil || object == nil {
		return errors.New("browser management input must be a JSON object")
	}
	return nil
}

// ValidateResponse checks a response against the request it answers.
func ValidateResponse(response Response, request Request) error {
	if response.Version != ManagementVersion || response.Kind != request.Kind || response.Action != request.Action {
		return errors.New("browser management response does not match its request")
	}
	if response.Status == "" || len(response.Status) > maxStatusBytes {
		return errors.New("browser management response needs a status")
	}
	if len(response.Result) > maxResultBytes || len(response.Result) > 0 && !json.Valid(response.Result) {
		return errors.New("browser management response has invalid or oversized result JSON")
	}
	switch request.Kind + "." + request.Action {
	case "session.endpoint":
		return validateEndpointResult(response.Result)
	case "extension.activate":
		if response.Status == StatusInstalled {
			return errors.New("session activation cannot report persistent installation")
		}
	case "extension.install":
		if response.Status == StatusActivated {
			return errors.New("installation cannot report session activation")
		}
	}
	return nil
}

// EndpointResult is the result of session.endpoint. Its URL is a credential:
// whoever can read it and reach its port controls the browser. String and
// GoString redact it; JSON carries the real value.
type EndpointResult struct {
	Protocol string `json:"protocol"` // cdp or bidi
	Endpoint string `json:"endpoint"`
}

func (r EndpointResult) String() string {
	redacted := "<redacted>"
	if parsed, err := url.Parse(r.Endpoint); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		redacted = parsed.Scheme + "://" + parsed.Host + "/<redacted>"
	}
	return r.Protocol + " endpoint " + redacted
}

func (r EndpointResult) GoString() string { return r.String() }

// ValidateEndpoint accepts only a WebSocket URL with an explicit port on a
// loopback host. Its errors never include the URL.
func ValidateEndpoint(result EndpointResult) error {
	if result.Protocol != "cdp" && result.Protocol != "bidi" {
		return errors.New("endpoint protocol must be cdp or bidi")
	}
	if result.Endpoint == "" || len(result.Endpoint) > maxEndpointBytes {
		return errors.New("endpoint URL is empty or too long")
	}
	parsed, err := url.Parse(result.Endpoint)
	if err != nil || parsed.Scheme != "ws" && parsed.Scheme != "wss" || parsed.Hostname() == "" {
		return errors.New("endpoint must be a WebSocket URL")
	}
	if parsed.User != nil || strings.ContainsAny(result.Endpoint, "?#") {
		return errors.New("endpoint must not carry credentials, a query, or a fragment")
	}
	if ip := net.ParseIP(parsed.Hostname()); !strings.EqualFold(parsed.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback()) {
		return errors.New("endpoint must be on a loopback address")
	}
	if parsed.Port() == "" {
		return errors.New("endpoint needs an explicit port")
	}
	return nil
}

func validateEndpointResult(data json.RawMessage) error {
	if len(data) > maxEndpointResultBytes {
		return errors.New("endpoint response result exceeds its bound")
	}
	var result EndpointResult
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return errors.New("endpoint response result is not an endpoint")
	}
	return ValidateEndpoint(result)
}

// SessionTarget is one page in the result of session.targets.
type SessionTarget struct {
	ID       string `json:"id,omitempty"`
	Protocol string `json:"protocol"` // cdp or bidi
	Endpoint string `json:"endpoint"`
	URL      string `json:"url,omitempty"`
	Title    string `json:"title,omitempty"`
}

// BrowserTarget is one installation and profile in the result of
// extension.targets.
type BrowserTarget struct {
	ID               string `json:"id"`
	Browser          string `json:"browser"`
	Name             string `json:"name"`
	Profile          string `json:"profile,omitempty"`
	ExecutablePath   string `json:"executablePath"`
	ProfilePath      string `json:"profilePath,omitempty"`
	ProfileDirectory string `json:"profileDirectory,omitempty"`
	InstallMode      string `json:"installMode"`
	Reason           string `json:"reason,omitempty"`
}
