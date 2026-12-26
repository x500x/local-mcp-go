package sessions

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSessionReadRef(t *testing.T) {
	deepLink := "localmcp://open?url=https%3A%2F%2Fappassets.androidplatform.net%2Fremote%2Fchat%2Fwin_94seu4y2hdpr%2Fcodex%2Fsession%2F01a28d39-6e99-7603-8519-b456d225d502"
	ref := ParseSessionReadRef(deepLink, "")
	if ref.Kind != "deep_link" || ref.DeviceID != "win_94seu4y2hdpr" || ref.Engine != "codex" || ref.SessionID != "01a28d39-6e99-7603-8519-b456d225d502" {
		t.Fatalf("unexpected deepLink parse: %+v", ref)
	}

	webURL := "https://mcp.example.com/remote/chat/win_abc/antigravity/session/81327c65-2690-4403-9251-a2b9288f7c93"
	ref2 := ParseSessionReadRef(webURL, "")
	if ref2.Kind != "deep_link" || ref2.DeviceID != "win_abc" || ref2.Engine != "antigravity" || ref2.SessionKey != "antigravity:81327c65-2690-4403-9251-a2b9288f7c93" {
		t.Fatalf("unexpected webURL parse: %+v", ref2)
	}

	rel := ParseSessionReadRef("/remote/chat/claude/session/sess-001", "")
	if rel.Kind != "deep_link" || rel.DeviceID != "" || rel.SessionKey != "claude:sess-001" {
		t.Fatalf("unexpected rel parse: %+v", rel)
	}

	alias := ParseSessionReadRef("ag:142ef5c5", "")
	if alias.Kind != "qualified" || alias.Engine != "antigravity" || alias.SessionID != "142ef5c5" || alias.SessionKey != "antigravity:142ef5c5" {
		t.Fatalf("unexpected alias parse: %+v", alias)
	}

	bare := ParseSessionReadRef("01a28d39-6e99-7603-8519-b456d225d502", "")
	if bare.Kind != "bare" || bare.Engine != "" || bare.SessionID != "01a28d39-6e99-7603-8519-b456d225d502" {
		t.Fatalf("unexpected bare parse: %+v", bare)
	}
}

func TestExtractCleanSessionMessages(t *testing.T) {
	detail := SessionDetail{
		Session: SessionSummary{
			ID:        "codex:sess-1",
			SessionID: "sess-1",
			Engine:    "codex",
			Title:     "Test Session",
		},
		Messages: []MessageTurn{
			{Role: "system", Text: "system prompt noise"},
			{Role: "user", Text: "First question"},
			{Role: "assistant", Text: "", Steps: []ToolCallStep{{Kind: "tool", Name: "run_shell"}}},
			{Role: "assistant", Text: "First answer"},
			{Role: "user", Text: "Second question"},
			{Role: "assistant", Text: strings.Repeat("A", 3000)},
		},
	}

	res := ExtractCleanSessionMessages(detail, 2, 0)
	if !res.OK || res.TotalMessages != 4 || res.ReturnedCount != 2 || !res.HasOlder || res.NextBefore != 3 || !res.Truncated {
		t.Fatalf("unexpected extract result: %+v", res)
	}
	if res.Messages[0].Role != "user" || res.Messages[0].Text != "Second question" {
		t.Fatalf("unexpected first returned message: %+v", res.Messages[0])
	}
	if len([]rune(res.Messages[1].Text)) > defaultMaxMessageChars+1 {
		t.Fatalf("expected truncated message <= %d runes, got %d", defaultMaxMessageChars+1, len([]rune(res.Messages[1].Text)))
	}

	// Paginate backwards using nextBefore=3
	older := ExtractCleanSessionMessages(detail, 10, res.NextBefore)
	if older.ReturnedCount != 2 || older.HasOlder || older.Messages[0].Text != "First question" || older.Messages[1].Text != "First answer" {
		t.Fatalf("unexpected older page: %+v", older)
	}
}

