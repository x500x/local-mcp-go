package tools

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MaxOfficeExtractFileBytes = 16 * 1024 * 1024
	MaxXMLEntryInflatedBytes  = 4 * 1024 * 1024
	MaxTotalInflatedBytes     = 8 * 1024 * 1024
	MaxZipEntriesScan         = 300
	MaxZipListEntries         = 200
)

// EmbeddedMediaItem describes a binary media asset inside an OOXML document.
type EmbeddedMediaItem struct {
	Name string `json:"name"`
	Size uint64 `json:"size"`
}

// ExtractedDocument holds structured Markdown extracted from an Office or ZIP file.
type ExtractedDocument struct {
	Matched            bool                `json:"matched"`
	OK                 bool                `json:"ok"`
	Reason             string              `json:"reason,omitempty"`
	Format             string              `json:"format,omitempty"`
	ExtractedKind      string              `json:"extractedKind,omitempty"`
	Notice             string              `json:"notice,omitempty"`
	Text               string              `json:"text,omitempty"`
	EmbeddedMediaCount int                 `json:"embeddedMediaCount,omitempty"`
	EmbeddedMedia      []EmbeddedMediaItem `json:"embeddedMedia,omitempty"`
}

// BinarySniffResult summarizes file header magic and category classification.
type BinarySniffResult struct {
	IsText       bool
	MagicMatched bool
	Format       string
	Mime         string
	Category     string
}

// BinaryReadNotice describes an actionable message returned instead of dumping binary garbage as UTF-8.
type BinaryReadNotice struct {
	Format   string
	Mime     string
	Category string
	Hint     string
	Content  string
}

var ooxmlExts = map[string]bool{
	".docx": true,
	".xlsx": true,
	".xlsm": true,
	".pptx": true,
}

var legacyOLE2OfficeExts = map[string]string{
	".doc": "DOC (Legacy OLE2 Word)",
	".xls": "XLS (Legacy OLE2 Excel)",
	".ppt": "PPT (Legacy OLE2 PowerPoint)",
	".wps": "WPS (Legacy Kingsoft Writer)",
	".et":  "ET (Legacy Kingsoft Spreadsheets)",
	".dps": "DPS (Legacy Kingsoft Presentation)",
}

// IsOOXMLExt reports whether ext (lowercase, with leading dot) is a supported OOXML extension.
func IsOOXMLExt(ext string) bool {
	return ooxmlExts[strings.ToLower(strings.TrimSpace(ext))]
}

// IsZipMagic reports whether buf starts with a standard PK ZIP signature.
func IsZipMagic(buf []byte) bool {
	if len(buf) < 4 || buf[0] != 0x50 || buf[1] != 0x4b {
		return false
	}
	return (buf[2] == 0x03 && buf[3] == 0x04) ||
		(buf[2] == 0x05 && buf[3] == 0x06) ||
		(buf[2] == 0x07 && buf[3] == 0x08)
}

