package protocol

import (
	"encoding/json"
	"io"
)

type Message struct {
	Type string `json:"type"`
	From string `json:"from"`
	Body string `json:"body"`
}

func WriteMessage(w io.Writer, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}
