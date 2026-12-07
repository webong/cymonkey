// Package run is the host side of a command service: it forwards a command to
// the installed package that serves a contract, prints the log lines that
// stream back while it runs, and writes what the command returned.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	native "github.com/webong/ext/pkg/ext-go/cengine/plugin"
	plugin "github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/process"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/store"
	"jangolova/commandkit"
)

// Timeout bounds one command. Model installs download large files and a serve
// loop runs until it is stopped, so the bound is long; canceling the context
// ends a command at any time.
const Timeout = 7 * 24 * time.Hour

// Policy admits the one operation a command service serves.
func Policy(_ context.Context, request plugin.Request) error {
	if request.Operation != commandkit.Operation {
		return fmt.Errorf("command service operation %q is not allowed", request.Operation)
	}
	return nil
}

// Command runs a command in the package. The package starts with ext's scrubbed
// environment plus env, so a command sees only the variables the host chose to
// give it. Canceling ctx stops the command and is not reported as a failure.
func Command(ctx context.Context, installed store.Installed, contract string, args []string, stdin []byte, env []string, stdout, stderr io.Writer) error {
	executable, err := installed.Executable()
	if err != nil {
		return err
	}
	// The command runs where the user ran it, so a relative path in its
	// arguments means what the user expects, not a path in the package.
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	engine, err := native.Default()
	if err != nil {
		return err
	}
	// Long-running command services can own a listener. Retain the Ext process
	// transport so Command waits for the child to be reaped even when the native
	// session's cancellation and drain are racing.
	var child atomic.Pointer[process.Process]
	defer func() {
		if running := child.Load(); running != nil {
			_ = running.Close() // Close waits for this exact child to exit.
		}
	}()
	session, err := engine.Open(ctx, installed.Manifest.Descriptor, plugin.Options{
		Verify: func(context.Context, plugin.Descriptor) error { return installed.Verify() },
		Connect: func(ctx context.Context, _ plugin.Descriptor) (plugin.Backend, error) {
			running, err := process.Start(ctx, process.Command{Path: executable, Dir: dir, Env: env})
			if err != nil {
				return nil, err
			}
			child.Store(running)
			return running, nil
		},
		Authorize: Policy,
		Timeout:   Timeout,
	})
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := session.Close(closeCtx); err != nil {
			_ = session.Abort() // Best-effort native cleanup; the child is reaped separately.
		}
	}()
	ref, operation, err := session.Descriptor().ResolveMethod(contract + "." + commandkit.Operation)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(commandkit.Request{Args: args, Stdin: stdin})
	if err != nil {
		return err
	}
	var result commandkit.Result
	response, err := session.CallProgress(ctx, ref, operation, payload, LogPrinter(stderr))
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return fmt.Errorf("decode command result: %w", err)
	}
	if _, err := stdout.Write(result.Stdout); err != nil {
		return err
	}
	if _, err := stderr.Write(result.Stderr); err != nil {
		return err
	}
	if result.Truncated {
		fmt.Fprintln(stderr, "command output was truncated")
	}
	if result.Error != "" {
		return errors.New(result.Error)
	}
	return nil
}

// Exec runs the package's verified executable as a child with the process's own
// input and output, for commands that speak a stdio protocol of their own (an MCP
// server, a live event stream) and cannot be a single call. It gets the same
// scrubbed environment as a call.
func Exec(ctx context.Context, installed store.Installed, args []string, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := installed.Verify(); err != nil {
		return err
	}
	executable, err := installed.Executable()
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, executable, args...)
	if dir, err := os.Getwd(); err == nil {
		command.Dir = dir
	}
	command.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
	if err := command.Run(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// LogPrinter prints a command's streamed log lines as they arrive. A line the
// rate limit dropped is reported as a count, so a gap is never silent.
func LogPrinter(stderr io.Writer) func(plugin.Progress) {
	return func(event plugin.Progress) {
		if event.Dropped > 0 {
			fmt.Fprintf(stderr, "[%d log lines were dropped]\n", event.Dropped)
		}
		if event.Kind == "log" && (event.Text != "" || event.Dropped == 0) {
			fmt.Fprintln(stderr, event.Text)
		}
	}
}