// SniffFileBuffer inspects up to 4 KiB of file header bytes and file extension to detect non-text formats.
func SniffFileBuffer(head []byte, filePath string) BinarySniffResult {
	ext := strings.ToLower(filepath.Ext(filePath))
	if len(head) >= 5 && string(head[:5]) == "%PDF-" {
		return BinarySniffResult{MagicMatched: true, Format: "PDF", Mime: "application/pdf", Category: "pdf"}
	}
	if len(head) >= 8 && bytes.Equal(head[:8], []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		fmtName := "OLE2 Compound Document"
		if lbl, ok := legacyOLE2OfficeExts[ext]; ok {
			fmtName = lbl
		}
		return BinarySniffResult{MagicMatched: true, Format: fmtName, Mime: "application/x-ole-storage", Category: "legacy_office"}
	}
	if len(head) >= 8 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return BinarySniffResult{MagicMatched: true, Format: "PNG", Mime: "image/png", Category: "image"}
	}
	if len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF {
		return BinarySniffResult{MagicMatched: true, Format: "JPEG", Mime: "image/jpeg", Category: "image"}
	}
	if len(head) >= 6 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a") {
		return BinarySniffResult{MagicMatched: true, Format: "GIF", Mime: "image/gif", Category: "image"}
	}
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
		return BinarySniffResult{MagicMatched: true, Format: "WEBP", Mime: "image/webp", Category: "image"}
	}
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE" {
		return BinarySniffResult{MagicMatched: true, Format: "WAV", Mime: "audio/wav", Category: "audio"}
	}
	if len(head) >= 4 && string(head[:4]) == "OggS" {
		return BinarySniffResult{MagicMatched: true, Format: "OGG", Mime: "audio/ogg", Category: "audio"}
	}
	if len(head) >= 4 && string(head[:4]) == "fLaC" {
		return BinarySniffResult{MagicMatched: true, Format: "FLAC", Mime: "audio/flac", Category: "audio"}
	}
	if len(head) >= 3 && string(head[:3]) == "ID3" {
		return BinarySniffResult{MagicMatched: true, Format: "MP3", Mime: "audio/mpeg", Category: "audio"}
	}
	if len(head) >= 8 && string(head[4:8]) == "ftyp" {
		return BinarySniffResult{MagicMatched: true, Format: "MP4/MOV", Mime: "video/mp4", Category: "video"}
	}
	if len(head) >= 4 && bytes.Equal(head[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return BinarySniffResult{MagicMatched: true, Format: "MKV/WEBM", Mime: "video/webm", Category: "video"}
	}
	if len(head) >= 2 && head[0] == 'M' && head[1] == 'Z' {
		return BinarySniffResult{MagicMatched: true, Format: "PE Executable", Mime: "application/vnd.microsoft.portable-executable", Category: "binary"}
	}
	if len(head) >= 4 && bytes.Equal(head[:4], []byte{0x7F, 'E', 'L', 'F'}) {
		return BinarySniffResult{MagicMatched: true, Format: "ELF Binary", Mime: "application/x-elf", Category: "binary"}
	}
	if len(head) >= 16 && string(head[:16]) == "SQLite format 3\x00" {
		return BinarySniffResult{MagicMatched: true, Format: "SQLite Database", Mime: "application/vnd.sqlite3", Category: "database"}
	}
	if IsZipMagic(head) {
		switch ext {
		case ".docx":
			return BinarySniffResult{MagicMatched: true, Format: "DOCX", Mime: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", Category: "office"}
		case ".xlsx", ".xlsm":
			return BinarySniffResult{MagicMatched: true, Format: "XLSX", Mime: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Category: "office"}
		case ".pptx":
			return BinarySniffResult{MagicMatched: true, Format: "PPTX", Mime: "application/vnd.openxmlformats-officedocument.presentationml.presentation", Category: "office"}
		default:
			return BinarySniffResult{MagicMatched: true, Format: "ZIP", Mime: "application/zip", Category: "archive"}
		}
	}
	if len(head) >= 2 && head[0] == 0x1F && head[1] == 0x8B {
		return BinarySniffResult{MagicMatched: true, Format: "GZIP", Mime: "application/gzip", Category: "archive"}
	}
	if len(head) >= 6 && bytes.Equal(head[:6], []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}) {
		return BinarySniffResult{MagicMatched: true, Format: "7Z", Mime: "application/x-7z-compressed", Category: "archive"}
	}
	if len(head) >= 6 && string(head[:4]) == "Rar!" {
		return BinarySniffResult{MagicMatched: true, Format: "RAR", Mime: "application/vnd.rar", Category: "archive"}
	}

	switch ext {
	case ".pdf":
		return BinarySniffResult{Format: "PDF", Mime: "application/pdf", Category: "pdf"}
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".tiff":
		return BinarySniffResult{Format: strings.ToUpper(strings.TrimPrefix(ext, ".")), Mime: "image/" + strings.TrimPrefix(ext, "."), Category: "image"}
	case ".mp3", ".wav", ".ogg", ".flac", ".m4a", ".aac":
		return BinarySniffResult{Format: strings.ToUpper(strings.TrimPrefix(ext, ".")), Mime: "audio/" + strings.TrimPrefix(ext, "."), Category: "audio"}
	case ".mp4", ".mkv", ".mov", ".avi", ".webm", ".flv":
		return BinarySniffResult{Format: strings.ToUpper(strings.TrimPrefix(ext, ".")), Mime: "video/" + strings.TrimPrefix(ext, "."), Category: "video"}
	}
	if lbl, ok := legacyOLE2OfficeExts[ext]; ok {
		return BinarySniffResult{Format: lbl, Mime: "application/octet-stream", Category: "legacy_office"}
	}

	hasNul := bytes.IndexByte(head, 0x00) >= 0
	trimmedUTF8 := trimTrailingIncompleteUTF8(head)
	if !hasNul && utf8.Valid(trimmedUTF8) {
		return BinarySniffResult{IsText: true, Format: "UTF-8 Text", Mime: "text/plain", Category: "text"}
	}
	return BinarySniffResult{Format: "Binary", Mime: "application/octet-stream", Category: "binary"}
}

// BuildBinaryReadNotice builds a structured, actionable message when default UTF-8 read_file hits a binary file.
func BuildBinaryReadNotice(filePath string, sniff BinarySniffResult, size int64, extractErr string) BinaryReadNotice {
	format := sniff.Format
	if format == "" {
		format = "Binary"
	}
	mime := sniff.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	cat := sniff.Category
	if cat == "" {
		cat = "binary"
	}

	var hint string
	switch cat {
	case "pdf":
		hint = "Use transfer_file(action=\"read\") or Python/pypdf/pdftotext via run_command to extract PDF text, or pass encoding=\"base64\" / byteOffset for raw bytes."
	case "legacy_office":
		hint = "Legacy OLE2 Office binary (.doc/.xls/.ppt) cannot be decoded as UTF-8 text directly; convert to .docx/.xlsx/.pptx or inspect via script, or pass encoding=\"base64\"."
	case "image", "audio", "video":
		hint = "Use transfer_file(action=\"read\") to receive native MCP image/audio/resource content, or pass encoding=\"base64\" / byteOffset for raw byte chunks."
	default:
		hint = "Pass encoding=\"base64\" or explicit byteOffset/maxBytes to read raw binary chunks, or use transfer_file."
	}
	if extractErr != "" {
		hint = fmt.Sprintf("Auto-extraction skipped (%s). %s", extractErr, hint)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "[Binary File Blocked from UTF-8 Dump: %s (%s, %d bytes)]\n", filepath.Base(filePath), format, size)
	if extractErr != "" {
		fmt.Fprintf(&b, "Extract status: %s\n", extractErr)
	}
	fmt.Fprintf(&b, "Hint: %s", hint)
	return BinaryReadNotice{
		Format:   format,
		Mime:     mime,
		Category: cat,
		Hint:     hint,
		Content:  b.String(),
	}
}

