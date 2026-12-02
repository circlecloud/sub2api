package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAIExcelJSONRawFieldsDefaultsAndSelection(t *testing.T) {
	defaults := DefaultOpenAIExcelJSONRawFieldsConfig()
	require.Equal(t, []string{"code", "content", "command", "cmd", "query", "pattern"}, defaults.Code)
	require.Equal(t, []string{}, defaults.References)
	require.Equal(t, []string{"explanation", "description", "path", "cwd", "workdir"}, defaults.ExtendedSummary)
	require.Equal(t, map[string]OpenAIExcelJSONRawFieldGroups{}, defaults.Methods)
	require.NoError(t, defaults.Validate())
	require.Equal(t, defaults, parseOpenAIExcelSettings(nil).JSONRawFields)
	require.Equal(t, defaults, parseOpenAIExcelSettings(map[string]string{SettingKeyOpenAIExcelToolTransport: `{"default":"json","models":{}}`}).JSONRawFields)
	require.Equal(t, defaults, openAIExcelSettingsFromSystem(&SystemSettings{}).JSONRawFields)
	require.Equal(t, defaults, (*SettingService)(nil).GetOpenAIExcelSettings(t.Context()).JSONRawFields)

	leaf := OpenAIExcelJSONRawFieldGroups{Code: []string{"leaf"}, References: []string{"reference"}, ExtendedSummary: []string{}}
	full := OpenAIExcelJSONRawFieldGroups{Code: []string{}, References: []string{}, ExtendedSummary: []string{"full"}}
	config := defaults.Clone()
	config.Methods["Run"] = leaf
	config.Methods["Namespace.Run"] = full
	config.Methods["Other.Run"] = leaf
	require.NoError(t, config.Validate())
	require.Equal(t, full, config.Resolve("NAMESPACE.RUN"))
	require.Equal(t, leaf, config.Resolve("different.run"))
	require.Equal(t, leaf, config.Resolve("run"))
	require.Equal(t, defaults.groups(), config.Resolve("namespace.other"))
	delete(config.Methods, "Run")
	require.Equal(t, defaults.groups(), config.Resolve("different.run"))

	clone := config.Clone()
	clone.Code[0] = "changed"
	clone.ExtendedSummary[0] = "changed"
	clone.Methods["Other.Run"].Code[0] = "changed"
	clone.Methods["Other.Run"].References[0] = "changed"
	clone.Methods["Namespace.Run"].ExtendedSummary[0] = "changed"
	delete(clone.Methods, "Namespace.Run")
	require.Equal(t, "code", config.Code[0])
	require.Equal(t, "explanation", config.ExtendedSummary[0])
	require.Equal(t, "leaf", config.Methods["Other.Run"].Code[0])
	require.Equal(t, "reference", config.Methods["Other.Run"].References[0])
	require.Equal(t, "full", config.Methods["Namespace.Run"].ExtendedSummary[0])
	resolved := config.Resolve("other.run")
	resolved.Code[0], resolved.References[0] = "local", "local"
	require.Equal(t, "leaf", config.Methods["Other.Run"].Code[0])
	require.Equal(t, "reference", config.Methods["Other.Run"].References[0])

	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		var transport OpenAIExcelToolTransportConfig
		raw := fmt.Sprintf(`{"default":%q,"models":{"Exact/ID":%q}}`, protocol, protocol)
		require.NoError(t, json.Unmarshal([]byte(raw), &transport))
		require.Equal(t, protocol, transport.Resolve("Exact/ID"))
	}
}

