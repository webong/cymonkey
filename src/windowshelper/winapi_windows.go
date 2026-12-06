//go:build windows

package main

import (
	"errors"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procEnumWindows                = user32.NewProc("EnumWindows")
	procIsWindowVisible            = user32.NewProc("IsWindowVisible")
	procGetWindowTextLengthW       = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW             = user32.NewProc("GetWindowTextW")
	procGetWindowThreadProcessID   = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect              = user32.NewProc("GetWindowRect")
	procSetForegroundWindow        = user32.NewProc("SetForegroundWindow")
	procSetThreadDPI               = user32.NewProc("SetThreadDpiAwarenessContext")
	procGetForegroundWindow        = user32.NewProc("GetForegroundWindow")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
)

var errUnavailable = errors.New("native desktop operation unavailable")

const (
	processQueryLimitedInformation = 0x1000
)

type rect struct{ Left, Top, Right, Bottom int32 }

func (r rect) width() int  { return int(r.Right - r.Left) }
func (r rect) height() int { return int(r.Bottom - r.Top) }

type nativeWindow struct {
	hwnd              uintptr
	pid               uint32
	thread            uintptr
	startID           string
	executable, title string
	bounds            rect
}

func enumerateWindows(config helperConfig) ([]nativeWindow, error) {
	// Ext uses physical, per-monitor-v2 bounds for its WindowReference.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, _ := procSetThreadDPI.Call(^uintptr(3))
	if previous == 0 {
		return nil, errUnavailable
	}
	defer procSetThreadDPI.Call(previous)
	var values []nativeWindow
	callback := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
		title := windowText(hwnd)
		if strings.TrimSpace(title) == "" {
			return 1
		}
		var pid uint32
		thread, _, _ := procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 || thread == 0 {
			return 1
		}
		executable, startID, err := processIdentity(pid)
		if err != nil || !config.allowsExecutable(executable) {
			return 1
		}
		var bounds rect
		if result, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&bounds))); result == 0 || bounds.width() <= 0 || bounds.height() <= 0 {
			return 1
		}
		values = append(values, nativeWindow{hwnd: hwnd, pid: pid, thread: thread, startID: startID, executable: executable, title: title, bounds: bounds})
		return 1
	})
	if result, _, _ := procEnumWindows.Call(callback, 0); result == 0 {
		return nil, errUnavailable
	}
	return values, nil
}

func processIdentity(pid uint32) (string, string, error) {
	handle, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		return "", "", errUnavailable
	}
	defer procCloseHandle.Call(handle)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.Handle(handle), &created, &exited, &kernel, &user); err != nil {
		return "", "", err
	}
	buffer := make([]uint16, 32768)
	length := uint32(len(buffer))
	result, _, _ := procQueryFullProcessImageNameW.Call(handle, 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&length)))
	if result == 0 {
		return "", "", errUnavailable
	}
	start := uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
	return strings.ToLower(filepath.Base(syscall.UTF16ToString(buffer[:length]))), strconv.FormatUint(start, 10), nil
}

func windowText(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if length == 0 {
		return ""
	}
	buffer := make([]uint16, int(length)+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return syscall.UTF16ToString(buffer)
}

func (w nativeWindow) appSurface() windowsSurface {
	return windowsSurface{ID: w.target().surfaceID("windows-app:", w.thread), Domain: "viewer", Runtime: "windows-app", Kind: "window", Label: w.title, Properties: map[string]any{"processId": w.pid, "executable": w.executable, "bounds": w.target().Bounds}}
}
func (w nativeWindow) viewerSurface() windowsSurface {
	return windowsSurface{ID: w.target().surfaceID("windows-viewer:", w.thread), Domain: "viewer", Runtime: "windows-viewer", Kind: "viewport", Label: w.title, Properties: map[string]any{"processId": w.pid, "executable": w.executable, "bounds": windowBounds{Width: w.bounds.width(), Height: w.bounds.height()}}}
}
func (w nativeWindow) viewerDescription() map[string]any {
	focus, _, _ := procGetForegroundWindow.Call()
	return map[string]any{"surfaceId": w.viewerSurface().ID, "width": w.bounds.width(), "height": w.bounds.height(), "coordinateSpace": "window-local", "focused": focus == w.hwnd}
}
func (w nativeWindow) target() windowTarget {
	return windowTarget{Handle: uint64(w.hwnd), PID: w.pid, StartID: w.startID,
		Bounds: windowBounds{X: int(w.bounds.Left), Y: int(w.bounds.Top), Width: w.bounds.width(), Height: w.bounds.height()}}
}

func resolveWindow(config helperConfig, prefix, surfaceID string) (nativeWindow, error) {
	if !strings.HasPrefix(surfaceID, prefix) {
		return nativeWindow{}, errors.New("surface belongs to another runtime")
	}
	windows, err := enumerateWindows(config)
	if err != nil {
		return nativeWindow{}, err
	}
	for _, window := range windows {
		if window.target().surfaceID(prefix, window.thread) == surfaceID {
			return window, nil
		}
	}
	return nativeWindow{}, errors.New("desktop window reference is unavailable or stale")
}

func (w nativeWindow) activate() error {
	if result, _, _ := procSetForegroundWindow.Call(w.hwnd); result == 0 {
		return errUnavailable
	}
	return nil
}
