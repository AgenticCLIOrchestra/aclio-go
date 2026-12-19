package claudeevent

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseUser(t *testing.T) {
	tests := []struct {
		name string
		line string
		want UserEvent
	}{
		{
			"tool results",
			`{"type":"user","session_id":"s-1","message":{"role":"user","content":[` +
				`{"type":"tool_result","tool_use_id":"toolu_1","content":"ok","is_error":false},` +
				`{"type":"tool_result","tool_use_id":"toolu_2","content":"blocked","is_error":true},` +
				`{"type":"something_new","whatever":1}]}}`,
			UserEvent{Message: UserMessage{
				Role: "user",
				Content: []UserContentBlock{
					{Type: BlockToolResult, ToolUseID: "toolu_1", Content: "ok"},
					{Type: BlockToolResult, ToolUseID: "toolu_2", Content: "blocked", IsError: true},
					{Type: "something_new"},
				},
			}},
		},
		{
			"tool result content as an array, beside a string denial",
			`{"type":"user","message":{"role":"user","content":[` +
				`{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"result from an MCP tool"}]},` +
				`{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":"Claude requested permissions to use Bash, but you haven't granted it yet."}]}}`,
			UserEvent{Message: UserMessage{
				Role: "user",
				Content: []UserContentBlock{
					{
						Type: BlockToolResult, ToolUseID: "t1", Content: "result from an MCP tool",
						ContentBlocks: []ToolResultContent{{Type: "text", Text: "result from an MCP tool"}},
					},
					{Type: BlockToolResult, ToolUseID: "t2", IsError: true, Content: "Claude requested permissions to use Bash, but you haven't granted it yet."},
				},
			}},
		},
		{
			"array content joins its non-blank text items",
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":[` +
				`{"type":"text","text":"a"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},` +
				`{"type":"text","text":"  "},{"type":"text","text":"b"}]}]}}`,
			UserEvent{Message: UserMessage{
				Content: []UserContentBlock{{
					Type: BlockToolResult, ToolUseID: "t1", IsError: true, Content: "a\nb",
					ContentBlocks: []ToolResultContent{{Type: "text", Text: "a"}, {Type: "image"}, {Type: "text", Text: "  "}, {Type: "text", Text: "b"}},
				}},
			}},
		},
		{
			"empty array content",
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[]}]}}`,
			UserEvent{Message: UserMessage{
				Content: []UserContentBlock{{Type: BlockToolResult, ToolUseID: "t1", ContentBlocks: []ToolResultContent{}}},
			}},
		},
		{
			"absent and null content",
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"},{"type":"tool_result","tool_use_id":"t2","content":null}]}}`,
			UserEvent{Message: UserMessage{
				Content: []UserContentBlock{{Type: BlockToolResult, ToolUseID: "t1"}, {Type: BlockToolResult, ToolUseID: "t2"}},
			}},
		},
		{
			"a block that doesn't match keeps what decodes, beside its siblings",
			`{"type":"user","message":{"content":[` +
				`{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":42},` +
				`{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":7}]},` +
				`{"type":"tool_result","tool_use_id":3,"is_error":true,"content":"x"},` +
				`"not an object",` +
				`null,` +
				`{"type":"tool_result","tool_use_id":"t5","content":"ok"}]}}`,
			UserEvent{Message: UserMessage{
				Content: []UserContentBlock{
					{Type: BlockToolResult, ToolUseID: "t1", IsError: true},
					{Type: BlockToolResult, ToolUseID: "t2"},
					{Type: BlockToolResult, IsError: true},
					{},
					{},
					{Type: BlockToolResult, ToolUseID: "t5", Content: "ok"},
				},
			}},
		},
		{
			"empty content",
			`{"type":"user","message":{"role":"user","content":[]}}`,
			UserEvent{Message: UserMessage{Role: "user", Content: []UserContentBlock{}}},
		},
		{
			"no message",
			`{"type":"user"}`,
			UserEvent{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseUser([]byte(tt.line))
			if err != nil {
				t.Fatalf("ParseUser: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseUser =\n %#v\nwant\n %#v", got, tt.want)
			}
		})
	}
}

func TestParseUserErrors(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		notUser bool
	}{
		{"malformed JSON", `{"type":"user"`, false},
		{"message of the wrong shape", `{"type":"user","message":"hi"}`, false},
		{"content of the wrong shape", `{"type":"user","message":{"content":"hi"}}`, false},
		{"role of the wrong shape", `{"type":"user","message":{"role":1,"content":[]}}`, false},
		{"another type", `{"type":"assistant","message":{}}`, true},
		{"no type", `{"message":{}}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseUser([]byte(tt.line))
			if err == nil {
				t.Fatalf("ParseUser = %#v, want an error", got)
			}
			if errors.Is(err, ErrNotUser) != tt.notUser {
				t.Errorf("errors.Is(err, ErrNotUser) = %v, want %v (err: %v)", !tt.notUser, tt.notUser, err)
			}
		})
	}
}
