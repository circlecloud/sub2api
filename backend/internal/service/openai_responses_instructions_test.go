//go:build unit

package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMigrateOpenAIResponsesInstructionsModels(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"gpt-6.1-sol", false}, {"gpt-6", false}, {"gpt-5.5", false},
		{"gpt-6.2", false}, {"gpt-6.2-sol", true}, {"gpt-6.2-astra", true}, {"gpt-6.2-astra-max", false},
		{"gpt-6.2-sol-openai-compact", false}, {"gpt-6.3", false}, {"gpt-6.20-sol", false},
		{"gpt-7", false}, {"gpt-7.0", false}, {"gpt-7.0-astra", false}, {"gpt-10.1", false},
		{" openai/GPT_6.2_SOL ", false}, {"GPT 6.2 SOL", false}, {"GPT-6.2-sol", false},
		{"gpt-6.1.20", false}, {"gpt-6.2.1", false}, {"gpt-6.2preview", false},
		{"gpt-6.2.", false}, {"gpt-6.2-", false}, {"gpt-6.x-sol", false},
		{"gpt-6.2e3", false}, {"gpt-6.200000000000000000000", false},
		{"claude-6.2", false}, {"other-gpt-6.2", false}, {"anthropic/gpt-6.2", false},
		{"vendor/openai/gpt-6.2", false}, {"openai/vendor/gpt-6.2", false}, {"", false},
	} {
		t.Run(tc.model, func(t *testing.T) {
			model, err := json.Marshal(tc.model)
			require.NoError(t, err)
			body := []byte(`{"model":` + string(model) + `,"instructions":"rule","input":"hello"}`)
			original := bytes.Clone(body)
			got, err := migrateOpenAIResponsesInstructions(body, "", DefaultOpenAIResponsesDeveloperPrefixModels())
			require.NoError(t, err)
			require.Equal(t, original, body)
			if tc.want {
				require.False(t, gjson.GetBytes(got, "instructions").Exists())
				require.Equal(t, "developer", gjson.GetBytes(got, "input.0.role").String())
				require.Equal(t, "rule", gjson.GetBytes(got, "input.0.content").String())
				require.Equal(t, "user", gjson.GetBytes(got, "input.1.role").String())
				require.Equal(t, "hello", gjson.GetBytes(got, "input.1.content").String())
			} else {
				require.Equal(t, body, got)
				require.Same(t, &body[0], &got[0])
			}
		})
	}
}

