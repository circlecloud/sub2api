package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestGoogleSettings_DefaultsAreAntigravityModelsAndCopies(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	want := make([]string, 0)
	for _, model := range antigravity.DefaultModels() {
		want = append(want, model.ID)
	}
	settings, err := svc.GetGoogleSettings(nil)
	require.NoError(t, err)
	require.Equal(t, want, settings.AntigravityModelIDs)
	require.Nil(t, settings.AntigravityFreeModelIDs)
	require.Nil(t, settings.AntigravityPaidModelIDs)
	require.NotNil(t, settings.AntigravityHiddenQuotaWindows)
	require.Empty(t, settings.AntigravityHiddenQuotaWindows)
	require.Equal(t, []AntigravityQuotaBucketCatalogEntry{}, settings.AntigravityQuotaBucketCatalog)
	settings.AntigravityModelIDs[0] = "mutated"

	ids, err := svc.GetAntigravityModelIDs(context.Background())
	require.NoError(t, err)
	require.Equal(t, want, ids)
	ids[0] = "mutated-again"
	again, err := svc.GetGoogleSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, want, again.AntigravityModelIDs)
	var nilService *SettingService
	defaults, err := nilService.GetGoogleSettings(nil)
	require.NoError(t, err)
	require.Equal(t, again, defaults)
}

func TestGoogleSettings_ReadFallbackIsPerFieldAndPreservesStoredValues(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", "not-json", "{}", `[null]`, `[" ", ""]`, `["good", null]`, `["bad model"]`, `["model-*"]`, `["bad\u0000"]`, `["\ufeffmodel"]`, `["model\u0085"]`} {
		t.Run("models/"+raw, func(t *testing.T) {
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyAntigravityModelIDs] = raw
			repo.data[SettingKeyAntigravityHiddenQuotaWindows] = `[{"group_key":" Future/Argon ","window":" CUSTOM-14D "}]`
			settings, err := newKiroTestSettingService(repo).GetGoogleSettings(context.Background())
			require.NoError(t, err)
			require.Equal(t, defaultGoogleSettings().AntigravityModelIDs, settings.AntigravityModelIDs)
			require.Equal(t, []AntigravityHiddenQuotaWindow{{GroupKey: "future/argon", Window: "custom-14d"}}, settings.AntigravityHiddenQuotaWindows)
			require.Equal(t, raw, repo.data[SettingKeyAntigravityModelIDs])
		})
	}
	for _, raw := range []string{"", "null", "not-json", "{}", `[null]`, `[{"group_key":"","window":"5h"}]`, `[{"group_key":"gemini","window":""}]`, `[{"group_key":"\ufeffgemini","window":"5h"}]`, `[{"group_key":"gemini","window":"week\nly"}]`, `[{"group_key":"gemini","window":"5h\u0085"}]`} {
		t.Run("hidden/"+raw, func(t *testing.T) {
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyAntigravityModelIDs] = `[" custom-id ","custom-id"]`
			repo.data[SettingKeyAntigravityHiddenQuotaWindows] = raw
			settings, err := newKiroTestSettingService(repo).GetGoogleSettings(context.Background())
			require.NoError(t, err)
			require.Equal(t, []string{"custom-id"}, settings.AntigravityModelIDs)
			require.Equal(t, []AntigravityHiddenQuotaWindow{}, settings.AntigravityHiddenQuotaWindows)
			require.Equal(t, raw, repo.data[SettingKeyAntigravityHiddenQuotaWindows])
		})
	}
}

func TestGoogleSettings_RepositoryReadErrorsRemainErrors(t *testing.T) {
	unavailable := errors.New("repository unavailable")
	repo := newKiroTestSettingRepo()
	repo.getMultipleErr = unavailable
	svc := newKiroTestSettingService(repo)
	settings, err := svc.GetGoogleSettings(context.Background())
	require.ErrorIs(t, err, unavailable)
	require.Nil(t, settings)
	ids, err := svc.GetAntigravityModelIDs(context.Background())
	require.ErrorIs(t, err, unavailable)
	require.Nil(t, ids)
}