func TestOpenAIExcelJSONRawFieldsStrictValidation(t *testing.T) {
	for _, raw := range []string{
		`{"code":[],"references":[],"extended_summary":[]}`,
		`{"code":["Code"],"references":["code"],"extended_summary":["a/b"],"methods":{}}`,
		`{"code":[" ","\n","\u0000","😀"],"references":[],"extended_summary":[],"methods":{" ../ método/\n ":{"code":[],"references":[],"extended_summary":[]}}}`,
		`{"code":["\ud83d\ude00"],"references":[],"extended_summary":[]}`,
	} {
		var config OpenAIExcelJSONRawFieldsConfig
		require.NoError(t, json.Unmarshal([]byte(raw), &config), raw)
		require.NoError(t, config.Validate())
		require.NotNil(t, config.Methods)
	}
	for _, raw := range []string{
		`null`, `[]`, `true`, `"fields"`, `{}`,
		`{"code":[],"references":[]}`,
		`{"code":[],"references":[],"extended_summary":[],"unknown":[]}`,
		`{"code":[],"references":[],"extended_summary":[],"code":[]}`,
		`{"code":null,"references":[],"extended_summary":[]}`,
		`{"code":{},"references":[],"extended_summary":[]}`,
		`{"code":[1],"references":[],"extended_summary":[]}`,
		`{"code":[null],"references":[],"extended_summary":[]}`,
		`{"code":[""],"references":[],"extended_summary":[]}`,
		`{"code":["a","a"],"references":[],"extended_summary":[]}`,
		`{"code":["a"],"references":["a"],"extended_summary":[]}`,
		`{"code":[],"references":["a"],"extended_summary":["a"]}`,
		`{"code":["a/b"],"references":[],"extended_summary":[]}`,
		`{"code":[],"references":["a/b"],"extended_summary":[]}`,
		`{"code":["\ud800"],"references":[],"extended_summary":[]}`,
		`{"code":["\udc00"],"references":[],"extended_summary":[]}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":null}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":[]}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":{}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":null}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[],"extra":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[],"code":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":["a"],"references":["a"],"extended_summary":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"":{"code":[],"references":[],"extended_summary":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"r*n":{"code":[],"references":[],"extended_summary":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run?":{"code":[],"references":[],"extended_summary":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"\ud800":{"code":[],"references":[],"extended_summary":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[]},"run":{"code":[],"references":[],"extended_summary":[]}}}`,
		`{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[]},"RUN":{"code":[],"references":[],"extended_summary":[]}}}`,
		"{\"code\":[\"\xff\"],\"references\":[],\"extended_summary\":[]}",
	} {
		t.Run(raw, func(t *testing.T) {
			var config OpenAIExcelJSONRawFieldsConfig
			require.Error(t, json.Unmarshal([]byte(raw), &config))
		})
	}
}

func TestOpenAIExcelJSONRawFieldsUnicodeMethodMatching(t *testing.T) {
	config := DefaultOpenAIExcelJSONRawFieldsConfig()
	groups := OpenAIExcelJSONRawFieldGroups{Code: []string{"value"}, References: []string{}, ExtendedSummary: []string{}}
	config.Methods["İ"] = groups
	config.Methods["i"] = OpenAIExcelJSONRawFieldGroups{Code: []string{}, References: []string{}, ExtendedSummary: []string{}}
	require.NoError(t, config.Validate())
	require.Equal(t, groups, config.Resolve("tools.i\u0307"))
	config.Methods["i\u0307"] = groups
	require.Error(t, config.Validate())
	delete(config.Methods, "i\u0307")
	config.Methods["ΟΣ"] = groups
	require.NoError(t, config.Validate())
	require.Equal(t, groups, config.Resolve("tools.ος"))
	config.Methods["ος"] = groups
	require.Error(t, config.Validate())
}

func TestOpenAIExcelJSONRawFieldsBounds(t *testing.T) {
	config := DefaultOpenAIExcelJSONRawFieldsConfig()
	config.Code = []string{strings.Repeat("😀", 128)}
	require.NoError(t, config.Validate())
	config.Code[0] += "x"
	require.Error(t, config.Validate())
	config.Code = []string{string([]byte{0xff})}
	require.Error(t, config.Validate())
	config.Code = []string{}
	for i := 0; i < 64; i++ {
		config.Code = append(config.Code, fmt.Sprint(i))
	}
	require.NoError(t, config.Validate())
	config.Code = append(config.Code, "65")
	require.Error(t, config.Validate())
	config.Code = []string{}
	groups := OpenAIExcelJSONRawFieldGroups{Code: []string{}, References: []string{}, ExtendedSummary: []string{}}
	for i := 0; i < 32; i++ {
		config.Methods[fmt.Sprint(i)] = groups
	}
	require.NoError(t, config.Validate())
	config.Methods["33"] = groups
	require.Error(t, config.Validate())
	config.Methods = map[string]OpenAIExcelJSONRawFieldGroups{strings.Repeat("界", 128): groups}
	require.NoError(t, config.Validate())
	config.Methods = map[string]OpenAIExcelJSONRawFieldGroups{strings.Repeat("界", 129): groups}
	require.Error(t, config.Validate())
	config.Methods = map[string]OpenAIExcelJSONRawFieldGroups{string([]byte{0xff}): groups}
	require.Error(t, config.Validate())
	large := groups.Clone()
	for i := 0; i < 64; i++ {
		large.Code = append(large.Code, strings.Repeat("😀", 126)+fmt.Sprintf("%02d", i))
		large.References = append(large.References, strings.Repeat("界", 126)+fmt.Sprintf("%02d", i))
		large.ExtendedSummary = append(large.ExtendedSummary, strings.Repeat("文", 126)+fmt.Sprintf("%02d", i))
	}
	config.Methods = map[string]OpenAIExcelJSONRawFieldGroups{"one": large}
	require.NoError(t, config.Validate())
	config.Methods["two"] = large
	require.Error(t, config.Validate())
}

