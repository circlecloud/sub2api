package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func sandboxMessageForTest(id, role, text string) map[string]any {
	return map[string]any{"id": id, "author": map[string]any{"role": role}, "channel": "final", "content": map[string]any{"content_type": "text", "parts": []any{text}}}
}

func sandboxDocumentForTest(t *testing.T, cid, userID string, messages ...map[string]any) []byte {
	t.Helper()
	mapping := map[string]any{userID: map[string]any{"parent": nil, "message": sandboxMessageForTest(userID, "user", "draw sandbox:/mnt/data/input.zip")}}
	parent := userID
	for _, message := range messages {
		id := message["id"].(string)
		mapping[id] = map[string]any{"parent": parent, "message": message}
		parent = id
	}
	body, err := json.Marshal(map[string]any{"id": cid, "current_node": parent, "mapping": mapping})
	require.NoError(t, err)
	return body
}

func sandboxObserveForTest(t *testing.T, tracker *openAIWebSandboxTracker, event any) {
	t.Helper()
	body, err := json.Marshal(event)
	require.NoError(t, err)
	tracker.Observe(body)
}

func TestOpenAIWebSandboxSafePaths(t *testing.T) {
	for _, value := range []string{
		"/tmp/a.png", "/mnt/data/../private.zip", "/mnt/data/%2e%2e/private.zip", "/mnt/data/%252e%252e/private.zip", "/mnt/data//x.png", "/mnt/data/./x.png", "/mnt/data/a\\b.png", "/mnt/data/a.png?secret=yes", "/mnt/data/a.png%3fsecret=yes", "/mnt/data/a.png#secret", "/mnt/data/a%00.png", "/mnt/data/a%7f.png", "/mnt/data/a%0a.png", "/mnt/data/a.svg", "/mnt/data/a.html", "/mnt/data/a%zz.png", "/mnt/data/" + strings.Repeat("a", 2048) + ".png",
	} {
		t.Run(value[:min(len(value), 70)], func(t *testing.T) {
			_, ok := normalizeOpenAIWebSandboxPath(value)
			require.False(t, ok)
		})
	}
	for _, value := range []string{"sandbox:/mnt/data/a%20b.PNG", "/mnt/data/result.ppt", "/mnt/data/result.pptx", "/mnt/data/result.psd", "/mnt/data/images.zip"} {
		p, ok := normalizeOpenAIWebSandboxPath(value)
		require.True(t, ok)
		require.True(t, strings.HasPrefix(p, "/mnt/data/"))
	}
}

func TestOpenAIWebSandboxStreamAndDetailCurrentTurn(t *testing.T) {
	messages := []map[string]any{
		sandboxMessageForTest("tool", "tool", "sandbox:/mnt/data/shared.zip sandbox:/mnt/data/b.png"),
		sandboxMessageForTest("final", "assistant", "[shared](sandbox:/mnt/data/shared.zip) sandbox:/mnt/data/c.png"),
	}
	tracker := newOpenAIWebSandboxTracker("user")
	parent := "user"
	for _, message := range messages {
		sandboxObserveForTest(t, tracker, map[string]any{"message": message, "parent_id": parent})
		parent = message["id"].(string)
	}
	expected := []openAIWebSandboxReference{{"conversation", "tool", "/mnt/data/b.png"}, {"conversation", "final", "/mnt/data/shared.zip"}, {"conversation", "final", "/mnt/data/c.png"}}
	require.Equal(t, expected, tracker.References("conversation"))
	body := sandboxDocumentForTest(t, "conversation", "user", messages...)
	require.Equal(t, expected, extractOpenAIWebSandboxReferences(body, "conversation", "user"))
	var document map[string]any
	require.NoError(t, json.Unmarshal(body, &document))
	mapping := document["mapping"].(map[string]any)
	mapping["side"] = map[string]any{"parent": "user", "message": sandboxMessageForTest("side", "assistant", "sandbox:/mnt/data/side.zip")}
	mapping["history"] = map[string]any{"parent": nil, "message": sandboxMessageForTest("history", "assistant", "sandbox:/mnt/data/history.zip")}
	mapping["user"].(map[string]any)["parent"] = "history"
	body, _ = json.Marshal(document)
	require.Equal(t, expected, extractOpenAIWebSandboxReferences(body, "conversation", "user"))
	require.Empty(t, extractOpenAIWebSandboxReferences(body, "other-conversation", "user"))
	require.Empty(t, extractOpenAIWebSandboxReferences(body, "conversation", "other-user"))
	document["current_node"] = "missing"
	body, _ = json.Marshal(document)
	require.Empty(t, extractOpenAIWebSandboxReferences(body, "conversation", "user"))
}

