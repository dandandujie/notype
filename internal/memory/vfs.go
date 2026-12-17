package memory

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"notype/internal/config"
)

const (
	vfsMagic        = "NTVFS01\n"
	maxFileBytes    = 32 * 1024
	DefaultMemory   = "memory.md"
	DefaultPrefs    = "preferences.md"
	DefaultNotes    = "notes.md"
	vfsFileName     = "memory.vfs"
	localKeyName    = ".vfs.key"
	vfsMasterKeyRef = "vfs_master_key"
)

var (
	ErrInvalidPath = errors.New("invalid virtual memory path")
	ErrTooLarge    = errors.New("virtual memory file exceeds 32KB limit")
	slugSanitizer  = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// FileMeta describes one virtual Markdown file inside the encrypted local VFS.
type FileMeta struct {
	Path      string    `json:"path"`
	Version   int       `json:"version"`
	SizeBytes int       `json:"sizeBytes"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type vfsEntry struct {
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type vfsSnapshot struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Files         map[string]vfsEntry `json:"files"`
}

// VFS is a Skydive-aligned local encrypted virtual filesystem for agent memory,
// preferences, task notes, and per-app notes. Uses pure-Go AES-256-GCM + atomic writes
// so it stays 100% CGO_ENABLED=0 cross-platform across macOS, Windows, and Linux.
type VFS struct {
	mu      sync.RWMutex
	dbPath  string
	key     []byte
	entries map[string]vfsEntry
}

// NewVFS opens or initializes an encrypted local VFS in dataDir.
// Pass dataDir == "" for an ephemeral in-memory VFS in tests.
func NewVFS(dataDir string, secrets config.SecretStore) (*VFS, error) {
	v := &VFS{
		entries: map[string]vfsEntry{},
	}

	var err error
	if dataDir != "" {
		if err = os.MkdirAll(dataDir, 0o700); err != nil {
			return nil, fmt.Errorf("create vfs dir: %w", err)
		}
		v.dbPath = filepath.Join(dataDir, vfsFileName)
	}

	v.key, err = resolveOrCreateKey(dataDir, secrets)
	if err != nil {
		return nil, err
	}

	if v.dbPath != "" {
		if err := v.loadLocked(); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}

	// Ensure default Skydive-style virtual files exist cleanly.
	now := time.Now().UTC()
	for _, p := range []string{DefaultMemory, DefaultPrefs, DefaultNotes} {
		if _, ok := v.entries[p]; !ok {
			v.entries[p] = vfsEntry{Path: p, Content: "", Version: 0, UpdatedAt: now}
		}
	}
	return v, nil
}

// NormalizePath validates and normalizes virtual paths to prevent traversal.
// Allowed: memory.md, preferences.md, notes.md, apps/<slug>.md.
func NormalizePath(raw string) (string, error) {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" || strings.Contains(p, "..") {
		return "", ErrInvalidPath
	}
	lower := strings.ToLower(p)
	switch lower {
	case DefaultMemory, DefaultPrefs, DefaultNotes:
		return lower, nil
	}
	if strings.HasPrefix(lower, "apps/") && strings.HasSuffix(lower, ".md") {
		name := strings.TrimSuffix(strings.TrimPrefix(lower, "apps/"), ".md")
		name = slugSanitizer.ReplaceAllString(name, "-")
		name = strings.Trim(name, "-.")
		if name == "" {
			return "", ErrInvalidPath
		}
		return "apps/" + name + ".md", nil
	}
	return "", fmt.Errorf("%w: %q (allowed: memory.md, preferences.md, notes.md, apps/<name>.md)", ErrInvalidPath, raw)
}

// AppNotePath converts an app name into its canonical VFS path (apps/<slug>.md).
func AppNotePath(appName string) string {
	slug := slugSanitizer.ReplaceAllString(strings.ToLower(strings.TrimSpace(appName)), "-")
	slug = strings.Trim(slug, "-.")
	if slug == "" {
		slug = "unknown"
	}
	return "apps/" + slug + ".md"
}

func (v *VFS) Read(path string) (string, error) {
	norm, err := NormalizePath(path)
	if err != nil {
		return "", err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	ent, ok := v.entries[norm]
	if !ok {
		return "", nil
	}
	return ent.Content, nil
}

func (v *VFS) Write(path, content string) (FileMeta, error) {
	norm, err := NormalizePath(path)
	if err != nil {
		return FileMeta{}, err
	}
	if len(content) > maxFileBytes {
		return FileMeta{}, ErrTooLarge
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	prev := v.entries[norm]
	ent := vfsEntry{
		Path:      norm,
		Content:   content,
		Version:   prev.Version + 1,
		UpdatedAt: time.Now().UTC(),
	}
	v.entries[norm] = ent
	if err := v.persistLocked(); err != nil {
		return FileMeta{}, err
	}
	return FileMeta{
		Path:      ent.Path,
		Version:   ent.Version,
		SizeBytes: len(ent.Content),
		UpdatedAt: ent.UpdatedAt,
	}, nil
}

func (v *VFS) Append(path, line string) (FileMeta, error) {
	norm, err := NormalizePath(path)
	if err != nil {
		return FileMeta{}, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return v.Meta(norm)
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	prev := v.entries[norm]
	next := line
	if strings.TrimSpace(prev.Content) != "" {
		next = strings.TrimRight(prev.Content, "\n") + "\n" + line
	}
	if len(next) > maxFileBytes {
		return FileMeta{}, ErrTooLarge
	}
	ent := vfsEntry{
		Path:      norm,
		Content:   next,
		Version:   prev.Version + 1,
		UpdatedAt: time.Now().UTC(),
	}
	v.entries[norm] = ent
	if err := v.persistLocked(); err != nil {
		return FileMeta{}, err
	}
	return FileMeta{
		Path:      ent.Path,
		Version:   ent.Version,
		SizeBytes: len(ent.Content),
		UpdatedAt: ent.UpdatedAt,
	}, nil
}

func (v *VFS) Delete(path string) error {
	norm, err := NormalizePath(path)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if norm == DefaultMemory || norm == DefaultPrefs || norm == DefaultNotes {
		ent := v.entries[norm]
		ent.Content = ""
		ent.Version++
		ent.UpdatedAt = time.Now().UTC()
		v.entries[norm] = ent
	} else {
		delete(v.entries, norm)
	}
	return v.persistLocked()
}

func (v *VFS) Meta(path string) (FileMeta, error) {
	norm, err := NormalizePath(path)
	if err != nil {
		return FileMeta{}, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	ent := v.entries[norm]
	return FileMeta{
		Path:      norm,
		Version:   ent.Version,
		SizeBytes: len(ent.Content),
		UpdatedAt: ent.UpdatedAt,
	}, nil
}

func (v *VFS) List() []FileMeta {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]FileMeta, 0, len(v.entries))
	for _, ent := range v.entries {
		out = append(out, FileMeta{
			Path:      ent.Path,
			Version:   ent.Version,
			SizeBytes: len(ent.Content),
			UpdatedAt: ent.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}

// BuildPromptContext formats non-empty VFS files (preferences, memory, notes, active app note)
// into a bounded block for Tier 2 Planner injection.
func (v *VFS) BuildPromptContext(appName string, maxChars int) string {
	if v == nil {
		return ""
	}
	if maxChars <= 0 {
		maxChars = 1400
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	order := []string{DefaultPrefs, DefaultMemory, DefaultNotes}
	if strings.TrimSpace(appName) != "" {
		order = append(order, AppNotePath(appName))
	}

	var b strings.Builder
	for _, p := range order {
		ent, ok := v.entries[p]
		if !ok {
			continue
		}
		body := strings.TrimSpace(ent.Content)
		if body == "" {
			continue
		}
		section := fmt.Sprintf("[%s] %s\n", p, body)
		if b.Len()+len(section) > maxChars {
			remain := maxChars - b.Len()
			if remain > 24 {
				b.WriteString(section[:remain-3])
				b.WriteString("...")
			}
			break
		}
		b.WriteString(section)
	}
	return strings.TrimSpace(b.String())
}

func (v *VFS) loadLocked() error {
	raw, err := os.ReadFile(v.dbPath)
	if err != nil {
		return err
	}
	if len(raw) < len(vfsMagic)+12 || string(raw[:len(vfsMagic)]) != vfsMagic {
		return errors.New("corrupt encrypted vfs header")
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonceSize := gcm.NonceSize()
	payload := raw[len(vfsMagic):]
	if len(payload) < nonceSize {
		return errors.New("corrupt encrypted vfs payload")
	}
	plain, err := gcm.Open(nil, payload[:nonceSize], payload[nonceSize:], []byte(vfsMagic))
	if err != nil {
		return fmt.Errorf("decrypt vfs: %w", err)
	}
	var snap vfsSnapshot
	if err := json.Unmarshal(plain, &snap); err != nil {
		return fmt.Errorf("decode vfs: %w", err)
	}
	if snap.Files != nil {
		v.entries = snap.Files
	}
	return nil
}

func (v *VFS) persistLocked() error {
	if v.dbPath == "" {
		return nil
	}
	snap := vfsSnapshot{
		SchemaVersion: 1,
		Files:         v.entries,
	}
	plain, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(nil, nonce, plain, []byte(vfsMagic))

	out := make([]byte, 0, len(vfsMagic)+len(nonce)+len(sealed))
	out = append(out, vfsMagic...)
	out = append(out, nonce...)
	out = append(out, sealed...)

	tmp := v.dbPath + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, v.dbPath)
}

func resolveOrCreateKey(dataDir string, secrets config.SecretStore) ([]byte, error) {
	if secrets != nil {
		if encoded, err := secrets.Get(vfsMasterKeyRef); err == nil && encoded != "" {
			if k, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(k) == 32 {
				return k, nil
			}
		}
	}
	if dataDir != "" {
		keyPath := filepath.Join(dataDir, localKeyName)
		if raw, err := os.ReadFile(keyPath); err == nil {
			if k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw))); err == nil && len(k) == 32 {
				return k, nil
			}
		}
	}

	k := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, k); err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(k)
	if secrets != nil {
		if err := secrets.Set(vfsMasterKeyRef, encoded); err == nil {
			return k, nil
		}
	}
	if dataDir != "" {
		keyPath := filepath.Join(dataDir, localKeyName)
		if err := os.WriteFile(keyPath, []byte(encoded), 0o600); err != nil {
			return nil, err
		}
	}
	return k, nil
}
