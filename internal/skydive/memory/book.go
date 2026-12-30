package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Book has everyone's memory, a file for each in one folder.
// When Dir is empty, defaultDir() under the user's config directory is used.
type Book struct {
	Dir string

	mu     sync.Mutex
	stores map[string]*Store
	tasks  map[string]*Tasks
}

func defaultDir() string {
	if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
		return filepath.Join(cfg, "localmcp", "skydive-memory")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "localmcp", "skydive-memory")
	}
	return filepath.Join(os.TempDir(), "localmcp-skydive-memory")
}

func (b *Book) root() string {
	if strings.TrimSpace(b.Dir) != "" {
		return b.Dir
	}
	return defaultDir()
}

// Store is ChatGPT's memory of what these words name together: whose it
// is, and the account it is with.
func (b *Book) Store(of ...string) *Store {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.open()
	p := b.name("chatgpt-", of) + ".jsonl"
	if b.stores[p] == nil {
		b.stores[p] = Open(p)
	}
	return b.stores[p]
}

// Tasks are what another vendor's models were asked, as Store is.
func (b *Book) Tasks(of ...string) *Tasks {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.open()
	p := b.name("tasks-", of) + ".json"
	if b.tasks[p] == nil {
		b.tasks[p] = OpenTasks(p)
	}
	return b.tasks[p]
}

func (b *Book) name(kind string, of []string) string {
	sum := sha256.Sum256([]byte(strings.Join(of, "\x00")))
	return filepath.Join(b.root(), kind+hex.EncodeToString(sum[:12]))
}

func (b *Book) open() {
	if b.stores != nil {
		return
	}
	b.stores, b.tasks = map[string]*Store{}, map[string]*Tasks{}
	d := b.root()
	l, _ := os.ReadDir(d)
	for _, e := range l {
		if i, err := e.Info(); err == nil && time.Since(i.ModTime()) > Days*24*time.Hour {
			_ = os.Remove(filepath.Join(d, e.Name()))
		}
	}
}

// Kept reports whether any memory files exist in Book's directory.
func (b *Book) Kept() bool {
	l, _ := os.ReadDir(b.root())
	return len(l) > 0
}

// Forget removes all remembered sessions and tasks in Book's directory.
func (b *Book) Forget() error {
	b.mu.Lock()
	b.stores = nil
	b.tasks = nil
	d := b.root()
	b.mu.Unlock()
	return os.RemoveAll(d)
}

// Kept reports whether anything is remembered in the default directory.
func Kept() bool {
	var b Book
	return b.Kept()
}

// Forget removes everything in the default directory.
func Forget() error {
	var b Book
	return b.Forget()
}