func TestGoogleSettings_UpdateNormalizesAndUnknownItemsRoundTrip(t *testing.T) {
	repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	svc := &SettingService{settingRepo: repo}
	calls := 0
	svc.SetOnUpdateCallback(func() { calls++ })
	ids := []string{" custom/model:preview ", "", "custom/model:preview", "\u00a0Future-Alias\u3000", "future-alias", "model,preview", `model"quoted`, `model\path`, "model,preview"}
	hidden := []AntigravityHiddenQuotaWindow{
		{GroupKey: " Gemini ", Window: " 5H "},
		{GroupKey: "gemini", Window: "5h"},
		{GroupKey: " Future/Argon-A ", Window: " CUSTOM-14D "},
		{GroupKey: "future/argon-b", Window: "custom-14d"},
		{GroupKey: "\u00a0Future Group\u3000", Window: " Two Weeks "},
		{GroupKey: "FUTURE\u00a0GROUP", Window: "CUSTOM\u2028WINDOW"},
		{GroupKey: " İ ", Window: " ΟΣ "},
		{GroupKey: "i\u0307", Window: "ος"},
	}
	settings, err := svc.UpdateGoogleSettings(nil, &GoogleSettingsPatch{
		AntigravityModelIDs: &ids, AntigravityHiddenQuotaWindows: &hidden,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"custom/model:preview", "Future-Alias", "future-alias", "model,preview", `model"quoted`, `model\path`}, settings.AntigravityModelIDs)
	require.Equal(t, []AntigravityHiddenQuotaWindow{
		{GroupKey: "gemini", Window: "5h"},
		{GroupKey: "future/argon-a", Window: "custom-14d"},
		{GroupKey: "future/argon-b", Window: "custom-14d"},
		{GroupKey: "future group", Window: "two weeks"},
		{GroupKey: "future\u00a0group", Window: "custom\u2028window"},
		{GroupKey: "i\u0307", Window: "ος"},
	}, settings.AntigravityHiddenQuotaWindows)
	require.Equal(t, 1, calls)
	require.Len(t, repo.writes, 1)
	require.Len(t, repo.writes[0], 2)
	again, err := svc.GetGoogleSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, settings, again)
	ids[0] = "changed-input"
	hidden[0].Window = "changed-input"
	require.Equal(t, "custom/model:preview", settings.AntigravityModelIDs[0])
	require.Equal(t, "5h", settings.AntigravityHiddenQuotaWindows[0].Window)
}

func TestGoogleSettings_UpdateRejectsInvalidModelsBeforeAnyWrite(t *testing.T) {
	for _, ids := range [][]string{nil, {}, {"", " "}, {"*"}, {"gemini-*"}, {"white space"}, {"inner\tspace"}, {"\ncontrol"}, {"control\x7f"}, {"non\u00a0break"}, {"valid", "bad*"}, {"\uFEFFmodel"}, {"model\uFEFF"}, {"mo\uFEFFdel"}, {"\u0085model"}, {"model\u0085"}, {"mo\u0080del"}, {"model\u009f"}, {"model\u2028name"}} {
		t.Run(string(mustGoogleSettingsJSON(t, ids)), func(t *testing.T) {
			repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
			svc := &SettingService{settingRepo: repo}
			calls := 0
			svc.SetOnUpdateCallback(func() { calls++ })
			hidden := []AntigravityHiddenQuotaWindow{{GroupKey: "valid", Window: "weekly"}}
			settings, err := svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityModelIDs: &ids, AntigravityHiddenQuotaWindows: &hidden})
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
			require.Nil(t, settings)
			require.Empty(t, repo.writes)
			require.Empty(t, repo.data)
			require.Zero(t, repo.getMultipleCalls.Load())
			require.Zero(t, calls)
		})
	}
}