func readZipFileSafe(zf *zip.File, maxBytes int, budget *int) ([]byte, string) {
	if zf == nil {
		return nil, "entry_missing"
	}
	if zf.Flags&0x01 != 0 {
		return nil, "encrypted"
	}
	limit := maxBytes
	if budget != nil && *budget < limit {
		limit = *budget
	}
	if limit <= 0 {
		return nil, "zip_bomb_or_too_large"
	}
	if zf.UncompressedSize64 > uint64(limit) {
		return nil, "entry_too_large"
	}
	rc, err := zf.Open()
	if err != nil {
		return nil, "inflate_failed"
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, int64(limit)+1))
	if err != nil {
		return nil, "inflate_failed"
	}
	if len(data) > limit {
		return nil, "zip_bomb_or_too_large"
	}
	if budget != nil {
		*budget -= len(data)
	}
	return data, ""
}

var (
	hexEntityRe = regexp.MustCompile(`&#x([0-9a-fA-F]+);`)
	decEntityRe = regexp.MustCompile(`&#([0-9]+);`)
)

func decodeXMLEntities(s string) string {
	if s == "" {
		return ""
	}
	out := hexEntityRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := hexEntityRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		v, err := strconv.ParseInt(sub[1], 16, 32)
		if err != nil || v < 0 || v > 0x10ffff {
			return ""
		}
		return string(rune(v))
	})
	out = decEntityRe.ReplaceAllStringFunc(out, func(m string) string {
		sub := decEntityRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		v, err := strconv.ParseInt(sub[1], 10, 32)
		if err != nil || v < 0 || v > 0x10ffff {
			return ""
		}
		return string(rune(v))
	})
	return html.UnescapeString(out)
}

func parseXMLAttr(attrText, attrName string) string {
	if attrText == "" || attrName == "" {
		return ""
	}
	pat := `(?i)(?:^|\s)` + regexp.QuoteMeta(attrName) + `="([^"]*)"`
	re := regexp.MustCompile(pat)
	m := re.FindStringSubmatch(attrText)
	if len(m) >= 2 {
		return decodeXMLEntities(m[1])
	}
	return ""
}

func normalizeZipEntryName(name string) string {
	return strings.TrimLeft(strings.ReplaceAll(name, "\\", "/"), "/")
}

func normalizeZipTargetPath(baseDir, rawTarget string) string {
	t := strings.TrimSpace(strings.ReplaceAll(rawTarget, "\\", "/"))
	if t == "" {
		return ""
	}
	if strings.HasPrefix(t, "/") {
		return path.Clean(strings.TrimLeft(t, "/"))
	}
	return path.Clean(path.Join(baseDir, t))
}

func findZipEntryCI(files []*zip.File, target string) *zip.File {
	wanted := strings.ToLower(normalizeZipEntryName(target))
	for _, f := range files {
		if strings.ToLower(normalizeZipEntryName(f.Name)) == wanted {
			return f
		}
	}
	return nil
}