func TestOpenAIExcelJSONRawFieldsInputPresence(t *testing.T) {
	for _, raw := range []string{`{}`, `{"value":null}`, `{"value":{"code":[],"references":[],"extended_summary":[]}}`} {
		var request struct {
			Value OpenAIExcelJSONRawFieldsInput `json:"value"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &request))
		if raw == `{}` {
			require.Nil(t, request.Value.Config)
		} else if raw == `{"value":null}` {
			require.Equal(t, DefaultOpenAIExcelJSONRawFieldsConfig(), *request.Value.Config)
		} else {
			require.Empty(t, request.Value.Config.Code)
			require.Empty(t, request.Value.Config.ExtendedSummary)
		}
	}
	var request struct {
		Value OpenAIExcelJSONRawFieldsInput `json:"value"`
	}
	require.Error(t, json.Unmarshal([]byte(`{"value":null,"value":null}`), &request))
}

func TestOpenAIExcelJSONRawFieldsPersistenceAndSnapshots(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		t.Run(entry, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
			svc := NewSettingService(repo, &config.Config{})
			update := svc.UpdateSettings
			if entry == "openai" {
				update = svc.UpdateOpenAISettings
			}
			defaults := DefaultOpenAIExcelJSONRawFieldsConfig()
			require.Equal(t, defaults, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields)
			loaded, err := svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			require.False(t, loaded.OpenAIExcelJSONRawFieldsSet)
			loaded.OpenAIExcelJSONRawFields.Code[0] = "not-an-update"
			require.NoError(t, update(t.Context(), loaded))
			require.NotContains(t, repo.values, SettingKeyOpenAIExcelJSONRawFields)
			require.Equal(t, defaults, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields)

			replacement := defaults.Clone()
			replacement.Code = []string{"source"}
			replacement.References = []string{"ref"}
			replacement.Methods["Tools.Run"] = OpenAIExcelJSONRawFieldGroups{Code: []string{"method"}, References: []string{"method_ref"}, ExtendedSummary: []string{}}
			loaded, err = svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			loaded.OpenAIExcelJSONRawFields, loaded.OpenAIExcelJSONRawFieldsSet = &replacement, true
			require.NoError(t, update(t.Context(), loaded))
			inFlight := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, replacement, inFlight.JSONRawFields)
			snapshot := svc.GetOpenAIExcelSettings(t.Context())
			snapshot.JSONRawFields.Code[0] = "local"
			snapshot.JSONRawFields.Methods["Tools.Run"].References[0] = "local"
			require.Equal(t, replacement, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields)
			copied := &SystemSettings{}
			copyOpenAISettings(copied, loaded)
			require.False(t, copied.OpenAIExcelJSONRawFieldsSet)
			copied.OpenAIExcelJSONRawFields.Methods["Tools.Run"].Code[0] = "local"
			require.Equal(t, "method", replacement.Methods["Tools.Run"].Code[0])
			stored := repo.values[SettingKeyOpenAIExcelJSONRawFields]
			loaded, err = svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			loaded.OpenAIExcelBlankDeltaThreshold = 24
			require.NoError(t, update(t.Context(), loaded))
			require.Equal(t, stored, repo.values[SettingKeyOpenAIExcelJSONRawFields])
			loaded, err = svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			loaded.OpenAIExcelJSONRawFields, loaded.OpenAIExcelJSONRawFieldsSet = nil, true
			require.NoError(t, update(t.Context(), loaded))
			require.Equal(t, defaults, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields)
			require.Equal(t, replacement, inFlight.JSONRawFields)
		})
	}
}

func TestOpenAIExcelJSONRawFieldsInvalidUpdateAndStorageRepair(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		for _, raw := range []string{"", "broken", "null", `{}`, `{"code":[],"references":[],"extended_summary":[],"methods":null}`} {
			t.Run(entry+"/"+raw, func(t *testing.T) {
				gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
				t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
				repo := &gatewayForwardingSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelJSONRawFields: raw}}
				svc := NewSettingService(repo, &config.Config{})
				update := svc.UpdateSettings
				if entry == "openai" {
					update = svc.UpdateOpenAISettings
				}
				require.Error(t, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields.Validate())
				loaded, err := svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				loaded.OpenAIExcelBlankDeltaThreshold = 22
				require.NoError(t, update(t.Context(), loaded))
				require.Equal(t, raw, repo.values[SettingKeyOpenAIExcelJSONRawFields])
				invalid := DefaultOpenAIExcelJSONRawFieldsConfig()
				invalid.References = []string{"code"}
				loaded.OpenAIExcelJSONRawFields, loaded.OpenAIExcelJSONRawFieldsSet = &invalid, true
				before := make(map[string]string, len(repo.values))
				for key, value := range repo.values {
					before[key] = value
				}
				require.Error(t, update(t.Context(), loaded))
				require.Equal(t, before, repo.values)
				loaded.OpenAIExcelJSONRawFields = nil
				require.NoError(t, update(t.Context(), loaded))
				require.Equal(t, DefaultOpenAIExcelJSONRawFieldsConfig(), svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields)
			})
		}
	}
}

type excelJSONRawInterleavingRepo struct {
	*gatewayForwardingSettingRepoStub
	beforeWrite func()
	readError   error
}

func (repo *excelJSONRawInterleavingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if repo.readError != nil {
		return nil, repo.readError
	}
	return repo.gatewayForwardingSettingRepoStub.GetMultiple(ctx, keys)
}

func (repo *excelJSONRawInterleavingRepo) SetMultiple(ctx context.Context, updates map[string]string) error {
	if repo.beforeWrite != nil {
		hook := repo.beforeWrite
		repo.beforeWrite = nil
		hook()
	}
	return repo.gatewayForwardingSettingRepoStub.SetMultiple(ctx, updates)
}

func TestOpenAIExcelJSONRawFieldsConcurrentPartialUpdatePreservesCache(t *testing.T) {
	for _, readFailure := range []bool{false, true} {
		for _, outerFieldsUpdate := range []bool{false, true} {
			t.Run(fmt.Sprintf("readFailure=%v/outerFields=%v", readFailure, outerFieldsUpdate), func(t *testing.T) {
				gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
				t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
				repo := &excelJSONRawInterleavingRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{}}}
				svc := NewSettingService(repo, &config.Config{})
				svc.GetOpenAIExcelSettings(t.Context())
				fields := DefaultOpenAIExcelJSONRawFieldsConfig()
				fields.Code = []string{"new_source"}
				transport := DefaultOpenAIExcelToolTransportConfig()
				transport.Default = ExcelToolProtocolJSONRaw
				fieldsSettings, err := svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				fieldsSettings.OpenAIExcelJSONRawFields, fieldsSettings.OpenAIExcelJSONRawFieldsSet = &fields, true
				transportSettings, err := svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				transportSettings.OpenAIExcelToolTransport, transportSettings.OpenAIExcelToolTransportSet = &transport, true
				outer, inner := transportSettings, fieldsSettings
				if outerFieldsUpdate {
					outer, inner = fieldsSettings, transportSettings
				}
				repo.beforeWrite = func() {
					require.NoError(t, svc.UpdateOpenAISettings(t.Context(), inner))
					svc.GetOpenAIExcelSettings(t.Context())
					if readFailure {
						repo.readError = errors.New("temporary settings read failure")
					}
				}
				require.NoError(t, svc.UpdateOpenAISettings(t.Context(), outer))
				snapshot := svc.GetOpenAIExcelSettings(t.Context())
				require.Equal(t, ExcelToolProtocolJSONRaw, snapshot.ToolTransport.Default)
				require.Equal(t, fields, snapshot.JSONRawFields)
				require.NoError(t, snapshot.Validate())
			})
		}
	}
}