func TestGoogleSettings_UpdateRejectsInvalidHiddenItemsBeforeAnyWrite(t *testing.T) {
	for _, hidden := range [][]AntigravityHiddenQuotaWindow{
		nil,
		{{GroupKey: "", Window: "weekly"}},
		{{GroupKey: "gemini", Window: " "}},
		{{GroupKey: "\nclaude", Window: "5h"}},
		{{GroupKey: "gemini", Window: "5h\x00"}},
		{{GroupKey: "\uFEFFgemini", Window: "5h"}},
		{{GroupKey: "gemini\uFEFF", Window: "5h"}},
		{{GroupKey: "ge\uFEFFmini", Window: "5h"}},
		{{GroupKey: "gemini", Window: "\uFEFF5h"}},
		{{GroupKey: "gemini", Window: "5h\uFEFF"}},
		{{GroupKey: "gemini", Window: "5\uFEFFh"}},
		{{GroupKey: "\u0085gemini", Window: "5h"}},
		{{GroupKey: "gemini\u0085", Window: "5h"}},
		{{GroupKey: "ge\u0080mini", Window: "5h"}},
		{{GroupKey: "gemini", Window: "5h\u009f"}},
		{{GroupKey: "\u00a0\u3000", Window: "5h"}},
		{{GroupKey: "gemini", Window: "\u2028\u2029"}},
	} {
		t.Run(string(mustGoogleSettingsJSON(t, hidden)), func(t *testing.T) {
			repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
			svc := &SettingService{settingRepo: repo}
			calls := 0
			svc.SetOnUpdateCallback(func() { calls++ })
			ids := []string{"valid"}
			settings, err := svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityModelIDs: &ids, AntigravityHiddenQuotaWindows: &hidden})
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
			require.Nil(t, settings)
			require.Empty(t, repo.writes)
			require.Empty(t, repo.data)
			require.Zero(t, repo.getMultipleCalls.Load())
			require.Zero(t, calls)
		})
	}
}

func TestGoogleSettings_PartialUpdateWritesOnlySuppliedKey(t *testing.T) {
	repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	repo.data[SettingKeyAntigravityModelIDs] = `["existing"]`
	repo.data[SettingKeyAntigravityHiddenQuotaWindows] = `[{"group_key":"future","window":"custom"}]`
	svc := &SettingService{settingRepo: repo}
	ids := []string{" updated "}
	settings, err := svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	require.Equal(t, map[string]string{SettingKeyAntigravityModelIDs: `["updated"]`}, repo.writes[0])
	require.Equal(t, []AntigravityHiddenQuotaWindow{{GroupKey: "future", Window: "custom"}}, settings.AntigravityHiddenQuotaWindows)

	hidden := []AntigravityHiddenQuotaWindow{}
	settings, err = svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityHiddenQuotaWindows: &hidden})
	require.NoError(t, err)
	require.Equal(t, map[string]string{SettingKeyAntigravityHiddenQuotaWindows: `[]`}, repo.writes[1])
	require.Equal(t, []string{"updated"}, settings.AntigravityModelIDs)
	require.NotNil(t, settings.AntigravityHiddenQuotaWindows)
	require.Empty(t, settings.AntigravityHiddenQuotaWindows)
	prefixes := []AntigravityQuotaTagPrefix{{GroupKey: " Gemini ", Window: " 7D ", TagPrefix: " 周用量 "}, {GroupKey: "gemini", Window: "7d", TagPrefix: "duplicate"}, {GroupKey: "claude", Window: "5h", TagPrefix: " "}}
	catalog := []AntigravityQuotaBucketCatalogEntry{
		{GroupKey: " Gemini ", Window: " CUSTOM-14D ", GroupName: " Gemini Models ", GroupDescription: "First line\nSecond line", BucketIDs: []string{" GEMINI-CUSTOM-14D ", "gemini-custom-14d"}},
		{GroupKey: "gemini", Window: "custom-14d", BucketIDs: []string{"gemini-custom-14d"}},
	}
	settings, err = svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityQuotaTagPrefixes: &prefixes, AntigravityQuotaBucketCatalog: &catalog, AntigravityHiddenQuotaWindows: &hidden})
	require.NoError(t, err)
	require.Equal(t, []AntigravityQuotaTagPrefix{{GroupKey: "gemini", Window: "7d", TagPrefix: "周用量"}}, settings.AntigravityQuotaTagPrefixes)
	require.Equal(t, []AntigravityQuotaBucketCatalogEntry{{GroupKey: "gemini", Window: "custom-14d", GroupName: "Gemini Models", GroupDescription: "First line\nSecond line", BucketIDs: []string{"gemini-custom-14d"}}}, settings.AntigravityQuotaBucketCatalog)
	require.Equal(t, []string{"updated"}, settings.AntigravityModelIDs)
	require.Empty(t, settings.AntigravityHiddenQuotaWindows)
	require.Len(t, repo.writes[2], 3, "directory, prefixes and visibility are saved together")
	again, err := svc.GetGoogleSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, settings, again)
}