func collectZipMediaEntries(files []*zip.File, prefix string) []*zip.File {
	normPrefix := strings.ToLower(prefix)
	var out []*zip.File
	for _, f := range files {
		norm := strings.ToLower(normalizeZipEntryName(f.Name))
		if strings.HasPrefix(norm, normPrefix) && !strings.HasSuffix(norm, "/") && !f.FileInfo().IsDir() {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var xmlRelTagRe = regexp.MustCompile(`(?i)<Relationship\b([^>]*?)/?>`)

func parseOOXMLRelationships(files []*zip.File, relsPath, baseDir, typeFilter string, budget *int) map[string]string {
	relMap := make(map[string]string)
	zf := findZipEntryCI(files, relsPath)
	if zf == nil {
		return relMap
	}
	data, reason := readZipFileSafe(zf, MaxXMLEntryInflatedBytes, budget)
	if reason != "" {
		return relMap
	}
	matches := xmlRelTagRe.FindAllStringSubmatch(string(data), -1)
	for _, m := range matches {
		attrs := m[1]
		id := parseXMLAttr(attrs, "Id")
		target := parseXMLAttr(attrs, "Target")
		typ := strings.ToLower(parseXMLAttr(attrs, "Type"))
		mode := strings.ToLower(parseXMLAttr(attrs, "TargetMode"))
		if id == "" || target == "" || mode == "external" {
			continue
		}
		if typeFilter != "" && typ != "" && !strings.Contains(typ, typeFilter) {
			continue
		}
		relMap[id] = normalizeZipTargetPath(baseDir, target)
	}
	return relMap
}

func escapeMdCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " / ")
	s = strings.ReplaceAll(s, "\r", " / ")
	s = strings.ReplaceAll(s, "\n", " / ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.TrimSpace(s)
}

func formatMdTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	maxCols := 0
	for _, r := range rows {
		if len(r) > maxCols {
			maxCols = len(r)
		}
	}
	if maxCols == 0 {
		return ""
	}
	var lines []string
	for i, r := range rows {
		cells := make([]string, maxCols)
		for c := 0; c < maxCols; c++ {
			if c < len(r) {
				cells[c] = escapeMdCell(r[c])
			}
		}
		lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
		if i == 0 {
			sep := make([]string, maxCols)
			for c := 0; c < maxCols; c++ {
				sep[c] = "---"
			}
			lines = append(lines, "| "+strings.Join(sep, " | ")+" |")
		}
	}
	return strings.Join(lines, "\n")
}

func formatEmbeddedMediaSummary(media []*zip.File, referenced map[string]bool) string {
	if len(media) == 0 {
		return ""
	}
	shown := media
	if len(shown) > 50 {
		shown = shown[:50]
	}
	lines := []string{
		fmt.Sprintf("## Embedded Media (%d)", len(media)),
		"Note: Embedded images/media are binary assets and were not OCR/vision decoded. Extract them from this Office zip with a script if visual inspection is needed.",
	}
	for _, f := range shown {
		norm := strings.ToLower(normalizeZipEntryName(f.Name))
		tag := "embedded"
		if referenced != nil {
			if referenced[norm] {
				tag = "inline"
			} else {
				tag = "unreferenced/header/footer"
			}
		}
		lines = append(lines, fmt.Sprintf("- %s (%d bytes, %s)", normalizeZipEntryName(f.Name), f.UncompressedSize64, tag))
	}
	if len(media) > len(shown) {
		lines = append(lines, fmt.Sprintf("- ... (%d more media files omitted)", len(media)-len(shown)))
	}
	return strings.Join(lines, "\n")
}

func buildEmbeddedMediaItems(media []*zip.File) []EmbeddedMediaItem {
	if len(media) == 0 {
		return nil
	}
	limit := len(media)
	if limit > 50 {
		limit = 50
	}
	out := make([]EmbeddedMediaItem, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, EmbeddedMediaItem{
			Name: normalizeZipEntryName(media[i].Name),
			Size: media[i].UncompressedSize64,
		})
	}
	return out
}

var (
	wordBodyRe   = regexp.MustCompile(`(?is)<w:body(?:\s[^>]*)?>([\s\S]*)</w:body>`)
	wordBlockRe  = regexp.MustCompile(`(?i)<w:tbl(?:\s[^>]*)?>|</w:tbl>|<w:p(?:\s[^>]*)?/>|<w:p(?:\s[^>]*)?>|</w:p>`)
	wordStyleRe  = regexp.MustCompile(`(?i)<w:pStyle\b[^>]*\bw:val="([^"]+)"`)
	wordTokenRe  = regexp.MustCompile(`(?is)<w:t(?:\s[^>]*)?>([\s\S]*?)</w:t>|<w:(tab|br|cr)(?:\s[^>]*)?/>|<a:blip\b([^>]*?)/?>|<v:imagedata\b([^>]*?)/?>`)
	wordTrRe     = regexp.MustCompile(`(?i)<w:tr\b[^>]*>|</w:tr>`)
	wordTcRe     = regexp.MustCompile(`(?i)<w:tc\b[^>]*>|</w:tc>`)
	wordParaInTc = regexp.MustCompile(`(?is)<w:p(?:\s[^>]*)?>([\s\S]*?)</w:p>`)
	multiNLRe    = regexp.MustCompile(`\n{3,}`)
	trailSpaceNL = regexp.MustCompile(`[ \t]+\n`)
)

func formatInlineImageMarker(attrs string, relMap map[string]string, mediaByName map[string]*zip.File, referenced map[string]bool) string {
	rID := parseXMLAttr(attrs, "r:embed")
	if rID == "" {
		rID = parseXMLAttr(attrs, "r:id")
	}
	target := ""
	if rID != "" && relMap != nil {
		target = relMap[rID]
	}
	if target == "" {
		return "[Embedded Image]"
	}
	lower := strings.ToLower(target)
	if referenced != nil {
		referenced[lower] = true
	}
	if zf, ok := mediaByName[lower]; ok {
		return fmt.Sprintf("[Embedded Image: %s, %d bytes]", normalizeZipEntryName(zf.Name), zf.UncompressedSize64)
	}
	return fmt.Sprintf("[Embedded Image: %s]", target)
}

func extractWordParagraphText(pXML string, relMap map[string]string, mediaByName map[string]*zip.File, referenced map[string]bool) string {
	var parts []string
	matches := wordTokenRe.FindAllStringSubmatch(pXML, -1)
	for _, m := range matches {
		full := strings.ToLower(m[0])
		switch {
		case strings.HasPrefix(full, "<w:t"):
			parts = append(parts, decodeXMLEntities(m[1]))
		case m[2] != "":
			if strings.EqualFold(m[2], "tab") {
				parts = append(parts, "\t")
			} else {
				parts = append(parts, "\n")
			}
		default:
			attrs := m[3]
			if attrs == "" {
				attrs = m[4]
			}
			parts = append(parts, formatInlineImageMarker(attrs, relMap, mediaByName, referenced))
		}
	}
	joined := trailSpaceNL.ReplaceAllString(strings.Join(parts, ""), "\n")
	return strings.TrimSpace(joined)
}

