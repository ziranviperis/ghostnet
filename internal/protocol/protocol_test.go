package protocol

import "testing"

// TestTypeWireValuesAreStable 钉住每种消息类型的线上取值。
//
// 这些数字直接进入加密帧的帧头：旧版本节点会按旧含义解释它们，所以重排或复用
// 号段等于静默地改变协议。这条测试的作用是让"顺手调一下顺序"立刻变成一次失败的
// 构建，而不是一次线上的行为漂移。
func TestTypeWireValuesAreStable(t *testing.T) {
	cases := []struct {
		typ  Type
		want uint8
	}{
		{TypeChat, 1},
		{TypeGreeting, 2},
	}

	for _, tc := range cases {
		if got := uint8(tc.typ); got != tc.want {
			t.Errorf("%v 的线上取值是 %d，期望 %d", tc.typ, got, tc.want)
		}
	}
}

// TestTypeString 验证类型名字可读，且未登记的类型不会被静默显示成空字符串。
func TestTypeString(t *testing.T) {
	cases := []struct {
		typ  Type
		want string
	}{
		{TypeChat, "chat"},
		{TypeGreeting, "greeting"},
		{0, "type(0)"},
		{99, "type(99)"},
	}

	for _, tc := range cases {
		if got := tc.typ.String(); got != tc.want {
			t.Errorf("Type(%d).String() = %q，期望 %q", uint8(tc.typ), got, tc.want)
		}
	}
}
