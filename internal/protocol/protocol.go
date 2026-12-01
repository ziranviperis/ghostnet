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

// WriteMessage 将消息序列化为 JSON 并追加换行后写出。
// @param  w   目标写入端
// @param  msg 待发送消息
// @return 写入失败时返回错误
func WriteMessage(w io.Writer, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

// ReadMessage 读取一条以换行结尾的消息并解析；缺少结尾换行的消息视为不完整而丢弃。
// @param  r 带缓冲的读取器
// @return 解析出的消息；读取或解析失败时返回错误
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
