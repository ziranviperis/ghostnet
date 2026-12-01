package discovery

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ziranviperis/ghostnet/internal/identity"
)

// newTestIdentity 生成一个随机身份，避免测试去读写真实的配置目录。
func newTestIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return &identity.Identity{Priv: priv}
}

// flipHexBit 换掉十六进制串的首字符，得到一个格式合法但与原值不同的 ID。
func flipHexBit(s string) string {
	b := []byte(s)
	if b[0] == '0' {
		b[0] = '1'
	} else {
		b[0] = '0'
	}
	return string(b)
}

// TestNewAnnounce 验证构造函数把版本、ID、公钥与入参都填到位了。
func TestNewAnnounce(t *testing.T) {
	id := newTestIdentity(t)
	a := NewAnnounce(id, "节点-α", 9000)

	if a.V != Version {
		t.Errorf("V = %d, want %d", a.V, Version)
	}
	if a.ID != id.ID() {
		t.Errorf("ID = %q, want %q", a.ID, id.ID())
	}
	if !bytes.Equal(a.Pub, id.PublicKey()) {
		t.Errorf("Pub = %x, want %x", a.Pub, id.PublicKey())
	}
	if a.Name != "节点-α" {
		t.Errorf("Name = %q, want %q", a.Name, "节点-α")
	}
	if a.Port != 9000 {
		t.Errorf("Port = %d, want 9000", a.Port)
	}
	if err := a.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

// TestNewAnnounceDoesNotValidate 记录一条有意为之的契约：构造函数只负责填派生字段，
// 不做校验。非法参数（端口为 0、名字超长）要到 Marshal 时才暴露，这样构造函数
// 可以返回裸值，调用点不必处理构造错误。
//
// 若有人想给 NewAnnounce 加校验，应当先看到这条测试，意识到那是一个需要讨论的决定。
func TestNewAnnounceDoesNotValidate(t *testing.T) {
	id := newTestIdentity(t)
	a := NewAnnounce(id, "", 0)

	if a.V != Version || a.ID != id.ID() {
		t.Fatalf("派生字段未填充: %+v", a)
	}
	if err := a.Validate(); err == nil {
		t.Fatal("Validate() = nil, 期望端口 0 被拒绝")
	}
}

// TestValidate 逐个校验项验证，并覆盖各字段的边界值。
func TestValidate(t *testing.T) {
	id := newTestIdentity(t)
	valid := NewAnnounce(id, "node", 9000)

	// wantErr 是期望错误信息里出现的子串；为空表示期望校验通过。
	// 用子串而不是布尔值，是为了钉住"因为正确的原因被拒绝"：只判断 err != nil
	// 的话，某个用例被别的原因拒绝时测试照样会绿。
	tests := []struct {
		name    string
		mutate  func(a *Announce)
		wantErr string
	}{
		{name: "原样通过"},
		{name: "版本为 0", mutate: func(a *Announce) { a.V = 0 }, wantErr: "unsupported version"},
		{name: "版本高于当前", mutate: func(a *Announce) { a.V = Version + 1 }, wantErr: "unsupported version"},
		{name: "公钥为空", mutate: func(a *Announce) { a.Pub = nil }, wantErr: "invalid public key size"},
		{name: "公钥短一字节", mutate: func(a *Announce) { a.Pub = a.Pub[:ed25519.PublicKeySize-1] }, wantErr: "invalid public key size"},
		{name: "公钥长一字节", mutate: func(a *Announce) { a.Pub = append(a.Pub, 0x00) }, wantErr: "invalid public key size"},
		{name: "ID 为空", mutate: func(a *Announce) { a.ID = "" }, wantErr: "invalid id"},
		{name: "ID 短一字符", mutate: func(a *Announce) { a.ID = a.ID[:len(a.ID)-1] }, wantErr: "invalid id"},
		{name: "ID 全大写", mutate: func(a *Announce) { a.ID = strings.Repeat("A", 32) }, wantErr: "invalid id"},
		{name: "ID 含非十六进制字符", mutate: func(a *Announce) { a.ID = strings.Repeat("g", 32) }, wantErr: "invalid id"},
		{name: "ID 与公钥不匹配", mutate: func(a *Announce) { a.ID = flipHexBit(a.ID) }, wantErr: "does not match public key"},
		{name: "端口为 0", mutate: func(a *Announce) { a.Port = 0 }, wantErr: "port must not be 0"},
		{name: "端口取最大值", mutate: func(a *Announce) { a.Port = 65535 }},
		{name: "名字为空", mutate: func(a *Announce) { a.Name = "" }},
		{name: "名字恰好 MaxNameLen", mutate: func(a *Announce) { a.Name = strings.Repeat("a", MaxNameLen) }},
		{name: "名字超过 MaxNameLen 一字节", mutate: func(a *Announce) { a.Name = strings.Repeat("a", MaxNameLen+1) }, wantErr: "name too long"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := valid
			if tc.mutate != nil {
				tc.mutate(&a)
			}
			err := a.Validate()

			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() = nil, want an error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Validate() = %q, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

// TestMarshalUnmarshalRoundTrip 验证编解码互逆，且再编码得到完全相同的字节。
func TestMarshalUnmarshalRoundTrip(t *testing.T) {
	id := newTestIdentity(t)
	a := NewAnnounce(id, "节点-α", 9000)

	b, err := Marshal(a)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if len(b) > MaxAnnounceSize {
		t.Fatalf("len = %d, want <= %d", len(b), MaxAnnounceSize)
	}

	got, err := Unmarshal(b)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.V != a.V || got.ID != a.ID || got.Name != a.Name || got.Port != a.Port || !bytes.Equal(got.Pub, a.Pub) {
		t.Errorf("got %+v, want %+v", got, a)
	}

	again, err := Marshal(got)
	if err != nil {
		t.Fatalf("Marshal after Unmarshal: %v", err)
	}
	if !bytes.Equal(again, b) {
		t.Errorf("re-encoded bytes differ:\n got %s\nwant %s", again, b)
	}
}

// TestMarshalRejectsInvalid 验证 Marshal 把 Validate 的错误透出来，不会编码非法报文。
func TestMarshalRejectsInvalid(t *testing.T) {
	id := newTestIdentity(t)
	a := NewAnnounce(id, "node", 9000)
	a.Port = 0

	if _, err := Marshal(a); err == nil {
		t.Fatal("Marshal() = nil error, 期望拒绝端口为 0 的报文")
	}
}

// TestMarshalWorstCaseEscaping 验证最坏转义情况：名字全是 <，每个都被编码成六字节的
// \u003c，报文体积约为 MaxNameLen 的六倍，但仍然是合法且可编码的。
func TestMarshalWorstCaseEscaping(t *testing.T) {
	id := newTestIdentity(t)
	a := NewAnnounce(id, "", 9000)
	a.Name = strings.Repeat("<", MaxNameLen)

	b, err := Marshal(a)
	if err != nil {
		t.Fatalf("max-length escaped name must still marshal: %v", err)
	}
	if len(b) > MaxAnnounceSize {
		t.Errorf("len = %d, want <= %d", len(b), MaxAnnounceSize)
	}

	escaped := `\u003c`
	if n := strings.Count(string(b), escaped); n != MaxNameLen {
		t.Errorf("escaped sequences = %d, want %d", n, MaxNameLen)
	}
	t.Logf("最坏转义报文 %d 字节，上界 %d 字节", len(b), MaxAnnounceSize)

	got, err := Unmarshal(b)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.Name != a.Name {
		t.Errorf("Name round-trip = %q, want %q", got.Name, a.Name)
	}
}

// TestUnmarshalRejectsOversize 验证超过 MaxAnnounceSize 的输入在解码之前就被拒绝。
func TestUnmarshalRejectsOversize(t *testing.T) {
	if _, err := Unmarshal(make([]byte, MaxAnnounceSize+1)); err == nil {
		t.Fatal("oversized datagram must be rejected, got nil")
	}
}

// TestUnmarshalRejectsGarbage 验证空输入、非 JSON、以及语义不合法的报文都会被拒绝。
func TestUnmarshalRejectsGarbage(t *testing.T) {
	for _, in := range [][]byte{nil, {}, []byte("not json"), []byte("{}"), []byte("[]")} {
		if _, err := Unmarshal(in); err == nil {
			t.Errorf("Unmarshal(%q) = nil error, want an error", in)
		}
	}
}

// TestUnmarshalIgnoresUnknownFields 验证未知字段被忽略，旧版本节点能读新版本报文。
func TestUnmarshalIgnoresUnknownFields(t *testing.T) {
	id := newTestIdentity(t)
	a := NewAnnounce(id, "node", 9000)

	b, err := Marshal(a)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal to map: %v", err)
	}
	m["future_field"] = "should be ignored"
	widened, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}

	got, err := Unmarshal(widened)
	if err != nil {
		t.Fatalf("Unmarshal with unknown field: %v", err)
	}
	if got.ID != a.ID {
		t.Errorf("ID = %q, want %q", got.ID, a.ID)
	}
}
