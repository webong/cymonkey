package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/webong/ext/pkg/ext-go/cengine/ledger"
	"github.com/webong/ext/pkg/ext-go/cengine/library"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/adapter"
)

// These providers all serve a stateful MCP connection with the "mcp" subcommand.
var desktopProviders = []string{"cua-driver", "agent-desktop", "open-computer-use"}

// Host-configured executables are resolved by Ledger. Arguments are passed
// directly to the selected program, including an empty list for stdio servers.
func computerProviderArgs() (map[string][]string, error) {
	providers := make(map[string][]string)
	for _, name := range desktopProviders {
		providers[name] = []string{"mcp"}
	}
	if raw := os.Getenv("CYMONKEY_COMPUTER_PROVIDERS"); raw != "" {
		var custom map[string][]string
		if err := json.Unmarshal([]byte(raw), &custom); err != nil || custom == nil {
			return nil, errors.New("CYMONKEY_COMPUTER_PROVIDERS must be a JSON object mapping executable names to argument lists")
		}
		valid := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
		for name, args := range custom {
			if !valid.MatchString(name) || name == "codex" || name == "codex-sky" || args == nil {
				return nil, fmt.Errorf("invalid computer-use provider configuration for %q", name)
			}
			providers[name] = args
		}
	}
	return providers, nil
}

// Ledger observes executable presence. Desktop permissions and tool availability
// inside a particular agent session can only be established by that session.
func computerPrograms(ctx context.Context) ([]ledger.Program, error) {
	path := os.Getenv("EXT_LEDGER_LIBRARY")
	var native *library.Library
	var err error
	if path == "" {
		if _, provided := library.Provided("ext_ledger"); provided {
			native, err = library.OpenProvided("ext_ledger", "")
		} else {
			exe, e := os.Executable()
			if e != nil {
				return nil, e
			}
			name := "libext_ledger.so"
			switch runtime.GOOS {
			case "darwin":
				name = "libext_ledger.dylib"
			case "windows":
				name = "ext_ledger.dll"
			}
			path = filepath.Join(filepath.Dir(exe), "ext-lib", name)
		}
	}
	if path != "" {
		native, err = library.Open(path)
	}
	if err != nil {
		return nil, fmt.Errorf("open ext ledger (set EXT_LEDGER_LIBRARY): %w", err)
	}
	lib, err := ledger.Bind(native)
	if err != nil {
		return nil, err
	}
	providers, err := computerProviderArgs()
	if err != nil {
		return nil, err
	}
	names := []string{"codex"}
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	programs, err := lib.ScanPrograms(ctx, names, os.Getenv("PATH"))
	if err != nil || runtime.GOOS != "darwin" {
		return programs, err
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(user, ".codex")
	}
	client := filepath.Join(home, "computer-use", "Codex Computer Use.app", "Contents", "SharedSupport", "SkyComputerUseClient.app", "Contents", "MacOS", "SkyComputerUseClient")
	sky, err := lib.InspectProgram(ctx, "codex-sky", client)
	if ledger.Code(err) == "not_found" {
		return programs, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect Codex Computer Use client: %w", err)
	}
	sky.Source = "codex-home"
	return append(programs, sky), nil
}

type computerAgent struct {
	adapter      *adapter.Adapter
	codex        ledger.Program
	provider     ledger.Program
	providerArgs []string
}

// Selection is deferred until an adapter actually needs desktop interaction.
func automaticComputerAgent(programs []ledger.Program) string {
	available := map[string]bool{}
	for _, p := range programs {
		if p.Path != "" {
			available[p.Name] = true
		}
	}
	if !available["codex"] {
		return ""
	}
	if available["codex-sky"] {
		return "codex"
	}
	for _, name := range desktopProviders {
		if available[name] {
			return "codex+" + name
		}
	}
	for _, p := range programs {
		if p.Name != "codex" && available[p.Name] {
			return "codex+" + p.Name
		}
	}
	return ""
}

func resolveComputerAgent(ctx context.Context, name string) (*computerAgent, error) {
	providers, err := computerProviderArgs()
	if err != nil {
		return nil, err
	}
	backend := "codex-sky"
	if name != "codex" && name != "codex-sky" {
		var found bool
		backend, found = strings.CutPrefix(name, "codex+")
		if _, ok := providers[backend]; !found || !ok {
			return nil, fmt.Errorf("unknown computer agent %q (use codex or codex+PROVIDER with a configured provider)", name)
		}
	}
	store := browserHost().Store()
	a, err := store.Load("codex")
	if err != nil {
		return nil, fmt.Errorf("load the ext Codex computer adapter: %w", err)
	}
	if !a.IsRuntime("computer") || !a.HasComputerCommand("codex") || !a.HasCapability("run") {
		return nil, errors.New("Codex adapter must declare the codex computer command and run operation")
	}
	if err := store.AssertTrusted(a); err != nil {
		return nil, err
	}
	programs, err := computerPrograms(ctx)
	if err != nil {
		return nil, err
	}
	agent := &computerAgent{adapter: a, providerArgs: providers[backend]}
	for _, p := range programs {
		switch p.Name {
		case "codex":
			if agent.codex.Path == "" {
				agent.codex = p
			}
		case backend:
			if agent.provider.Path == "" {
				agent.provider = p
			}
		}
	}
	if agent.codex.Path == "" {
		return nil, errors.New("ext ledger found no Codex executable on PATH")
	}
	if agent.provider.Path == "" {
		return nil, fmt.Errorf("ext ledger found no %s computer-use provider", backend)
	}
	return agent, nil
}

