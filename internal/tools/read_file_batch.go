package tools

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/x500x/local-mcp-go/internal/core"
)

const (
	maxBatchReadPaths      = 20
	maxBatchReadPathLen    = 4096
	maxBatchReadTotalBytes = 1048576 // 1 MiB strict batch payload budget
)

// trimTrailingIncompleteUTF8 trims up to 3 trailing bytes if they form an
// incomplete multi-byte UTF-8 sequence at the end of a byte-chunk read.
func trimTrailingIncompleteUTF8(b []byte) []byte {
	if len(b) == 0 || utf8.Valid(b) {
		return b
	}
	for back := 1; back <= 3 && back < len(b); back++ {
		if utf8.Valid(b[:len(b)-back]) {
			return b[:len(b)-back]
		}
	}
	return b
}

func handleSingleReadFile(cfg *core.RuntimeConfig, args map[string]any, rawPath string) core.ToolResult {
	p, err := cfg.ResolveAllowedPath(rawPath, true, "read")
	if err != nil {
		return core.ErrorResult(err)
	}
	enc := strArg(args, "encoding")
	if enc == "" {
		enc = "utf8"
	}
	byteOffset := intArg(args, "byteOffset", -1)
	maxBytes := intArg(args, "maxBytes", 0)
	if enc == "base64" || byteOffset >= 0 || maxBytes > 0 {
		if byteOffset < 0 {
			byteOffset = 0
		}
		if maxBytes <= 0 {
			maxBytes = cfg.State().MaxReadBytes
		}
		f, err := os.Open(p)
		if err != nil {
			return core.ErrorResult(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return core.ErrorResult(err)
		}
		if st.IsDir() {
			return core.ErrorResult(fmt.Errorf("cannot read directory as file: %s", p))
		}
		if byteOffset > 0 {
			_, _ = f.Seek(int64(byteOffset), io.SeekStart)
		}
		buf := make([]byte, maxBytes)
		n, err := f.Read(buf)
		if err != nil && err != io.EOF {
			return core.ErrorResult(err)
		}
		chunk := buf[:n]
		content := string(chunk)
		if enc == "base64" {
			content = base64.StdEncoding.EncodeToString(chunk)
		}
		return core.JSONResult(map[string]any{
			"path":       p,
			"encoding":   enc,
			"byteOffset": byteOffset,
			"bytesRead":  n,
			"totalBytes": st.Size(),
			"eof":        int64(byteOffset+n) >= st.Size(),
			"content":    content,
		})
	}

	f, err := os.Open(p)
	if err != nil {
		return core.ErrorResult(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return core.ErrorResult(err)
	}
	if st.IsDir() {
		return core.ErrorResult(fmt.Errorf("cannot read directory as file: %s", p))
	}
	startLine := intArg(args, "startLine", 0)
	endLine := intArg(args, "endLine", 0)
	if startLine == 0 {
		off := intArg(args, "offset", 0)
		startLine = off + 1
	}
	if startLine < 1 {
		startLine = 1
	}
	maxLines := intArg(args, "limit", intArg(args, "maxLines", 500))
	if endLine <= 0 {
		endLine = startLine + maxLines - 1
	}
	withNums := boolArg(args, "withLineNumbers", false)
	if st.Size() == 0 {
		if startLine > 1 {
			return core.TextResult("")
		}
		if withNums {
			return core.TextResult("1: ")
		}
		return core.TextResult("")
	}
	if endLine < startLine {
		return core.TextResult("")
	}

	var readerSource io.Reader = f
	var structuredMeta map[string]any
	headBuf := make([]byte, 4096)
	headN, _ := io.ReadFull(f, headBuf)
	head := headBuf[:headN]
	_, _ = f.Seek(0, io.SeekStart)

	ext := strings.ToLower(filepath.Ext(p))
	sniff := SniffFileBuffer(head, p)
	if (IsOOXMLExt(ext) || ext == ".zip") && IsZipMagic(head) {
		if st.Size() > MaxOfficeExtractFileBytes {
			notice := BuildBinaryReadNotice(p, sniff, st.Size(), fmt.Sprintf("file_too_large_for_auto_extract (%d > %d)", st.Size(), MaxOfficeExtractFileBytes))
			res := core.TextResult(notice.Content)
			res.StructuredContent = map[string]any{
				"path":         p,
				"encoding":     "utf8",
				"size":         st.Size(),
				"binary":       true,
				"format":       notice.Format,
				"mime":         notice.Mime,
				"category":     notice.Category,
				"extractError": "file_too_large_for_auto_extract",
				"hint":         notice.Hint,
				"eof":          true,
				"truncated":    false,
				"content":      notice.Content,
			}
			return res
		}
		fullBuf, rerr := io.ReadAll(io.LimitReader(f, MaxOfficeExtractFileBytes+1))
		if rerr != nil {
			return core.ErrorResult(rerr)
		}
		extracted := ExtractStructuredDocumentText(p, fullBuf)
		if extracted.Matched && !extracted.OK {
			notice := BuildBinaryReadNotice(p, sniff, st.Size(), extracted.Reason)
			res := core.TextResult(notice.Content)
			res.StructuredContent = map[string]any{
				"path":         p,
				"encoding":     "utf8",
				"size":         st.Size(),
				"binary":       true,
				"format":       notice.Format,
				"mime":         notice.Mime,
				"category":     notice.Category,
				"extractError": extracted.Reason,
				"hint":         notice.Hint,
				"eof":          true,
				"truncated":    false,
				"content":      notice.Content,
			}
			return res
		}
		if extracted.Matched && extracted.OK {
			readerSource = strings.NewReader(extracted.Text)
			structuredMeta = map[string]any{
				"path":            p,
				"encoding":        "utf8",
				"size":            len(extracted.Text),
				"rawSize":         st.Size(),
				"extractedText":   true,
				"extractedFormat": extracted.Format,
				"extractedKind":   extracted.ExtractedKind,
				"notice":          extracted.Notice,
			}
			if extracted.EmbeddedMediaCount > 0 {
				structuredMeta["embeddedMediaCount"] = extracted.EmbeddedMediaCount
				structuredMeta["embeddedMedia"] = extracted.EmbeddedMedia
			}
		}
	} else if !sniff.IsText {
		notice := BuildBinaryReadNotice(p, sniff, st.Size(), "")
		res := core.TextResult(notice.Content)
		res.StructuredContent = map[string]any{
			"path":      p,
			"encoding":  "utf8",
			"size":      st.Size(),
			"binary":    true,
			"format":    notice.Format,
			"mime":      notice.Mime,
			"category":  notice.Category,
			"hint":      notice.Hint,
			"eof":       true,
			"truncated": false,
			"content":   notice.Content,
		}
		return res
	}

	br := bufio.NewReaderSize(readerSource, 8*1024)
	outLines := make([]string, 0, min(endLine-startLine+1, 512))
	endedWithNewline := false
	for lineNo := 1; lineNo <= endLine; lineNo++ {
		part, rerr := br.ReadString('\n')
		if len(part) == 0 && rerr == io.EOF {
			if endedWithNewline {
				if lineNo >= startLine {
					if withNums {
						outLines = append(outLines, fmt.Sprintf("%d: ", lineNo))
					} else {
						outLines = append(outLines, "")
					}
				}
			}
			break
		}
		if strings.HasSuffix(part, "\n") {
			endedWithNewline = true
			part = strings.TrimSuffix(strings.TrimSuffix(part, "\n"), "\r")
		} else {
			endedWithNewline = false
		}
		if lineNo >= startLine {
			if withNums {
				outLines = append(outLines, fmt.Sprintf("%d: %s", lineNo, part))
			} else {
				outLines = append(outLines, part)
			}
		}
		if rerr != nil {
			break
		}
	}
	joined := strings.Join(outLines, "\n")
	res := core.TextResult(joined)
	if structuredMeta != nil {
		structuredMeta["startLine"] = startLine
		structuredMeta["endLine"] = startLine + max(0, len(outLines)-1)
		structuredMeta["content"] = joined
		res.StructuredContent = structuredMeta
	}
	return res
}

func handleBatchReadFiles(cfg *core.RuntimeConfig, args map[string]any, rawPaths []any) core.ToolResult {
	enc := strArg(args, "encoding")
	if enc == "" {
		enc = "utf8"
	}
	byteOffset := intArg(args, "byteOffset", -1)
	maxBytes := intArg(args, "maxBytes", 0)
	byteMode := enc == "base64" || byteOffset >= 0 || maxBytes > 0

	results := make([]map[string]any, 0, len(rawPaths))
	succeeded := 0
	failed := 0
	truncated := false
	usedBytes := 256 // reserve envelope overhead

	for idx, item := range rawPaths {
		raw, ok := item.(string)
		raw = strings.TrimSpace(raw)
		if !ok || raw == "" {
			failed++
			results = append(results, map[string]any{
				"index": idx,
				"ok":    false,
				"error": "path must be a non-empty string",
			})
			continue
		}
		if len(raw) > maxBatchReadPathLen {
			failed++
			results = append(results, map[string]any{
				"index": idx,
				"path":  raw[:64] + "...",
				"ok":    false,
				"error": fmt.Sprintf("path exceeds max length %d", maxBatchReadPathLen),
			})
			continue
		}
		if truncated {
			results = append(results, map[string]any{
				"index":     idx,
				"path":      raw,
				"ok":        false,
				"truncated": true,
				"error":     "batch response budget (1 MiB) exceeded",
			})
			failed++
			continue
		}

		entry := readOneBatchEntry(cfg, args, raw, enc, byteMode, byteOffset, maxBytes)
		entry["index"] = idx
		encoded, _ := json.Marshal(entry)
		if usedBytes+len(encoded)+2 > maxBatchReadTotalBytes {
			truncated = true
			failed++
			results = append(results, map[string]any{
				"index":     idx,
				"path":      raw,
				"ok":        false,
				"truncated": true,
				"error":     "batch response budget (1 MiB) exceeded",
			})
			continue
		}
		usedBytes += len(encoded) + 2
		if okFlag, _ := entry["ok"].(bool); okFlag {
			succeeded++
		} else {
			failed++
		}
		results = append(results, entry)
	}

	return core.JSONResult(map[string]any{
		"ok":        failed == 0 && !truncated,
		"batch":     true,
		"total":     len(rawPaths),
		"succeeded": succeeded,
		"failed":    failed,
		"truncated": truncated,
		"results":   results,
	})
}

func readOneBatchEntry(
	cfg *core.RuntimeConfig,
	args map[string]any,
	rawPath, enc string,
	byteMode bool,
	byteOffset, maxBytes int,
) map[string]any {
	p, err := cfg.ResolveAllowedPath(rawPath, true, "read")
	if err != nil {
		return map[string]any{"path": rawPath, "ok": false, "error": err.Error()}
	}
	f, err := os.Open(p)
	if err != nil {
		return map[string]any{"path": p, "ok": false, "error": err.Error()}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return map[string]any{"path": p, "ok": false, "error": err.Error()}
	}
	if st.IsDir() {
		return map[string]any{"path": p, "ok": false, "error": fmt.Sprintf("cannot read directory as file: %s", p)}
	}

	if byteMode {
		off := byteOffset
		if off < 0 {
			off = 0
		}
		limit := maxBytes
		if limit <= 0 {
			limit = cfg.State().MaxReadBytes
		}
		if off > 0 {
			_, _ = f.Seek(int64(off), io.SeekStart)
		}
		buf := make([]byte, limit)
		n, rerr := f.Read(buf)
		if rerr != nil && rerr != io.EOF {
			return map[string]any{"path": p, "ok": false, "error": rerr.Error()}
		}
		chunk := buf[:n]
		if enc == "utf8" {
			// Trim trailing incomplete multi-byte UTF-8 sequence when more bytes remain.
			if int64(off+n) < st.Size() {
				chunk = trimTrailingIncompleteUTF8(chunk)
				n = len(chunk)
			}
			if !utf8.Valid(chunk) {
				return map[string]any{
					"path":          p,
					"ok":            false,
					"errorCode":     "UTF8_BYTES_INVALID",
					"retryEncoding": "base64",
					"error":         "file contains invalid UTF-8 bytes; retry with encoding='base64'",
				}
			}
			return map[string]any{
				"path":       p,
				"ok":         true,
				"encoding":   "utf8",
				"byteOffset": off,
				"bytesRead":  n,
				"totalBytes": st.Size(),
				"eof":        int64(off+n) >= st.Size(),
				"content":    string(chunk),
			}
		}
		return map[string]any{
			"path":       p,
			"ok":         true,
			"encoding":   "base64",
			"byteOffset": off,
			"bytesRead":  n,
			"totalBytes": st.Size(),
			"eof":        int64(off+n) >= st.Size(),
			"content":    base64.StdEncoding.EncodeToString(chunk),
		}
	}

	// Line mode: validate full-file UTF-8 strictly before slicing lines.
	rawBytes, err := io.ReadAll(io.LimitReader(f, maxBatchReadTotalBytes+1))
	if err != nil {
		return map[string]any{"path": p, "ok": false, "error": err.Error()}
	}
	if !utf8.Valid(rawBytes) {
		return map[string]any{
			"path":          p,
			"ok":            false,
			"errorCode":     "UTF8_BYTES_INVALID",
			"retryEncoding": "base64",
			"error":         "file contains invalid UTF-8 bytes; retry with encoding='base64'",
		}
	}

	startLine := intArg(args, "startLine", 0)
	endLine := intArg(args, "endLine", 0)
	if startLine == 0 {
		startLine = intArg(args, "offset", 0) + 1
	}
	if startLine < 1 {
		startLine = 1
	}
	maxLines := intArg(args, "limit", intArg(args, "maxLines", 500))
	if endLine <= 0 {
		endLine = startLine + maxLines - 1
	}
	withNums := boolArg(args, "withLineNumbers", false)
	if len(rawBytes) == 0 {
		content := ""
		if startLine == 1 && withNums {
			content = "1: "
		}
		return map[string]any{"path": p, "ok": true, "totalBytes": st.Size(), "content": content}
	}
	if endLine < startLine {
		return map[string]any{"path": p, "ok": true, "totalBytes": st.Size(), "content": ""}
	}

	lines := strings.Split(strings.ReplaceAll(string(rawBytes), "\r\n", "\n"), "\n")
	outLines := make([]string, 0, min(endLine-startLine+1, len(lines)))
	for lineNo := startLine; lineNo <= endLine && lineNo <= len(lines); lineNo++ {
		if withNums {
			outLines = append(outLines, fmt.Sprintf("%d: %s", lineNo, lines[lineNo-1]))
		} else {
			outLines = append(outLines, lines[lineNo-1])
		}
	}
	return map[string]any{
		"path":       p,
		"ok":         true,
		"totalBytes": st.Size(),
		"content":    strings.Join(outLines, "\n"),
	}
}
