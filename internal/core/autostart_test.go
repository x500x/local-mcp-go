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
