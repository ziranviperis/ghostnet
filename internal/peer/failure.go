package peer

// Failure 说明一次发送为什么失败，界面据此决定标记的醒目程度。
//
// 三种原因的后果完全不同，所以不能都用同一个红点糊过去：
//
//   - 连不上：对端关了或网络不通，等一会儿再试就行；
//   - 认证失败：对面在，但不是它自称的那个人，或者版本对不上——这是安全事件；
//   - 全在冷却：这一轮根本没尝试，什么也不用做，过几秒自己会好。
type Failure uint8

const (
	// FailureNone 表示没有失败。
	FailureNone Failure = iota

	// FailureUnreachable 表示连不上：对端没开，或者路不通。
	FailureUnreachable

	// FailureAuth 表示握手没通过。
	//
	// 它比连不上严重得多：连不上只说明对方不在，认证失败说明对方在、而且说得出话，
	// 只是证明不了它是它自称的那个人。
	FailureAuth

	// FailureCooldown 表示所有地址都刚失败过，这一轮没有尝试。
	FailureCooldown
)

// String 返回给人看的原因，用于界面上的说明行。
func (f Failure) String() string {
	switch f {
	case FailureNone:
		return ""
	case FailureUnreachable:
		return "连不上"
	case FailureAuth:
		return "认证失败"
	case FailureCooldown:
		return "地址都在冷却中"
	default:
		return "发送失败"
	}
}
