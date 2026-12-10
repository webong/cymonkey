package main

import (
	"path/filepath"
	"runtime"

	"cymonkey/src/internal/orchestrator"
	"cymonkey/src/internal/targetconn"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/home"
)

// displayPolicy is the host's endpoint and credential policy, offered to display
// engine packages through the display.host contract.
type displayPolicy struct{}

func (displayPolicy) ValidateEndpoint(endpoint orchestrator.TargetEndpoint) error {
	return targetconn.Validate(endpoint)
}

func (displayPolicy) WorkerEnvironment(endpoint orchestrator.TargetEndpoint, environment []string) ([]string, error) {
	return targetconn.NodeEnvironment(endpoint, environment)
}

func (displayPolicy) Redact(message string, target orchestrator.EngineTarget) string {
	return targetconn.RedactString(message, target)
}

// displayLaunchEnvironment supplies the host-selected paths that the installed
// display engine needs inside Ext's scrubbed process environment.
func displayLaunchEnvironment() []string {
	var environment []string
	if runtime.GOOS == "darwin" {
		if extHome, err := filepath.Abs(home.Config()); err == nil {
			environment = append(environment, "EXT_HOME="+extHome)
		}
		environment = withPluginEngine(environment)
	}
	if worker, err := resolveBrowserWorker("browser"); err == nil {
		environment = append(environment, "CYMONKEY_WORKER="+worker)
	}
	return environment
}
