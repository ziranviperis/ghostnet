// Package persist 把运行时状态落到磁盘：每个对端的聊天记录，以及手动添加的节点。
//
// 两条硬规矩：
//
//   - **聊天记录用追加写**，不用 bufio.Writer。缓冲意味着进程被强杀时最后几条消息
//     直接消失；追加写最坏只丢半行，恢复时丢掉解析不了的那一行即可。
//   - **peers.json 用临时文件 + rename**。它是整体重写，崩在写入中间会丢掉整张表。
//
// 落盘是明文。线路加密不等于磁盘加密，拿到磁盘的人不受那套握手保护——这一点在
// README 与 docs/m2-design.md 里都写明了。
package persist

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

// Version 是两个文件共用的格式版本。现在加一行成本为零，将来迁移时救命。
const Version = 1

const (
	historyDirName = "history"
	peersFileName  = "peers.json"

	// maxHistoryBytes 是单个聊天记录文件的上限，超过就重写保留尾部。
	maxHistoryBytes = 1 << 20 // 1 MiB
	// historyKeepBytes 是重写时保留的尾部大小。
	historyKeepBytes = 512 << 10 // 512 KiB
)

// Entry 是一条聊天记录。
type Entry struct {
	At   time.Time
	Self bool // 自己发的
	Body string
}

// Dir 是落盘目录。零值不可用，必须用 Open 构造。
type Dir struct {
	root string
}

// Open 准备落盘目录，并在需要时创建 history/ 子目录。
//
// 只在启用聊天记录时调用：关闭时连目录都不该建出来。
func Open(root string) (Dir, error) {
	if root == "" {
		return Dir{}, errors.New("persist: 配置目录为空")
	}
	if err := os.MkdirAll(filepath.Join(root, historyDirName), 0o700); err != nil {
		return Dir{}, fmt.Errorf("创建历史目录: %w", err)
	}
	return Dir{root: root}, nil
}

// chatLine 是聊天记录的一行。dir 用 "in"/"out" 而不是布尔，纯粹是为了读文件时
// 不用去数 0 和 1。
type chatLine struct {
	V    int    `json:"v"`
	T    int64  `json:"t"`
	Dir  string `json:"dir"`
	Body string `json:"body"`
}

// AppendChat 追加一条聊天记录。
//
// 每条都独立打开、写完就关：不缓冲就没有"忘了 Flush"这一类问题，一条消息一次
// open/write/close 的开销在这个量级上完全看不见。
func (d Dir) AppendChat(peerID string, e Entry) error {
	path, err := d.chatPath(peerID)
	if err != nil {
		return err
	}

	dir := "in"
	if e.Self {
		dir = "out"
	}
	line, err := json.Marshal(chatLine{V: Version, T: e.At.Unix(), Dir: dir, Body: e.Body})
	if err != nil {
		return fmt.Errorf("编码历史记录: %w", err)
	}
	line = append(line, '\n')

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("打开历史文件: %w", err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入历史记录: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭历史文件: %w", err)
	}

	return d.rotate(peerID, path)
}

// LoadChat 读取某个对端的最近 limit 条记录，按时间顺序返回。
//
// 没有文件时返回空而不是错误：没有任何记录是正常状态。无法解析的行被跳过——
// 进程被强杀时最后一行本来就是半截的。
func (d Dir) LoadChat(peerID string, limit int) ([]Entry, error) {
	path, err := d.chatPath(peerID)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取历史文件: %w", err)
	}

	var out []Entry
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec chatLine
		if err := json.Unmarshal(line, &rec); err != nil {
			continue // 半截的尾行
		}
		if rec.V != Version {
			continue
		}
		out = append(out, Entry{
			At:   time.Unix(rec.T, 0),
			Self: rec.Dir == "out",
			Body: rec.Body,
		})
	}

	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// rotate 在文件超过上限时重写，只保留尾部若干字节（对齐到行边界）。
