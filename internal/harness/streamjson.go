package harness

import (
	"encoding/json"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// resultTerminal recognizes the Claude-flavored stream-json `result` event as a
// native terminal, mapping is_error to the protocol status. Both claude and
// cursor-agent emit this same shape (verified against both CLIs), so the two
// adapters share it. A harness whose native vocabulary differs (codex, gemini)
// will normalize into this shape in its own adapter (spec 02).
func resultTerminal(event []byte) (string, bool) {
	var r struct {
		Type    string `json:"type"`
		IsError bool   `json:"is_error"`
	}
	if json.Unmarshal(event, &r) != nil || r.Type != "result" {
		return "", false
	}
	if r.IsError {
		return protocol.StatusFailure, true
	}
	return protocol.StatusSuccess, true
}
