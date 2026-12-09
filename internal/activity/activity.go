// Package activity keeps a short in-memory log of proxied calls.
package activity

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

type Event struct {
	Time    time.Time `json:"time"`
	Profile string    `json:"profile"`
	Server  string    `json:"server"`
	// IDs key observations so renames keep them.
	ProfileID string `json:"profileId"`
	ServerID  string `json:"serverId"`
	HTTP      string `json:"http"`
	Method    string `json:"method,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Client    string `json:"client,omitempty"`
	Status    int    `json:"status"`
	Duration  int64  `json:"durationMs"`
	Error     string `json:"error,omitempty"`
}

type Log struct {
	mu     sync.Mutex
	events []Event
	max    int
}

func NewLog(max int) *Log { return &Log{max: max} }

func (l *Log) Add(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	if len(l.events) > l.max {
		l.events = l.events[len(l.events)-l.max:]
	}
}

// Recent returns events newest first.
func (l *Log) Recent() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Event, len(l.events))
	for i, e := range l.events {
		out[len(l.events)-1-i] = e
	}
	return out
}

// Peek extracts call metadata, including clientInfo.name on initialize only.
// JSON-RPC batches report their first message.
func Peek(body []byte) (method, tool, client string) {
	var msg struct {
		Method string `json:"method"`
		Params struct {
			Name       string `json:"name"`
			ClientInfo struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		} `json:"params"`
	}
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var batch []json.RawMessage
		if json.Unmarshal(body, &batch) != nil || len(batch) == 0 {
			return "", "", ""
		}
		body = batch[0]
	}
	if json.Unmarshal(body, &msg) != nil {
		return "", "", ""
	}
	if msg.Method == "tools/call" {
		tool = msg.Params.Name
	}
	if msg.Method == "initialize" {
		client = msg.Params.ClientInfo.Name
	}
	return msg.Method, tool, client
}
