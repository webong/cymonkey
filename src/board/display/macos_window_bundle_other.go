//go:build !darwin

package display

import "errors"

func macOSRunningBundleID(int) (string, error) {
	return "", errors.New("Jangolova Ext window driver requires macOS")
}

func macOSRunningBundlePID(string) (int, error) {
	return 0, errors.New("Jangolova Ext window driver requires macOS")
}