func TestGoogleSettings_ConcurrentPartialUpdatesReturnPersistedSnapshot(t *testing.T) {
	for _, firstKey := range []string{SettingKeyAntigravityModelIDs, SettingKeyAntigravityHiddenQuotaWindows} {
		t.Run(firstKey, func(t *testing.T) {
			firstWrite, resumeFirstWrite := make(chan struct{}), make(chan struct{})
			var resumeOnce sync.Once
			resume := func() { resumeOnce.Do(func() { close(resumeFirstWrite) }) }
			defer resume()
			repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
			repo.afterWrite = func(updates map[string]string) {
				if _, ok := updates[firstKey]; ok {
					close(firstWrite)
					<-resumeFirstWrite
				}
			}
			repo.data[SettingKeyAntigravityModelIDs] = `["old"]`
			repo.data[SettingKeyAntigravityHiddenQuotaWindows] = `[]`
			svc := &SettingService{settingRepo: repo}
			var calls atomic.Int64
			svc.SetOnUpdateCallback(func() { calls.Add(1) })
			ids := []string{"new-model"}
			hidden := []AntigravityHiddenQuotaWindow{{GroupKey: "argon-a", Window: "weekly"}}
			firstPatch := &GoogleSettingsPatch{AntigravityModelIDs: &ids}
			secondPatch := &GoogleSettingsPatch{AntigravityHiddenQuotaWindows: &hidden}
			if firstKey == SettingKeyAntigravityHiddenQuotaWindows {
				firstPatch, secondPatch = secondPatch, firstPatch
			}
			type result struct {
				settings *GoogleSettings
				err      error
			}
			firstResult := make(chan result, 1)
			go func() {
				settings, err := svc.UpdateGoogleSettings(context.Background(), firstPatch)
				firstResult <- result{settings, err}
			}()
			<-firstWrite
			secondSettings, secondErr := svc.UpdateGoogleSettings(context.Background(), secondPatch)
			resume()
			first := <-firstResult
			require.NoError(t, first.err)
			require.NoError(t, secondErr)
			want := &GoogleSettings{AntigravityModelIDs: ids, AntigravityHiddenQuotaWindows: hidden, AntigravityQuotaTagPrefixes: []AntigravityQuotaTagPrefix{}, AntigravityQuotaBucketCatalog: []AntigravityQuotaBucketCatalogEntry{}}
			require.Equal(t, want, first.settings)
			require.Equal(t, want, secondSettings)
			require.Equal(t, `["new-model"]`, repo.data[SettingKeyAntigravityModelIDs])
			require.Equal(t, `[{"group_key":"argon-a","window":"weekly"}]`, repo.data[SettingKeyAntigravityHiddenQuotaWindows])
			require.Len(t, repo.writes, 2)
			for _, write := range repo.writes {
				require.Len(t, write, 1)
			}
			require.Equal(t, int64(2), calls.Load())
		})
	}
}

