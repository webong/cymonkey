package display

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// windowsRunningExecutable names the executable of a process for Cymonkey's
// policy. Windows are still found and operated through the reviewed Ext guest.
func windowsRunningExecutable(pid int) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", fmt.Errorf("the selected Windows application has exited or can't be identified: %w", err)
	}
	defer windows.CloseHandle(process)
	path := make([]uint16, 32_768)
	length := uint32(len(path))
	if err := windows.QueryFullProcessImageName(process, 0, &path[0], &length); err != nil {
		return "", fmt.Errorf("identify the selected Windows application: %w", err)
	}
	return strings.ToLower(filepath.Base(windows.UTF16ToString(path[:length]))), nil
}

// windowsRunningPIDs returns the processes of an executable in this sign-in
// session, whose desktop is the only one the guest can see.
func windowsRunningPIDs(executable string) ([]int, error) {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return nil, err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	var pids []int
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		var owner uint32
		if strings.ToLower(windows.UTF16ToString(entry.ExeFile[:])) == executable &&
			windows.ProcessIdToSessionId(entry.ProcessID, &owner) == nil && owner == session {
			pids = append(pids, int(entry.ProcessID))
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	if len(pids) == 0 {
		return nil, errors.New("the approved Windows application is not running")
	}
	return pids, nil
}
