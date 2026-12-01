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
