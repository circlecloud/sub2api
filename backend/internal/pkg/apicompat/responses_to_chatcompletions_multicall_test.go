package apicompat

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBufferedResponseAccumulator_InterleavedToolCalls(t *testing.T) {
	for _, kind := range []string{"function_call", "custom_tool_call"} {
		t.Run(kind, func(t *testing.T) {
			acc := NewBufferedResponseAccumulator()
			deltaType, doneType := "response.function_call_arguments.delta", "response.function_call_arguments.done"
			if kind == "custom_tool_call" {
				deltaType, doneType = "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done"
			}
			// Each call starts streaming before later added events grow the slice.
			for i := 0; i < 6; i++ {
				acc.ProcessEvent(&ResponsesStreamEvent{
					Type: "response.output_item.added", OutputIndex: i + 2,
					Item: &ResponsesOutput{Type: kind, CallID: fmt.Sprintf("call_%d", i), Name: "lookup"},
				})
				acc.ProcessEvent(&ResponsesStreamEvent{Type: deltaType, OutputIndex: i + 2, Delta: `{"id":`})
			}
			// Resume earlier calls after the slice has grown, before any done reset.
			for i := 0; i < 6; i++ {
				acc.ProcessEvent(&ResponsesStreamEvent{Type: deltaType, OutputIndex: i + 2, Delta: fmt.Sprintf("%d}", i)})
			}
			output := acc.BuildOutput()
			require.Len(t, output, 6)
			for i := range output {
				require.Equal(t, fmt.Sprintf("call_%d", i), output[i].CallID)
				require.Equal(t, "lookup", output[i].Name)
				require.Equal(t, fmt.Sprintf(`{"id":%d}`, i), output[i].Arguments)
				event := &ResponsesStreamEvent{Type: doneType, OutputIndex: i + 2}
				completed := fmt.Sprintf(`{"id":%d,"complete":true}`, i)
				if kind == "custom_tool_call" {
					event.Input = completed
				} else {
					event.Arguments = completed
				}
				acc.ProcessEvent(event)
			}
			output = acc.BuildOutput()
			for i := range output {
				require.Equal(t, fmt.Sprintf(`{"id":%d,"complete":true}`, i), output[i].Arguments)
			}
			if kind == "function_call" {
				response := &ResponsesResponse{Output: []ResponsesOutput{
					{Type: "function_call", CallID: "call_5"},
					{Type: "function_call", CallID: "call_0"},
				}}
				acc.SupplementResponseOutput(response)
				require.Equal(t, output[5].Arguments, response.Output[0].Arguments)
				require.Equal(t, output[0].Arguments, response.Output[1].Arguments)
			}
		})
	}
}
