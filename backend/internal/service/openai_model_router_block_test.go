package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func routerBlockTestConfig() OpenAIModelRouterBlockConfig {
	return OpenAIModelRouterBlockConfig{Enabled: true, Rules: []OpenAIModelRouterBlockRule{{RequestModel: "gpt-6-astra", ResponseModel: "gpt-5.6-luna", CooldownMinutes: 10}, {RequestModel: "other", ResponseModel: "different", CooldownMinutes: 10}}}
}

func TestModelRouterBlockExactPairs(t *testing.T) {
	config := routerBlockTestConfig()
	snapshot, err := CompileOpenAIModelRouterBlock(config)
	require.NoError(t, err)
	for _, pair := range []struct {
		request, response string
		match             bool
	}{
		{"gpt-6-astra", "gpt-5.6-luna", true},
		{"gpt-6-astra", "gpt-6-astra", false},
		{"gpt-6-astra-mini", "gpt-5.6-luna", false},
		{"gpt-6-astra", "gpt-5.6-luna-2026-01-01", false},
		{"GPT-6-ASTRA", "gpt-5.6-luna", false},
		{"gpt-6-astra", "GPT-5.6-LUNA", false},
		{"gpt-5.6-luna", "gpt-6-astra", false},
		{"gpt-6-astra", "different", false},
		{"other", "gpt-5.6-luna", false},
		{"gpt-6-astra", " gpt-5.6-luna", false},
		{"", "gpt-5.6-luna", false},
		{"gpt-6-astra", "", false},
	} {
		require.Equal(t, pair.match, snapshot.Matches(pair.request, pair.response), "%+v", pair)
	}
	config.Rules[0].ResponseModel = "changed"
	require.True(t, snapshot.Matches("gpt-6-astra", "gpt-5.6-luna"))
	err = snapshot.Check("gpt-6-astra", "gpt-5.6-luna", "req-1", "resp-1")
	var blocked *ModelRouterBlockedError
	require.True(t, errors.As(fmt.Errorf("forward: %w", err), &blocked))
	require.Equal(t, "req-1", blocked.RequestID)
	require.Equal(t, "resp-1", blocked.ResponseID)
	require.Contains(t, blocked.Error(), "gpt-5.6-luna")
	require.NoError(t, snapshot.Check("my-model", "gpt-5.6-luna", "", ""))
	config.Enabled = false
	disabled, err := CompileOpenAIModelRouterBlock(config)
	require.NoError(t, err)
	require.False(t, disabled.Matches("other", "different"))
	empty, err := CompileOpenAIModelRouterBlock(OpenAIModelRouterBlockConfig{Enabled: true})
	require.NoError(t, err)
	require.False(t, empty.Matches("other", "different"))
	require.False(t, (*ModelRouterBlockSnapshot)(nil).Matches("other", "different"))
}

func TestModelRouterBlockConfigValidation(t *testing.T) {
	for _, raw := range []string{
		`null`, `{}`, `[]`, `true`, `{"enabled":true}`, `{"rules":[]}`,
		`{"enabled":null,"rules":[]}`, `{"enabled":true,"rules":null}`,
		`{"enabled":"true","rules":[]}`, `{"enabled":false,"rules":{}}`,
		`{"enabled":false,"rules":[null]}`,
		`{"enabled":true,"rules":[{"request_model":"a"}]}`,
		`{"enabled":true,"rules":[{"request_model":"a","response_model":3}]}`,
		`{"enabled":true,"rules":[],"unexpected":true}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var config OpenAIModelRouterBlockConfig
			require.Error(t, json.Unmarshal([]byte(raw), &config))
		})
	}
	for _, model := range []string{"", " a", "a ", "\u2003a", "a\u00a0", "a\nb", "a\x00b", "a\x7fb", strings.Repeat("a", 257), strings.Repeat("模", 86), string([]byte{0xff})} {
		config := routerBlockTestConfig()
		config.Rules[0].RequestModel = model
		require.Error(t, config.Validate(), "%q", model)
		config = routerBlockTestConfig()
		config.Rules[0].ResponseModel = model
		require.Error(t, config.Validate(), "%q", model)
	}
	config := routerBlockTestConfig()
	config.Rules = append(config.Rules, config.Rules[0])
	require.Error(t, config.Validate())
	config.Rules = nil
	for i := 0; i < 100; i++ {
		config.Rules = append(config.Rules, OpenAIModelRouterBlockRule{RequestModel: fmt.Sprint(i), ResponseModel: strings.Repeat("a", 256)})
	}
	require.NoError(t, config.Validate())
	config.Rules = append(config.Rules, OpenAIModelRouterBlockRule{RequestModel: "extra", ResponseModel: "x"})
	require.Error(t, config.Validate())
	config.Rules = []OpenAIModelRouterBlockRule{{RequestModel: "custom 模型", ResponseModel: "custom 模型"}}
	require.NoError(t, config.Validate())
	var decoded OpenAIModelRouterBlockConfig
	require.NoError(t, json.Unmarshal([]byte(`{"enabled":false,"rules":[]}`), &decoded))
	require.Empty(t, decoded.Rules)
	require.NotNil(t, decoded.Rules)
}

func TestExtractOpenAIRawResponseModel(t *testing.T) {
	for _, tc := range []struct {
		payload string
		event   bool
		model   string
		found   bool
	}{
		{`{"type":"response.created","response":{"model":"gpt-5.6-luna"}}`, true, "gpt-5.6-luna", true},
		{`{"type":"response.completed","response":{"model":"GPT-5.6-LUNA "}}`, true, "GPT-5.6-LUNA ", true},
		{`{"model":"a","response":{"model":"b"}}`, true, "b", true},
		{`{"model":"a","response":{"model":"b"}}`, false, "a", true},
		{`{"response":{"output":[{"model":"tool-model"}]}}`, true, "", false},
		{`{"output":[{"model":"tool-model"}],"data":[{"model":"nested"}]}`, false, "", false},
		{`{"model":null}`, false, "", false}, {`{"model":123}`, false, "", false},
		{`{"model":""}`, false, "", false}, {`{"model":true}`, false, "", false},
		{`{"model":"top-only"}`, true, "", false}, {`[DONE]`, false, "", false},
		{`{"response":{"model":null}}`, true, "", false},
		{`{"response":{"model":"a"}`, true, "", false},
	} {
		model, found := ExtractOpenAIRawResponseModel([]byte(tc.payload), tc.event)
		require.Equal(t, tc.model, model, tc.payload)
		require.Equal(t, tc.found, found, tc.payload)
	}
}
