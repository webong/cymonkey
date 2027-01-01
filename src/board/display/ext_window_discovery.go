package display

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"jangolova/displaykit/sdk"
)

// Ext's session contract bounds a title to this many bytes, on one line.
const extWindowTitleLimit = 1024

type extWindowCandidate struct {
	WindowID  string `json:"windowId"`
	SurfaceID string `json:"surfaceId"`
	// A Windows application can have windows in several processes.
	ProcessID int             `json:"processId,omitempty"`
	Bounds    extWindowBounds `json:"bounds"`
	// Title is the application's own text. It helps a person choose and identifies nothing.
	Title string `json:"title,omitempty"`
}

func (p *extWindowPlatform) discover(ctx context.Context, request NativeWindowDiscoveryOptions, policy PolicyLimits) (sdk.EngineInstance, error) {
	app := p.discoveredApp(request)
	if !p.validApp(app) || request.ProcessID < 0 || request.ProcessID > math.MaxInt32 {
		return nil, extWindowError("invalid_request", fmt.Sprintf("window discovery requires a %s %s and an optional positive process ID", p.name, p.app))
	}
	if !slices.Contains(p.allowedApps(policy), app) {
		return nil, extWindowError("denied", fmt.Sprintf("window discovery requires approval for the %s %s", p.name, p.app))
	}
	pids := []int{request.ProcessID}
	if request.ProcessID == 0 {
		var err error
		if pids, err = p.runningPIDs(app); err != nil {
			return nil, err
		}
	} else if err := p.checkApp(request.ProcessID, []string{app}); err != nil {
		return nil, err
	}

	guest, err := p.open(ctx, "")
	if err != nil {
		return nil, err
	}
	candidates, discoverErr := p.candidates(ctx, guest, app, pids)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := errors.Join(discoverErr, guest.Close(cleanup)); err != nil {
		return nil, err
	}
	result := struct {
		BundleID   string               `json:"bundleId,omitempty"`
		Executable string               `json:"executable,omitempty"`
		ProcessID  int                  `json:"processId,omitempty"`
		Windows    []extWindowCandidate `json:"windows"`
	}{BundleID: request.BundleID, Executable: request.Executable, Windows: candidates}
	if p == macOSExtWindow {
		result.ProcessID = pids[0]
	}
	description, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return &extWindowDiscovery{description: description}, nil
}

// candidates lists the windows of an application's processes. A process that
// ends while others are listed has no windows left to offer.
func (p *extWindowPlatform) candidates(ctx context.Context, guest extWindowGuest, app string, pids []int) ([]extWindowCandidate, error) {
	candidates := []extWindowCandidate{}
	for _, pid := range pids {
		windows, err := discoverExtWindow(ctx, guest, pid, true)
		if err != nil {
			return nil, err
		}
		if len(pids) > 1 && len(windows) == 0 {
			continue
		}
		if err := p.checkApp(pid, []string{app}); err != nil {
			if len(pids) > 1 {
				continue
			}
			return nil, err
		}
		found, err := p.processCandidates(windows, pid)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, found...)
	}
	return candidates, nil
}

func (p *extWindowPlatform) processCandidates(windows []extWindowDescription, pid int) ([]extWindowCandidate, error) {
	candidates := make([]extWindowCandidate, 0, len(windows))
	seen := make(map[string]struct{}, len(windows))
	for _, window := range windows {
		if window.PID != pid || !validExtWindowID(window.ID) || window.Bounds.Width < 1 || window.Bounds.Height < 1 {
			return nil, extWindowError("native_failure", fmt.Sprintf("Ext returned an invalid window for the approved %s application", p.name))
		}
		if len(window.Title) > extWindowTitleLimit || strings.ContainsFunc(window.Title, unicode.IsControl) {
			return nil, extWindowError("native_failure", fmt.Sprintf("Ext returned an invalid %s window title", p.name))
		}
		if _, exists := seen[window.ID]; exists {
			return nil, extWindowError("native_failure", fmt.Sprintf("Ext returned duplicate %s window IDs", p.name))
		}
		seen[window.ID] = struct{}{}
		candidate := extWindowCandidate{WindowID: window.ID, SurfaceID: p.surfacePrefix() + window.ID, Bounds: window.Bounds, Title: window.Title}
		if p != macOSExtWindow {
			candidate.ProcessID = pid
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

// Discovery retains only a snapshot. Viewers attach separately with an exact window grant.
type extWindowDiscovery struct {
	description json.RawMessage
	closed      atomic.Bool
}

func (s *extWindowDiscovery) Call(ctx context.Context, method string, _ json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, extWindowError("stale_reference", "window discovery is closed")
	}
	if method != sdk.MethodDescribe {
		return nil, extWindowError("denied", "window discovery only supports describe")
	}
	return bytes.Clone(s.description), nil
}

func (s *extWindowDiscovery) Disconnect(context.Context) error {
	s.closed.Store(true)
	return nil
}

func (*extWindowDiscovery) Authorize(context.Context, sdk.AuthorizeRequest) (sdk.AuthorizeDecision, error) {
	return sdk.AuthorizeDecision{Reason: "window discovery is read-only"}, nil
}
