package core

import "testing"

func TestNormalizeCrossPlatformPathForOS(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		goos string
		want string
	}{
		{
			name: "wsl mnt drive subdir",
			raw:  "/mnt/e/work/local-mcp-go",
			goos: "windows",
			want: `E:\work\local-mcp-go`,
		},
		{
			name: "wsl mnt drive root",
			raw:  "/mnt/c",
			goos: "windows",
			want: `C:\`,
		},
		{
			name: "wsl unc dollar forward slash",
			raw:  "//wsl$/Ubuntu/home/dev/repo",
			goos: "windows",
			want: `\\wsl.localhost\Ubuntu\home\dev\repo`,
		},
		{
			name: "wsl unc localhost backslash",
			raw:  `\\wsl.localhost\Ubuntu-24.04\home\dev\app\`,
			goos: "windows",
			want: `\\wsl.localhost\Ubuntu-24.04\home\dev\app`,
		},
		{
			name: "wsl unc wrapping windows mnt drive",
			raw:  `\\wsl.localhost\Ubuntu\mnt\d\projects\demo`,
			goos: "windows",
			want: `D:\projects\demo`,
		},
		{
			name: "windows verbatim unc prefix",
			raw:  `\\?\UNC\wsl.localhost\Ubuntu\home\u`,
			goos: "windows",
			want: `\\wsl.localhost\Ubuntu\home\u`,
		},
		{
			name: "linux leaves posix untouched",
			raw:  "/mnt/e/work/local-mcp-go",
			goos: "linux",
			want: "/mnt/e/work/local-mcp-go",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeCrossPlatformPathForOS(tc.raw, tc.goos)
			if got != tc.want {
				t.Fatalf("NormalizeCrossPlatformPathForOS(%q, %q) = %q, want %q", tc.raw, tc.goos, got, tc.want)
			}
		})
	}
}
