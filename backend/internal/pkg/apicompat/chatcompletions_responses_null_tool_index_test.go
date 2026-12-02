package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func feedChatChunks(t *testing.T, state *ChatCompletionsToResponsesBridgeStreamState, chunks []string) []ResponsesStreamEvent {
	t.Helper()
	var events []ResponsesStreamEvent
	for _, payload := range chunks {
		var chunk ChatCompletionsChunk
		require.NoError(t, json.Unmarshal([]byte(payload), &chunk))
		events = append(events, ChatCompletionsStreamChunkToResponsesEvents(&chunk, state)...)
	}
	return events
}

func doneFunctionCalls(events []ResponsesStreamEvent) []*ResponsesOutput {
	var calls []*ResponsesOutput
	for _, e := range events {
		if e.Type == "response.output_item.done" && e.Item != nil && e.Item.Type == "function_call" {
			calls = append(calls, e.Item)
		}
	}
	return calls
}

// Google AI Studio's OpenAI-compatible endpoint streams parallel tool calls
// without an index: each call arrives whole in its own chunk with its own id.
// Treating a missing index as 0 merged both calls into one item whose
// arguments were {"cmd":"ls /tmp"}{"cmd":"date"}, so the stream failed.
func TestStream_ParallelToolCallsWithoutIndexStaySeparate(t *testing.T) {
	state := NewChatCompletionsToResponsesStreamState("gemini-4-neon")
	events := feedChatChunks(t, state, []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":\"ls /tmp\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":\"date\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`,
	})

	require.NoError(t, state.ValidateToolCallArguments())
	events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)

	calls := doneFunctionCalls(events)
	require.Len(t, calls, 2)
	require.Equal(t, "call_a", calls[0].CallID)
	require.JSONEq(t, `{"cmd":"ls /tmp"}`, calls[0].Arguments)
	require.Equal(t, "call_b", calls[1].CallID)
	require.JSONEq(t, `{"cmd":"date"}`, calls[1].Arguments)
}

// Upstreams that omit the index but send the id only on the first chunk (or
// repeat the same id) must still accumulate later fragments into that call.
func TestStream_ToolCallFragmentsWithoutIndexContinueLastCall(t *testing.T) {
	state := NewChatCompletionsToResponsesStreamState("some-model")
	events := feedChatChunks(t, state, []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"ls /tmp\""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})

	require.NoError(t, state.ValidateToolCallArguments())
	events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)

	calls := doneFunctionCalls(events)
	require.Len(t, calls, 1)
	require.Equal(t, "call_a", calls[0].CallID)
	require.JSONEq(t, `{"cmd":"ls /tmp"}`, calls[0].Arguments)
}

// Indexed streams (OpenAI, Unity LiteLLM) keep their exact behavior, including
// interleaved fragments for different indices.
func TestStream_IndexedParallelToolCallsUnchanged(t *testing.T) {
	state := NewChatCompletionsToResponsesStreamState("gpt")
	events := feedChatChunks(t, state, []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":\"date\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"ls\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})

	require.NoError(t, state.ValidateToolCallArguments())
	events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)

	calls := doneFunctionCalls(events)
	require.Len(t, calls, 2)
	byID := map[string]string{}
	for _, c := range calls {
		byID[c.CallID] = c.Arguments
	}
	require.JSONEq(t, `{"cmd":"ls"}`, byID["call_a"])
	require.JSONEq(t, `{"cmd":"date"}`, byID["call_b"])
}

func TestStream_ToolCallSlotMixedIndexFragments(t *testing.T) {
	const parallelStart = `{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}},{"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`
	const finish = `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`
	for _, test := range []struct {
		name   string
		chunks []string
	}{
		{
			name: "parallel omitted indexes",
			chunks: []string{
				parallelStart,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"ls\"}"}},{"function":{"arguments":"\"date\"}"}}]}}]}`,
				finish,
			},
		},
		{
			name: "parallel null indexes",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":null,"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}},{"index":null,"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":null,"function":{"arguments":"\"ls\"}"}},{"index":null,"function":{"arguments":"\"date\"}"}}]}}]}`,
				finish,
			},
		},
		{
			name: "new call after sparse index",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":\"ls\"}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"date\"}"}}]}}]}`,
				finish,
			},
		},
		{
			name: "fragment continues sparse call",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":7,"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"ls\"}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":\"date\"}"}}]}}]}`,
				finish,
			},
		},
		{
			name: "parallel sparse slots follow opening order",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":7,"id":"call_a","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}},{"index":2,"id":"call_b","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"ls\"}"}},{"function":{"arguments":"\"date\"}"}}]}}]}`,
				finish,
			},
		},
		{
			name: "identified fragments arrive out of order",
			chunks: []string{
				parallelStart,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","function":{"arguments":"\"date\"}"}},{"id":"call_a","function":{"arguments":"\"ls\"}"}}]}}]}`,
				finish,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := NewChatCompletionsToResponsesStreamState("gpt")
			events := feedChatChunks(t, state, test.chunks)
			require.Len(t, state.ToolCalls, 2)
			require.NoError(t, state.ValidateToolCallArguments())
			events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)

			calls := doneFunctionCalls(events)
			require.Len(t, calls, 2)
			require.Equal(t, "call_a", calls[0].CallID)
			require.JSONEq(t, `{"cmd":"ls"}`, calls[0].Arguments)
			require.Equal(t, "call_b", calls[1].CallID)
			require.JSONEq(t, `{"cmd":"date"}`, calls[1].Arguments)
		})
	}
}

