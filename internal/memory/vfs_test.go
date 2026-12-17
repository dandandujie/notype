package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"notype/internal/config"
)

func TestVFSEncryptedPersistenceAndContext(t *testing.T) {
	dir := t.TempDir()
	secrets := config.NewMemorySecretStore()

	v, err := NewVFS(dir, secrets)
	if err != nil {
		t.Fatalf("NewVFS: %v", err)
	}

	if _, err := v.Write("preferences.md", "偏好使用中文快捷键提示"); err != nil {
		t.Fatalf("Write preferences: %v", err)
	}
	if _, err := v.Append("memory.md", "Figma 导出使用 Cmd+Shift+E"); err != nil {
		t.Fatalf("Append memory: %v", err)
	}
	if _, err := v.Write("apps/Safari.md", "地址栏快捷键 Cmd+L"); err != nil {
		t.Fatalf("Write app note: %v", err)
	}

	// Verify ciphertext on disk does not contain plaintext.
	rawDisk, err := os.ReadFile(filepath.Join(dir, vfsFileName))
	if err != nil {
		t.Fatalf("read vfs file: %v", err)
	}
	if strings.Contains(string(rawDisk), "Figma") || strings.Contains(string(rawDisk), "Safari") {
		t.Fatalf("expected encrypted vfs on disk, found plaintext")
	}

	// Re-open with same secret store and verify full recovery.
	v2, err := NewVFS(dir, secrets)
	if err != nil {
		t.Fatalf("reopen VFS: %v", err)
	}
	got, err := v2.Read("memory.md")
	if err != nil || !strings.Contains(got, "Cmd+Shift+E") {
		t.Fatalf("expected persisted memory, got %q err=%v", got, err)
	}

	ctxBlock := v2.BuildPromptContext("Safari", 1000)
	if !strings.Contains(ctxBlock, "[preferences.md]") || !strings.Contains(ctxBlock, "[apps/safari.md]") {
		t.Fatalf("unexpected prompt context: %s", ctxBlock)
	}

	// Path traversal must be rejected.
	if _, err := v2.Read("../etc/passwd"); err == nil {
		t.Fatalf("expected path traversal rejection")
	}
	if _, err := v2.Write("random.txt", "nope"); err == nil {
		t.Fatalf("expected unsupported path rejection")
	}
}
