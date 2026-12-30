package core

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestToSpotlightQueryNoEverythingSyntax(t *testing.T) {
	spec := parseFilePatternSpec("main.go", nil, false, false)
	sq := spec.toSpotlightQuery()
	if strings.Contains(sq, "path:") {
		t.Fatalf("Spotlight query must never emit Windows Everything path: syntax, got %q", sq)
	}
	if sq != `kMDItemFSName == "*main.go*"cd` {
		t.Fatalf("unexpected single-term Spotlight query: %q", sq)
	}

	multi := parseFilePatternSpec("server plugin|admin page", nil, false, false)
	msq := multi.toSpotlightQuery()
	if !strings.Contains(msq, "&&") || !strings.Contains(msq, "||") || strings.Contains(msq, "path:") {
		t.Fatalf("unexpected multi-branch Spotlight query: %q", msq)
	}

	// Verify MaxDepth=0 SearchFiles works end-to-end in temp directory
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "spotlight_probe.go")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := SearchFiles(context.Background(), SearchOptions{
		RootDir:    dir,
		Query:      "spotlight_probe.go",
		MaxDepth:   0,
		FilterDirs: true,
	})
	if res.Count != 1 || res.Entries[0].Name != "spotlight_probe.go" {
		t.Fatalf("expected MaxDepth=0 search to find spotlight_probe.go, got count=%d entries=%+v", res.Count, res.Entries)
	}
}

func TestDetectMacAppBundleAndExpectedAssetNames(t *testing.T) {
	macAppExe := filepath.Join("/Applications", "LocalMCP.app", "Contents", "MacOS", "localmcp")
	gotBundle := detectMacAppBundlePath(macAppExe)
	wantBundle := filepath.Clean(filepath.Join("/Applications", "LocalMCP.app"))
	if gotBundle != wantBundle {
		t.Fatalf("detectMacAppBundlePath(%q) = %q, want %q", macAppExe, gotBundle, wantBundle)
	}
	if detectMacAppBundlePath("/usr/local/bin/localmcp") != "" {
		t.Fatalf("expected empty bundle path for standalone CLI binary")
	}

	macAppAssets := expectedAssetNamesForTarget("darwin", "arm64", macAppExe, false, false)
	if len(macAppAssets) == 0 || macAppAssets[0] != "localmcp-darwin-arm64.zip" {
		t.Fatalf("macOS .app bundle must prefer signed .zip asset to preserve code signature, got %v", macAppAssets)
	}

	macCLIAssets := expectedAssetNamesForTarget("darwin", "arm64", "/opt/homebrew/bin/localmcp", false, false)
	if len(macCLIAssets) == 0 || macCLIAssets[0] != "localmcp-darwin-arm64" {
		t.Fatalf("macOS standalone CLI must prefer raw binary asset, got %v", macCLIAssets)
	}

	appImgAssets := expectedAssetNamesForTarget("linux", "amd64", "/home/user/LocalMCP.AppImage", false, true)
	if len(appImgAssets) == 0 || appImgAssets[0] != "localmcp-linux-amd64.AppImage" {
		t.Fatalf("Linux AppImage runtime must prefer .AppImage asset, got %v", appImgAssets)
	}
}