func TestCodexEmptyDraftFilterAndDshProjCacheTitles(t *testing.T) {
	home := t.TempDir()

	// 1. Codex sessions: one empty draft (only session_meta), one active session.
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "20")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	emptyDraft := filepath.Join(codexDir, "rollout-2026-12-20-empty.jsonl")
	if err := os.WriteFile(emptyDraft, []byte(`{"type":"session_meta","payload":{"id":"empty-1","cwd":"E:\\work"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	activeRollout := filepath.Join(codexDir, "rollout-2026-12-20-active.jsonl")
	if err := os.WriteFile(activeRollout, []byte(
		`{"type":"session_meta","payload":{"id":"active-1","cwd":"E:\\work"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"user_message","message":"Fix auth bug"}}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	pc := newTransientPeekCache("")
	codexSessions := scanCodexSessions(home, pc)
	if len(codexSessions) != 1 || codexSessions[0].SessionID != "rollout-2026-12-20-active" {
		t.Fatalf("expected only active Codex session, got %+v", codexSessions)
	}

	// 2. DSH session_projcache title formats: string val + titleSnapshot.val.title
	dshSessDir := filepath.Join(home, ".dsh", "sessions", "ws1")
	dshCacheDir := filepath.Join(home, ".dsh", "storages", "session_projcache", "sessions")
	_ = os.MkdirAll(dshSessDir, 0o755)
	_ = os.MkdirAll(dshCacheDir, 0o755)
	_ = os.WriteFile(filepath.Join(dshSessDir, "sess-str.jsonl"), []byte(`{"type":"meta"}`+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dshCacheDir, "sess-str.json"), []byte(`{"record":{"identity":{"cwd":"E:\\proj-str"},"rows":{"title":{"val":"New String Title"}}}}`), 0o600)
	_ = os.WriteFile(filepath.Join(dshSessDir, "sess-snap.jsonl"), []byte(`{"type":"meta"}`+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dshCacheDir, "sess-snap.json"), []byte(`{"record":{"identity":{"cwd":"E:\\proj-snap"},"rows":{"titleSnapshot":{"val":{"title":"Snapshot Title"}}}}}`), 0o600)

	dshSessions := scanDshSessions(home, pc)
	if len(dshSessions) != 2 {
		t.Fatalf("expected 2 DSH sessions, got %d", len(dshSessions))
	}
	titles := map[string]string{}
	for _, s := range dshSessions {
		titles[s.SessionID] = s.Title
	}
	if titles["sess-str"] != "New String Title" || titles["sess-snap"] != "Snapshot Title" {
		t.Fatalf("unexpected DSH titles: %+v", titles)
	}
}

func TestAntigravityPrefersFullTranscript(t *testing.T) {
	home := t.TempDir()
	logsDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-ag-01", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compactPath := filepath.Join(logsDir, "transcript.jsonl")
	fullPath := filepath.Join(logsDir, "transcript_full.jsonl")
	if err := os.WriteFile(compactPath, []byte(
		`{"role":"user","content":"Tell me everything"}`+"\n"+
			`{"role":"assistant","content":"truncated..."}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(
		`{"role":"user","content":"Tell me everything"}`+"\n"+
			`{"role":"assistant","content":"FULL_UNTRUNCATED_ASSISTANT_ANSWER_98765"}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := PreferFullAntigravityTranscriptPath(compactPath); got != fullPath {
		t.Fatalf("expected PreferFullAntigravityTranscriptPath -> %q, got %q", fullPath, got)
	}

	pc := newTransientPeekCache("")
	list := scanAntigravitySessions(home, pc)
	if len(list) != 1 || list[0].FilePath != fullPath {
		t.Fatalf("expected scanAntigravitySessions to choose transcript_full.jsonl, got %+v", list)
	}

	// ReadSessionDetail via compact path must automatically upgrade and return full text.
	compactSummary := list[0]
	compactSummary.FilePath = compactPath
	detail := ReadSessionDetail(compactSummary, 20)
	foundFull := false
	for _, m := range detail.Messages {
		if strings.Contains(m.Text, "FULL_UNTRUNCATED_ASSISTANT_ANSWER_98765") {
			foundFull = true
		}
	}
	if !foundFull {
		t.Fatalf("expected full assistant answer from transcript_full.jsonl, got %+v", detail.Messages)
	}
}

type sqliteTestTable struct {
	name string
	cols []string
	rows [][]string
}

func buildMultiTableSQLiteDB(tables []sqliteTestTable) []byte {
	const pageSize = 4096
	numPages := 1 + len(tables)
	db := make([]byte, pageSize*numPages)
	copy(db[0:16], "SQLite format 3\x00")
	binary.BigEndian.PutUint16(db[16:18], pageSize)
	db[18] = 1
	db[19] = 1
	db[21] = 64
	db[22] = 32
	db[23] = 32
	binary.BigEndian.PutUint32(db[28:32], uint32(numPages))
	binary.BigEndian.PutUint32(db[40:44], 1)
	binary.BigEndian.PutUint32(db[44:48], 4)
	binary.BigEndian.PutUint32(db[56:60], 1)

	encodeVarint := func(v uint64) []byte {
		if v <= 0x7f {
			return []byte{byte(v)}
		}
		var tmp [9]byte
		n := 0
		for x := v; x > 0; x >>= 7 {
			tmp[n] = byte(x & 0x7f)
			n++
		}
		out := make([]byte, n)
		for i := 0; i < n; i++ {
			b := tmp[n-1-i]
			if i < n-1 {
				b |= 0x80
			}
			out[i] = b
		}
		return out
	}

	encodeRecord := func(types []uint64, bodies [][]byte) []byte {
		var hdr []byte
		for _, t := range types {
			hdr = append(hdr, encodeVarint(t)...)
		}
		totalHdrLen := uint64(len(hdr) + 1)
		if totalHdrLen > 127 {
			totalHdrLen = uint64(len(hdr) + 2)
		}
		rec := append(encodeVarint(totalHdrLen), hdr...)
		for _, b := range bodies {
			rec = append(rec, b...)
		}
		return rec
	}

	writeLeafCells := func(page []byte, hdrOff int, records [][]byte) {
		page[hdrOff] = 0x0d
		binary.BigEndian.PutUint16(page[hdrOff+3:hdrOff+5], uint16(len(records)))
		cellEnd := pageSize
		for i, rec := range records {
			var cell []byte
			cell = append(cell, encodeVarint(uint64(len(rec)))...)
			cell = append(cell, encodeVarint(uint64(i+1))...)
			cell = append(cell, rec...)
			cellEnd -= len(cell)
			copy(page[cellEnd:], cell)
			ptrOff := hdrOff + 8 + i*2
			binary.BigEndian.PutUint16(page[ptrOff:ptrOff+2], uint16(cellEnd))
		}
		binary.BigEndian.PutUint16(page[hdrOff+5:hdrOff+7], uint16(cellEnd))
	}

	schemaRecs := make([][]byte, 0, len(tables))
	for idx, tbl := range tables {
		rootPage := byte(idx + 2)
		colDefs := make([]string, len(tbl.cols))
		for i, c := range tbl.cols {
			colDefs[i] = c + " TEXT"
		}
		createSQL := "CREATE TABLE " + tbl.name + " (" + strings.Join(colDefs, ", ") + ")"
		schemaRecs = append(schemaRecs, encodeRecord(
			[]uint64{
				uint64(len("table")*2 + 13),
				uint64(len(tbl.name)*2 + 13),
				uint64(len(tbl.name)*2 + 13),
				1,
				uint64(len(createSQL)*2 + 13),
			},
			[][]byte{
				[]byte("table"),
				[]byte(tbl.name),
				[]byte(tbl.name),
				{rootPage},
				[]byte(createSQL),
			},
		))

		rowRecs := make([][]byte, 0, len(tbl.rows))
		for _, r := range tbl.rows {
			ts := make([]uint64, len(tbl.cols))
			bs := make([][]byte, len(tbl.cols))
			for i := range tbl.cols {
				v := ""
				if i < len(r) {
					v = r[i]
				}
				ts[i] = uint64(len(v)*2 + 13)
				bs[i] = []byte(v)
			}
			rowRecs = append(rowRecs, encodeRecord(ts, bs))
		}
		pageStart := (idx + 1) * pageSize
		writeLeafCells(db[pageStart:pageStart+pageSize], 0, rowRecs)
	}
	writeLeafCells(db[0:pageSize], 100, schemaRecs)
	return db
}

func TestOpenCodeSQLiteV2SessionScanAndDetail(t *testing.T) {
	home := t.TempDir()
	dbDir := filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbBytes := buildMultiTableSQLiteDB([]sqliteTestTable{
		{
			name: "session_v2",
			cols: []string{"id", "title", "directory", "time_updated", "time_archived"},
			rows: [][]string{
				{"oc-v2-active", "Rune 2.x Session", "/tmp/project", "1766700000000", ""},
				{"oc-v2-archived", "Archived Session", "/tmp/old", "1766700001000", "1766700002000"},
			},
		},
		{
			name: "session_message",
			cols: []string{"id", "session_id", "type", "seq", "data", "time_created"},
			rows: [][]string{
				{"msg-1", "oc-v2-active", "user", "1", `{}`, "1766700000100"},
				{"msg-2", "oc-v2-active", "assistant", "2", `{}`, "1766700000200"},
			},
		},
		{
			name: "session_part",
			cols: []string{"message_id", "session_id", "ordinal", "type", "data"},
			rows: [][]string{
				{"msg-1", "oc-v2-active", "1", "text", `{"text":"Explain OpenCode v2"}`},
				{"msg-2", "oc-v2-active", "1", "text", `{"text":"OpenCode 2.x uses session_v2 tables."}`},
			},
		},
	})
	dbPath := filepath.Join(dbDir, "opencode.db")
	if err := os.WriteFile(dbPath, dbBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	counts := countAllEngineSessions(home)
	if counts["opencode"] != 1 {
		t.Fatalf("expected opencode count=1 (excluding archived), got %d", counts["opencode"])
	}

	list := scanOpenCodeSessions(home, nil)
	if len(list) != 1 || list[0].SessionID != "oc-v2-active" || list[0].Title != "Rune 2.x Session" {
		t.Fatalf("unexpected OpenCode v2 scan result: %+v", list)
	}

	detail := ReadSessionDetail(list[0], 20)
	if len(detail.Messages) != 2 || detail.Messages[0].Text != "Explain OpenCode v2" || detail.Messages[1].Text != "OpenCode 2.x uses session_v2 tables." {
		t.Fatalf("unexpected OpenCode v2 detail messages: %+v", detail.Messages)
	}
}

