package claudeevent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// TypeUser is the stream line type of a user event. In a stream these carry
// the results of the model's tool calls back to it.
const TypeUser = "user"

// BlockToolResult is the content block type of a tool call's result in a user
// message. Untyped, so it compares directly with UserContentBlock.Type.
const BlockToolResult = "tool_result"

// UserEvent is one user line of the stream.
type UserEvent struct {
	Message UserMessage `json:"message"`
}

// UserMessage is the message inside a UserEvent.
//
// Its blocks are decoded one by one: a block whose fields don't match
// UserContentBlock keeps those of Type, ToolUseID and IsError that do (a block
// that isn't a JSON object is left zero), so the other blocks, and the
// block's own refusal, aren't lost.
type UserMessage struct {
	Role    string             `json:"role"`
	Content []UserContentBlock `json:"content"`
}

// UnmarshalJSON decodes a UserMessage, tolerating blocks that don't match
// UserContentBlock (see UserMessage). It fails when the message isn't an
// object, its role isn't a string or its content isn't an array.
func (m *UserMessage) UnmarshalJSON(data []byte) error {
	if isNull(data) {
		return nil
	}
	var msg struct {
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return err
	}
	decoded := UserMessage{Role: msg.Role}
	if msg.Content != nil {
		decoded.Content = make([]UserContentBlock, len(msg.Content))
		for i, raw := range msg.Content {
			decoded.Content[i] = decodeUserBlock(raw)
		}
	}
	*m = decoded
	return nil
}

// decodeUserBlock decodes one block of a UserMessage. When the block doesn't
// match UserContentBlock, it keeps whichever of type, tool_use_id and is_error
// decode on their own.
func decodeUserBlock(raw json.RawMessage) UserContentBlock {
	var block UserContentBlock
	if err := json.Unmarshal(raw, &block); err == nil {
		return block
	}
	block = UserContentBlock{}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return block
	}
	var typ, toolUseID string
	var isError bool
	if json.Unmarshal(fields["type"], &typ) == nil {
		block.Type = typ
	}
	if json.Unmarshal(fields["tool_use_id"], &toolUseID) == nil {
		block.ToolUseID = toolUseID
	}
	if json.Unmarshal(fields["is_error"], &isError) == nil {
		block.IsError = isError
	}
	return block
}

// UserContentBlock is one block of a UserMessage. For BlockToolResult,
// ToolUseID names the tool call, Content is its output and IsError is set
// when the call failed or was refused.
//
// A tool result's content is either a string or, as MCP tools and some
// built-in tools return it, an array of content blocks (type "text", "image",
// "document", …). A string is kept in Content, with ContentBlocks nil. An
// array is kept in ContentBlocks, and Content is then the text of its
// non-blank "text" items joined with "\n" (other items add nothing). An absent
// or null content leaves both empty.
type UserContentBlock struct {
	Type          string              `json:"type"`
	Content       string              `json:"content"`
	ContentBlocks []ToolResultContent `json:"-"`
	IsError       bool                `json:"is_error"`
	ToolUseID     string              `json:"tool_use_id"`
}

// ToolResultContent is one item of a tool result's content when it is an
// array (see UserContentBlock). Text is set for items of type "text"; items of
// other types (e.g. "image") keep only Type.
type ToolResultContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// UnmarshalJSON decodes a UserContentBlock whose content is a string, an
// array of ToolResultContent, null or absent. It fails on content of any other
// shape, or on another field of the wrong type.
func (b *UserContentBlock) UnmarshalJSON(data []byte) error {
	if isNull(data) {
		return nil
	}
	var block struct {
		Type      string          `json:"type"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
		ToolUseID string          `json:"tool_use_id"`
	}
	if err := json.Unmarshal(data, &block); err != nil {
		return err
	}
	decoded := UserContentBlock{Type: block.Type, IsError: block.IsError, ToolUseID: block.ToolUseID}
	content := bytes.TrimSpace(block.Content)
	switch {
	case len(content) == 0 || isNull(content):
	case content[0] == '[':
		if err := json.Unmarshal(content, &decoded.ContentBlocks); err != nil {
			return fmt.Errorf("tool result content: %w", err)
		}
		decoded.Content = toolResultText(decoded.ContentBlocks)
	default:
		if err := json.Unmarshal(content, &decoded.Content); err != nil {
			return fmt.Errorf("tool result content: %w", err)
		}
	}
	*b = decoded
	return nil
}

// toolResultText joins the text of the non-blank "text" items of items with
// "\n".
func toolResultText(items []ToolResultContent) string {
	var parts []string
	for _, item := range items {
		if item.Type == BlockText && strings.TrimSpace(item.Text) != "" {
			parts = append(parts, item.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func isNull(data []byte) bool {
	return bytes.Equal(bytes.TrimSpace(data), []byte("null"))
}

// ErrNotUser is returned by ParseUser for a line whose type isn't "user".
var ErrNotUser = errors.New("not a user event")

// ParseUser decodes one stream line holding a user event. It fails on
// malformed JSON, on a line of another type, or on a message that isn't an
// object, whose role isn't a string or whose content isn't an array. A block
// that doesn't match UserContentBlock doesn't fail it: the block keeps the
// fields that do decode (see UserMessage), and the other blocks decode as
// usual.
func ParseUser(raw []byte) (UserEvent, error) {
	var event struct {
		Type string `json:"type"`
		UserEvent
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return UserEvent{}, fmt.Errorf("parse user event: %w", err)
	}
	if event.Type != TypeUser {
		return UserEvent{}, fmt.Errorf("parse user event: %w (type %q)", ErrNotUser, event.Type)
	}
	return event.UserEvent, nil
}
