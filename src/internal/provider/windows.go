package provider

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"cymonkey/src/internal/manifest"
	"cymonkey/src/internal/orchestrator"
	"jangolova/displaykit/sdk"
)

func windowsCommand(args []string, stdout io.Writer, registryFactory RegistryFactory) (result error) {
	flags := flag.NewFlagSet("display windows", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	app := flags.String("app", "", "bundle ID of the running macOS application")
	var pid int64
	flags.Func("pid", "process ID when more than one instance is running", func(value string) error {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed <= 0 {
			return errors.New("must be a positive macOS process ID")
		}
		pid = parsed
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("display windows accepts flags only")
	}
	bundleID := strings.TrimSpace(*app)
	if bundleID == "" {
		return errors.New("display windows requires --app <bundle-id>")
	}

	registry, err := registryFrom(registryFactory)
	if err != nil {
		return err
	}
	adapter, ok := registry.Engine("cymonkey")
	if !ok {
		return errors.New("display adapter \"cymonkey\" is not registered")
	}
	selection := struct {
		BundleID  string `json:"bundleId"`
		ProcessID int64  `json:"processId,omitempty"`
	}{BundleID: bundleID, ProcessID: pid}
	options, err := json.Marshal(map[string]any{
		"domain": "viewer",
		"driver": "macos-ext-window",
		"native": map[string]any{"windowDiscovery": selection},
		"policy": map[string]any{"allowedBundleIds": []string{bundleID}},
	})
	if err != nil {
		return err
	}
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupt, 30*time.Second)
	defer cancel()
	instance, err := adapter.Connect(ctx, manifest.EngineSpec{Adapter: "cymonkey", Options: options},
		orchestrator.EngineTarget{Kind: "macos-application"})
	if err != nil {
		return fmt.Errorf("connect for macOS window discovery: %w", err)
	}
	if instance == nil {
		return errors.New("display adapter returned no macOS window discovery session")
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := instance.Disconnect(ctx); err != nil {
			result = errors.Join(result, fmt.Errorf("disconnect macOS window discovery: %w", err))
		}
	}()
	caller, ok := instance.(sdk.Caller)
	if !ok {
		return errors.New("display adapter does not support macOS window discovery calls")
	}
	description, err := caller.Call(ctx, sdk.MethodDescribe, json.RawMessage(`{}`))
	if err != nil {
		return fmt.Errorf("describe macOS windows: %w", err)
	}
	if !json.Valid(description) {
		return errors.New("display adapter returned invalid window discovery JSON")
	}
	return json.NewEncoder(stdout).Encode(description)
}
