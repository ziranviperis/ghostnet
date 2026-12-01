package identity

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

const (
	keyFileName = "identity.key"
	dirName     = "ghostnet"
)

// Identity 封装 Ed25519 私钥，提供公钥派生、签名与标识能力。
type Identity struct {
	Priv ed25519.PrivateKey
}

// ID 返回由公钥派生的稳定标识符。
// @return 32 位十六进制 ID
func (id *Identity) ID() string {
	return pubKeyToID(id.PublicKey())
}

// PublicKey 返回与私钥对应的 Ed25519 公钥。
// @return 32 字节公钥
func (id *Identity) PublicKey() ed25519.PublicKey {
	return id.Priv.Public().(ed25519.PublicKey)
}

// Sign 使用私钥对消息进行签名。
// @param  message 待签名的原始字节
// @return 64 字节 Ed25519 签名
func (id *Identity) Sign(message []byte) []byte {
	return ed25519.Sign(id.Priv, message)
}

// Verify 使用给定公钥校验签名。
// @param  pub     验签用公钥
// @param  message 原始消息
// @param  sig     待校验签名
// @return 签名有效返回 true
func Verify(pub ed25519.PublicKey, message, sig []byte) bool {
	return ed25519.Verify(pub, message, sig)
}

// PubKeyHex 返回公钥的十六进制字符串。
// @return 64 位十六进制字符串
func (id *Identity) PubKeyHex() string {
	return hex.EncodeToString(id.PublicKey())
}

// ShortID 截取 ID 前 8 个字符用于展示。
// @param  id 完整 ID
// @return 截断后的 ID（长度 ≤ 8）
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// pubKeyToID 由公钥计算 ID：SHA-256 取前 16 字节的十六进制。
// @param  pub 公钥
// @return 32 位十六进制 ID
func pubKeyToID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:16])
}

// LoadOrCreate 从默认配置目录加载身份，首次运行时生成并持久化。
// @return 身份对象；失败时返回错误
func LoadOrCreate() (*Identity, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("get config dir: %w", err)
	}
	return loadOrCreate(filepath.Join(base, dirName))
}

// loadOrCreate 在指定目录下加载或创建密钥，逻辑可独立测试。
// @param  dir 密钥存放目录
// @return 身份对象；失败时返回错误
func loadOrCreate(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", dir, err)
	}

	keyPath := filepath.Join(dir, keyFileName)

	data, err := os.ReadFile(keyPath)
	if err == nil {
		if len(data) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("invalid private key size: got %d, want %d",
				len(data), ed25519.PrivateKeySize)
		}
		return &Identity{Priv: ed25519.PrivateKey(data)}, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read private key: %w", err)
	}

	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}

	tmpPath := keyPath + ".tmp"
	if err := os.WriteFile(tmpPath, priv, 0o600); err != nil {
		return nil, fmt.Errorf("write tmp key: %w", err)
	}
	if err := os.Rename(tmpPath, keyPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("rename key: %w", err)
	}

	return &Identity{Priv: priv}, nil
}