func detectWordHeadingPrefix(pXML string) string {
	m := wordStyleRe.FindStringSubmatch(pXML)
	if len(m) < 2 {
		return ""
	}
	raw := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(decodeXMLEntities(m[1]))), " ", "")
	switch raw {
	case "title", "heading1", "1":
		return "# "
	case "heading2", "2":
		return "## "
	case "heading3", "3":
		return "### "
	default:
		return ""
	}
}

func extractWordTableRows(tblXML string, relMap map[string]string, mediaByName map[string]*zip.File, referenced map[string]bool) [][]string {
	var rows [][]string
	locs := wordTrRe.FindAllStringIndex(tblXML, -1)
	depth := 0
	rowStart := -1
	for _, loc := range locs {
		tag := tblXML[loc[0]:loc[1]]
		if strings.HasPrefix(tag, "</") {
			depth--
			if depth == 0 && rowStart >= 0 {
				rowXML := tblXML[rowStart:loc[0]]
				cells := extractWordRowCells(rowXML, relMap, mediaByName, referenced)
				hasNonEmpty := false
				for _, c := range cells {
					if c != "" {
						hasNonEmpty = true
						break
					}
				}
				if len(cells) > 0 && hasNonEmpty {
					rows = append(rows, cells)
				}
				rowStart = -1
			}
		} else {
			if depth == 0 {
				rowStart = loc[1]
			}
			depth++
		}
	}
	return rows
}

func extractWordRowCells(rowXML string, relMap map[string]string, mediaByName map[string]*zip.File, referenced map[string]bool) []string {
	var cells []string
	locs := wordTcRe.FindAllStringIndex(rowXML, -1)
	depth := 0
	cellStart := -1
	for _, loc := range locs {
		tag := rowXML[loc[0]:loc[1]]
		if strings.HasPrefix(tag, "</") {
			depth--
			if depth == 0 && cellStart >= 0 {
				cellXML := rowXML[cellStart:loc[0]]
				var paras []string
				for _, pm := range wordParaInTc.FindAllStringSubmatch(cellXML, -1) {
					t := extractWordParagraphText(pm[1], relMap, mediaByName, referenced)
					if t != "" {
						paras = append(paras, strings.ReplaceAll(t, "\n", " / "))
					}
				}
				cells = append(cells, strings.TrimSpace(strings.Join(paras, " / ")))
				cellStart = -1
			}
		} else {
			if depth == 0 {
				cellStart = loc[1]
			}
			depth++
		}
	}
	return cells
}

