package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"cymonkey/src/internal/manifest"
	"cymonkey/src/internal/orchestrator"
	"jangolova/displaykit/sdk"
)

type windowDiscoveryAdapterFunc func(context.Context, manifest.EngineSpec, orchestrator.EngineTarget) (orchestrator.EngineInstance, error)

func (f windowDiscoveryAdapterFunc) Connect(ctx context.Context, spec manifest.EngineSpec, target orchestrator.EngineTarget) (orchestrator.EngineInstance, error) {
	return f(ctx, spec, target)
}

type windowDiscoverySession struct {
	describe   func(context.Context) (json.RawMessage, error)
	disconnect func(context.Context) error
	t          *testing.T
}

func (s windowDiscoverySession) Authorize(context.Context, orchestrator.AuthorizeRequest) (orchestrator.AuthorizeDecision, error) {
	s.t.Fatal("window discovery attempted to authorize an action")
	return orchestrator.AuthorizeDecision{}, nil
}

func (s windowDiscoverySession) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if method != sdk.MethodDescribe || string(params) != "{}" {
		s.t.Fatalf("discovery called %s with %s", method, params)
	}
	return s.describe(ctx)
}

func (s windowDiscoverySession) Disconnect(ctx context.Context) error {
	return s.disconnect(ctx)
}

func TestDisplayWindows(t *testing.T) {
	const bundle = "com.example.Fixture"
	const response = `{"bundleId":"com.example.Fixture","processId":17,"windows":[{"windowId":"window:exact","surfaceId":"macos-viewer:window:exact","bounds":{"x":0,"y":0,"width":100,"height":100}}]}`
	discoveryFailure := errors.New("window discovery failed")
	closeFailure := errors.New("window discovery cleanup failed")
	for _, tc := range []struct {
		name       string
		args       []string
		pidOption  string
		describe   error
		disconnect error
	}{
		{name: "app"},
		{name: "explicit PID", args: []string{"--pid", "17"}, pidOption: `,"processId":17`},
		{name: "failed discovery still disconnects", describe: discoveryFailure, disconnect: closeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := orchestrator.NewRegistry()
			var discoveryCtx context.Context
			disconnects := 0
			session := windowDiscoverySession{
				t: t,
				describe: func(ctx context.Context) (json.RawMessage, error) {
					discoveryCtx = ctx
					return json.RawMessage(response), tc.describe
				},
				disconnect: func(ctx context.Context) error {
					disconnects++
					if _, bounded := ctx.Deadline(); !bounded || ctx == discoveryCtx || ctx.Err() != nil {
						t.Fatalf("disconnect context is not independently bounded: %v", ctx)
					}
					return tc.disconnect
				},
			}
			adapter := windowDiscoveryAdapterFunc(func(_ context.Context, spec manifest.EngineSpec, target orchestrator.EngineTarget) (orchestrator.EngineInstance, error) {
				wantOptions := `{"domain":"viewer","driver":"macos-ext-window","native":{"windowDiscovery":{"bundleId":"com.example.Fixture"` +
					tc.pidOption + `}},"policy":{"allowedBundleIds":["com.example.Fixture"]}}`
				if target.Kind != "macos-application" || spec.Adapter != "cymonkey" || string(spec.Options) != wantOptions {
					t.Fatalf("unexpected discovery connection: target=%+v spec=%+v options=%s", target, spec, spec.Options)
				}
				return session, nil
			})
			if err := registry.RegisterEngine("cymonkey", adapter); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			args := append([]string{"windows", "--app", bundle}, tc.args...)
			err := Run("cymy display", args, &output, io.Discard, func() (*orchestrator.Registry, error) {
				return registry, nil
			})
			if !errors.Is(err, tc.describe) || (tc.disconnect != nil && !errors.Is(err, tc.disconnect)) {
				t.Fatalf("discovery returned %v", err)
			}
			wantOutput := response + "\n"
			if tc.describe != nil {
				wantOutput = ""
			}
			if output.String() != wantOutput || discoveryCtx == nil || disconnects != 1 {
				t.Fatalf("discovery output=%q context=%v disconnects=%d", output.String(), discoveryCtx, disconnects)
			}
		})
	}
}

func TestDisplayWindowsValidatesFlagsBeforeOpeningAdapter(t *testing.T) {
	for _, args := range [][]string{
		{"windows"},
		{"windows", "--app", "com.example.Fixture", "--pid", "0"},
		{"windows", "--app", "com.example.Fixture", "--pid", "2147483648"},
		{"windows", "--app", "com.example.Fixture", "extra"},
	} {
		err := Run("cymy display", args, io.Discard, io.Discard, func() (*orchestrator.Registry, error) {
			t.Fatalf("invalid arguments reached the registry: %v", args)
			return nil, nil
		})
		if err == nil {
			t.Errorf("accepted invalid arguments %v", args)
		}
	}
}

func TestDisplayWindowsOfAWindowsProgram(t *testing.T) {
	registry := orchestrator.NewRegistry()
	refused := errors.New("not on this computer")
	if err := registry.RegisterEngine("cymonkey", windowDiscoveryAdapterFunc(func(_ context.Context, spec manifest.EngineSpec, target orchestrator.EngineTarget) (orchestrator.EngineInstance, error) {
		const want = `{"domain":"viewer","driver":"windows-ext-window","native":{"windowDiscovery":{"executable":"Notepad.exe","processId":17}},"policy":{"allowedExecutableNames":["Notepad.exe"]}}`
		if target.Kind != "windows-application" || string(spec.Options) != want {
			t.Fatalf("unexpected discovery connection: target=%+v options=%s", target, spec.Options)
		}
		return nil, refused
	})); err != nil {
		t.Fatal(err)
	}
	err := Run("cymy display", []string{"windows", "--app", "Notepad.exe", "--pid", "17"}, io.Discard, io.Discard,
		func() (*orchestrator.Registry, error) { return registry, nil })
	if !errors.Is(err, refused) {
		t.Fatal(err)
	}
}