func TestGoogleSettings_ConcurrentModelOverwriteIsVisibleInBothResponses(t *testing.T) {
	firstWrite, resumeFirstWrite := make(chan struct{}), make(chan struct{})
	var resumeOnce sync.Once
	resume := func() { resumeOnce.Do(func() { close(resumeFirstWrite) }) }
	defer resume()
	repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	repo.afterWrite = func(updates map[string]string) {
		if updates[SettingKeyAntigravityModelIDs] == `["first"]` {
			close(firstWrite)
			<-resumeFirstWrite
		}
	}
	svc := &SettingService{settingRepo: repo}
	firstIDs, secondIDs := []string{"first"}, []string{"second"}
	var firstSettings *GoogleSettings
	var firstErr error
	done := make(chan struct{})
	go func() {
		firstSettings, firstErr = svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityModelIDs: &firstIDs})
		close(done)
	}()
	<-firstWrite
	secondSettings, secondErr := svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityModelIDs: &secondIDs})
	resume()
	<-done
	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
	require.Equal(t, secondIDs, firstSettings.AntigravityModelIDs)
	require.Equal(t, secondSettings, firstSettings)
	require.Equal(t, `["second"]`, repo.data[SettingKeyAntigravityModelIDs])
	require.Equal(t, []map[string]string{
		{SettingKeyAntigravityModelIDs: `["first"]`},
		{SettingKeyAntigravityModelIDs: `["second"]`},
	}, repo.writes)
}

func TestGoogleSettings_UpdateErrorsAndNoopDoNotNotify(t *testing.T) {
	for _, failure := range []string{"write", "nil patch", "no-op", "no-op read"} {
		t.Run(failure, func(t *testing.T) {
			repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
			repo.data[SettingKeyAntigravityModelIDs] = `["existing"]`
			svc := &SettingService{settingRepo: repo}
			calls := 0
			svc.SetOnUpdateCallback(func() { calls++ })
			ids := []string{"new"}
			patch := &GoogleSettingsPatch{AntigravityModelIDs: &ids}
			switch failure {
			case "no-op read":
				patch = &GoogleSettingsPatch{}
				repo.getMultipleErr = errors.New("read unavailable")
			case "write":
				repo.setErr = errors.New("write unavailable")
			case "nil patch":
				patch = nil
			case "no-op":
				patch = &GoogleSettingsPatch{}
			}
			settings, err := svc.UpdateGoogleSettings(context.Background(), patch)
			if failure == "no-op" {
				require.NoError(t, err)
				require.Equal(t, []string{"existing"}, settings.AntigravityModelIDs)
			} else {
				require.Error(t, err)
				require.Nil(t, settings)
				require.NotEqual(t, "GOOGLE_SETTINGS_COMMITTED_READ_FAILED", infraerrors.Reason(err))
			}
			require.Equal(t, `["existing"]`, repo.data[SettingKeyAntigravityModelIDs])
			require.Zero(t, calls)
			if failure == "no-op" || failure == "no-op read" {
				require.Equal(t, int64(1), repo.getMultipleCalls.Load())
			} else {
				require.Zero(t, repo.getMultipleCalls.Load())
			}
			if failure != "write" {
				require.Empty(t, repo.writes)
			}
		})
	}
}