func TestOpenAIWebSandboxGenUILinksAreStaticAndVisible(t *testing.T) {
	for _, language := range []string{"html", "javascript", "jsx", "tsx"} {
		t.Run(language, func(t *testing.T) {
			message := sandboxMessageForTest("final", "assistant", "")
			message["content"] = map[string]any{"content_type": "code", "language": language, "text": `globalThis.GenUI.openUrl("sandbox:/mnt/data/gallery.zip"); throw new Error("never execute");`}
			body := sandboxDocumentForTest(t, "conversation", "user", message)
			require.Len(t, extractOpenAIWebSandboxReferences(body, "conversation", "user"), 1)
		})
	}
	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["channel"] = "analysis" },
		func(m map[string]any) { m["recipient"] = "python.exec" },
		func(m map[string]any) { m["author"] = map[string]any{"role": "user"} },
		func(m map[string]any) {
			m["content"] = map[string]any{"content_type": "code", "language": "python", "text": `print("sandbox:/mnt/data/private.zip")`}
		},
		func(m map[string]any) {
			m["content"] = map[string]any{"content_type": "text", "parts": []any{"```python\nprint('sandbox:/mnt/data/private.zip')\n```"}}
		},
		func(m map[string]any) {
			m["content"] = map[string]any{"content_type": "text", "parts": []any{"done"}}
			m["metadata"] = map[string]any{"download_url": "sandbox:/mnt/data/private.zip"}
		},
	} {
		message := sandboxMessageForTest("output", "assistant", "sandbox:/mnt/data/private.zip")
		mutate(message)
		require.Empty(t, extractOpenAIWebSandboxReferences(sandboxDocumentForTest(t, "conversation", "user", message), "conversation", "user"))
	}
}

func TestOpenAIWebSandboxInlineCodeIsNotADownloadLink(t *testing.T) {
	for _, text := range []string{"Use `print('sandbox:/mnt/data/private.png')`", "Use ``print(`sandbox:/mnt/data/private.png`)``", "Use `print(\n'sandbox:/mnt/data/private.png')`"} {
		message := sandboxMessageForTest("final", "assistant", text+" [download](sandbox:/mnt/data/visible.png)")
		refs := extractOpenAIWebSandboxReferences(sandboxDocumentForTest(t, "conversation", "user", message), "conversation", "user")
		require.Equal(t, []openAIWebSandboxReference{{"conversation", "final", "/mnt/data/visible.png"}}, refs)
	}
	for _, language := range []string{"html", "js", "jsx", "tsx"} {
		text := "```" + language + "\nconst link = `sandbox:/mnt/data/visible.png`;\n```"
		message := sandboxMessageForTest("final", "assistant", text)
		require.Len(t, extractOpenAIWebSandboxReferences(sandboxDocumentForTest(t, "conversation", "user", message), "conversation", "user"), 1)
	}
}

func TestOpenAIWebSandboxTrackerPatchesAndBranchSelection(t *testing.T) {
	tracker := newOpenAIWebSandboxTracker("user")
	sandboxObserveForTest(t, tracker, map[string]any{"o": "add", "v": map[string]any{"conversation_id": "conversation", "message": sandboxMessageForTest("output", "assistant", "")}})
	tracker.Observe([]byte(`{"o":"patch","v":[{"p":"/message/content/parts/0","o":"append","v":"[files](sandbox:/mnt/"}]}`))
	tracker.Observe([]byte(`{"o":"patch","v":[{"p":"/message/content/parts/0","o":"append","v":"data/images.zip)"}]}`))
	require.Equal(t, []openAIWebSandboxReference{{"conversation", "output", "/mnt/data/images.zip"}}, tracker.References("conversation"))
	tracker.Observe([]byte(`{"p":"/message/channel","o":"replace","v":"analysis"}`))
	require.Empty(t, tracker.References("conversation"))
	tracker.Observe([]byte(`{"p":"/message/channel","o":"replace","v":"final"}`))
	sandboxObserveForTest(t, tracker, map[string]any{"message": sandboxMessageForTest("side", "assistant", "sandbox:/mnt/data/side.zip"), "parent_id": "user"})
	tracker.Observe([]byte(`{"current_node":"output"}`))
	require.Equal(t, "/mnt/data/images.zip", tracker.References("conversation")[0].Path)
	require.Empty(t, tracker.References("other-conversation"))
	tracker.Observe([]byte(`[DONE]`))
	tracker.Observe([]byte(`{"current_node":"missing"}`))
	require.Empty(t, tracker.References("conversation"))
}

