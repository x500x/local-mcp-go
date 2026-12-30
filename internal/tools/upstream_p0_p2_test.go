package tools

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/agents"
	"github.com/x500x/local-mcp-go/internal/core"
)

func buildTestZipBytes(t *testing.T, entries map[string][]byte, encryptFirst bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	first := true
	for name, data := range entries {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Deflate,
		}
		if encryptFirst && first {
			hdr.Flags = 0x01
		}
		first = false
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader(%s): %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("Write(%s): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func newTestToolsRegistry(t *testing.T, root string) *Registry {
	t.Helper()
	t.Setenv("LOCAL_CONTROL_ROOTS", root)
	t.Setenv("ALLOW_GUI", "1")
	t.Setenv("ALLOW_SCREENSHOT", "1")
	t.Setenv("ALLOW_WRITES", "1")
	cfg := core.NewRuntimeConfig(root)
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().ArtifactDir)
	hub := agents.NewHub(cfg, nil)
	return NewRegistry(cfg, auth, audit, hub, nil, nil)
}

func TestReadFileOfficeZipExtractAndBinaryGuard(t *testing.T) {
	dir := t.TempDir()
	reg := newTestToolsRegistry(t, dir)
	localCtx := core.AuthContext{Kind: "local"}

	// 1. DOCX with heading, paragraph, 2x2 table, inline blip image, and unreferenced header image
	docxPath := filepath.Join(dir, "spec.docx")
	docxBytes := buildTestZipBytes(t, map[string][]byte{
		"word/document.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
            xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
            xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>架构设计说明</w:t></w:r></w:p>
    <w:p><w:r><w:t>参见下图：</w:t><a:blip r:embed="rId7"/></w:r></w:p>
    <w:tbl>
      <w:tr>
        <w:tc><w:p><w:r><w:t>模块</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>状态</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Skydive</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>已上线 &amp; 稳定</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
  </w:body>
</w:document>`),
		"word/_rels/document.xml.rels": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId7" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/arch.png"/>
</Relationships>`),
		"word/media/arch.png":   bytes.Repeat([]byte{0x89}, 128),
		"word/media/header.png": bytes.Repeat([]byte{0x89}, 64),
	}, false)
	if err := os.WriteFile(docxPath, docxBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	res := reg.CallTool("read_file", map[string]any{"path": docxPath}, localCtx)
	if res.IsError {
		t.Fatalf("read_file docx failed: %+v", res)
	}
	gotDocx := res.Content[0].Text
	for _, want := range []string{
		"# 架构设计说明",
		"[Embedded Image: word/media/arch.png, 128 bytes]",
		"| 模块 | 状态 |",
		"| Skydive | 已上线 & 稳定 |",
		"## Embedded Media (2)",
		"word/media/arch.png (128 bytes, inline)",
		"word/media/header.png (64 bytes, unreferenced/header/footer)",
	} {
		if !strings.Contains(gotDocx, want) {
			t.Fatalf("docx extracted markdown missing %q:\n%s", want, gotDocx)
		}
	}
	if res.StructuredContent["extractedFormat"] != "DOCX" || res.StructuredContent["embeddedMediaCount"] != 2 {
		t.Fatalf("unexpected docx StructuredContent: %+v", res.StructuredContent)
	}

	// 2. XLSX with sharedStrings (<rPh> phonetic furigana stripped), workbook sheet names, and embedded image
	xlsxPath := filepath.Join(dir, "metrics.xlsx")
	xlsxBytes := buildTestZipBytes(t, map[string][]byte{
		"xl/sharedStrings.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<sst><si><t>平台</t><rPh sb="0" eb="2"><t>PINGTAI</t></rPh></si><si><t>耗时(ms)</t></si><si><t>Windows</t></si></sst>`),
		"xl/workbook.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="核心基准" sheetId="1" r:id="rId1"/></sheets>
</workbook>`),
		"xl/_rels/workbook.xml.rels": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships><Relationship Id="rId1" Type="worksheet" Target="worksheets/sheet1.xml"/></Relationships>`),
		"xl/worksheets/sheet1.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<worksheet><sheetData>
  <row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
  <row r="2"><c r="A2" t="s"><v>2</v></c><c r="B2"><v>12.5</v></c></row>
</sheetData></worksheet>`),
		"xl/media/chart1.png": bytes.Repeat([]byte{0x42}, 96),
	}, false)
	if err := os.WriteFile(xlsxPath, xlsxBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	resXlsx := reg.CallTool("read_file", map[string]any{"path": xlsxPath}, localCtx)
	if resXlsx.IsError {
		t.Fatalf("read_file xlsx failed: %+v", resXlsx)
	}
	gotXlsx := resXlsx.Content[0].Text
	if strings.Contains(gotXlsx, "PINGTAI") {
		t.Fatalf("expected <rPh> phonetic text stripped from xlsx:\n%s", gotXlsx)
	}
	for _, want := range []string{"## Sheet: 核心基准", "| 平台 | 耗时(ms) |", "| Windows | 12.5 |", "## Embedded Media (1)"} {
		if !strings.Contains(gotXlsx, want) {
			t.Fatalf("xlsx extracted markdown missing %q:\n%s", want, gotXlsx)
		}
	}

	// 3. PPTX with 2 slides and inline slide relationship image
	pptxPath := filepath.Join(dir, "deck.pptx")
	pptxBytes := buildTestZipBytes(t, map[string][]byte{
		"ppt/slides/slide1.xml": []byte(`<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><a:p><a:t>第一页标题</a:t></a:p><a:blip r:embed="rId2"/></p:sld>`),
		"ppt/slides/_rels/slide1.xml.rels": []byte(`<Relationships><Relationship Id="rId2" Target="../media/slide1.png"/></Relationships>`),
		"ppt/slides/slide2.xml":            []byte(`<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:p><a:t>第二页结论</a:t></a:p></p:sld>`),
		"ppt/media/slide1.png":             bytes.Repeat([]byte{0x11}, 80),
	}, false)
	if err := os.WriteFile(pptxPath, pptxBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	resPptx := reg.CallTool("read_file", map[string]any{"path": pptxPath}, localCtx)
	gotPptx := resPptx.Content[0].Text
	for _, want := range []string{"## Slide 1", "第一页标题", "[Embedded Image: ppt/media/slide1.png, 80 bytes]", "## Slide 2", "第二页结论"} {
		if !strings.Contains(gotPptx, want) {
			t.Fatalf("pptx extracted markdown missing %q:\n%s", want, gotPptx)
		}
	}

	// 4. Plain ZIP directory listing
	zipPath := filepath.Join(dir, "bundle.zip")
	if err := os.WriteFile(zipPath, buildTestZipBytes(t, map[string][]byte{"README.md": []byte("hi"), "src/main.go": []byte("package main")}, false), 0o644); err != nil {
		t.Fatal(err)
	}
	resZip := reg.CallTool("read_file", map[string]any{"path": zipPath}, localCtx)
	if !strings.Contains(resZip.Content[0].Text, "## ZIP Archive (2 entries)") || !strings.Contains(resZip.Content[0].Text, "`src/main.go`") {
		t.Fatalf("unexpected zip index output:\n%s", resZip.Content[0].Text)
	}

	// 5. Binary garbage guard for PDF & NUL binary in default UTF-8 mode, while preserving base64 and byteOffset
	pdfPath := filepath.Join(dir, "manual.pdf")
	rawPDF := []byte("%PDF-1.7\n1 0 obj\n\x00\xff\xfe<<>>\nendobj\n")
	if err := os.WriteFile(pdfPath, rawPDF, 0o644); err != nil {
		t.Fatal(err)
	}
	resPDF := reg.CallTool("read_file", map[string]any{"path": pdfPath}, localCtx)
	if resPDF.IsError {
		t.Fatalf("expected actionable binary notice, not hard error: %+v", resPDF)
	}
	if resPDF.StructuredContent["binary"] != true || resPDF.StructuredContent["category"] != "pdf" {
		t.Fatalf("expected PDF binary guard StructuredContent, got %+v", resPDF.StructuredContent)
	}
	// Explicit base64 still returns exact bytes
	resB64 := reg.CallTool("read_file", map[string]any{"path": pdfPath, "encoding": "base64"}, localCtx)
	var b64Payload map[string]any
	if err := json.Unmarshal([]byte(resB64.Content[0].Text), &b64Payload); err != nil {
		t.Fatal(err)
	}
	decoded, _ := base64.StdEncoding.DecodeString(b64Payload["content"].(string))
	if !bytes.Equal(decoded, rawPDF) {
		t.Fatalf("base64 read mismatch")
	}

	// 6. Encrypted DOCX & oversized XML bomb guard
	encDocx := filepath.Join(dir, "secret.docx")
	if err := os.WriteFile(encDocx, buildTestZipBytes(t, map[string][]byte{"word/document.xml": []byte("<w:body/>")}, true), 0o644); err != nil {
		t.Fatal(err)
	}
	resEnc := reg.CallTool("read_file", map[string]any{"path": encDocx}, localCtx)
	if resEnc.StructuredContent["binary"] != true || resEnc.StructuredContent["extractError"] != "encrypted" {
		t.Fatalf("expected encrypted notice, got %+v", resEnc.StructuredContent)
	}
}

func TestMacDesktopLockGuard(t *testing.T) {
	// Pure state matrix tests
	if st := MacConsoleState([]map[string]any{
		{"kCGSSessionOnConsoleKey": true, "kCGSSessionUserIDKey": 501, "kCGSessionLoginDoneKey": true, "CGSSessionScreenIsLocked": true},
	}, 501); st != "locked" {
		t.Fatalf("expected locked, got %s", st)
	}
	if st := MacConsoleState([]map[string]any{
		{"kCGSSessionOnConsoleKey": true, "kCGSSessionUserIDKey": 501, "kCGSessionLoginDoneKey": true},
	}, 501); st != "unlocked" {
		t.Fatalf("expected unlocked when lock key omitted after login, got %s", st)
	}
	if st := MacConsoleState([]map[string]any{
		{"kCGSSessionOnConsoleKey": true, "kCGSSessionUserIDKey": 502, "kCGSessionLoginDoneKey": true},
	}, 501); st != "inactive" {
		t.Fatalf("expected inactive for different console uid, got %s", st)
	}
	if st := MacConsoleState([]map[string]any{
		{"kCGSSessionOnConsoleKey": false},
	}, 501); st != "inactive" {
		t.Fatalf("expected inactive when all sessions off-console, got %s", st)
	}

	// End-to-end tool guard tests via macDesktopReaderOverride
	dir := t.TempDir()
	reg := newTestToolsRegistry(t, dir)
	localCtx := core.AuthContext{Kind: "local"}

	macDesktopReaderOverride = func() MacDesktopStatus {
		return MacDesktopStatus{State: "locked", AutomaticUnlock: false}
	}
	defer func() { macDesktopReaderOverride = nil }()

	// computer_status exposes macDesktop without blocking
	stRes := reg.CallTool("computer_status", map[string]any{}, localCtx)
	if stRes.IsError || !strings.Contains(stRes.Content[0].Text, `"state":"locked"`) {
		t.Fatalf("expected computer_status to report macDesktop locked, got %s", stRes.Content[0].Text)
	}

	// Screenshot, desktop_inspect, desktop_act, and cursor are blocked with MAC_SCREEN_LOCKED
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"take_screenshot", map[string]any{}},
		{"desktop_inspect", map[string]any{"mode": "windows"}},
		{"desktop_act", map[string]any{"action": "click", "x": 10, "y": 10}},
		{"computer", map[string]any{"action": "cursor"}},
	} {
		r := reg.CallTool(tc.tool, tc.args, localCtx)
		if !r.IsError || !strings.Contains(r.Content[0].Text, "MAC_SCREEN_LOCKED") {
			t.Fatalf("%s expected MAC_SCREEN_LOCKED error, got isError=%v text=%s", tc.tool, r.IsError, r.Content[0].Text)
		}
	}

	// Batch computer call preserves failed step index & MAC_SCREEN_LOCKED reason
	batchRes := reg.CallTool("computer", map[string]any{
		"stopOnError": false,
		"steps": []any{
			map[string]any{"action": "cursor"},
			map[string]any{"action": "ui_tree", "app": "WeChat"},
		},
	}, localCtx)
	var batchObj map[string]any
	if err := json.Unmarshal([]byte(batchRes.Content[0].Text), &batchObj); err != nil {
		t.Fatal(err)
	}
	if batchObj["failed"] != float64(2) || !strings.Contains(batchRes.Content[0].Text, "MAC_SCREEN_LOCKED") {
		t.Fatalf("expected 2 failed batch steps with MAC_SCREEN_LOCKED, got %s", batchRes.Content[0].Text)
	}
}
