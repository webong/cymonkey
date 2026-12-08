package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/webong/ext/pkg/ext-go/cengine/ledger"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/adapter"
)

// Exercise the installer, trust checks, Ledger discovery, and the separate
// agent process together. The fake CLI records which MCP provider it received.
func TestComputerUseInstallHandoff(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getenv("EXT_LEDGER_LIBRARY") == "" {
		t.Skip("requires POSIX fixture commands and native ext ledger")
	}
	for _, tc := range []struct{ provider, status string }{
		{"cua-driver", "completed"},
		{"cua-driver", "needs-user"},
		{"agent-desktop", "completed"},
		{"open-computer-use", "completed"},
	} {
		t.Run(tc.provider+"/"+tc.status, func(t *testing.T) {
			status := tc.status
			agent := "codex+" + tc.provider
			root := t.TempDir()
			t.Setenv("CYMONKEY_ADAPTER_HOME", filepath.Join(root, "packages"))
			t.Setenv("CODEX_HOME", root)
			t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("COMPUTER_TEST_LOG", filepath.Join(root, "calls"))
			t.Setenv("COMPUTER_TEST_STATUS", status)
			for file, code := range map[string]string{
				tc.provider: "#!/bin/sh\nexit 1\n",
				"codex": `#!/bin/sh
printf '%s\n' "$@" >> "$COMPUTER_TEST_LOG"
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '{"status":"%s","detail":"fixture"}' "$COMPUTER_TEST_STATUS" > "$2"
    break
  fi
  shift
done
cat >> "$COMPUTER_TEST_LOG"
`,
			} {
				if err := os.WriteFile(filepath.Join(root, file), []byte(code), 0700); err != nil {
					t.Fatal(err)
				}
			}
			source := t.TempDir()
			if err := adapter.WriteKeyValueManifest(source, strings.Join([]string{
				`api_version = "2.0"`, `name = "codex"`, `runtime = "computer"`, `surfaces = "shell"`,
				`computer_commands = "codex"`, `executable = "ctx-codex"`, `capabilities = "validate,doctor,run"`,
			}, "\n")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(source, "ctx-codex"), []byte("#!/bin/sh\nshift 2\nexec \"$EXT_ADAPTER_REAL_COMMAND\" \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			store := browserHost().Store()
			a, err := store.Install(source)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := resolveComputerAgent(t.Context(), agent); err == nil {
				t.Fatal("accepted untrusted agent")
			}
			if err := store.Trust(a); err != nil {
				t.Fatal(err)
			}
			if _, err := resolveComputerAgent(t.Context(), "codex"); err == nil {
				t.Fatal("substituted CUA Driver for missing Sky")
			}
			notice := `{"status":"awaiting-browser-action","browser":"chrome","source":"/fixture/staged","profile":"/fixture/profile","nextAction":"Load unpacked"}`
			installFakeAdapter(t, "chrome", chromeOperations, map[string]string{
				"extension.install": managementResponse("extension", "install", "awaiting-browser-action", notice),
			}, map[string]string{"extension.install": "browser management progress: " + notice + "\n"})
			executable := "/fixture/Google Chrome.app/Contents/MacOS/Google Chrome"
			args := []string{"install", "--browser", "chrome", "--browser-bin", executable, "--source", "/fixture/source", "--revision", "sha256:example"}
			if tc.provider == "agent-desktop" {
				t.Setenv("CYMONKEY_COMPUTER_AGENT", agent)
			} else {
				args = append(args, "--computer-agent", agent)
			}
			err = extensionCommand(args, io.Discard)
			if status == "completed" && err != nil || status == "needs-user" && (err == nil || !strings.Contains(err.Error(), status)) {
				t.Fatalf("outcome %s: %v", status, err)
			}
			data, err := os.ReadFile(os.Getenv("COMPUTER_TEST_LOG"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(data, []byte("--ephemeral")) != 1 || !bytes.Contains(data, []byte("mcp_servers.cymy-"+tc.provider+".command=")) || !bytes.Contains(data, []byte("/fixture/staged")) {
				t.Fatalf("wrong handoff: %s", data)
			}
			if !bytes.Contains(data, []byte("/fixture/profile")) || !bytes.Contains(data, []byte("chrome://version")) {
				t.Fatalf("missing Chrome profile verification in handoff: %s", data)
			}
			if !bytes.Contains(data, []byte(`"Executable":"`+executable+`"`)) {
				t.Fatalf("missing selected browser executable in handoff: %s", data)
			}
		})
	}
}

func TestCustomComputerProvider(t *testing.T) {
	t.Setenv("CYMONKEY_COMPUTER_PROVIDERS", `{"viewer-agent":["serve","--stdio"],"agent-desktop":["--headed","mcp"]}`)
	providers, err := computerProviderArgs()
	if err != nil || strings.Join(providers["viewer-agent"], " ") != "serve --stdio" || strings.Join(providers["agent-desktop"], " ") != "--headed mcp" || len(providers["cua-driver"]) != 1 {
		t.Fatalf("unexpected providers: %v, %v", providers, err)
	}
	for _, invalid := range []string{`{"../tool":[]}`, `{"codex-sky":[]}`, `{"tool":null}`, `[]`} {
		t.Setenv("CYMONKEY_COMPUTER_PROVIDERS", invalid)
		if _, err := computerProviderArgs(); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}

func TestComputerUseConfiguredRelay(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getenv("EXT_LEDGER_LIBRARY") == "" {
		t.Skip("requires POSIX fixture and ext Ledger")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "viewer-agent"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CYMONKEY_COMPUTER_PROVIDERS", `{"viewer-agent":["serve","single argument"]}`)
	var out bytes.Buffer
	if err := computerUseCommand([]string{"mcp", "--provider", "viewer-agent"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "serve\nsingle argument\n" {
		t.Fatal(out.String())
	}
}

func TestAutomaticComputerAgent(t *testing.T) {
	programs := []ledger.Program{{Name: "codex", Path: "/bin/codex"}, {Name: "local-desktop", Path: "/bin/local-desktop"}}
	if automaticComputerAgent(programs) != "codex+local-desktop" {
		t.Fatal("custom desktop not selected")
	}
	programs = append(programs, ledger.Program{Name: "codex-sky", Path: "/bin/sky"})
	if automaticComputerAgent(programs) != "codex" {
		t.Fatal("Sky not selected")
	}
	if automaticComputerAgent(programs[1:]) != "" {
		t.Fatal("missing agent executable")
	}
}
