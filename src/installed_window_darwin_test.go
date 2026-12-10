package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"cymonkey/res/macos-helper/scripts/viewer-smoke"
	"cymonkey/src/internal/engineprovider"
	"jangolova/displaykit/sdk"
)

const scopedWriteAction = "ui.attribute.set"

func TestPackagedMacOSWindow(t *testing.T) {
	dir := os.Getenv("CYMONKEY_VIEWER_SMOKE_DIR")
	if dir == "" {
		t.Skip("requires a signed, disposable macOS fixture from run-viewer-smoke.sh")
	}
	t.Logf("Cymonkey host and display build architecture: %s", runtime.GOARCH)
	installDisplayEngines(t, "cymonkey", "playwright")
	registry, err := engineRegistry()
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	service, err := engineprovider.NewService(registry, token)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(service.Routes())
	defer server.Close()
	defer service.Close(t.Context())
	client := engineprovider.NewClient(server.URL, token)
	checkExtWindowListing(t, client, true)
	err = viewersmoke.RunExtWindow(dir, func(ctx context.Context, options json.RawMessage, actions []string) (viewersmoke.Attachment, error) {
		if err := checkInstalledWindowDiscovery(ctx, client, options); err != nil {
			return nil, err
		}
		attached, err := client.Connect(ctx, engineprovider.ConnectRequest{
			APIVersion: engineprovider.APIVersion,
			InstanceID: "ext-window-fixture",
			Engine: engineprovider.EngineSpec{
				Adapter: "cymonkey", Options: options, RequiredCapabilities: actions,
				Approval: engineprovider.ApprovalPolicy{RequiredActions: []string{scopedWriteAction}},
			},
			Target: engineprovider.Target{Kind: "macos-application", TargetID: "cymonkey-ext-live-fixture"},
		})
		if err != nil {
			return nil, err
		}
		return &signedWindowAttachment{client: client, server: server, token: token, id: attached.InstanceID}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkExtWindowListing(t, client, false)
}

func checkInstalledWindowDiscovery(ctx context.Context, client *engineprovider.Client, attachmentOptions json.RawMessage) (result error) {
	const bundleID = "com.cymonkey.signed-viewer-fixture"
	var selection struct {
		Native struct {
			Window struct {
				ProcessID int    `json:"processId"`
				WindowID  string `json:"windowId"`
			} `json:"window"`
		} `json:"native"`
	}
	if err := json.Unmarshal(attachmentOptions, &selection); err != nil {
		return fmt.Errorf("read the fixture's approved window: %w", err)
	}
	selected := selection.Native.Window
	if selected.ProcessID <= 0 || selected.WindowID == "" {
		return fmt.Errorf("fixture supplied an incomplete window selection: %+v", selected)
	}
	var cliOutput bytes.Buffer
	if err := run([]string{"display", "windows", "--app", bundleID}, &cliOutput, io.Discard); err != nil {
		return fmt.Errorf("list discovered macOS windows through CLI: %w", err)
	}
	cliWindows, err := validateInstalledWindowDiscovery(cliOutput.Bytes(), bundleID, selected.ProcessID, selected.WindowID)
	if err != nil {
		return fmt.Errorf("validate CLI discovery: %w", err)
	}
	discovery, err := client.Connect(ctx, engineprovider.ConnectRequest{
		APIVersion: engineprovider.APIVersion,
		InstanceID: "ext-window-fixture-discovery",
		Engine: engineprovider.EngineSpec{
			Adapter: "cymonkey",
			Options: json.RawMessage(`{
				"domain":"viewer","driver":"macos-ext-window",
				"native":{"windowDiscovery":{"bundleId":"` + bundleID + `"}},
				"policy":{"allowedBundleIds":["` + bundleID + `"]}
			}`),
		},
		Target: engineprovider.Target{Kind: "macos-application"},
	})
	if err != nil {
		return fmt.Errorf("connect for installed macOS window discovery: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.Delete(cleanup, discovery.InstanceID); err != nil {
			result = errors.Join(result, fmt.Errorf("disconnect macOS window discovery: %w", err))
		}
	}()
	description, err := client.Call(ctx, discovery.InstanceID, sdk.MethodDescribe, nil)
	if err != nil {
		return fmt.Errorf("describe discovered macOS windows through HTTP: %w", err)
	}
	httpWindows, err := validateInstalledWindowDiscovery(description.Result, bundleID, selected.ProcessID, selected.WindowID)
	if err != nil {
		return fmt.Errorf("validate HTTP discovery: %w", err)
	}
	if !maps.Equal(cliWindows, httpWindows) {
		return fmt.Errorf("CLI and HTTP discovered different windows: CLI %v, HTTP %v", cliWindows, httpWindows)
	}
	fmt.Println("PASS: Cymonkey CLI and HTTP discovery listed the same two exact fixture windows")
	return nil
}

func validateInstalledWindowDiscovery(raw []byte, bundleID string, pid int, selectedWindowID string) (map[string]struct{}, error) {
	var discovered struct {
		BundleID  string `json:"bundleId"`
		ProcessID int    `json:"processId"`
		Windows   []struct {
			WindowID  string `json:"windowId"`
			SurfaceID string `json:"surfaceId"`
			Bounds    struct {
				X      int `json:"x"`
				Y      int `json:"y"`
				Width  int `json:"width"`
				Height int `json:"height"`
			} `json:"bounds"`
		} `json:"windows"`
	}
	// Reject undeclared fields, including any guest-scoped window handle.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&discovered); err != nil {
		return nil, fmt.Errorf("decode public macOS window discovery: %w", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, errors.New("discovery output must contain only one JSON value")
	}
	if discovered.BundleID != bundleID || discovered.ProcessID != pid || len(discovered.Windows) != 2 {
		return nil, fmt.Errorf("discovery should return both windows of %s (PID %d), got %+v", bundleID, pid, discovered)
	}
	seen := make(map[string]struct{}, len(discovered.Windows))
	for _, window := range discovered.Windows {
		digest, prefixed := strings.CutPrefix(window.WindowID, "window:")
		decoded, err := hex.DecodeString(digest)
		if !prefixed || err != nil || len(decoded) != 12 || digest != strings.ToLower(digest) || window.SurfaceID != "macos-viewer:"+window.WindowID {
			return nil, fmt.Errorf("discovery returned invalid exact window and surface IDs: %+v", window)
		}
		if window.Bounds.Width <= 0 || window.Bounds.Height <= 0 {
			return nil, fmt.Errorf("discovery returned invalid bounds: %+v", window)
		}
		if _, duplicate := seen[window.WindowID]; duplicate {
			return nil, fmt.Errorf("discovery returned duplicate window %q", window.WindowID)
		}
		seen[window.WindowID] = struct{}{}
	}
	if _, matched := seen[selectedWindowID]; !matched {
		return nil, fmt.Errorf("discovery did not include approved fixture window %q", selectedWindowID)
	}
	return seen, nil
}

func checkExtWindowListing(t *testing.T, client *engineprovider.Client, trusted bool) {
	t.Helper()
	engines, err := client.Adapters(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const capability = "target.macos-ext-window"
	for _, name := range []string{"cymonkey", "playwright"} {
		index := slices.IndexFunc(engines, func(engine engineprovider.EngineDescriptor) bool { return engine.Adapter == name })
		want := name == "cymonkey" && trusted
		if index < 0 || !engines[index].Available || slices.Contains(engines[index].Capabilities, capability) != want {
			t.Fatalf("display adapter listing should report %s=%t for %s, got %+v", capability, want, name, engines)
		}
	}
	t.Logf("public discovery lists the Ext window driver only for Cymonkey with an approved package (trusted=%t)", trusted)
}

type signedWindowAttachment struct {
	client *engineprovider.Client
	server *httptest.Server
	token  string
	id     string
}

func (a *signedWindowAttachment) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	result, err := a.client.Call(ctx, a.id, method, params)
	if err != nil {
		return nil, err
	}
	return result.Result, nil
}

func (a *signedWindowAttachment) Disconnect(ctx context.Context) error {
	return a.client.Delete(ctx, a.id)
}

func (a *signedWindowAttachment) CallAfterApproval(ctx context.Context, params json.RawMessage, checkBeforeApproval func() error) (json.RawMessage, error) {
	request := engineprovider.CallRequest{Method: sdk.MethodAct, Params: params}
	requireApproval := func() error {
		var refusal engineprovider.ErrorResponse
		if err := a.request(ctx, http.MethodPost, "/call", request, http.StatusForbidden, &refusal); err != nil {
			return err
		}
		if refusal.Code != "approval_required" {
			return fmt.Errorf("expected an approval refusal, got %q", refusal.Code)
		}
		return nil
	}
	if err := requireApproval(); err != nil {
		return nil, fmt.Errorf("refuse the unapproved write: %w", err)
	}
	if err := checkBeforeApproval(); err != nil {
		return nil, err
	}

	var approval engineprovider.Approval
	if err := a.request(ctx, http.MethodPost, "/approvals", engineprovider.ApprovalRequest{Params: params}, http.StatusCreated, &approval); err != nil {
		return nil, err
	}
	if approval.Status != "pending" || approval.Action != scopedWriteAction || approval.InstanceID != a.id || approval.ApprovalID == "" {
		return nil, fmt.Errorf("unexpected pending approval: %+v", approval)
	}
	request.ApprovalID = approval.ApprovalID
	if err := a.request(ctx, http.MethodPost, "/approvals/"+url.PathEscape(request.ApprovalID),
		engineprovider.ApprovalResolution{Approved: true}, http.StatusOK, &approval); err != nil {
		return nil, err
	}
	if approval.Status != "approved" || approval.ApprovalID != request.ApprovalID {
		return nil, fmt.Errorf("unexpected resolved approval: %+v", approval)
	}
	var result engineprovider.CallResponse
	if err := a.request(ctx, http.MethodPost, "/call", request, http.StatusOK, &result); err != nil {
		return nil, err
	}
	if err := requireApproval(); err != nil {
		return nil, fmt.Errorf("refuse use of the consumed approval: %w", err)
	}

	var batch engineprovider.InstanceEventBatch
	if err := a.request(ctx, http.MethodGet, "/events", nil, http.StatusOK, &batch); err != nil {
		return nil, err
	}
	var events []string
	for _, event := range batch.Events {
		action, _, _ := strings.Cut(event.Message, ":")
		if action == scopedWriteAction {
			events = append(events, event.Type)
		}
	}
	want := []string{
		"action.requested", "action.denied",
		"action.approval_requested", "action.approval_approved",
		"action.requested", "action.approval_consumed", "action.completed",
		"action.requested", "action.denied",
	}
	if !slices.Equal(events, want) {
		return nil, fmt.Errorf("scoped write audit = %v, want %v", events, want)
	}
	fmt.Println("PASS: the scoped Accessibility write required a single-use owner approval and logged each audit event")
	return result.Result, nil
}

func (a *signedWindowAttachment) request(ctx context.Context, method, route string, body any, status int, result any) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(raw)
	}
	endpoint := a.server.URL + "/v1/display-instances/" + url.PathEscape(a.id) + route
	req, err := http.NewRequestWithContext(ctx, method, endpoint, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	response, err := a.server.Client().Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != status {
		return fmt.Errorf("%s %s returned HTTP %d, want %d: %s", method, route, response.StatusCode, status, raw)
	}
	return json.Unmarshal(raw, result)
}