func TestGoogleSettings_PostWriteReadErrorPreservesCommitAndNotification(t *testing.T) {
	unavailable := errors.New("read unavailable")
	repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	repo.data[SettingKeyAntigravityModelIDs] = `["existing"]`
	repo.data[SettingKeyAntigravityHiddenQuotaWindows] = `[{"group_key":"future","window":"weekly"}]`
	repo.getMultipleErr = unavailable
	svc := &SettingService{settingRepo: repo}
	calls := 0
	svc.SetOnUpdateCallback(func() { calls++ })
	repo.getMultipleHook = func(context.Context) {
		require.Equal(t, 1, calls, "notification must precede the post-write read")
		require.Equal(t, `["updated"]`, repo.data[SettingKeyAntigravityModelIDs])
	}
	ids := []string{" updated "}
	settings, err := svc.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.ErrorIs(t, err, unavailable)
	require.Equal(t, http.StatusInternalServerError, infraerrors.Code(err))
	require.Equal(t, "GOOGLE_SETTINGS_COMMITTED_READ_FAILED", infraerrors.Reason(err))
	require.Equal(t, "设置已保存，但读取结果失败", infraerrors.Message(err))
	require.Nil(t, settings)
	require.Equal(t, `["updated"]`, repo.data[SettingKeyAntigravityModelIDs])
	require.Equal(t, `[{"group_key":"future","window":"weekly"}]`, repo.data[SettingKeyAntigravityHiddenQuotaWindows])
	require.Equal(t, []map[string]string{{SettingKeyAntigravityModelIDs: `["updated"]`}}, repo.writes)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
	require.Equal(t, 1, calls)
}

func TestGoogleSettings_TierOverridesPreserveInheritanceAndEmptyLists(t *testing.T) {
	repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	repo.data[SettingKeyAntigravityModelIDs] = `["public"]`
	repo.data[SettingKeyAntigravityPaidModelIDs] = `["paid-existing"]`
	svc := &SettingService{settingRepo: repo}
	var patch GoogleSettingsPatch
	require.NoError(t, json.Unmarshal([]byte(`{"antigravity_free_model_ids":[]}`), &patch))
	settings, err := svc.UpdateGoogleSettings(context.Background(), &patch)
	require.NoError(t, err)
	require.NotNil(t, settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{}, *settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{"paid-existing"}, *settings.AntigravityPaidModelIDs)
	require.Equal(t, map[string]string{SettingKeyAntigravityFreeModelIDs: `[]`}, repo.writes[0])
	require.NoError(t, json.Unmarshal([]byte(`{"antigravity_free_model_ids":null}`), &patch))
	settings, err = svc.UpdateGoogleSettings(context.Background(), &patch)
	require.NoError(t, err)
	require.Nil(t, settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{"public"}, settings.AntigravityModelIDs)
	require.Equal(t, map[string]string{SettingKeyAntigravityFreeModelIDs: `null`}, repo.writes[1])
	require.NoError(t, json.Unmarshal([]byte(`{}`), &patch))
	_, err = svc.UpdateGoogleSettings(context.Background(), &patch)
	require.NoError(t, err)
	require.Len(t, repo.writes, 2)
	encoded := mustGoogleSettingsJSON(t, settings)
	require.Contains(t, string(encoded), `"antigravity_free_model_ids":null`)
	require.Contains(t, string(encoded), `"antigravity_paid_model_ids":["paid-existing"]`)
}

func TestGoogleSettings_InvalidTierOverridesDoNotBecomeInheritance(t *testing.T) {
	for _, raw := range []string{``, `{}`, `not-json`, `[null]`, `[" "]`, `["bad*"]`, `["bad model"]`} {
		t.Run(raw, func(t *testing.T) {
			repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
			repo.data[SettingKeyAntigravityFreeModelIDs] = raw
			svc := &SettingService{settingRepo: repo}
			settings, err := svc.GetGoogleSettings(context.Background())
			require.Error(t, err)
			require.Nil(t, settings)
			require.Empty(t, repo.writes)
		})
	}
	for _, payload := range []string{`{"antigravity_free_model_ids":[null]}`, `{"antigravity_paid_model_ids":{}}`, `{"antigravity_free_model_ids":["bad*"]}`, `{"antigravity_paid_model_ids":[" "]}`} {
		t.Run(payload, func(t *testing.T) {
			repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
			var patch GoogleSettingsPatch
			err := json.Unmarshal([]byte(payload), &patch)
			if err == nil {
				_, err = (&SettingService{settingRepo: repo}).UpdateGoogleSettings(context.Background(), &patch)
			}
			require.Error(t, err)
			require.Empty(t, repo.writes)
		})
	}
}