func TestMigrateOpenAIResponsesInstructionsConfiguredList(t *testing.T) {
	for _, tc := range []struct {
		name, model, fallback string
		models                []string
		want                  bool
	}{
		{"empty disables default", "gpt-6.2-sol", "", []string{}, false},
		{"nil list disables", "gpt-6.2-sol", "", nil, false},
		{"custom exact", "custom-model", "", []string{"custom-model"}, true},
		{"case sensitive", "Custom-Model", "", []string{"custom-model"}, false},
		{"wire spelling exact", " custom-model", "", []string{"custom-model"}, false},
		{"no wildcard", "gpt-6.2-sol", "", []string{"gpt-6.2-*"}, false},
		{"wire overrides selected alias", "upstream", "selected-alias", []string{"selected-alias"}, false},
		{"wire overrides unselected alias", "upstream", "alias", []string{"upstream"}, true},
		{"missing wire fallback", "", "upstream", []string{"upstream"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"instructions":"rules","input":[]}`)
			if tc.model != "" {
				model, err := json.Marshal(tc.model)
				require.NoError(t, err)
				body = []byte(`{"model":` + string(model) + `,"instructions":"rules","input":[]}`)
			}
			wire, err := migrateOpenAIResponsesInstructions(body, tc.fallback, tc.models)
			require.NoError(t, err)
			require.Equal(t, !tc.want, gjson.GetBytes(wire, "instructions").Exists())
		})
	}
}

func TestMigrateOpenAIResponsesInstructionsInputAndFallback(t *testing.T) {
	for _, tc := range []struct {
		name, body, fallback, want string
	}{
		{"array", `{"model":"gpt-6.2","instructions":"rule","input":[]}`, "", `[{"role":"developer","content":"rule"}]`},
		{"string", `{"model":"gpt-6.2","instructions":"rule","input":""}`, "", `[{"role":"developer","content":"rule"},{"role":"user","content":""}]`},
		{"fallback", `{"instructions":"rule","input":[]}`, "gpt-6.3", `[{"role":"developer","content":"rule"}]`},
		{"actual new", `{"model":"gpt-6.2","instructions":"rule","input":[]}`, "gpt-6.1", `[{"role":"developer","content":"rule"}]`},
		{"actual old", `{"model":"gpt-6.1","instructions":"rule","input":[]}`, "gpt-6.2", ""},
		{"empty model", `{"model":" ","instructions":"rule","input":[]}`, "gpt-6.2", ""},
		{"null model", `{"model":null,"instructions":"rule","input":[]}`, "gpt-6.2", ""},
		{"numeric model", `{"model":62,"instructions":"rule","input":[]}`, "gpt-6.2", ""},
		{"missing input", `{"model":"gpt-6.2","instructions":"rule"}`, "", ""},
		{"null input", `{"model":"gpt-6.2","instructions":"rule","input":null}`, "", ""},
		{"object input", `{"model":"gpt-6.2","instructions":"rule","input":{}}`, "", ""},
		{"number input", `{"model":"gpt-6.2","instructions":"rule","input":42}`, "", ""},
		{"missing instructions", `{"model":"gpt-6.2","input":[]}`, "", ""},
		{"empty instructions", `{"model":"gpt-6.2","instructions":"","input":[]}`, "", ""},
		{"blank instructions", `{"model":"gpt-6.2","instructions":" \n\t","input":[]}`, "", ""},
		{"null instructions", `{"model":"gpt-6.2","instructions":null,"input":[]}`, "", ""},
		{"array instructions", `{"model":"gpt-6.2","instructions":["rule"],"input":[]}`, "", ""},
		{"object instructions", `{"model":"gpt-6.2","instructions":{},"input":[]}`, "", ""},
		{"numeric instructions", `{"model":"gpt-6.2","instructions":42,"input":[]}`, "", ""},
		{"create frame", `{"type":"response.create","instructions":"rule","input":[]}`, "gpt-6.2", `[{"role":"developer","content":"rule"}]`},
		{"update frame", `{"type":"session.update","model":"gpt-6.2","instructions":"rule","input":[]}`, "", ""},
		{"invalid type", `{"type":null,"model":"gpt-6.2","instructions":"rule","input":[]}`, "", ""},
		{"escaped create frame", `{"t\u0079pe":"response.cre\u0061te","mo\u0064el":"gpt-6.2","instructions":"rule","input":[]}`, "", `[{"role":"developer","content":"rule"}]`},
		{"first duplicate type", `{"t\u0079pe":"session.update","type":"response.create","model":"gpt-6.2","instructions":"rule","input":[]}`, "", ""},
		{"first duplicate model", `{"mo\u0064el":"gpt-6.2","model":"gpt-6.1","instructions":"rule","input":[]}`, "", `[{"role":"developer","content":"rule"}]`},
		{"root array", `[]`, "gpt-6.2", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			got, err := migrateOpenAIResponsesInstructions(body, tc.fallback, []string{"gpt-6.2", "gpt-6.3"})
			require.NoError(t, err)
			if tc.want == "" {
				require.Equal(t, body, got)
				require.Same(t, &body[0], &got[0])
			} else {
				require.JSONEq(t, tc.want, gjson.GetBytes(got, "input").Raw)
				require.False(t, gjson.GetBytes(got, "instructions").Exists())
			}
			again, err := migrateOpenAIResponsesInstructions(got, tc.fallback, []string{"gpt-6.2", "gpt-6.3"})
			require.NoError(t, err)
			require.Equal(t, got, again)
		})
	}
	for _, body := range []string{`{"model":"gpt-6.2","instructions":"rule","input":[}`, `{"model":`} {
		for _, models := range [][]string{nil, {"gpt-6.2"}} {
			got, err := migrateOpenAIResponsesInstructions([]byte(body), "gpt-6.2", models)
			require.EqualError(t, err, "migrate responses instructions: invalid JSON")
			require.Nil(t, got)
		}
	}
}

func TestMigrateOpenAIResponsesInstructionsIndexedRetryRestoresSource(t *testing.T) {
	for _, input := range []string{`"hello"`, `[{"role":"developer","content":"history"},{"role":"user","content":"hello"}]`} {
		body := []byte(`{"model":"gpt-6.2-sol","instructions":"rule","truncation":"auto","input":` + input + `,"large":9007199254740993123456789}`)
		wire, err := migrateOpenAIResponsesInstructions(body, "", DefaultOpenAIResponsesDeveloperPrefixModels())
		require.NoError(t, err)
		retry, _, changed, err := normalizeOpenAIResponsesRejectedFieldRetryBodyWithInstructions(400, body, wire, []byte(`{"error":{"code":"unsupported_parameter","param":"truncation","message":"Unsupported parameter: truncation."}}`))
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "rule", gjson.GetBytes(retry, "instructions").String())
		require.Equal(t, input, gjson.GetBytes(retry, "input").Raw)
		require.Equal(t, "9007199254740993123456789", gjson.GetBytes(retry, "large").Raw)
		require.False(t, gjson.GetBytes(retry, "truncation").Exists())
	}
	body := []byte(`{"model":"gpt-6.2-sol","instructions":"rule","input":[{"type":"message","content":"history","status":"keep"},{"type":"reasoning","summary":[],"status":"remove"}]}`)
	wire, err := migrateOpenAIResponsesInstructions(body, "", DefaultOpenAIResponsesDeveloperPrefixModels())
	require.NoError(t, err)
	retry, _, changed, err := normalizeOpenAIResponsesRejectedFieldRetryBodyWithInstructions(400, body, wire, []byte(`{"error":{"code":"unknown_parameter","param":"input[2].status","message":"Unknown parameter: 'input[2].status'."}}`))
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "rule", gjson.GetBytes(retry, "instructions").String())
	require.Len(t, gjson.GetBytes(retry, "input").Array(), 2)
	require.Equal(t, "keep", gjson.GetBytes(retry, "input.0.status").String())
	require.False(t, gjson.GetBytes(retry, "input.1.status").Exists())
	require.Equal(t, "remove", gjson.GetBytes(body, "input.1.status").String())
}

func TestMigrateOpenAIResponsesInstructionsHTTPRetryUsesActualWire(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		models      []string
		shifted     bool
	}{
		{"custom migrated", "custom", []string{"custom"}, true},
		{"default disabled", "gpt-6.2-sol", []string{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"` + tc.model + `","instructions":"rules","input":[{"type":"reasoning","summary":[],"status":"remove"},{"type":"message","content":"hello","status":"keep"}]}`)
			wire, err := migrateOpenAIResponsesInstructions(body, "", tc.models)
			require.NoError(t, err)
			req, err := http.NewRequest(http.MethodPost, "https://example.test/v1/responses", bytes.NewReader(wire))
			require.NoError(t, err)
			param := "input[0].status"
			if tc.shifted {
				param = "input[1].status"
			}
			retry, _, changed, err := normalizeOpenAIResponsesRejectedFieldHTTPRetryBody(400, body, []byte(`{"error":{"code":"unknown_parameter","param":"`+param+`","message":"Unknown parameter: `+param+`."}}`), req)
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, "rules", gjson.GetBytes(retry, "instructions").String())
			require.False(t, gjson.GetBytes(retry, "input.0.status").Exists())
			require.Equal(t, "keep", gjson.GetBytes(retry, "input.1.status").String())
			require.Len(t, gjson.GetBytes(retry, "input").Array(), 2)
		})
	}
}

