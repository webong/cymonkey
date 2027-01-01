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
	app := flags.String("app", "", "bundle ID of a running macOS application, or executable name of a Windows one")
	var pid int64
	flags.Func("pid", "process ID when more than one instance is running", func(value string) error {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed <= 0 {
			return errors.New("must be a positive process ID")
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
	name := strings.TrimSpace(*app)
	if name == "" {
		return errors.New("display windows requires --app <bundle-id or executable.exe>")
	}
	system, driver, targetKind, appKey, policyKey := "macOS", "macos-ext-window", "macos-application", "bundleId", "allowedBundleIds"
	if strings.HasSuffix(strings.ToLower(name), ".exe") {
		system, driver, targetKind, appKey, policyKey = "Windows", "windows-ext-window", "windows-application", "executable", "allowedExecutableNames"
	}

	registry, err := registryFrom(registryFactory)
	if err != nil {
		return err
	}
	adapter, ok := registry.Engine("cymonkey")
	if !ok {
		return errors.New("display adapter \"cymonkey\" is not registered")
	}
	selection := map[string]any{appKey: name}
	if pid != 0 {
		selection["processId"] = pid
	}
	options, err := json.Marshal(map[string]any{
		"domain": "viewer",
		"driver": driver,
		"native": map[string]any{"windowDiscovery": selection},
		"policy": map[string]any{policyKey: []string{name}},
	})
	if err != nil {
		return err
	}
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupt, 30*time.Second)
	defer cancel()
	instance, err := adapter.Connect(ctx, manifest.EngineSpec{Adapter: "cymonkey", Options: options},
		orchestrator.EngineTarget{Kind: targetKind})
	if err != nil {
		return fmt.Errorf("connect for %s window discovery: %w", system, err)
	}
	if instance == nil {
		return fmt.Errorf("display adapter returned no %s window discovery session", system)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := instance.Disconnect(ctx); err != nil {
			result = errors.Join(result, fmt.Errorf("disconnect %s window discovery: %w", system, err))
		}
	}()
	caller, ok := instance.(sdk.Caller)
	if !ok {
		return fmt.Errorf("display adapter does not support %s window discovery calls", system)
	}
	description, err := caller.Call(ctx, sdk.MethodDescribe, json.RawMessage(`{}`))
	if err != nil {
		return fmt.Errorf("describe %s windows: %w", system, err)
	}
	if !json.Valid(description) {
		return errors.New("display adapter returned invalid window discovery JSON")
	}
	return json.NewEncoder(stdout).Encode(description)
}
