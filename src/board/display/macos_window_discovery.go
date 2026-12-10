package display

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"jangolova/displaykit/sdk"
)

type macOSWindowCandidate struct {
	WindowID  string             `json:"windowId"`
	SurfaceID string             `json:"surfaceId"`
	Bounds    windowDarwinBounds `json:"bounds"`
}

func discoverMacOSWindows(ctx context.Context, request NativeWindowDiscoveryOptions, policy PolicyLimits) (sdk.EngineInstance, error) {
	if !macOSBundleIDPattern.MatchString(request.BundleID) || request.ProcessID < 0 || request.ProcessID > math.MaxInt32 {
		return nil, windowDarwinError("invalid_request", "window discovery requires a macOS bundle ID and an optional positive process ID")
	}
	if !slices.Contains(policy.AllowedBundleIDs, request.BundleID) {
		return nil, windowDarwinError("denied", "window discovery requires approval for the macOS application bundle")
	}
	pid := request.ProcessID
	if pid == 0 {
		var err error
		pid, err = macOSRunningBundlePID(request.BundleID)
		if err != nil {
			return nil, err
		}
	}
	approvedApp := PolicyLimits{AllowedBundleIDs: []string{request.BundleID}}
	if err := checkMacOSWindowBundle(pid, approvedApp); err != nil {
		return nil, err
	}

	guest, err := openWindowDarwinGuest(ctx)
	if err != nil {
		return nil, err
	}
	windows, discoverErr := discoverWindowDarwin(ctx, guest, pid)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := errors.Join(discoverErr, guest.Close(cleanup)); err != nil {
		return nil, err
	}
	if err := checkMacOSWindowBundle(pid, approvedApp); err != nil {
		return nil, err
	}
	candidates, err := macOSWindowCandidates(windows, pid)
	if err != nil {
		return nil, err
	}
	description, err := json.Marshal(struct {
		BundleID  string                 `json:"bundleId"`
		ProcessID int                    `json:"processId"`
		Windows   []macOSWindowCandidate `json:"windows"`
	}{request.BundleID, pid, candidates})
	if err != nil {
		return nil, err
	}
	return &macOSWindowDiscovery{description: description}, nil
}

func macOSWindowCandidates(windows []windowDarwinDescription, pid int) ([]macOSWindowCandidate, error) {
	candidates := make([]macOSWindowCandidate, 0, len(windows))
	seen := make(map[string]struct{}, len(windows))
	for _, window := range windows {
		if window.PID != pid || !validMacOSWindowID(window.ID) || window.Bounds.Width < 1 || window.Bounds.Height < 1 {
			return nil, windowDarwinError("native_failure", "Ext returned an invalid window for the approved macOS application")
		}
		if _, exists := seen[window.ID]; exists {
			return nil, windowDarwinError("native_failure", "Ext returned duplicate macOS window IDs")
		}
		seen[window.ID] = struct{}{}
		candidates = append(candidates, macOSWindowCandidate{window.ID, windowDarwinSurfacePrefix + window.ID, window.Bounds})
	}
	return candidates, nil
}

// Discovery retains only a snapshot. Viewers attach separately with an exact window grant.
type macOSWindowDiscovery struct {
	description json.RawMessage
	closed      atomic.Bool
}

func (s *macOSWindowDiscovery) Call(ctx context.Context, method string, _ json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, windowDarwinError("stale_reference", "window discovery is closed")
	}
	if method != sdk.MethodDescribe {
		return nil, windowDarwinError("denied", "window discovery only supports describe")
	}
	return bytes.Clone(s.description), nil
}

func (s *macOSWindowDiscovery) Disconnect(context.Context) error {
	s.closed.Store(true)
	return nil
}

func (*macOSWindowDiscovery) Authorize(context.Context, sdk.AuthorizeRequest) (sdk.AuthorizeDecision, error) {
	return sdk.AuthorizeDecision{Reason: "window discovery is read-only"}, nil
}
