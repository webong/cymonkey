//go:build !windows

package display

import "errors"

func windowsRunningExecutable(int) (string, error) {
	return "", errors.New("Jangolova Ext window driver for Windows applications requires Windows")
}

func windowsRunningPIDs(string) ([]int, error) {
	return nil, errors.New("Jangolova Ext window driver for Windows applications requires Windows")
}
