package core

import (
	"strings"
	"testing"
)

func TestBuildWindowsPreLoginTaskXML(t *testing.T) {
	xml := BuildWindowsPreLoginTaskXML(`C:\Program Files\LocalMCP & Tools\localmcp.exe`, `E:\work\local-mcp-go`)
	required := []string{
		"<BootTrigger>",
		"<UserId>S-1-5-18</UserId>",
		"<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<RestartOnFailure>",
		"<Arguments>start --no-tray --no-open --resume</Arguments>",
		`C:\Program Files\LocalMCP &amp; Tools\localmcp.exe`,
		`<WorkingDirectory>E:\work\local-mcp-go</WorkingDirectory>`,
	}
	for _, want := range required {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected XML to contain %q, got:\n%s", want, xml)
		}
	}
}

func TestAutostartAndroidDoesNotFallBackToSystemd(t *testing.T) {
	t.Setenv("LOCALMCP_NATIVE_LIB_DIR", "/data/app/test/lib/arm64")
	st := AutostartStatus()
	if st["platform"] != "android" || st["path"] != "Android BootReceiver" {
		t.Fatalf("unexpected Android autostart status: %+v", st)
	}
	if _, err := InstallAutostartWithOptions(t.TempDir(), AutostartOptions{}); err == nil || !strings.Contains(err.Error(), "Android") {
		t.Fatalf("expected Android autostart guidance error, got %v", err)
	}
	if _, err := UninstallAutostart(); err == nil || !strings.Contains(err.Error(), "Android") {
		t.Fatalf("expected Android uninstall guidance error, got %v", err)
	}
}