func extractDocxFromZip(files []*zip.File) ExtractedDocument {
	budget := MaxTotalInflatedBytes
	docEntry := findZipEntryCI(files, "word/document.xml")
	if docEntry == nil {
		return ExtractedDocument{Matched: true, OK: false, Reason: "missing_word_document_xml"}
	}
	xmlBytes, reason := readZipFileSafe(docEntry, MaxXMLEntryInflatedBytes, &budget)
	if reason != "" {
		return ExtractedDocument{Matched: true, OK: false, Reason: reason}
	}

	mediaEntries := collectZipMediaEntries(files, "word/media/")
	mediaByName := make(map[string]*zip.File, len(mediaEntries))
	for _, mf := range mediaEntries {
		mediaByName[strings.ToLower(normalizeZipEntryName(mf.Name))] = mf
	}
	var relMap map[string]string
	if len(mediaEntries) > 0 {
		relMap = parseOOXMLRelationships(files, "word/_rels/document.xml.rels", "word", "", &budget)
	}
	referenced := make(map[string]bool)

	xmlStr := string(xmlBytes)
	bodyXML := xmlStr
	if bm := wordBodyRe.FindStringSubmatch(xmlStr); len(bm) >= 2 {
		bodyXML = bm[1]
	}

	var lines []string
	locs := wordBlockRe.FindAllStringIndex(bodyXML, -1)
	tblDepth, tblStart := 0, -1
	pDepth, pStart := 0, -1
	for _, loc := range locs {
		tag := bodyXML[loc[0]:loc[1]]
		low := strings.ToLower(tag)
		switch {
		case strings.HasPrefix(low, "<w:tbl"):
			if tblDepth == 0 {
				tblStart = loc[1]
			}
			tblDepth++
		case low == "</w:tbl>":
			if tblDepth > 0 {
				tblDepth--
			}
			if tblDepth == 0 && tblStart >= 0 {
				rows := extractWordTableRows(bodyXML[tblStart:loc[0]], relMap, mediaByName, referenced)
				if md := formatMdTable(rows); md != "" {
					lines = append(lines, "", md, "")
				}
				tblStart = -1
			}
		case tblDepth == 0:
			if strings.HasSuffix(low, "/>") {
				continue
			}
			if strings.HasPrefix(low, "<w:p") {
				if pDepth == 0 {
					pStart = loc[1]
				}
				pDepth++
			} else if low == "</w:p>" {
				if pDepth > 0 {
					pDepth--
				}
				if pDepth == 0 && pStart >= 0 {
					pXML := bodyXML[pStart:loc[0]]
					txt := extractWordParagraphText(pXML, relMap, mediaByName, referenced)
					if txt != "" {
						prefix := detectWordHeadingPrefix(pXML)
						if prefix != "" {
							lines = append(lines, prefix+strings.ReplaceAll(txt, "\n", " "))
						} else {
							lines = append(lines, txt)
						}
					}
					pStart = -1
				}
			}
		}
	}

	if summary := formatEmbeddedMediaSummary(mediaEntries, referenced); summary != "" {
		lines = append(lines, "", summary)
	}
	text := strings.TrimSpace(multiNLRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	if text != "" {
		text += "\n"
	}
	return ExtractedDocument{
		Matched:            true,
		OK:                 true,
		Format:             "DOCX",
		ExtractedKind:      "markdown",
		Notice:             "Auto-extracted DOCX XML text & tables as UTF-8 Markdown.",
		Text:               text,
		EmbeddedMediaCount: len(mediaEntries),
		EmbeddedMedia:      buildEmbeddedMediaItems(mediaEntries),
	}
}

var (
	xlsxSiRe      = regexp.MustCompile(`(?is)<si(?:\s[^>]*)?>([\s\S]*?)</si>`)
	xlsxRphRe     = regexp.MustCompile(`(?is)<rPh(?:\s[^>]*)?>[\s\S]*?</rPh>`)
	xlsxTRe       = regexp.MustCompile(`(?is)<t(?:\s[^>]*)?>([\s\S]*?)</t>`)
	xlsxSheetRe   = regexp.MustCompile(`(?i)<sheet\b([^>]*?)/?>`)
	xlsxSheetFnRe = regexp.MustCompile(`(?i)^xl/worksheets/sheet(\d+)\.xml$`)
	xlsxRowRe     = regexp.MustCompile(`(?is)<row\b[^>]*>([\s\S]*?)</row>`)
	xlsxCellRe    = regexp.MustCompile(`(?is)<c\b([^>]*?)(?:/>|>([\s\S]*?)</c>)`)
	xlsxVRe       = regexp.MustCompile(`(?is)<v(?:\s[^>]*)?>([\s\S]*?)</v>`)
	xlsxIsRe      = regexp.MustCompile(`(?is)<is(?:\s[^>]*)?>([\s\S]*?)</is>`)
	excelColRe    = regexp.MustCompile(`^([A-Za-z]+)`)
)

func parseSharedStringsXML(xmlStr string) []string {
	var out []string
	for _, m := range xlsxSiRe.FindAllStringSubmatch(xmlStr, -1) {
		cleaned := xlsxRphRe.ReplaceAllString(m[1], "")
		var sb strings.Builder
		for _, tm := range xlsxTRe.FindAllStringSubmatch(cleaned, -1) {
			sb.WriteString(decodeXMLEntities(tm[1]))
		}
		out = append(out, sb.String())
	}
	return out
}

func excelColLettersToIndex(cellRef string) int {
	m := excelColRe.FindStringSubmatch(cellRef)
	if len(m) < 2 {
		return -1
	}
	letters := strings.ToUpper(m[1])
	col := 0
	for i := 0; i < len(letters); i++ {
		col = col*26 + int(letters[i]-'A'+1)
	}
	return col - 1
}

func parseWorksheetRows(xmlStr string, sharedStrings []string) [][]string {
	var rows [][]string
	for _, rm := range xlsxRowRe.FindAllStringSubmatch(xmlStr, -1) {
		rowXML := rm[1]
		var cells []string
		nextCol := 0
		for _, cm := range xlsxCellRe.FindAllStringSubmatch(rowXML, -1) {
			attrs := cm[1]
			inner := cm[2]
			ref := parseXMLAttr(attrs, "r")
			colIdx := excelColLettersToIndex(ref)
			actualCol := nextCol
			if colIdx >= 0 {
				actualCol = colIdx
			}
			nextCol = actualCol + 1
			if actualCol > 256 {
				continue
			}
			for len(cells) <= actualCol {
				cells = append(cells, "")
			}
			if inner == "" {
				continue
			}
			typ := parseXMLAttr(attrs, "t")
			var val string
			switch typ {
			case "s":
				if vm := xlsxVRe.FindStringSubmatch(inner); len(vm) >= 2 {
					idx, err := strconv.Atoi(strings.TrimSpace(decodeXMLEntities(vm[1])))
					if err == nil && idx >= 0 && idx < len(sharedStrings) {
						val = sharedStrings[idx]
					}
				}
			case "inlineStr":
				scope := inner
				if ism := xlsxIsRe.FindStringSubmatch(inner); len(ism) >= 2 {
					scope = ism[1]
				}
				cleaned := xlsxRphRe.ReplaceAllString(scope, "")
				var sb strings.Builder
				for _, tm := range xlsxTRe.FindAllStringSubmatch(cleaned, -1) {
					sb.WriteString(decodeXMLEntities(tm[1]))
				}
				val = sb.String()
			case "b":
				if vm := xlsxVRe.FindStringSubmatch(inner); len(vm) >= 2 {
					if strings.TrimSpace(vm[1]) == "1" {
						val = "TRUE"
					} else {
						val = "FALSE"
					}
				}
			default:
				if vm := xlsxVRe.FindStringSubmatch(inner); len(vm) >= 2 {
					val = decodeXMLEntities(strings.TrimSpace(vm[1]))
				}
			}
			cells[actualCol] = val
		}
		hasNonEmpty := false
		for _, c := range cells {
			if strings.TrimSpace(c) != "" {
				hasNonEmpty = true
				break
			}
		}
		if hasNonEmpty {
			rows = append(rows, cells)
		}
	}
	return rows
}

func extractXlsxFromZip(files []*zip.File) ExtractedDocument {
	budget := MaxTotalInflatedBytes
	var sharedStrings []string
	if ssEntry := findZipEntryCI(files, "xl/sharedStrings.xml"); ssEntry != nil {
		data, reason := readZipFileSafe(ssEntry, MaxXMLEntryInflatedBytes, &budget)
		if reason != "" {
			return ExtractedDocument{Matched: true, OK: false, Reason: reason}
		}
		sharedStrings = parseSharedStringsXML(string(data))
	}

	type sheetItem struct {
		name string
		file *zip.File
	}
	var sheets []sheetItem
	if wbEntry := findZipEntryCI(files, "xl/workbook.xml"); wbEntry != nil {
		if wbData, reason := readZipFileSafe(wbEntry, MaxXMLEntryInflatedBytes, &budget); reason == "" {
			relMap := parseOOXMLRelationships(files, "xl/_rels/workbook.xml.rels", "xl", "worksheet", &budget)
			for _, sm := range xlsxSheetRe.FindAllStringSubmatch(string(wbData), -1) {
				name := parseXMLAttr(sm[1], "name")
				if name == "" {
					name = fmt.Sprintf("Sheet%d", len(sheets)+1)
				}
				rID := parseXMLAttr(sm[1], "r:id")
				if rID == "" {
					rID = parseXMLAttr(sm[1], "id")
				}
				if target := relMap[rID]; target != "" {
					if zf := findZipEntryCI(files, target); zf != nil {
						sheets = append(sheets, sheetItem{name: name, file: zf})
					}
				}
			}
		}
	}
	if len(sheets) == 0 {
		type numberedSheet struct {
			num  int
			file *zip.File
		}
		var fallback []numberedSheet
		for _, f := range files {
			norm := normalizeZipEntryName(f.Name)
			if m := xlsxSheetFnRe.FindStringSubmatch(norm); len(m) >= 2 {
				n, _ := strconv.Atoi(m[1])
				fallback = append(fallback, numberedSheet{num: n, file: f})
			}
		}
		sort.Slice(fallback, func(i, j int) bool { return fallback[i].num < fallback[j].num })
		for idx, item := range fallback {
			sheets = append(sheets, sheetItem{name: fmt.Sprintf("Sheet%d", idx+1), file: item.file})
		}
	}
	if len(sheets) == 0 {
		return ExtractedDocument{Matched: true, OK: false, Reason: "missing_xlsx_worksheets"}
	}

	var sections []string
	for _, sh := range sheets {
		data, reason := readZipFileSafe(sh.file, MaxXMLEntryInflatedBytes, &budget)
		if reason != "" {
			return ExtractedDocument{Matched: true, OK: false, Reason: reason}
		}
		rows := parseWorksheetRows(string(data), sharedStrings)
		md := formatMdTable(rows)
		if md == "" {
			sections = append(sections, fmt.Sprintf("## Sheet: %s\n\n*(empty)*", sh.name))
		} else {
			sections = append(sections, fmt.Sprintf("## Sheet: %s\n\n%s", sh.name, md))
		}
	}

	mediaEntries := collectZipMediaEntries(files, "xl/media/")
	if summary := formatEmbeddedMediaSummary(mediaEntries, nil); summary != "" {
		sections = append(sections, summary)
	}
	text := strings.TrimSpace(strings.Join(sections, "\n\n"))
	if text != "" {
		text += "\n"
	}
	return ExtractedDocument{
		Matched:            true,
		OK:                 true,
		Format:             "XLSX",
		ExtractedKind:      "markdown",
		Notice:             "Auto-extracted XLSX workbook sheets as UTF-8 Markdown tables.",
		Text:               text,
		EmbeddedMediaCount: len(mediaEntries),
		EmbeddedMedia:      buildEmbeddedMediaItems(mediaEntries),
	}
}

var (
	pptxSlideFnRe = regexp.MustCompile(`(?i)^ppt/slides/slide(\d+)\.xml$`)
	pptxParaRe    = regexp.MustCompile(`(?is)<a:p(?:\s[^>]*)?>([\s\S]*?)</a:p>|<a:blip\b([^>]*?)/?>`)
	pptxTextRe    = regexp.MustCompile(`(?is)<a:t(?:\s[^>]*)?>([\s\S]*?)</a:t>|<a:br(?:\s[^>]*)?/>`)
)

func extractPptxFromZip(files []*zip.File) ExtractedDocument {
	budget := MaxTotalInflatedBytes
	type slideEntry struct {
		num  int
		file *zip.File
	}
	var slides []slideEntry
	for _, f := range files {
		norm := normalizeZipEntryName(f.Name)
		if m := pptxSlideFnRe.FindStringSubmatch(norm); len(m) >= 2 {
			n, _ := strconv.Atoi(m[1])
			slides = append(slides, slideEntry{num: n, file: f})
		}
	}
	if len(slides) == 0 {
		return ExtractedDocument{Matched: true, OK: false, Reason: "missing_pptx_slides"}
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].num < slides[j].num })

	mediaEntries := collectZipMediaEntries(files, "ppt/media/")
	mediaByName := make(map[string]*zip.File, len(mediaEntries))
	for _, mf := range mediaEntries {
		mediaByName[strings.ToLower(normalizeZipEntryName(mf.Name))] = mf
	}
	referenced := make(map[string]bool)

	var sections []string
	for _, sl := range slides {
		data, reason := readZipFileSafe(sl.file, MaxXMLEntryInflatedBytes, &budget)
		if reason != "" {
			return ExtractedDocument{Matched: true, OK: false, Reason: reason}
		}
		relsPath := fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", sl.num)
		var relMap map[string]string
		if len(mediaEntries) > 0 {
			relMap = parseOOXMLRelationships(files, relsPath, "ppt/slides", "", &budget)
		}
		var slideLines []string
		for _, pm := range pptxParaRe.FindAllStringSubmatch(string(data), -1) {
			if pm[2] != "" {
				slideLines = append(slideLines, formatInlineImageMarker(pm[2], relMap, mediaByName, referenced))
				continue
			}
			var sb strings.Builder
			for _, tm := range pptxTextRe.FindAllStringSubmatch(pm[1], -1) {
				if strings.HasPrefix(strings.ToLower(tm[0]), "<a:br") {
					sb.WriteByte('\n')
				} else {
					sb.WriteString(decodeXMLEntities(tm[1]))
				}
			}
			line := strings.TrimSpace(sb.String())
			if line != "" {
				slideLines = append(slideLines, line)
			}
		}
		body := "*(empty slide)*"
		if len(slideLines) > 0 {
			body = strings.Join(slideLines, "\n")
		}
		sections = append(sections, fmt.Sprintf("## Slide %d\n\n%s", sl.num, body))
	}

	if summary := formatEmbeddedMediaSummary(mediaEntries, referenced); summary != "" {
		sections = append(sections, summary)
	}
	text := strings.TrimSpace(strings.Join(sections, "\n\n"))
	if text != "" {
		text += "\n"
	}
	return ExtractedDocument{
		Matched:            true,
		OK:                 true,
		Format:             "PPTX",
		ExtractedKind:      "markdown",
		Notice:             "Auto-extracted PPTX slides as UTF-8 Markdown.",
		Text:               text,
		EmbeddedMediaCount: len(mediaEntries),
		EmbeddedMedia:      buildEmbeddedMediaItems(mediaEntries),
	}
}

