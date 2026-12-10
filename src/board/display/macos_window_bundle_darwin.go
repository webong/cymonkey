package display

import (
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var appKitClasses = sync.OnceValues(func() (objc.Class, error) {
	const appKit = "/System/Library/Frameworks/AppKit.framework/AppKit"
	if _, err := purego.Dlopen(appKit, purego.RTLD_LAZY|purego.RTLD_LOCAL); err != nil {
		return 0, fmt.Errorf("load AppKit for Jangolova window approval: %w", err)
	}
	class := objc.GetClass("NSRunningApplication")
	if class == 0 {
		return 0, errors.New("AppKit cannot identify the running macOS application")
	}
	return class, nil
})

// macOSRunningBundleID verifies the application's bundle for Cymonkey's policy.
// All window discovery and operations still go through the reviewed Ext guest.
func macOSRunningBundleID(pid int) (string, error) {
	class, err := appKitClasses()
	if err != nil {
		return "", err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	app := objc.ID(class).Send(objc.RegisterName("runningApplicationWithProcessIdentifier:"), int32(pid))
	if app == 0 || objc.Send[bool](app, objc.RegisterName("isTerminated")) {
		return "", errors.New("the selected macOS application has exited")
	}
	value := app.Send(objc.RegisterName("bundleIdentifier"))
	if value != 0 {
		if identifier := objc.Send[string](value, objc.RegisterName("UTF8String")); identifier != "" {
			return identifier, nil
		}
	}
	return "", errors.New("the selected macOS application has no bundle identifier")
}

func macOSRunningBundlePID(bundleID string) (int, error) {
	class, err := appKitClasses()
	if err != nil {
		return 0, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	identifier := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), bundleID)
	apps := objc.ID(class).Send(objc.RegisterName("runningApplicationsWithBundleIdentifier:"), identifier)
	count := objc.Send[uint](apps, objc.RegisterName("count"))
	pid := 0
	for index := uint(0); index < count; index++ {
		app := apps.Send(objc.RegisterName("objectAtIndex:"), index)
		if objc.Send[bool](app, objc.RegisterName("isTerminated")) {
			continue
		}
		process := int(objc.Send[int32](app, objc.RegisterName("processIdentifier")))
		if process <= 0 {
			continue
		}
		if pid != 0 {
			return 0, errors.New("multiple instances of the approved macOS app are running. Specify its process ID")
		}
		pid = process
	}
	if pid == 0 {
		return 0, errors.New("the approved macOS application is not running")
	}
	return pid, nil
}