func (a *computerAgent) run(ctx context.Context, task string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := browserHost().Store().AssertTrusted(a.adapter); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "cymy-computer-use-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// Pass per-invocation MCP settings. Desktop installs may register Sky with
	// a relative command which the isolated agent working directory cannot resolve.
	server := "computer-use"
	if a.provider.Name != "codex-sky" {
		server = "cymy-" + a.provider.Name
	}
	prefix := "mcp_servers." + server + "."
	argsJSON, _ := json.Marshal(a.providerArgs)
	if a.provider.Name == "codex-sky" {
		argsJSON = []byte(`["mcp"]`)
	}
	settings := []string{"-c", prefix + "command=" + strconv.Quote(a.provider.RealPath), "-c", prefix + "args=" + string(argsJSON), "-c", prefix + "cwd=" + strconv.Quote(dir)}
	prompt := fmt.Sprintf("Use only the %s MCP computer-use tools supplied for this task (%s). Target only the requested windows. Report completed only after observing the requested outcome. Report needs-user for user approval or blocked for unavailable tools. Use the specified provider throughout.\n", server, a.provider.Name) + task
	const schema = `{"type":"object","properties":{"status":{"type":"string","enum":["completed","needs-user","blocked"]},"detail":{"type":"string"}},"required":["status","detail"],"additionalProperties":false}`
	if a.provider.Name == "codex-sky" {
		args := append([]string{"app-server", "--stdio"}, settings...)
		cmd, err := a.adapter.CommandContext(ctx, adapter.Invocation{Operation: "run", RealCommand: a.codex.RealPath, Arguments: args})
		if err != nil {
			return err
		}
		cmd.Dir = dir
		raw, err := runSkyTurn(ctx, cmd, prompt, json.RawMessage(schema), skyApprovalDialog)
		if err != nil {
			return err
		}
		return a.reportResult(strings.NewReader(raw), out)
	}
	schemaFile := filepath.Join(dir, "result-schema.json")
	if err := os.WriteFile(schemaFile, []byte(schema), 0600); err != nil {
		return err
	}
	resultFile := filepath.Join(dir, "result.json")
	args := []string{"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only",
		"--output-schema", schemaFile, "--output-last-message", resultFile}
	args = append(args, settings...)
	args = append(args, "-")
	cmd, err := a.adapter.CommandContext(ctx, adapter.Invocation{Operation: "run", RealCommand: a.codex.RealPath, Arguments: args})
	if err != nil {
		return err
	}
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stdout = io.Discard
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Codex execution failed: %w", err)
	}
	file, err := os.Open(resultFile)
	if err != nil {
		return err
	}
	defer file.Close()
	return a.reportResult(file, out)
}

func (a *computerAgent) reportResult(file io.Reader, out io.Writer) error {
	var result struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&result); err != nil {
		return fmt.Errorf("invalid Codex outcome: %w", err)
	}
	if _, err := fmt.Fprintln(out, result.Detail); err != nil {
		return err
	}
	switch result.Status {
	case "completed":
		return nil
	case "needs-user", "blocked":
		return fmt.Errorf("%s %s: %s", a.provider.Name, result.Status, result.Detail)
	default:
		return fmt.Errorf("unexpected Codex outcome %q", result.Status)
	}
}

func computerUseCommand(args []string, out io.Writer) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(args) == 1 && args[0] == "tools" {
		programs, err := computerPrograms(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(programs)
	}
	if len(args) > 0 && args[0] == "mcp" {
		flags := flag.NewFlagSet("computer-use mcp", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		name := flags.String("provider", "", "desktop MCP provider")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		providers, err := computerProviderArgs()
		if err != nil {
			return err
		}
		providerArgs, ok := providers[*name]
		if flags.NArg() != 0 || !ok {
			return errors.New("computer-use mcp requires --provider with a configured desktop provider")
		}
		programs, err := computerPrograms(ctx)
		if err != nil {
			return err
		}
		for _, program := range programs {
			if program.Name == *name {
				// Pass the streams unchanged so tool refs, images, notifications
				// and permission requests belong to this single client session.
				cmd := exec.CommandContext(ctx, program.RealPath, providerArgs...)
				cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
				return cmd.Run()
			}
		}
		return fmt.Errorf("ext ledger found no %s executable on PATH", *name)
	}
	if len(args) == 0 || args[0] != "run" {
		return errors.New("use computer-use tools, computer-use mcp --provider NAME, or computer-use run --agent NAME --task TEXT")
	}
	flags := flag.NewFlagSet("computer-use run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("agent", "codex", "computer agent")
	task := flags.String("task", "", "task and target for the agent")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || strings.TrimSpace(*task) == "" {
		return errors.New("computer-use run requires --task")
	}
	agent, err := resolveComputerAgent(ctx, *name)
	if err != nil {
		return err
	}
	return agent.run(ctx, *task, out)
}
