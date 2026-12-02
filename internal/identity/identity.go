// Package identity 管理本机在局域网中的稳定身份：一对 Ed25519 密钥，以及由公钥
// 派生出的 PeerID。
//
// 密钥在首次运行时生成并原子写入用户配置目录，之后每次启动读出同一份，因此
// PeerID 跨重启保持不变；删掉密钥文件即换成一个全新身份。
//
// 身份只在本机产生，永不从网络接收。校验他人身份时用 IDFromPublicKey 与 Verify，
// 不要采信报文里自称的 ID：announce 之类的东西任何人都能伪造，只有"能对挑战
// 签出正确名字"才证明对方持有该公钥对应的私钥。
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
	// KeyFileName 是身份密钥文件的文件名，位于配置目录下。
	KeyFileName = "identity.key"
	dirName     = "ghostnet"
)

// Identity 封装 Ed25519 私钥，提供公钥派生、签名与标识能力。
type Identity struct {
	Priv ed25519.PrivateKey
}

// ID 返回由公钥派生的稳定标识符，即 32 位十六进制字符串。
func (id *Identity) ID() string {
	return pubKeyToID(id.PublicKey())
}

// PublicKey 返回与私钥对应的 Ed25519 公钥，长度为 32 字节。
func (id *Identity) PublicKey() ed25519.PublicKey {
	return id.Priv.Public().(ed25519.PublicKey)
}

// Sign 使用私钥对 message 签名，返回 64 字节的 Ed25519 签名。
func (id *Identity) Sign(message []byte) []byte {
	return ed25519.Sign(id.Priv, message)
}

// Verify 用 pub 校验 sig 是否为 message 的有效签名，验证通过时返回 true。
func Verify(pub ed25519.PublicKey, message, sig []byte) bool {
	return ed25519.Verify(pub, message, sig)
}

// PubKeyHex 返回公钥的十六进制字符串，长度为 64 个字符。
func (id *Identity) PubKeyHex() string {
	return hex.EncodeToString(id.PublicKey())
}

// ShortID 截取 id 的前 8 个字符用于展示，长度不足 8 时原样返回。
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// IDFromPublicKey 由公钥派生稳定 ID，供其它包校验身份 ID 与公钥是否自洽。
//
// 它与 Identity.ID 共用同一段派生逻辑，避免出现第二份实现而分叉。
func IDFromPublicKey(pub ed25519.PublicKey) string {
	return pubKeyToID(pub)
}

// pubKeyToID 由公钥计算 ID：对公钥做 SHA-256，取前 16 字节的十六进制。
func pubKeyToID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:16])
}

// ConfigDir 返回 ghostnet 的用户配置目录，不创建也不保证存在。
//
// 它是本程序所有本地状态（身份、日志、将来的备注）的唯一根目录。放在这里是为了
// 让"配置放在哪"只有一处定义——任何别处再手拼一次路径，都会在改名时漏掉。
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("get config dir: %w", err)
	}
	return filepath.Join(base, dirName), nil
}

// LoadOrCreate 从默认配置目录加载身份，首次运行时生成密钥并持久化。
func LoadOrCreate() (*Identity, error) {
	dir, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	return loadOrCreate(dir)
}

// loadOrCreate 在 dir 目录下加载或创建密钥，与默认目录解耦以便独立测试。
func loadOrCreate(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", dir, err)
	}

	keyPath := filepath.Join(dir, KeyFileName)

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
