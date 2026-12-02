package admin

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAIModelRouterBlockUpdateJSON(t *testing.T) {
	for _, raw := range []string{
		`{"openai_model_router_block":null}`,
		`{"openai_model_router_block":{}}`,
		`{"openai_model_router_block":{"enabled":true}}`,
		`{"openai_model_router_block":{"rules":[]}}`,
		`{"openai_model_router_block":{"enabled":false,"rules":null}}`,
		`{"openai_model_router_block":{"enabled":true,"rules":[{"request_model":"a","response_model":" b"}]}}`,
	} {
		var req UpdateOpenAISettingsRequest
		require.Error(t, json.Unmarshal([]byte(raw), &req), raw)
	}
	previous := &service.SystemSettings{OpenAIModelRouterBlock: service.OpenAIModelRouterBlockConfig{Enabled: true, Rules: []service.OpenAIModelRouterBlockRule{{RequestModel: "a", ResponseModel: "b", CooldownMinutes: 10}}}}
	var req UpdateOpenAISettingsRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &req))
	require.Nil(t, req.OpenAIModelRouterBlock.Config)
	var target service.SystemSettings
	applyAdminOpenAISettingsUpdate(&target, previous, req)
	require.Equal(t, previous.OpenAIModelRouterBlock, target.OpenAIModelRouterBlock)
	target.OpenAIModelRouterBlock.Rules[0].RequestModel = "changed"
	require.Equal(t, "a", previous.OpenAIModelRouterBlock.Rules[0].RequestModel)
	require.NoError(t, json.Unmarshal([]byte(`{"openai_model_router_block":{"enabled":false,"rules":[{"request_model":"a","response_model":"b"}]}}`), &req))
	applyAdminOpenAISettingsUpdate(&target, previous, req)
	require.False(t, target.OpenAIModelRouterBlock.Enabled)
	require.Len(t, target.OpenAIModelRouterBlock.Rules, 1)
	require.NoError(t, json.Unmarshal([]byte(`{"openai_model_router_block":{"enabled":true,"rules":[]}}`), &req))
	applyAdminOpenAISettingsUpdate(&target, previous, req)
	require.True(t, target.OpenAIModelRouterBlock.Enabled)
	require.Empty(t, target.OpenAIModelRouterBlock.Rules)
	require.NotNil(t, target.OpenAIModelRouterBlock.Rules)
}

func TestOpenAIModelRouterBlockDTO(t *testing.T) {
	settings := &service.SystemSettings{OpenAIModelRouterBlock: service.OpenAIModelRouterBlockConfig{Enabled: true, Rules: []service.OpenAIModelRouterBlockRule{{RequestModel: "a", ResponseModel: "b", CooldownMinutes: 10}}}}
	openAI := buildOpenAISettingsDTO(settings)
	require.Equal(t, settings.OpenAIModelRouterBlock, openAI.OpenAIModelRouterBlock)
	var system dto.SystemSettings
	applyOpenAISettingsToSystemSettingsDTO(&system, settings)
	require.Equal(t, settings.OpenAIModelRouterBlock, system.OpenAIModelRouterBlock)
	encoded, err := json.Marshal(openAI)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &fields))
	require.JSONEq(t, `{"enabled":true,"rules":[{"request_model":"a","response_model":"b","cooldown_minutes":10}]}`, string(fields[service.SettingKeyOpenAIModelRouterBlock]))
	openAI.OpenAIModelRouterBlock.Rules[0].ResponseModel = "changed"
	require.Equal(t, "b", settings.OpenAIModelRouterBlock.Rules[0].ResponseModel)
	defaults := buildOpenAISettingsDTO(nil)
	encoded, err = json.Marshal(defaults.OpenAIModelRouterBlock)
	require.NoError(t, err)
	require.JSONEq(t, `{"enabled":false,"rules":[]}`, string(encoded))
}
