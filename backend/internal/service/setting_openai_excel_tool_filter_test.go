package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAIExcelToolFilterInputAndNormalization(t *testing.T) {
	defaults := DefaultOpenAIExcelToolFilterConfig()
	require.NoError(t, defaults.Validate())
	require.Equal(t, OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{}}, defaults)
	for _, raw := range []string{`{}`, `{"value":null}`, `{"value":{"mode":"off","names":[" private.compute ","执行","private.compute","Private.compute","\u001cteam-tool.run\u001f"]}}`} {
		var input struct {
			Value OpenAIExcelToolFilterInput `json:"value"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &input))
		switch raw {
		case `{}`:
			require.Nil(t, input.Value.Config)
		case `{"value":null}`:
			require.Equal(t, defaults, *input.Value.Config)
		default:
			require.Equal(t, "off", input.Value.Config.Mode)
			require.Equal(t, []string{"private.compute", "执行", "Private.compute", "team-tool.run"}, input.Value.Config.Names)
			clone := input.Value.Config.Clone()
			clone.Names[0] = "local"
			require.Equal(t, "private.compute", input.Value.Config.Names[0])
		}
	}
	for _, raw := range []string{
		`{}`, `null`, `[]`, `{"mode":"whitelist"}`, `{"names":[]}`, `{"mode":"OFF","names":[]}`,
		`{"mode":null,"names":[]}`, `{"mode":"off","names":null}`, `{"mode":"off","names":[null]}`,
		`{"mode":"off","names":[7]}`, `{"mode":"off","names":"run"}`, `{"mode":"off","names":[""]}`,
		`{"mode":"off","names":[".run"]}`, `{"mode":"off","names":["-run"]}`, `{"mode":"off","names":["a*b"]}`,
		`{"mode":"off","names":["a/b"]}`, `{"mode":"off","names":["\ud800"]}`,
		`{"mode":"off","names":[],"extra":true}`, `{"mode":"off","mode":"whitelist","names":[]}`,
	} {
		var value OpenAIExcelToolFilterConfig
		require.Error(t, json.Unmarshal([]byte(raw), &value), raw)
	}
	var duplicate struct {
		Value OpenAIExcelToolFilterInput `json:"value"`
	}
	require.Error(t, json.Unmarshal([]byte(`{"value":null,"value":null}`), &duplicate))
}

func TestOpenAIExcelToolFilterPythonStripBoundaries(t *testing.T) {
	// Complete chr(i).strip() == "" set from the reference Python interpreter.
	whitespace := []rune{0x9, 0xa, 0xb, 0xc, 0xd, 0x1c, 0x1d, 0x1e, 0x1f, 0x20, 0x85, 0xa0, 0x1680, 0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000}
	for _, r := range whitespace {
		names, err := normalizeOpenAIExcelToolFilterNames([]string{string(r) + "执行.run" + string(r), "执行.run"})
		require.NoError(t, err, "U+%04X", r)
		require.Equal(t, []string{"执行.run"}, names, "U+%04X", r)
		_, err = normalizeOpenAIExcelToolFilterNames([]string{string(r)})
		require.Error(t, err, "U+%04X", r)
	}
	for _, r := range []rune{0, 0x180e, 0x200b, 0x2060, 0xfeff} {
		_, err := normalizeOpenAIExcelToolFilterNames([]string{string(r) + "run" + string(r)})
		require.Error(t, err, "U+%04X must not be stripped", r)
	}
}

func TestOpenAIExcelToolFilterPythonIdentifierBoundaries(t *testing.T) {
	// Frozen from the reference Bridge's .venv Python 3.12.13 (Unicode 15.0):
	// name.strip().replace(".", "_").replace("-", "_").isidentifier().
	valid := []string{"执行", "private.compute", "team-tool.run", "_", "class", "\u2118", "\u212e", "\u1885", "a\u00b7b", "a\u1369", "a\u19da", "a\u0301", "ｔｏｏｌ", "a.9", "a..b", "a--b", "a_", "a\u0e33", "  run  ", "\u001crun\u001f"}
	invalid := []string{"\u037a", "\u0e33", "\u309b", "a\u309b", "a\u2e2f", "a\u200cb", "a\u200db", "a\u30fbb", "a\uff65b", "\U0002ebf0", "emoji😀", "²", "a²", "\u0301a", "9run", ".run", "-run", "a b", string([]byte{0xff})}
	for _, name := range valid {
		require.NoError(t, (OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{name}}).Validate(), "%q", name)
	}
	for _, name := range invalid {
		require.Error(t, (OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{name}}).Validate(), "%q", name)
	}
	value := OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{"ｔｏｏｌ", "tool", "e\u0301", "é"}}
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	var decoded OpenAIExcelToolFilterConfig
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.Equal(t, value, decoded, "NFKC validates names without rewriting exact permission keys")
}

func TestOpenAIExcelToolFilterPythonIdentifierUnicodeFingerprint(t *testing.T) {
	// Independently recorded with Bridge Python 3.12.13 over every Unicode code
	// point: byte = valid(chr(i)) + 2*valid("A"+chr(i)), including . / - mapping.
	// Python is a fixture source only; CI and production do not invoke it.
	flags := make([]byte, 0x110000)
	for codepoint := range flags {
		name := string(rune(codepoint))
		if openAIExcelToolFilterIdentifier(name) {
			flags[codepoint] = 1
		}
		if openAIExcelToolFilterIdentifier("A" + name) {
			flags[codepoint] |= 2
		}
	}
	require.Equal(t, "8181779815aa16476787f670de7930d5175e12df85b8534201854df41a5e547a", fmt.Sprintf("%x", sha256.Sum256(flags)))
}

func TestOpenAIExcelToolFilterStoredSafetyFallbacks(t *testing.T) {
	for _, tc := range []struct {
		raw, mode string
		names     []string
	}{
		{"", "whitelist", []string{}}, {"broken", "whitelist", []string{}}, {"null", "whitelist", []string{}}, {"[]", "whitelist", []string{}},
		{`{"mode":"other","names":["run"]}`, "whitelist", []string{"run"}},
		{`{"mode":true,"names":["run"]}`, "whitelist", []string{"run"}},
		{`{"mode":"blacklist","names":[]}`, "blacklist", []string{}},
		{`{"mode":"blacklist","names":["blocked"],"names":[]}`, "whitelist", []string{}},
		{`{"mode":"whitelist","mode":"off","names":[]}`, "whitelist", []string{}},
		{`{"mode":"blacklist","names":null}`, "whitelist", []string{}},
		{`{"mode":"blacklist","names":[7]}`, "whitelist", []string{}},
		{`{"mode":"blacklist","names":[".bad"]}`, "whitelist", []string{}},
		{`{"mode":"blacklist"}`, "whitelist", []string{}},
		{`{"mode":"off","names":null}`, "off", []string{}},
		{`{"mode":"off","names":[7]}`, "off", []string{}},
		{`{"mode":"off","names":["\ud800"]}`, "off", []string{}},
		{`{"mode":"whitelist","names":[" run ","run","执行"]}`, "whitelist", []string{"run", "执行"}},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			values := map[string]string{SettingKeyOpenAIExcelToolFilter: tc.raw}
			got := parseOpenAIExcelToolFilter(values)
			require.Equal(t, OpenAIExcelToolFilterConfig{Mode: tc.mode, Names: tc.names}, got)
			require.NoError(t, got.Validate())
			require.Equal(t, tc.raw, values[SettingKeyOpenAIExcelToolFilter])
		})
	}
}

func TestOpenAIExcelToolFilterPersistenceSnapshotsAndDefaults(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		t.Run(entry, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			repo := &gatewayForwardingSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelBlankDeltaThreshold: "32", SettingKeyOpenAIExcelBlankDeltaAction: "error", SettingKeyOpenAIExcelRetryIntervals: "[3,7]"}}
			svc := NewSettingService(repo, &config.Config{})
			update := svc.UpdateSettings
			if entry == "openai" {
				update = svc.UpdateOpenAISettings
			}
			initial := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, DefaultOpenAIExcelToolFilterConfig(), initial.ToolFilter)
			require.Equal(t, 32, initial.BlankDeltaThreshold)
			require.Equal(t, "error", initial.BlankDeltaAction)
			require.Equal(t, []int{3, 7}, initial.RetryIntervals)
			require.Equal(t, ExcelToolProtocolRAW, initial.ToolTransport.Default)
			require.Equal(t, DefaultOpenAIExcelJSONRawFieldsConfig(), initial.JSONRawFields)
			require.Equal(t, 10, defaultOpenAIExcelSettings().BlankDeltaThreshold)
			require.Equal(t, "complete_tools", defaultOpenAIExcelSettings().BlankDeltaAction)
			for _, mode := range []string{"whitelist", "blacklist", "off"} {
				loaded, err := svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				require.False(t, loaded.OpenAIExcelToolFilterSet)
				value := OpenAIExcelToolFilterConfig{Mode: mode, Names: []string{" run ", "执行", "run"}}
				loaded.OpenAIExcelToolFilter, loaded.OpenAIExcelToolFilterSet = &value, true
				require.NoError(t, update(t.Context(), loaded))
				want := OpenAIExcelToolFilterConfig{Mode: mode, Names: []string{"run", "执行"}}
				inFlight := svc.GetOpenAIExcelSettings(t.Context())
				require.Equal(t, want, inFlight.ToolFilter)
				snapshot := svc.GetOpenAIExcelSettings(t.Context())
				snapshot.ToolFilter.Names[0] = "local"
				require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
				loaded, err = svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				copied := &SystemSettings{}
				copyOpenAISettings(copied, loaded)
				copied.OpenAIExcelToolFilter.Names[0] = "local"
				require.False(t, copied.OpenAIExcelToolFilterSet)
				require.Equal(t, "run", loaded.OpenAIExcelToolFilter.Names[0])
				stored := repo.values[SettingKeyOpenAIExcelToolFilter]
				loaded.OpenAIExcelToolFilter.Names[0] = "snapshot-is-not-update"
				require.NoError(t, update(t.Context(), loaded))
				require.Equal(t, stored, repo.values[SettingKeyOpenAIExcelToolFilter])
				require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
				loaded.OpenAIExcelToolFilter, loaded.OpenAIExcelToolFilterSet = nil, true
				require.NoError(t, update(t.Context(), loaded))
				require.Equal(t, DefaultOpenAIExcelToolFilterConfig(), svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
				require.Equal(t, want, inFlight.ToolFilter)
			}
			got := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, initial.BlankDeltaThreshold, got.BlankDeltaThreshold)
			require.Equal(t, initial.BlankDeltaAction, got.BlankDeltaAction)
			require.Equal(t, initial.RetryIntervals, got.RetryIntervals)
		})
	}
}

func TestOpenAIExcelToolFilterCorruptOmissionAndInvalidWrite(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		for _, raw := range []string{"broken", `{"mode":"blacklist","names":[false]}`, `{"mode":"off","names":null}`} {
			t.Run(entry+raw, func(t *testing.T) {
				gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
				t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
				repo := &gatewayForwardingSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelToolFilter: raw}}
				svc := NewSettingService(repo, &config.Config{})
				update := svc.UpdateSettings
				if entry == "openai" {
					update = svc.UpdateOpenAISettings
				}
				loaded, err := svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				require.NoError(t, loaded.OpenAIExcelToolFilter.Validate())
				loaded.OpenAIExcelBlankDeltaThreshold = 23
				require.NoError(t, update(t.Context(), loaded))
				require.Equal(t, raw, repo.values[SettingKeyOpenAIExcelToolFilter])
				before, _ := repo.GetAll(t.Context())
				invalid := OpenAIExcelToolFilterConfig{Mode: "blacklist", Names: nil}
				loaded.OpenAIExcelToolFilter, loaded.OpenAIExcelToolFilterSet = &invalid, true
				require.Error(t, update(t.Context(), loaded))
				require.Equal(t, before, repo.values)
			})
		}
	}
}

func TestOpenAIExcelToolFilterTwoWriteEntriesInterleave(t *testing.T) {
	for _, failure := range []bool{false, true} {
		for _, outerEntry := range []string{"general", "openai"} {
			for _, outerFilter := range []bool{false, true} {
				t.Run(fmt.Sprintf("failure=%v/outer=%s/filter=%v", failure, outerEntry, outerFilter), func(t *testing.T) {
					gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
					t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
					repo := &excelJSONRawInterleavingRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{}}}
					svc := NewSettingService(repo, &config.Config{})
					svc.GetOpenAIExcelSettings(t.Context())
					filter, err := svc.GetAllSettings(t.Context())
					require.NoError(t, err)
					want := OpenAIExcelToolFilterConfig{Mode: "blacklist", Names: []string{"blocked"}}
					filter.OpenAIExcelToolFilter, filter.OpenAIExcelToolFilterSet = &want, true
					other, err := svc.GetAllSettings(t.Context())
					require.NoError(t, err)
					other.OpenAIExcelBlankDeltaThreshold = 19
					outer, inner := other, filter
					if outerFilter {
						outer, inner = filter, other
					}
					outerUpdate, innerUpdate := svc.UpdateSettings, svc.UpdateOpenAISettings
					if outerEntry == "openai" {
						outerUpdate, innerUpdate = innerUpdate, outerUpdate
					}
					repo.beforeWrite = func() {
						require.NoError(t, innerUpdate(t.Context(), inner))
						svc.GetOpenAIExcelSettings(t.Context())
						if failure {
							repo.readError = errors.New("temporary settings read failure")
						}
					}
					require.NoError(t, outerUpdate(t.Context(), outer))
					require.Equal(t, want, parseOpenAIExcelToolFilter(repo.values))
					require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
				})
			}
		}
	}
}

type excelToolFilterAfterWriteRepo struct {
	*gatewayForwardingSettingRepoStub
	afterWrite func()
}

func (repo *excelToolFilterAfterWriteRepo) SetMultiple(ctx context.Context, values map[string]string) error {
	if err := repo.gatewayForwardingSettingRepoStub.SetMultiple(ctx, values); err != nil {
		return err
	}
	if repo.afterWrite != nil {
		hook := repo.afterWrite
		repo.afterWrite = nil
		hook()
	}
	return nil
}

func TestOpenAIExcelToolFilterLaterExplicitWriteWinsCachePublication(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &excelToolFilterAfterWriteRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{}}}
	svc := NewSettingService(repo, &config.Config{})
	svc.GetOpenAIExcelSettings(t.Context())
	outer, err := svc.GetAllSettings(t.Context())
	require.NoError(t, err)
	inner, err := svc.GetAllSettings(t.Context())
	require.NoError(t, err)
	older := OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{"older"}}
	want := OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{"latest"}}
	outer.OpenAIExcelToolFilter, outer.OpenAIExcelToolFilterSet = &older, true
	inner.OpenAIExcelToolFilter, inner.OpenAIExcelToolFilterSet = &want, true
	repo.afterWrite = func() { require.NoError(t, svc.UpdateOpenAISettings(t.Context(), inner)) }
	require.NoError(t, svc.UpdateSettings(t.Context(), outer))
	require.Equal(t, want, parseOpenAIExcelToolFilter(repo.values))
	require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
}

// This repository freezes a batch read while a different settings writer commits.
// Only the batch read runs concurrently; the underlying map is copied under mu.
type excelToolFilterReadRaceRepo struct {
	*gatewayForwardingSettingRepoStub
	mu       sync.Mutex
	readHook func()
}

func (repo *excelToolFilterReadRaceRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	repo.mu.Lock()
	values, err := repo.gatewayForwardingSettingRepoStub.GetMultiple(ctx, keys)
	var hook func()
	for _, key := range keys {
		if key == SettingKeyOpenAIExcelToolFilter {
			hook, repo.readHook = repo.readHook, nil
			break
		}
	}
	repo.mu.Unlock()
	if hook != nil {
		hook()
	}
	return values, err
}

func (repo *excelToolFilterReadRaceRepo) SetMultiple(ctx context.Context, values map[string]string) error {
	repo.mu.Lock()
	defer repo.mu.Unlock()
	return repo.gatewayForwardingSettingRepoStub.SetMultiple(ctx, values)
}

func TestOpenAIExcelToolFilterInflightBatchCannotPublishOldNames(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &excelToolFilterReadRaceRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{}}}
	svc := NewSettingService(repo, &config.Config{})
	loaded, err := svc.GetAllSettings(t.Context())
	require.NoError(t, err)
	svc.GetOpenAIExcelSettings(t.Context())
	expireGatewayForwardingSettingsCache()
	started, release := make(chan struct{}), make(chan struct{})
	repo.readHook = func() { close(started); <-release }
	result := make(chan OpenAIExcelToolFilterConfig, 1)
	go func() { result <- svc.GetOpenAIExcelSettings(t.Context()).ToolFilter }()
	<-started
	want := OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{"kept"}}
	loaded.OpenAIExcelToolFilter, loaded.OpenAIExcelToolFilterSet = &want, true
	err = svc.UpdateOpenAISettings(t.Context(), loaded)
	close(release)
	require.NoError(t, err)
	require.Equal(t, want, <-result)
	require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
}