func TestStream_ToolCallSlotPositionContinuations(t *testing.T) {
	const finish = `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`
	const parallelStart = `{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}},{"id":"call_b","function":{"name":"b","arguments":"{\"b\":"}}]}}]}`
	for _, test := range []struct {
		name   string
		chunks []string
		want   map[string]string
	}{
		{
			name: "parallel batch then singleton anonymous fragment",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}},{"id":"call_b","function":{"name":"b","arguments":"{}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"1}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`, "call_b": `{}`},
		},
		{
			name: "numeric slots take precedence over opening order",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"b","arguments":"{\"b\":"}},{"index":0,"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"1}"}},{"function":{"arguments":"2}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`, "call_b": `{"b":2}`},
		},
		{
			name: "numeric and sparse fallbacks reserve distinct slots",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":7,"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}},{"index":0,"id":"call_b","function":{"name":"b","arguments":"{\"b\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"1}"}},{"function":{"arguments":"2}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":2}`, "call_b": `{"b":1}`},
		},
		{
			name: "sparse parallel batch then singleton fragment",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":7,"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}},{"index":2,"id":"call_b","function":{"name":"b","arguments":"{}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"1}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`, "call_b": `{}`},
		},
		{
			name: "google sequential IDs continue latest call",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","function":{"name":"b","arguments":"{\"b\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"2}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{}`, "call_b": `{"b":2}`},
		},
		{
			name: "new identified singleton starts sequential routing",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{}"}},{"id":"call_b","function":{"name":"b","arguments":"{}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_c","function":{"name":"c","arguments":"{\"c\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"3}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{}`, "call_b": `{}`, "call_c": `{"c":3}`},
		},
		{
			name: "new calls reserve later explicit index",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}},{"index":0,"id":"call_b","function":{"name":"b","arguments":"{\"b\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"1}"}},{"function":{"arguments":"2}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":2}`, "call_b": `{"b":1}`},
		},
		{
			name: "anonymous fallback excludes identified frame slot",
			chunks: []string{
				parallelStart,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"1}"}},{"index":0,"function":{"arguments":"2}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":2}`, "call_b": `{"b":1}`},
		},
		{
			name: "google repeated ID frame stays sequential",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","function":{"name":"b","arguments":"{\"b\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","function":{"arguments":"2"}},{"id":"call_b","function":{"arguments":"0"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{}`, "call_b": `{"b":20}`},
		},
		{
			name: "anonymous call receives real ID",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"name":"a","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"1}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`},
		},
		{
			name: "sparse anonymous call receives real ID",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":7,"function":{"name":"a","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"1}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`},
		},
		{
			name: "parallel anonymous calls receive real IDs",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"name":"a","arguments":"{\"a\":"}},{"function":{"name":"b","arguments":"{\"b\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"1}"}},{"id":"call_b","function":{"arguments":"2}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`, "call_b": `{"b":2}`},
		},
		{
			name: "explicit fragments may share a slot",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1"}},{"index":0,"function":{"arguments":"}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`},
		},
		{
			name: "existing ID fragments may share a slot",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"1"}},{"id":"call_a","function":{"arguments":"}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`},
		},
		{
			name: "new ID fragments may share a frame slot",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"name":"a","arguments":"{\"a\":"}},{"id":"call_a","function":{"arguments":"1}"}}]}}]}`,
			},
			want: map[string]string{"call_a": `{"a":1}`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := NewChatCompletionsToResponsesStreamState("gpt")
			events := feedChatChunks(t, state, append(test.chunks, finish))
			require.Len(t, state.ToolCalls, len(test.want))
			require.NoError(t, state.ValidateToolCallArguments())
			events = append(events, FinalizeChatCompletionsStreamToResponses(state)...)
			calls := doneFunctionCalls(events)
			require.Len(t, calls, len(test.want))
			got := make(map[string]string, len(calls))
			for _, call := range calls {
				got[call.CallID] = call.Arguments
			}
			require.Len(t, got, len(test.want))
			for id, arguments := range test.want {
				require.Contains(t, got, id)
				require.JSONEq(t, arguments, got[id], "tool call %s", id)
			}
		})
	}
}
