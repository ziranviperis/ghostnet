package persist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/transport"
)

const idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func testDir(t *testing.T) Dir {
	t.Helper()
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return d
}

// TestAppendAndLoadChat 验证写入的记录能原样读回来，顺序与方向都不丢。
func TestAppendAndLoadChat(t *testing.T) {
	d := testDir(t)
	at := time.Unix(1733151234, 0)

	if err := d.AppendChat(idA, Entry{At: at, Body: "第一条"}); err != nil {
		t.Fatalf("AppendChat: %v", err)
	}
	if err := d.AppendChat(idA, Entry{At: at.Add(time.Second), Self: true, Body: "第二条"}); err != nil {
		t.Fatalf("AppendChat: %v", err)
	}

	got, err := d.LoadChat(idA, 0)
	if err != nil {
		t.Fatalf("LoadChat: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("读回 %d 条，期望 2 条", len(got))
	}
	if got[0].Body != "第一条" || got[0].Self {
		t.Errorf("第一条是 %+v", got[0])
	}
	if got[1].Body != "第二条" || !got[1].Self {
		t.Errorf("第二条是 %+v", got[1])
	}
	if !got[0].At.Equal(at) {
		t.Errorf("时间是 %v，期望 %v", got[0].At, at)
	}
}

// TestLoadChatLimit 验证 limit 只取最近的若干条。
func TestLoadChatLimit(t *testing.T) {
	d := testDir(t)
	now := time.Now()
	for i := 0; i < 10; i++ {
		if err := d.AppendChat(idA, Entry{At: now.Add(time.Duration(i) * time.Second), Body: string(rune('a' + i))}); err != nil {
			t.Fatalf("AppendChat: %v", err)
		}
	}

	got, err := d.LoadChat(idA, 3)
	if err != nil {
		t.Fatalf("LoadChat: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("读回 %d 条，期望 3 条", len(got))
	}
	if got[0].Body != "h" || got[2].Body != "j" {
		t.Errorf("取到的是 %q..%q，期望最近三条", got[0].Body, got[2].Body)
	}
}

// TestLoadChatMissingFile 验证没有记录时返回空而不是错误。
func TestLoadChatMissingFile(t *testing.T) {
	d := testDir(t)
	got, err := d.LoadChat(idA, 10)
	if err != nil {
		t.Fatalf("LoadChat: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("期望空，实际 %d 条", len(got))
	}
}

// TestLoadChatSkipsTornTail 验证被截断的尾行被跳过，前面的记录照常读回。
//
// 进程被强杀时最后一行本来就可能是半截的，这不该让整个文件不可用。
func TestLoadChatSkipsTornTail(t *testing.T) {
	d := testDir(t)
	if err := d.AppendChat(idA, Entry{At: time.Now(), Body: "完整的一条"}); err != nil {
		t.Fatalf("AppendChat: %v", err)
	}

	path := filepath.Join(d.root, historyDirName, idA+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.WriteString(`{"v":1,"t":1733151234,"dir":"in","bo`); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = f.Close()

	got, err := d.LoadChat(idA, 0)
	if err != nil {
		t.Fatalf("LoadChat: %v", err)
	}
	if len(got) != 1 || got[0].Body != "完整的一条" {
		t.Errorf("读回 %+v，期望只保留完整的那一条", got)
	}
}

// TestChatPathRejectsBadID 验证非法 ID 不会被拼进文件名。
func TestChatPathRejectsBadID(t *testing.T) {
	d := testDir(t)
	for _, bad := range []string{"", "abcd", "../../etc/passwd", strings.Repeat("A", 32), strings.Repeat("g", 32)} {
		if _, err := d.chatPath(bad); err == nil {
			t.Errorf("%q 应当被拒绝", bad)
		}
	}
}

// TestSaveAndLoadPeers 验证只落地手动地址，读回来仍是手动来源、也还在"说过话"。
func TestSaveAndLoadPeers(t *testing.T) {
	d := testDir(t)
	now := time.Now()
	spoke := now.Add(-time.Hour)

	peers := []peer.Peer{
		{
			ID:        idA,
			Name:      "alpha",
			LastSpoke: spoke,
			Endpoints: []peer.Endpoint{
				{Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: "10.0.0.1:9000"}, Source: peer.SourceManual, LastSeen: now},
				{Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: "10.0.0.2:9000"}, Source: peer.SourceAnnounce, LastSeen: now},
			},
		},
		{
			ID:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Name: "beta",
			Endpoints: []peer.Endpoint{
				{Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: "10.0.0.3:9000"}, Source: peer.SourceAnnounce, LastSeen: now},
			},
		},
	}

	if err := d.SavePeers(peers); err != nil {
		t.Fatalf("SavePeers: %v", err)
	}

	got, err := d.LoadPeers()
	if err != nil {
		t.Fatalf("LoadPeers: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("读回 %d 个节点，期望 1 个（只有手动地址的那个）", len(got))
	}
	if got[0].ID != idA || got[0].Name != "alpha" {
		t.Errorf("节点是 %+v", got[0])
	}
	if len(got[0].Endpoints) != 1 {
		t.Fatalf("地址有 %d 个，期望 1 个（广播地址不该落盘）", len(got[0].Endpoints))
	}
	if got[0].Endpoints[0].Addr != "10.0.0.1:9000" {
		t.Errorf("地址是 %q", got[0].Endpoints[0].Addr)
	}
	if got[0].Endpoints[0].Source != peer.SourceManual {
		t.Errorf("来源是 %v，期望 manual", got[0].Endpoints[0].Source)
	}
	// 落盘精度只到秒：这个字段用来排序和显示"N 分钟前"，秒以下的差别没有意义。
	if !got[0].LastSpoke.Equal(spoke.Truncate(time.Second)) {
		t.Errorf("LastSpoke = %v，期望 %v", got[0].LastSpoke, spoke.Truncate(time.Second))
	}
}

// TestSavePeersRemovesFileWhenNothingToKeep 验证没有手动节点时会删掉旧文件。
//
// 否则用户删掉一个手动节点、重启后它又冒出来了。
func TestSavePeersRemovesFileWhenNothingToKeep(t *testing.T) {
	d := testDir(t)
	now := time.Now()

	if err := d.SavePeers([]peer.Peer{{
		ID:        idA,
		Name:      "alpha",
		Endpoints: []peer.Endpoint{{Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: "10.0.0.1:9000"}, Source: peer.SourceManual, LastSeen: now}},
	}}); err != nil {
		t.Fatalf("SavePeers: %v", err)
	}

	// 再来一次，这次只剩广播地址。
	if err := d.SavePeers([]peer.Peer{{
		ID:        idA,
		Endpoints: []peer.Endpoint{{Endpoint: transport.Endpoint{Network: transport.NetworkTCP, Addr: "10.0.0.1:9000"}, Source: peer.SourceAnnounce, LastSeen: now}},
	}}); err != nil {
		t.Fatalf("SavePeers: %v", err)
	}

	if _, err := os.Stat(filepath.Join(d.root, peersFileName)); !os.IsNotExist(err) {
		t.Error("没有可保留的手动节点时，peers.json 应当被删掉")
	}
}

// TestLoadPeersMissingFile 验证首次启动（没有文件）时返回空。
func TestLoadPeersMissingFile(t *testing.T) {
	d := testDir(t)
	got, err := d.LoadPeers()
	if err != nil {
		t.Fatalf("LoadPeers: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("期望空，实际 %d 个", len(got))
	}
}

// TestLoadPeersRejectsBadVersion 验证版本不匹配时明确报错，而不是猜着读。
func TestLoadPeersRejectsBadVersion(t *testing.T) {
	d := testDir(t)
	path := filepath.Join(d.root, peersFileName)
	if err := os.WriteFile(path, []byte(`{"v":99,"peers":[]}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := d.LoadPeers(); err == nil {
		t.Error("版本不匹配时应当报错")
	}
}

// TestRotateKeepsTail 验证超过上限之后文件被裁掉、且剩下的仍是完整记录。
func TestRotateKeepsTail(t *testing.T) {
	d := testDir(t)
	// 精度截到秒：JSON 里存的是 Unix 秒，带纳秒的 time.Now 比不回来。
	now := time.Unix(time.Now().Unix(), 0)
	body := strings.Repeat("x", 4096)
	const total = 400 // 约 1.6 MiB，超过 1 MiB 上限

	for i := 0; i < total; i++ {
		if err := d.AppendChat(idA, Entry{At: now.Add(time.Duration(i) * time.Second), Body: body}); err != nil {
			t.Fatalf("第 %d 条: %v", i, err)
		}
	}

	path := filepath.Join(d.root, historyDirName, idA+".jsonl")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size() > maxHistoryBytes {
		t.Errorf("文件仍有 %d 字节，超过了上限 %d", info.Size(), maxHistoryBytes)
	}

	got, err := d.LoadChat(idA, 0)
	if err != nil {
		t.Fatalf("LoadChat: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("裁剪之后不该一条都不剩")
	}
	// 剩下的每一条都必须是完整的：正文长度没被切断。
	for i, e := range got {
		if len(e.Body) != len(body) {
			t.Fatalf("第 %d 条正文长度是 %d，期望 %d（被切断了）", i, len(e.Body), len(body))
		}
	}
	// 尾部保留的应当是最近的那些。
	if !got[len(got)-1].At.Equal(now.Add(time.Duration(total-1) * time.Second)) {
		t.Error("保留的最后一条不是最新的一条")
	}
}
