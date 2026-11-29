//go:build !windows

package main

// currentSessions is only meaningful on Windows; other platforms report none.
func currentSessions() ([]SessionInfo, bool, error) {
	return []SessionInfo{}, false, nil
}