func extractZipDirectoryListing(files []*zip.File, totalCount int) ExtractedDocument {
	shown := files
	if len(shown) > MaxZipListEntries {
		shown = shown[:MaxZipListEntries]
	}
	lines := []string{
		fmt.Sprintf("## ZIP Archive (%d entries)", totalCount),
		"",
	}
	for _, f := range shown {
		encTag := ""
		if f.Flags&0x01 != 0 {
			encTag = ", encrypted"
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			lines = append(lines, fmt.Sprintf("- `%s` (dir)", normalizeZipEntryName(f.Name)))
		} else {
			lines = append(lines, fmt.Sprintf("- `%s` (%d bytes%s)", normalizeZipEntryName(f.Name), f.UncompressedSize64, encTag))
		}
	}
	if totalCount > len(shown) {
		lines = append(lines, fmt.Sprintf("- ... (%d more entries omitted)", totalCount-len(shown)))
	}
	return ExtractedDocument{
		Matched:       true,
		OK:            true,
		Format:        "ZIP",
		ExtractedKind: "zip_index",
		Notice:        "Listed ZIP archive entry index instead of dumping raw binary bytes.",
		Text:          strings.Join(lines, "\n") + "\n",
	}
}

// ExtractStructuredDocumentText parses an in-memory .docx/.xlsx/.xlsm/.pptx/.zip buffer into UTF-8 Markdown.
func ExtractStructuredDocumentText(filePath string, buf []byte) ExtractedDocument {
	ext := strings.ToLower(filepath.Ext(filePath))
	if !IsOOXMLExt(ext) && ext != ".zip" {
		return ExtractedDocument{Matched: false}
	}
	if !IsZipMagic(buf) {
		return ExtractedDocument{Matched: true, OK: false, Reason: "invalid_zip_signature"}
	}
	zr, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	if err != nil {
		return ExtractedDocument{Matched: true, OK: false, Reason: "corrupt_zip_archive"}
	}
	totalCount := len(zr.File)
	files := zr.File
	if len(files) > MaxZipEntriesScan && IsOOXMLExt(ext) {
		return ExtractedDocument{Matched: true, OK: false, Reason: "too_many_zip_entries"}
	}

	switch ext {
	case ".docx":
		return extractDocxFromZip(files)
	case ".xlsx", ".xlsm":
		return extractXlsxFromZip(files)
	case ".pptx":
		return extractPptxFromZip(files)
	case ".zip":
		return extractZipDirectoryListing(files, totalCount)
	default:
		return ExtractedDocument{Matched: false}
	}
}
