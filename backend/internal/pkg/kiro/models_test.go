package kiro

import (
	"encoding/json"
	"testing"
)

func TestDefaultModelsMatchLatestKiroPaidList(t *testing.T) {
	models := DefaultModels()
	wantIDs := []string{
		"auto",
		"claude-opus-4.7",
		"claude-opus-4.6",
		"claude-sonnet-4.6",
		"claude-opus-4.5",
		"claude-sonnet-4.5",
		"claude-sonnet-4",
		"claude-haiku-4.5",
		"deepseek-3.2",
		"minimax-m2.5",
		"minimax-m2.1",
		"glm-5",
		"qwen3-coder-next",
	}
	if len(models) != len(wantIDs) {
		t.Fatalf("DefaultModels size = %d, want %d", len(models), len(wantIDs))
	}
	for i, want := range wantIDs {
		if models[i].ID != want || models[i].Object != "model" || models[i].OwnedBy != "kiro" {
			t.Fatalf("DefaultModels[%d] = %+v, want ID %q kiro model", i, models[i], want)
		}
	}
}

func TestFreeModelsMatchLatestKiroFreeList(t *testing.T) {
	models := FreeModels()
	wantIDs := []string{
		"auto",
		"claude-sonnet-4.5",
		"claude-sonnet-4",
		"claude-haiku-4.5",
		"deepseek-3.2",
		"minimax-m2.5",
		"minimax-m2.1",
		"glm-5",
		"qwen3-coder-next",
	}
	if len(models) != len(wantIDs) {
		t.Fatalf("FreeModels size = %d, want %d", len(models), len(wantIDs))
	}
	for i, want := range wantIDs {
		if models[i].ID != want || models[i].Object != "model" || models[i].OwnedBy != "kiro" {
			t.Fatalf("FreeModels[%d] = %+v, want ID %q kiro model", i, models[i], want)
		}
	}
}

func TestKiroPayloadJSONShape(t *testing.T) {
	payload := &KiroPayload{}
	payload.ConversationState.ChatTriggerType = "MANUAL"
	payload.ConversationState.ConversationID = "conversation-id"
	payload.ConversationState.CurrentMessage.UserInputMessage = KiroUserInputMessage{
		Content: "hello",
		ModelID: "claude-sonnet-4.6",
		Origin:  "AI_EDITOR",
		UserInputMessageContext: &UserInputMessageContext{
			ToolResults: []KiroToolResult{{ToolUseID: "toolu_1", Content: []KiroResultContent{{Text: "result"}}, Status: "success"}},
		},
	}

	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	state := decoded["conversationState"].(map[string]any)
	current := state["currentMessage"].(map[string]any)
	msg := current["userInputMessage"].(map[string]any)
	if msg["content"] != "hello" || msg["modelId"] != "claude-sonnet-4.6" || msg["origin"] != "AI_EDITOR" {
		t.Fatalf("unexpected userInputMessage JSON: %s", string(b))
	}
	ctx := msg["userInputMessageContext"].(map[string]any)
	if _, ok := ctx["toolResults"]; !ok {
		t.Fatalf("missing toolResults in JSON: %s", string(b))
	}
}
