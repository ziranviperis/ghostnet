package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWriteReplacesExisting 验证覆盖写之后文件里只有新内容。
func TestWriteReplacesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.txt")

	if err := os.WriteFile(path, []byte("旧内容，比新的长很多"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := Write(path, []byte("新"), 0o600); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "新" {
		t.Errorf("内容是 %q，期望 新", got)
	}
}

// TestWriteCreatesFile 验证文件不存在时也能建出来。
func TestWriteCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")

	if err := Write(path, []byte("hello"), 0o600); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("内容是 %q", got)
	}
}

// TestWriteLeavesNoTempFiles 验证成功之后目录里没有残留的临时文件。
func TestWriteLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")

	if err := Write(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("Write: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("目录里有 %v，期望只有目标文件", names)
	}
}
