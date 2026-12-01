// Package protocol 定义节点之间在 TCP 上交换的报文格式。
//
// 一条消息编码为"一行 JSON 加一个换行"，接收方以换行符切分。这不是多余的包装：
// TCP 是字节流，读一次不等于一条消息，两条相邻消息会被合并、一条长消息会被切断，
// 所以必须有一个显式的边界标记。选换行而不是长度前缀，是因为 JSON 编码后不含裸
// 换行，且报文对人和 nc 之类的工具都可读。
//
// 以换行结尾是硬性约束：没有结尾换行的数据视为不完整并丢弃，而不是尝试解析。
package protocol

import (
	"bufio"
	"encoding/json"
	"io"
)

// Message 是节点间传输的单条消息，按换行分隔的 JSON 编码。
type Message struct {
	Type string `json:"type"`
	From string `json:"from"`
	Body string `json:"body"`
}

// WriteMessage 将 msg 序列化为 JSON 并追加换行后写入 w。
//
// 序列化或写入失败时返回对应的错误。
func WriteMessage(w io.Writer, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

// ReadMessage 从 r 读取一条以换行结尾的消息并解析。
//
// 缺少结尾换行的消息被视为不完整，此时返回错误而不做解析。
func ReadMessage(r *bufio.Reader) (Message, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return Message{}, err
	}
	var m Message
	if jerr := json.Unmarshal([]byte(line), &m); jerr != nil {
		return Message{}, jerr
	}
	return m, nil
}