func (d Dir) rotate(peerID, path string) error {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= maxHistoryBytes {
		return nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取历史文件: %w", err)
	}

	keepFrom := len(data) - historyKeepBytes
	if keepFrom < 0 {
		keepFrom = 0
	}
	// 对齐到下一行的开头，避免把某条记录切成两半。
	i := bytes.IndexByte(data[keepFrom:], '\n')
	if i < 0 {
		return nil // 整段没有完整的一行，先不动它
	}
	keepFrom += i + 1

	if err := writeFileAtomic(path, data[keepFrom:]); err != nil {
		return fmt.Errorf("重写历史文件: %w", err)
	}
	return nil
}

// chatPath 返回某个对端的历史文件路径。
//
// peerID 会被拼进文件名，所以必须先验证它确实是身份 ID 的形状。现在的调用方传进来
// 的都是公钥哈希，理论上不可能越界，但把校验放在这里，是为了将来任何新调用方漏了
// 检查也不会写到别的目录去。
func (d Dir) chatPath(peerID string) (string, error) {
	if !isPeerID(peerID) {
		return "", fmt.Errorf("persist: 非法的对端 ID %q", peerID)
	}
	return filepath.Join(d.root, historyDirName, peerID+".jsonl"), nil
}

// isPeerID 判断 s 是否恰为 32 个小写十六进制字符，即身份 ID 的规范形式。
func isPeerID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// peersFile 是 peers.json 的整体结构。
type peersFile struct {
	V     int       `json:"v"`
	Peers []peerRec `json:"peers"`
}

type peerRec struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Endpoints []epRec `json:"endpoints"`
}

type epRec struct {
	Network string `json:"network"`
	Addr    string `json:"addr"`
}

// SavePeers 把节点表写到 peers.json。
//
// 只写手动添加的地址：广播听来的地址是临时的，下次启动会重新听到，落盘只会带出
// 一堆过期的东西。没有任何手动地址时不写文件。
func (d Dir) SavePeers(peers []peer.Peer) error {
	recs := make([]peerRec, 0, len(peers))
	for _, p := range peers {
		rec := peerRec{ID: p.ID, Name: p.Name}
		for _, ep := range p.Endpoints {
			if ep.Source != peer.SourceManual {
				continue
			}
			rec.Endpoints = append(rec.Endpoints, epRec{Network: ep.Network, Addr: ep.Addr})
		}
		if len(rec.Endpoints) == 0 {
			continue
		}
		recs = append(recs, rec)
	}

	if len(recs) == 0 {
		// 没有手动节点时把旧文件删掉，免得重启后恢复出一批早就删掉的地址。
		if err := os.Remove(filepath.Join(d.root, peersFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("删除 peers.json: %w", err)
		}
		return nil
	}

	data, err := json.MarshalIndent(peersFile{V: Version, Peers: recs}, "", "  ")
	if err != nil {
		return fmt.Errorf("编码节点表: %w", err)
	}
	data = append(data, '\n')

	if err := writeFileAtomic(filepath.Join(d.root, peersFileName), data); err != nil {
		return fmt.Errorf("写入 peers.json: %w", err)
	}
	return nil
}

// LoadPeers 读回节点表。文件不存在时返回空。
//
// 恢复出来的地址一律是手动来源、LastSeen 为零：它们在表里只说明"用户登记过这个
// 节点"，不代表对端此刻在线，在线判据看的是最近有没有广播。
func (d Dir) LoadPeers() ([]peer.Peer, error) {
	data, err := os.ReadFile(filepath.Join(d.root, peersFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 peers.json: %w", err)
	}

	var file peersFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("解析 peers.json: %w", err)
	}
	if file.V != Version {
		return nil, fmt.Errorf("peers.json 版本不支持：%d", file.V)
	}

	out := make([]peer.Peer, 0, len(file.Peers))
	for _, rec := range file.Peers {
		if !isPeerID(rec.ID) {
			continue // 文件被改坏时跳过，不让它污染节点表
		}
		p := peer.Peer{ID: rec.ID, Name: rec.Name}
		for _, ep := range rec.Endpoints {
			p.Endpoints = append(p.Endpoints, peer.Endpoint{
				Endpoint: transport.Endpoint{Network: ep.Network, Addr: ep.Addr},
				Source:   peer.SourceManual,
			})
		}
		if len(p.Endpoints) == 0 {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// writeFileAtomic 先写同目录下的临时文件再 rename，保证要么是旧内容、要么是新内容。
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
