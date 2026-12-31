package run

import (
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/webong/ext/pkg/ext-go/engine/plugin/transport/jsonline"
)

// child is a command service's process and the JSON-line client bound to it.
// The engine can start a package itself, but when a call is canceled in flight
// its session close can return before the process is reaped. A command service
// may own a listener, so Command starts the process here and waits for it.
type child struct {
	*jsonline.Client
	pipes *childPipes
}

type childPipes struct {
	io.ReadCloser
	stdin   io.WriteCloser
	command *exec.Cmd
	once    sync.Once
}

// startChild starts the executable with ext's scrubbed environment plus env.
func startChild(executable, dir string, env []string) (*child, error) {
	command := exec.Command(executable)
	command.Dir = dir
	command.Env = []string{"PATH=" + os.Getenv("PATH")}
	if runtime.GOOS == "windows" {
		command.Env = append(command.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	command.Env = append(command.Env, env...)
	command.WaitDelay = 2 * time.Second
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	pipes := &childPipes{ReadCloser: stdout, stdin: stdin, command: command}
	return &child{Client: jsonline.NewClient(pipes), pipes: pipes}, nil
}

func (p *childPipes) Write(data []byte) (int, error) { return p.stdin.Write(data) }

// Close kills the process and returns once it has been reaped.
func (p *childPipes) Close() error {
	p.once.Do(func() {
		_ = p.command.Process.Kill()
		_ = p.stdin.Close()
		_ = p.ReadCloser.Close()
		_ = p.command.Wait()
	})
	return nil
}