func TestOpenAIWebSandboxTrackerFullMessageAndArrayPatches(t *testing.T) {
	tracker := newOpenAIWebSandboxTracker("user")
	message := sandboxMessageForTest("output", "assistant", "")
	message["content"].(map[string]any)["parts"] = []any{}
	sandboxObserveForTest(t, tracker, map[string]any{"p": "/message", "o": "add", "v": message})
	tracker.Observe([]byte(`{"o":"patch","v":[{"p":"/message/content/parts/-","o":"add","v":"sandbox:/mnt/data/first.png"},{"p":"/message/content/parts","o":"append","v":["sandbox:/mnt/data/second.png"]}]}`))
	require.Len(t, tracker.References("conversation"), 2)
	tracker.Observe([]byte(`{"p":"/message/content/parts/0","o":"remove"}`))
	require.Equal(t, []openAIWebSandboxReference{{"conversation", "output", "/mnt/data/second.png"}}, tracker.References("conversation"))
	tracker.Observe([]byte(`{"p":"/message/parent_id","o":"replace","v":"unknown"}`))
	require.Empty(t, tracker.References("conversation"))
}

func TestOpenAIWebSandboxUnknownLineageAndCyclesFailClosed(t *testing.T) {
	tracker := newOpenAIWebSandboxTracker("user")
	sandboxObserveForTest(t, tracker, map[string]any{"message": sandboxMessageForTest("output", "assistant", "sandbox:/mnt/data/x.png"), "parent_id": "unknown-history"})
	require.Empty(t, tracker.References("conversation"))
	sandboxObserveForTest(t, tracker, map[string]any{"message": sandboxMessageForTest("other-user", "user", "sandbox:/mnt/data/user.zip")})
	require.Empty(t, tracker.References("conversation"))
	body := []byte(`{"id":"conversation","current_node":"user","mapping":{"user":{"parent":"user","message":{"id":"user","author":{"role":"assistant"},"content":{"content_type":"text","parts":["sandbox:/mnt/data/cycle.zip"]}}}}}`)
	require.Empty(t, extractOpenAIWebSandboxReferences(body, "conversation", "user"))
}

func TestOpenAIWebSandboxTrackerBudgetsRetainedSnapshots(t *testing.T) {
	tracker := newOpenAIWebSandboxTracker("user")
	text := strings.Repeat("x", 100<<10) + " sandbox:/mnt/data/image.png"
	for i := 0; i < 20; i++ {
		sandboxObserveForTest(t, tracker, map[string]any{"message": sandboxMessageForTest("final", "assistant", text)})
	}
	require.False(t, tracker.disabled)
	require.LessOrEqual(t, tracker.contentBytes, openAIWebSandboxMaxContentBytes)
	for i := 0; i < 20; i++ {
		sandboxObserveForTest(t, tracker, map[string]any{"p": "/message/content/parts/0", "o": "replace", "v": text})
	}
	got, _, err := tracker.AssistantText("conversation")
	require.NoError(t, err)
	require.Equal(t, text, got)
	require.Len(t, tracker.References("conversation"), 1)
}

func TestOpenAIWebSandboxAssistantTextKeepsDocumentFences(t *testing.T) {
	tracker := newOpenAIWebSandboxTracker("user")
	text := "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0L1 1\"/></svg>\n```"
	sandboxObserveForTest(t, tracker, map[string]any{"message": sandboxMessageForTest("final", "assistant", text)})
	hidden := sandboxMessageForTest("hidden", "assistant", "do not use this")
	hidden["channel"] = "analysis"
	sandboxObserveForTest(t, tracker, map[string]any{"message": hidden})
	got, id, err := tracker.AssistantText("conversation")
	require.NoError(t, err)
	require.Equal(t, text, got)
	require.Equal(t, "final", id)
	tracker.Observe([]byte(strings.Repeat("x", openAIWebSandboxMaxContentBytes+1)))
	_, _, err = tracker.AssistantText("conversation")
	require.ErrorContains(t, err, "text_tracking_limit")
}
