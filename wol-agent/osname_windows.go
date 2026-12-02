//go:build windows

package main

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// osDisplayName reports a concrete product name such as "Windows 11 23H2"
// instead of the bare "windows" that runtime.GOOS gives.
//
// Windows 11 keeps reporting ProductName "Windows 10 Pro" in the registry for
// compatibility, so the build number is what separates 10 from 11 (22000+).
// Server SKUs already carry their own product name and are left untouched.
func osDisplayName() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "windows"
	}
	defer k.Close()

	product, _, _ := k.GetStringValue("ProductName")
	build, _, _ := k.GetStringValue("CurrentBuildNumber")
	if build == "" {
		build, _, _ = k.GetStringValue("CurrentBuild")
	}
	display, _, _ := k.GetStringValue("DisplayVersion")

	n := 0
	fmt.Sscanf(build, "%d", &n)
	server := strings.Contains(product, "Server")

	name := product
	switch {
	case server || n < 10240:
		if name == "" {
			name = "Windows"
		}
	case n >= 22000:
		name = "Windows 11"
	default:
		name = "Windows 10"
	}
	if display != "" && !server {
		name += " " + display
	}
	return name
}