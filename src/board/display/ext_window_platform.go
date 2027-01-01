package display

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	contract "jangolova/displaykit/contract"
)

// extWindowPlatform is what differs between the systems whose windows Board
// operates through an installed Ext package.
type extWindowPlatform struct {
	name             string // for messages
	goos             string
	backend          BackendName
	targetKind       string
	targetCapability string
	runtime          string
	viewerRuntime    string
	driver           contract.Driver
	packageID        string
	checkPackage     func(store.Installed) error

	// An application is a bundle ID on macOS and an executable's name on Windows.
	app           string
	validApp      func(string) bool
	discoveredApp func(NativeWindowDiscoveryOptions) string
	allowedApps   func(PolicyLimits) []string
	runningApp    func(pid int) (string, error)
	// runningPIDs finds the processes of an application whose windows to list.
	runningPIDs func(app string) ([]int, error)

	// inputs are the actions a window takes and the Ext input kind of each.
	inputs []extWindowInput
	// frontOnly is set where a window's input is "denied" only while another
	// window is in front, so the action stays on offer.
	frontOnly bool
	activates bool
	refused   map[string]string
}

type extWindowInput struct {
	action   string
	kind     string
	required []string
}

var macOSExtWindow = &extWindowPlatform{
	name: "macOS", goos: "darwin", backend: BackendMacOSExtWindow,
	targetKind: "macos-application", targetCapability: "target.macos-ext-window",
	runtime: "macos-app", viewerRuntime: "macos-viewer", driver: "macos-viewer",
	packageID: "window_darwin", checkPackage: checkWindowDarwin,
	app: "application bundle", validApp: macOSBundleIDPattern.MatchString,
	discoveredApp: func(request NativeWindowDiscoveryOptions) string { return request.BundleID },
	allowedApps:   func(policy PolicyLimits) []string { return policy.AllowedBundleIDs },
	runningApp:    macOSRunningBundleID,
	runningPIDs: func(bundleID string) ([]int, error) {
		pid, err := macOSRunningBundlePID(bundleID)
		return []int{pid}, err
	},
	inputs: []extWindowInput{
		{"pointer.click", "pointer-click", nil}, {"pointer.drag", "pointer-drag", nil}, {"pointer.scroll", "pointer-scroll", nil},
	},
	refused: map[string]string{
		"pointer.move":   "macOS can deliver standalone pointer moves to more than one window",
		"keyboard.type":  "macOS cannot guarantee keyboard delivery to the selected window",
		"keyboard.press": "macOS cannot guarantee keyboard delivery to the selected window",
	},
}

var windowsExtWindow = &extWindowPlatform{
	name: "Windows", goos: "windows", backend: BackendWindowsExtWindow,
	targetKind: "windows-application", targetCapability: "target.windows-ext-window",
	runtime: "windows-app", viewerRuntime: "windows-viewer", driver: "windows-viewer",
	packageID: "system.surface.windows", checkPackage: checkWindowsSurface,
	app: "executable", validApp: windowsExecutablePattern.MatchString,
	discoveredApp: func(request NativeWindowDiscoveryOptions) string { return request.Executable },
	allowedApps:   func(policy PolicyLimits) []string { return policy.AllowedExecutableNames },
	runningApp:    windowsRunningExecutable,
	runningPIDs:   windowsRunningPIDs,
	inputs: []extWindowInput{
		{"pointer.click", "pointer-click", []string{"x", "y"}}, {"pointer.drag", "pointer-drag", []string{"startX", "startY", "endX", "endY"}},
		{"pointer.scroll", "pointer-scroll", []string{"x", "y", "deltaY"}}, {"pointer.move", "pointer-move", []string{"x", "y"}},
		{"keyboard.type", "keyboard-text", []string{"text"}}, {"keyboard.press", "keyboard-key", []string{"key"}},
	},
	frontOnly: true, activates: true,
}

var extWindowPlatforms = []*extWindowPlatform{macOSExtWindow, windowsExtWindow}

var windowsExecutablePattern = regexp.MustCompile(`^[^\\/:*?"<>|\x00-\x1f]{1,251}\.exe$`)

func extWindowPlatformFor(driver string) *extWindowPlatform {
	index := slices.IndexFunc(extWindowPlatforms, func(p *extWindowPlatform) bool { return string(p.backend) == driver })
	if index < 0 {
		return nil
	}
	return extWindowPlatforms[index]
}

func (p *extWindowPlatform) surfacePrefix() string { return p.viewerRuntime + ":" }

func (p *extWindowPlatform) input(action string) (extWindowInput, bool) {
	index := slices.IndexFunc(p.inputs, func(input extWindowInput) bool { return input.action == action })
	if index < 0 {
		return extWindowInput{}, false
	}
	return p.inputs[index], true
}

func (p *extWindowPlatform) drivers() []contract.Driver {
	if p == macOSExtWindow {
		return []contract.Driver{p.driver, contract.DriverMacOSAccessibility}
	}
	return []contract.Driver{p.driver}
}

// takes reports whether the window takes the input now or once it is in front.
func (p *extWindowPlatform) takes(features extWindowFeatures, input extWindowInput) bool {
	status := features.Pointer
	if strings.HasPrefix(input.kind, "keyboard-") {
		status = features.Keyboard
	}
	if status != "available" && !(p.frontOnly && status == "denied") {
		return false
	}
	return len(features.InputKinds) == 0 && !p.frontOnly || slices.Contains(features.InputKinds, input.kind)
}

func (p *extWindowPlatform) checkApp(pid int, allowed []string) error {
	if len(allowed) == 0 {
		return fmt.Errorf("Jangolova Ext window driver requires an allowed %s %s", p.name, p.app)
	}
	app, err := p.runningApp(pid)
	if err != nil {
		return err
	}
	if !slices.Contains(allowed, app) {
		return fmt.Errorf("Jangolova policy denied the selected %s %s", p.name, p.app)
	}
	return nil
}
