package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadMissingFile 验证首次启动时"文件不存在"不是错误。
func TestLoadMissingFile(t *testing.T) {
	c, found, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if found {
		t.Error("文件不存在时 found 应当为 false")
	}
	if c != (Config{}) {
		t.Errorf("配置应当是零值，实际 %+v", c)
	}
}

// TestSaveThenLoad 验证写下去能原样读回。
func TestSaveThenLoad(t *testing.T) {
	root := t.TempDir()

	if err := Save(root, Config{Name: "alpha", Port: 9301}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	c, found, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !found {
		t.Fatal("写完就应当找得到")
	}
	if c.Name != "alpha" || c.Port != 9301 {
		t.Errorf("读回 %+v", c)
	}
}

// TestSaveFillsDefaultPort 验证没给端口时落盘的是默认端口。
func TestSaveFillsDefaultPort(t *testing.T) {
	root := t.TempDir()

	if err := Save(root, Config{Name: "alpha"}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	c, _, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Port != DefaultPort {
		t.Errorf("端口是 %d，期望默认值 %d", c.Port, DefaultPort)
	}
}

// TestLoadTrimsName 验证名字两端的空白被裁掉。
//
// 手写配置文件时很容易多敲一个空格，名字带着空白会一路显示到界面上。
func TestLoadTrimsName(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(Path(root), []byte(`{"v":1,"name":"  alpha  ","port":9000}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	c, _, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Name != "alpha" {
		t.Errorf("名字是 %q，期望 alpha", c.Name)
	}
}

// TestLoadRejectsBadVersion 验证版本不匹配时明确报错，而不是猜着读。
func TestLoadRejectsBadVersion(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(Path(root), []byte(`{"v":99,"name":"alpha","port":9000}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, _, err := Load(root); err == nil {
		t.Error("版本不匹配时应当报错")
	}
}

// TestLoadRejectsBrokenJSON 验证内容损坏时报错。
func TestLoadRejectsBrokenJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(Path(root), []byte(`{"v":1,"name":`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, _, err := Load(root); err == nil {
		t.Error("内容损坏时应当报错")
	}
}

// TestSaveIsAtomic 验证反复写之后目录里没有临时文件残留。
func TestSaveIsAtomic(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 3; i++ {
		if err := Save(root, Config{Name: "alpha", Port: 9000}); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(Path(root)) {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("目录里有 %v，期望只有配置文件", names)
	}
}