func TestGoogleSettingsPatch_JSONOmissionAndNull(t *testing.T) {
	var patch GoogleSettingsPatch
	require.NoError(t, json.Unmarshal([]byte(`{}`), &patch))
	require.Nil(t, patch.AntigravityModelIDs)
	require.Nil(t, patch.AntigravityHiddenQuotaWindows)
	require.NoError(t, json.Unmarshal([]byte(`{"antigravity_hidden_quota_windows":[]}`), &patch))
	require.Nil(t, patch.AntigravityModelIDs)
	require.NotNil(t, patch.AntigravityHiddenQuotaWindows)
	require.NotNil(t, *patch.AntigravityHiddenQuotaWindows)
	for _, payload := range []string{
		`null`, `[]`, `"invalid"`,
		`{"antigravity_model_ids":null}`, `{"antigravity_hidden_quota_windows":null}`,
		`{"antigravity_model_ids":[null]}`, `{"antigravity_hidden_quota_windows":[null]}`,
		`{"antigravity_model_ids":"model"}`, `{"antigravity_hidden_quota_windows":{}}`,
		`{"antigravity_model_ids":[42]}`, `{"antigravity_hidden_quota_windows":["gemini"]}`,
		`{"antigravity_free_model_catalog":null}`, `{"antigravity_paid_model_catalog":{}}`,
		`{"antigravity_free_model_source":null}`, `{"antigravity_paid_model_source":"manual"}`,
		`{"antigravity_quota_tag_prefixes":null}`, `{"antigravity_quota_bucket_catalog":null}`, `{"antigravity_quota_bucket_catalog":[null]}`,
	} {
		t.Run(payload, func(t *testing.T) {
			require.Error(t, json.Unmarshal([]byte(payload), &patch))
		})
	}
}

type googleSettingsTestRepo struct {
	*kiroTestSettingRepo
	mu         sync.Mutex
	writes     []map[string]string
	setErr     error
	afterWrite func(map[string]string)
}

func (r *kiroTestSettingRepo) UpdateGoogleModelSettings(ctx context.Context, _ []string, mutate func(map[string]string) (map[string]string, error)) error {
	updates, err := mutate(maps.Clone(r.data))
	if err != nil {
		return err
	}
	return r.SetMultiple(ctx, updates)
}

func (r *googleSettingsTestRepo) UpdateGoogleModelSettings(ctx context.Context, _ []string, mutate func(map[string]string) (map[string]string, error)) error {
	r.mu.Lock()
	updates, err := mutate(maps.Clone(r.data))
	if err == nil {
		r.writes = append(r.writes, maps.Clone(updates))
		err = r.setErr
		if err == nil {
			err = r.kiroTestSettingRepo.SetMultiple(ctx, updates)
		}
	}
	r.mu.Unlock()
	if err == nil && r.afterWrite != nil {
		r.afterWrite(updates)
	}
	return err
}

func (r *googleSettingsTestRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	values, err := r.kiroTestSettingRepo.GetMultiple(ctx, keys)
	r.mu.Unlock()
	return values, err
}

func (r *googleSettingsTestRepo) SetMultiple(ctx context.Context, updates map[string]string) error {
	r.mu.Lock()
	write := make(map[string]string, len(updates))
	for key, value := range updates {
		write[key] = value
	}
	r.writes = append(r.writes, write)
	err := r.setErr
	if err == nil {
		err = r.kiroTestSettingRepo.SetMultiple(ctx, updates)
	}
	r.mu.Unlock()
	if err == nil && r.afterWrite != nil {
		r.afterWrite(write)
	}
	return err
}

func mustGoogleSettingsJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}
