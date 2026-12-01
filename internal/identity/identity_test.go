package identity

import (
	"os"
	"path/filepath"
	"testing"
)

// TestIDStableAcrossReload 验证同一目录下重复加载得到相同身份 ID。
// @param  t 测试上下文
func TestIDStableAcrossReload(t *testing.T) {
	dir := t.TempDir()

	a, err := loadOrCreate(dir)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	b, err := loadOrCreate(dir)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if a.ID() != b.ID() {
		t.Errorf("ID changed across reload: %q -> %q", a.ID(), b.ID())
	}
}

// TestDifferentDirsGiveDifferentIDs 验证不同目录下生成的身份 ID 互不相同。
// @param  t 测试上下文
func TestDifferentDirsGiveDifferentIDs(t *testing.T) {
	a, err := loadOrCreate(t.TempDir())
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	b, err := loadOrCreate(t.TempDir())
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if a.ID() == b.ID() {
		t.Errorf("two new identities produced the same ID %q", a.ID())
	}
}

// TestCorruptKeyFile 验证密钥文件长度非法时加载会返回错误。
// @param  t 测试上下文
func TestCorruptKeyFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, keyFileName), []byte("too short"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if _, err := loadOrCreate(dir); err == nil {
		t.Fatal("expected an error for a corrupt key file, got nil")
	}
}

// TestSignatureSurvivesReload 验证重新加载身份后旧签名仍能通过校验。
// @param  t 测试上下文
func TestSignatureSurvivesReload(t *testing.T) {
	dir := t.TempDir()

	a, err := loadOrCreate(dir)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}

	msg := []byte("hello ghostnet")
	sig := a.Sign(msg)

	b, err := loadOrCreate(dir) // 重新加载一遍，模拟"下次启动"
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !Verify(b.PublicKey(), msg, sig) {
		t.Fatal("signature made before reload does not verify after reload")
	}
}
