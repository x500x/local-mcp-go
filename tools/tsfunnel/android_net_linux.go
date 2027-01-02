//go:build android || linux

package main

import (
	"errors"
	"os"
	"runtime"

	_ "tailscale.com/feature/androidbin"
	"tailscale.com/net/netmon"
)

func onAndroidRuntime() bool {
	if runtime.GOOS == "android" {
		return true
	}
	if os.Getenv("ANDROID_ROOT") != "" || os.Getenv("ANDROID_DATA") != "" {
		return true
	}
	_, err := os.Stat("/dev/__properties__")
	return err == nil || errors.Is(err, os.ErrPermission)
}

func configureAndroidNetmon() {
	if !onAndroidRuntime() {
		return
	}
	// Accept both upstream (LOCALMCP_ANDROID_INTERFACES_JSON / DEFAULT_ROUTE_IF / DEFAULT_GATEWAY)
	// and legacy local-mcp-go (LOCALMCP_ANDROID_INTERFACES / DEFAULT_IFACE / DEFAULT_GW) env names.
	rawIfaces := firstNonEmptyEnv("LOCALMCP_ANDROID_INTERFACES_JSON", "LOCALMCP_ANDROID_INTERFACES")
	defaultIf := firstNonEmptyEnv("LOCALMCP_ANDROID_DEFAULT_ROUTE_IF", "LOCALMCP_ANDROID_DEFAULT_IFACE")
	defaultGW := firstNonEmptyEnv("LOCALMCP_ANDROID_DEFAULT_GATEWAY", "LOCALMCP_ANDROID_DEFAULT_GW")

	updateAndroidDefaultRoute(defaultIf, defaultGW)

	// RegisterInterfaceGetter completely bypasses Go stdlib net.Interfaces()
	// (NETLINK_ROUTE), which Android API 30+ SELinux denies for app UIDs.
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		ifaces, inferredIf := selectAndroidInterfaces(rawIfaces, probeOutboundIP)
		if inferredIf == "android" {
			updateAndroidDefaultRoute("android", "")
		} else if inferredIf != "" && defaultIf == "" {
			updateAndroidDefaultRoute(inferredIf, "")
		}
		return ifaces, nil
	})
}
