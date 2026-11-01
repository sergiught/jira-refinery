package claude

import (
	"encoding/json"
	"errors"
	"strings"
)

// streamLine is the subset of a stream-json line the runner cares about.
// Fragile fields are raw and decoded separately so that one field of an
// unexpected type cannot drop the whole line.
type streamLine struct {
	Type             string          `json:"type"`
	SessionID        string          `json:"session_id"`
	Error            json.RawMessage `json:"error"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Message          json.RawMessage `json:"message"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

// parser accumulates state across stream-json lines.
type parser struct {
	onEvent    func(Event)
	sessionID  string // latest seen
	sentSess   bool
	sawResult  bool
	authFailed bool
	result     streamLine
}

func (p *parser) emit(e Event) {
	if p.onEvent != nil {
		p.onEvent(e)
	}
}

// feed handles one raw line. Unparseable lines and unknown types are ignored.
func (p *parser) feed(raw []byte) {
	var l streamLine
	if err := json.Unmarshal(raw, &l); err != nil {
		// Tolerate a mistyped field: the others are still populated.
		var ute *json.UnmarshalTypeError
		if !errors.As(err, &ute) {
			return
		}
	}
	if l.SessionID != "" {
		p.sessionID = l.SessionID
		if !p.sentSess {
			p.sentSess = true
			p.emit(Event{Kind: "session", SessionID: l.SessionID})
		}
	}
	switch l.Type {
	case "assistant":
		var e string
		if json.Unmarshal(l.Error, &e) == nil && e == "authentication_failed" {
			p.authFailed = true
		}
		var msg struct {
			Content []contentBlock `json:"content"`
		}
		_ = json.Unmarshal(l.Message, &msg)
		for _, b := range msg.Content {
			switch b.Type {
			case "text":
				p.emit(Event{Kind: "text", Text: b.Text})
			case "tool_use":
				p.emit(Event{Kind: "tool", Text: b.Name})
			}
		}
	case "result":
		p.sawResult = true
		p.result = l
	}
}

// structured applies the notes' rule: structured_output when present and not
// null, otherwise the result string when it is itself valid JSON.
func (p *parser) structured() json.RawMessage {
	if !p.sawResult || p.result.IsError {
		return nil
	}
	if so := p.result.StructuredOutput; len(so) > 0 && string(so) != "null" {
		return so
	}
	if s := strings.TrimSpace(p.result.Result); s != "" && json.Valid([]byte(s)) {
		// A bare JSON scalar such as "42" is not structured output.
		if s[0] == '{' || s[0] == '[' {
			return json.RawMessage(s)
		}
	}
	return nil
}