func TestUpdaterExtractZipAndTarGzArchives(t *testing.T) {
	tmp := t.TempDir()

	// 1. Build a macOS .app .zip archive with valid 64-bit Mach-O magic (0xcf 0xfa 0xed 0xfe)
	zipPath := filepath.Join(tmp, "localmcp-darwin-arm64.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	hdr := &zip.FileHeader{Name: "LocalMCP.app/Contents/MacOS/localmcp", Method: zip.Deflate}
	hdr.SetMode(0o755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	machOBin := append([]byte{0xcf, 0xfa, 0xed, 0xfe}, make([]byte, 128)...)
	if _, err := w.Write(machOBin); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = zf.Close()

	extractDir := filepath.Join(tmp, "unzipped")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractZipArchive(context.Background(), zipPath, extractDir); err != nil {
		t.Fatalf("extractZipArchive failed: %v", err)
	}
	appDir, _ := locateExtractedMacPayload(extractDir)
	if !strings.HasSuffix(appDir, "LocalMCP.app") {
		t.Fatalf("expected LocalMCP.app payload, got %q", appDir)
	}
	if err := validateBinaryFileMagicForOS(filepath.Join(appDir, "Contents", "MacOS", "localmcp"), "darwin"); err != nil {
		t.Fatalf("validateBinaryFileMagicForOS(darwin) failed: %v", err)
	}

	// 2. Build a Linux .tar.gz archive with valid ELF magic (\x7fELF)
	tgzPath := filepath.Join(tmp, "localmcp-linux-amd64.tar.gz")
	tf, err := os.Create(tgzPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(tf)
	tw := tar.NewWriter(gw)
	elfBin := append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 128)...)
	if err := tw.WriteHeader(&tar.Header{
		Name:    "localmcp/localmcp",
		Mode:    0o755,
		Size:    int64(len(elfBin)),
		ModTime: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(elfBin); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gw.Close()
	_ = tf.Close()

	tarExtractDir := filepath.Join(tmp, "untarred")
	if err := os.MkdirAll(tarExtractDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outBin, err := extractTarGzBinary(tgzPath, tarExtractDir)
	if err != nil {
		t.Fatalf("extractTarGzBinary failed: %v", err)
	}
	if err := validateBinaryFileMagicForOS(outBin, "linux"); err != nil {
		t.Fatalf("validateBinaryFileMagicForOS(linux) failed: %v", err)
	}
}

type fakeFileInfo struct {
	name  string
	isDir bool
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 1024 }
func (f fakeFileInfo) Mode() os.FileMode  { return 0o755 }
func (f fakeFileInfo) ModTime() time.Time { return time.Now() }
func (f fakeFileInfo) IsDir() bool        { return f.isDir }
func (f fakeFileInfo) Sys() any           { return nil }

func TestFindGitBashDynamicFromGitPathAndSkipsWSL(t *testing.T) {
	wantBash := filepath.Join(`D:\DevTools\Git`, "bin", "bash.exe")
	got := findGitBashWith(
		func(bin string) (string, error) {
			switch bin {
			case "git.exe", "git":
				return filepath.Join(`D:\DevTools\Git`, "cmd", "git.exe"), nil
			case "bash.exe":
				return `C:\Windows\System32\bash.exe`, nil
			default:
				return "", errors.New("not found")
			}
		},
		func(string) string { return "" },
		func(p string) (os.FileInfo, error) {
			if filepath.Clean(p) == filepath.Clean(wantBash) {
				return fakeFileInfo{name: "bash.exe"}, nil
			}
			return nil, os.ErrNotExist
		},
	)
	if filepath.Clean(got) != filepath.Clean(wantBash) {
		t.Fatalf("findGitBashWith = %q, want %q", got, wantBash)
	}

	// Ensure WSL System32\bash.exe stub is rejected when Git Bash is absent
	gotNoGit := findGitBashWith(
		func(bin string) (string, error) {
			if bin == "bash.exe" {
				return `C:\Windows\System32\bash.exe`, nil
			}
			return "", errors.New("not found")
		},
		func(string) string { return "" },
		func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	)
	if gotNoGit != "" {
		t.Fatalf("expected WSL System32\\bash.exe stub to be skipped, got %q", gotNoGit)
	}
}

func TestBuildMacOSLoginAndPreLoginPlistIncludesHomebrewPath(t *testing.T) {
	loginPlist := BuildMacOSLoginPlist("/Applications/LocalMCP.app/Contents/MacOS/localmcp", "/Users/alice/.localmcp", "/Users/alice")
	for _, want := range []string{
		"<key>EnvironmentVariables</key>",
		"/opt/homebrew/bin",
		"/usr/local/bin",
		"/Users/alice/.local/bin",
		"<key>HOME</key><string>/Users/alice</string>",
	} {
		if !strings.Contains(loginPlist, want) {
			t.Fatalf("BuildMacOSLoginPlist missing %q:\n%s", want, loginPlist)
		}
	}

	prePlist := BuildMacOSPreLoginPlist("/usr/local/bin/localmcp", "/var/localmcp", "alice")
	for _, want := range []string{
		"<key>EnvironmentVariables</key>",
		"/opt/homebrew/bin",
		"/usr/local/bin",
	} {
		if !strings.Contains(prePlist, want) {
			t.Fatalf("BuildMacOSPreLoginPlist missing %q:\n%s", want, prePlist)
		}
	}
}
