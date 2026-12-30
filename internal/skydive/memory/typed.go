package memory

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/x500x/local-mcp-go/internal/steady"
)

const (
	typedMost  = 100
	typedBytes = 64 << 10
)

type said struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

var typedMu sync.Mutex

func resolveTypedPath(dir string) string {
	if strings.TrimSpace(dir) == "" {
		dir = defaultDir()
	}
	return filepath.Join(dir, "typed.json")
}

// TypedIn returns recent typed prompts in dir, newest first.
func TypedIn(dir string, now time.Time) []string {
	typedMu.Lock()
	defer typedMu.Unlock()
	l, _ := typedAt(resolveTypedPath(dir), now)
	var texts []string
	for _, s := range slices.Backward(l) {
		texts = append(texts, s.Text)
	}
	return texts
}

// Typed returns recent typed prompts in the default directory, newest first.
func Typed(now time.Time) []string { return TypedIn("", now) }

func typedAt(p string, now time.Time) ([]said, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var l []said
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(l, func(s said) bool { return now.Sub(s.At) > Days*24*time.Hour }), nil
}

// AddTypedIn records text in dir's typed.json history.
func AddTypedIn(dir, text string, now time.Time) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	p := resolveTypedPath(dir)
	typedMu.Lock()
	defer typedMu.Unlock()
	l, err := typedAt(p, now)
	if err != nil {
		return err
	}
	l = append(slices.DeleteFunc(l, func(s said) bool { return s.Text == text }), said{now, text})
	from, size := len(l)-1, len(text)
	for from > 0 && len(l)-from < typedMost && size+len(l[from-1].Text) <= typedBytes {
		from--
		size += len(l[from].Text)
	}
	b, err := json.Marshal(l[from:])
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return steady.WriteFile(p, b, 0o600)
}

// AddTyped records text in the default directory.
func AddTyped(text string, now time.Time) error { return AddTypedIn("", text, now) }