func TestMigrateOpenAIResponsesInstructionsPreservesInputAndRawFields(t *testing.T) {
	body := []byte(`{"model":"gpt-6.2-sol","instructions":"  rule\n<>&  ","previous_response_id":"resp_previous","unknown":{"id":9007199254740993123456789,"decimal":1.234567890123456789e-30},"input":[{"role":"developer","content":"  rule\n<>&  "},{"type":"function_call_output","call_id":"call_1","output":"ok","number":9007199254740993123456789},{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,eA=="}]}]}`)
	original := bytes.Clone(body)
	got, err := migrateOpenAIResponsesInstructions(body, "", DefaultOpenAIResponsesDeveloperPrefixModels())
	require.NoError(t, err)
	require.Equal(t, original, body)
	require.Equal(t, "resp_previous", gjson.GetBytes(got, "previous_response_id").String())
	require.Equal(t, gjson.GetBytes(body, "unknown").Raw, gjson.GetBytes(got, "unknown").Raw)
	require.Equal(t, "  rule\n<>&  ", gjson.GetBytes(got, "input.0.content").String())
	before := gjson.GetBytes(body, "input").Array()
	after := gjson.GetBytes(got, "input").Array()
	require.Len(t, after, len(before)+1)
	for i := range before {
		require.Equal(t, before[i].Raw, after[i+1].Raw)
	}
	again, err := migrateOpenAIResponsesInstructions(got, "", DefaultOpenAIResponsesDeveloperPrefixModels())
	require.NoError(t, err)
	require.Equal(t, got, again)
	require.Same(t, &got[0], &again[0])
	independent, err := migrateOpenAIResponsesInstructions(body, "", DefaultOpenAIResponsesDeveloperPrefixModels())
	require.NoError(t, err)
	require.Equal(t, got, independent)
}
