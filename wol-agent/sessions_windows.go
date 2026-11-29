//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modWtsapi32                       = syscall.NewLazyDLL("wtsapi32.dll")
	procWTSEnumerateSessionsW         = modWtsapi32.NewProc("WTSEnumerateSessionsW")
	procWTSQuerySessionInformationW   = modWtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory                 = modWtsapi32.NewProc("WTSFreeMemory")
)

const wtsUserName = 5 // WTSUserName (WTS_CLASS_TYPE)

type wtsSessionInfoW struct {
	SessionId      uint32
	_              uint32 // amd64 alignment padding
	WinStationName *uint16
	State          uint32
}

var wtsStateNames = map[uint32]string{
	0: "Active", 1: "Connected", 2: "ConnectQuery", 3: "Shadow",
	4: "Disconnected", 5: "Idle", 6: "Listen", 7: "Reset",
	8: "Down", 9: "Init",
}

func wtsQuerySessionUser(sessionID uint32) string {
	var pBuf uintptr
	var bytesReturned uint32
	r1, _, _ := procWTSQuerySessionInformationW.Call(
		0, uintptr(sessionID), uintptr(wtsUserName),
		uintptr(unsafe.Pointer(&pBuf)), uintptr(unsafe.Pointer(&bytesReturned)))
	if r1 == 0 || pBuf == 0 {
		return ""
	}
	defer procWTSFreeMemory.Call(pBuf)
	return windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&pBuf)))
}

// currentSessions enumerates terminal sessions via WTS APIs (locale-proof,
// unlike parsing qwinsta output).
func currentSessions() ([]SessionInfo, bool, error) {
	var pBuf uintptr
	var count uint32
	r1, _, err := procWTSEnumerateSessionsW.Call(
		0, 0, 1,
		uintptr(unsafe.Pointer(&pBuf)), uintptr(unsafe.Pointer(&count)))
	if r1 == 0 {
		return nil, false, fmt.Errorf("WTSEnumerateSessions failed: %v", err)
	}
	defer procWTSFreeMemory.Call(pBuf)

	items := unsafe.Slice((*wtsSessionInfoW)(unsafe.Pointer(pBuf)), count)
	sessions := make([]SessionInfo, 0, count)
	hasInteractive := false
	for i := range items {
		item := &items[i]
		name := windows.UTF16PtrToString(item.WinStationName)
		state, ok := wtsStateNames[item.State]
		if !ok {
			state = fmt.Sprintf("State%d", item.State)
		}
		user := ""
		if item.State != 8 { // not Down
			user = wtsQuerySessionUser(item.SessionId)
		}
		sessions = append(sessions, SessionInfo{
			ID: int(item.SessionId), Name: name, User: user, State: state,
		})
		if user != "" {
			switch item.State {
			case 0, 1, 4: // Active / Connected / Disconnected
				hasInteractive = true
			}
		}
	}
	return sessions, hasInteractive, nil
}



