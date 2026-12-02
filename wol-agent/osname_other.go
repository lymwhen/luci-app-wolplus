//go:build !windows

package main

import (
	"runtime"
	"strings"

	"github.com/shirou/gopsutil/v4/host"
)

// osDisplayName reports e.g. "openwrt 23.05.3" or "ubuntu 22.04", falling back
// to runtime.GOOS when the platform cannot be read.
func osDisplayName() string {
	if info, err := host.Info(); err == nil && info.Platform != "" {
		name := strings.ToUpper(info.Platform[:1]) + info.Platform[1:]
		if info.PlatformVersion != "" {
			return name + " " + info.PlatformVersion
		}
		return name
	}
	return runtime.GOOS
}