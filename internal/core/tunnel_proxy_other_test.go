//go:build !windows

package core

import "testing"

func TestParseLinuxAndDarwinProxyHelpers(t *testing.T) {
	scutilRaw := `<dictionary> {
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}`
	info := parseDarwinScutilProxy(scutilRaw)
	if info.HTTPProxy != "http://127.0.0.1:7890" || info.AllProxy != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected parsed scutil proxy: %+v", info)
	}
	if got := cleanGSettingsString("'manual'\n"); got != "manual" {
		t.Fatalf("cleanGSettingsString = %q, want manual", got)
	}
	if got := cleanGSettingsString("uint32 7890\n"); got != "7890" {
		t.Fatalf("cleanGSettingsString uint32 = %q, want 7890", got)
	}
	if got := normalizeKDEProxyEntry("http://127.0.0.1 7890", "http"); got != "http://127.0.0.1:7890" {
		t.Fatalf("normalizeKDEProxyEntry = %q, want http://127.0.0.1:7890", got)
	}
}
