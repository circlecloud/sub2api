package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestImageSchedulingBackendParametersAreAccountLocal(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, test := range []struct {
			name   string
			mutate func(*OpenAIImageTask)
			reason string
		}{
			{name: "normalized defaults"},
			{name: "size and quality hints", mutate: func(task *OpenAIImageTask) {
				task.Size, task.Quality, task.Style, task.ExplicitSize = "1536x1024", "high", "vivid", true
			}},
			{name: "jpeg", mutate: func(task *OpenAIImageTask) { task.OutputFormat = "jpeg" }, reason: "image_backend_parameters"},
			{name: "webp", mutate: func(task *OpenAIImageTask) { task.OutputFormat = "webp" }, reason: "image_backend_parameters"},
			{name: "multiple images", mutate: func(task *OpenAIImageTask) { task.N = 2 }, reason: "image_backend_parameters"},
		} {
			t.Run(string(downstream)+"/"+test.name, func(t *testing.T) {
				partialImages := 1
				task := &OpenAIImageTask{
					Downstream: downstream, Model: "gpt-image-2", Prompt: "draw a cat", N: 1,
					Endpoint: openAIImagesGenerationsEndpoint, Size: "auto", Quality: "auto", OutputFormat: "png",
					PartialImages: &partialImages, HasNativeOptions: true, ImagesCapability: OpenAIImagesCapabilityNative,
				}
				if test.mutate != nil {
					test.mutate(task)
				}
				before := *task
				requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
				plan, reason := EvaluateOpenAIImageAccount(requirements, testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"))
				require.Equal(t, test.reason, reason)
				if reason == "" {
					require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
					require.Equal(t, OpenAIImagesCapabilityBasic, plan.ImagesCapability)
				}
				require.Equal(t, &before, task)
				// Backend adaptation must not weaken another account's native route.
				plan, reason = EvaluateOpenAIImageAccount(requirements, testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "plus"))
				require.Empty(t, reason)
				if downstream == OpenAIImageProtocolImages {
					require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
				} else {
					require.Equal(t, OpenAIImageProtocolResponses, plan.Upstream)
				}
				require.Equal(t, &before, task)
			})
		}
	}
}

func TestImageSchedulingPriorityAcrossProtocols(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			gid := int64(98761)
			firefly := testOpenAIImageRoutePlannerFireFlyAccount(1)
			firefly.Status, firefly.Schedulable, firefly.Priority, firefly.Concurrency, firefly.GroupIDs = StatusActive, true, 20, 2, []int64{gid}
			seedream := Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 2, GroupIDs: []int64{gid}, Credentials: map[string]any{"api_key": "fixture", "model_mapping": map[string]any{"gpt-image-2": "doubao-seedream-5-0-pro-260628"}, "openai_capabilities": []any{"seedream"}}}
			backend := testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free")
			backend.ID, backend.Status, backend.Schedulable, backend.Priority, backend.Concurrency, backend.GroupIDs = 3, StatusActive, true, 10, 2, []int64{gid}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*firefly, seedream, *backend}}
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			svc := &OpenAIGatewayService{accountRepo: repo, cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
			task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", RequestModel: "gpt-image-2", Prompt: "draw", N: 1, Endpoint: openAIImagesGenerationsEndpoint, OutputFormat: "jpeg", Size: "2048x2048"}
			ctx := WithOpenAIImageSchedulingDiagnostics(WithOpenAIImageGenerationIntent(context.Background()), task)
			selected, _, plan, err := svc.SelectAccountWithSchedulerForImageTask(ctx, &gid, "", "gpt-image-2", nil, NewOpenAIImageSchedulingRequirements(task, "", false, nil))
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, seedream.ID, selected.Account.ID)
			require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
			require.Zero(t, slots.active[firefly.ID])
			selected.ReleaseFunc()
			diagnostic := OpenAIImageSchedulingDiagnosticSnapshot(ctx)
			require.NotEmpty(t, diagnostic.Accounts)
			require.NotEmpty(t, diagnostic.Attempts)
		})
	}
}

func TestImageSchedulingFireFlyConstraintsAreAccountLocal(t *testing.T) {
	seedream := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-image-2": "doubao-seedream-5-0-pro-260628"}, "openai_capabilities": []any{"seedream"}}}
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, size := range []int{30719, 30720} {
			task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", Prompt: "draw", N: 1, Endpoint: openAIImagesGenerationsEndpoint, Uploads: []OpenAIImagesUpload{{FieldName: "file", FileName: "notes.txt", ContentType: "text/plain", Data: []byte(strings.Repeat("a", size))}}}
			requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
			plan, reason := EvaluateOpenAIImageAccount(requirements, seedream)
			require.Empty(t, reason)
			require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
			_, reason = EvaluateOpenAIImageAccount(requirements, testOpenAIImageRoutePlannerFireFlyAccount(1))
			if size >= 30720 {
				require.Equal(t, "image_firefly_"+string(requirements.constraint.Reason), reason)
			}
		}
	}
	for _, count := range []int{32000, 32001} {
		task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: strings.Repeat("a", count), N: 1, Endpoint: openAIImagesGenerationsEndpoint}
		requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
		_, reason := EvaluateOpenAIImageAccount(requirements, testOpenAIImageRoutePlannerFireFlyAccount(1))
		if count == 32001 {
			require.Equal(t, "image_firefly_"+string(requirements.constraint.Reason), reason)
		} else {
			require.Empty(t, reason)
		}
	}
}

func TestExcelImageAdaptationMatchesAdmissionAndOutgoingBody(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		task := excelImageTaskFixture()
		task.Downstream, task.Stream, task.Size, task.OutputFormat, task.Background = downstream, true, "2048x2048", "jpeg", "transparent"
		task.Moderation, task.InputFidelity, task.Style = "low", "high", "vivid"
		partial, compression := 2, 80
		task.PartialImages, task.OutputCompression = &partial, &compression
		before := *task
		account := excelImageAccountFixture()
		route, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolExcel, route.Upstream)
		require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), account))
		plan, reason := EvaluateOpenAIImageAccount(NewOpenAIImageSchedulingRequirements(task, "", false, nil), account)
		require.Empty(t, reason)
		require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
		body, _, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(body, &fields))
		require.Equal(t, "png", fields["output_format"])
		require.Equal(t, "auto", fields["size"])
		require.Equal(t, "auto", fields["background"])
		require.Equal(t, "draw a cat\n图片尺寸: 2048x2048", fields["prompt"])
		require.NotContains(t, fields, "partial_images")
		require.NotContains(t, fields, "output_compression")
		require.Equal(t, &before, task)
	}
}

func TestImageSchedulingBackendLoginBindingAndFreshRoute(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		gid := int64(98762)
		account := testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free")
		account.Type = AccountTypeWeb
		account.ID, account.Status, account.Schedulable, account.Concurrency, account.GroupIDs = 81, StatusActive, true, 2, []int64{gid}
		task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", Prompt: "draw", N: 1, Endpoint: openAIImagesGenerationsEndpoint}
		task.SetOpenAIImagePreuploadBinding(&OpenAIImagePreuploadBinding{AccountID: account.ID})
		requirements := NewOpenAIImageSchedulingRequirements(task, "", true, nil)
		plan, reason := EvaluateOpenAIImageAccount(requirements, account)
		require.Empty(t, reason)
		require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
		repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*account}}
		slots := &excelSharedSlotCache{active: map[int64]int{}}
		svc := &OpenAIGatewayService{accountRepo: repo, cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
		selection, _, plan, err := svc.SelectAccountWithSchedulerForImageTask(WithOpenAIImageGenerationIntent(context.Background()), &gid, "", "gpt-image-2", nil, requirements)
		require.NoError(t, err)
		require.NotNil(t, selection)
		require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
		selection.ReleaseFunc()
		require.Zero(t, slots.active[account.ID])
		// A fresh account snapshot switching to native Responses cannot weaken the binding.
		fresh := testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "plus")
		fresh.ID = account.ID
		_, reason = EvaluateOpenAIImageAccount(requirements, fresh)
		require.NotEmpty(t, reason)
	}
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
}

func TestImageSchedulingStickySurvivesTopKWithinPriority(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	scheduler := &defaultOpenAIAccountScheduler{service: svc, stats: newOpenAIAccountRuntimeStats()}
	first := &Account{ID: 1, Priority: 10, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	sticky := &Account{ID: 2, Priority: 10, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	req := OpenAIAccountScheduleRequest{StickyAccountID: sticky.ID, ImageRequirements: NewOpenAIImageSchedulingRequirements(excelImageTaskFixture(), "", false, nil), LegacyLoadAwareness: true}
	plan := openAIAccountLoadPlan{topK: 1, candidates: []openAIAccountCandidateScore{{account: first, score: 10}, {account: sticky, score: 1}}}
	order := scheduler.buildOpenAISelectionOrder(req, plan)
	require.Len(t, order, 2)
	require.Equal(t, sticky.ID, order[0].account.ID)
	req.ImageRequirements = nil
	require.Len(t, scheduler.buildOpenAISelectionOrder(req, plan), 1, "text scheduler keeps existing top-K behavior")
}

func TestImageSchedulingExcelDegradationUsesAdministratorPriority(t *testing.T) {
	for _, mode := range []string{"legacy", "advanced"} {
		t.Run(mode, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			parent, shadow, _ := excelResourceAccounts()
			gid := int64(98763)
			parent.Schedulable = false
			parent.GroupIDs, shadow.GroupIDs = []int64{gid}, []int64{gid}
			shadow.Credentials = excelImageAccountFixture().Credentials
			shadow.Priority = 1
			other := Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: 10, GroupIDs: []int64{gid}, Credentials: map[string]any{"api_key": "fixture", "model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"}}}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow, other}}
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
			if mode == "advanced" {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
			}
			task := excelImageTaskFixture()
			task.Downstream, task.OutputFormat, task.Size, task.Stream, task.Background = OpenAIImageProtocolResponses, "jpeg", "2048x2048", true, "transparent"
			ctx := WithOpenAIImageSchedulingDiagnostics(WithOpenAIImageGenerationIntent(context.Background()), task)
			requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
			selection, _, plan, err := svc.SelectAccountWithSchedulerForImageTask(ctx, &gid, "", "gpt-image-2", nil, requirements)
			require.NoError(t, err)
			require.Equal(t, shadow.ID, selection.Account.ID)
			require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
			require.True(t, selection.Acquired)
			require.Equal(t, 1, slots.active[shadow.ID])
			require.Zero(t, slots.active[parent.ID])
			selection.ReleaseFunc()
			require.Zero(t, slots.active[shadow.ID])
			require.Zero(t, slots.active[parent.ID])
			snapshot := OpenAIImageSchedulingDiagnosticSnapshot(ctx)
			found := false
			for _, account := range snapshot.Accounts {
				if account.AccountID == shadow.ID {
					require.NotEmpty(t, account.Adaptations)
					found = true
				}
			}
			require.True(t, found)
			selection, _, _, err = svc.SelectAccountWithSchedulerForImageTask(ctx, &gid, "", "gpt-image-2", map[int64]struct{}{shadow.ID: {}}, requirements)
			require.NoError(t, err)
			require.Equal(t, other.ID, selection.Account.ID)
			selection.ReleaseFunc()

			maskedTask := *task
			maskedTask.HasMask = true
			maskedRequirements := NewOpenAIImageSchedulingRequirements(&maskedTask, "", false, nil)
			selection, _, _, err = svc.SelectAccountWithSchedulerForImageTask(ctx, &gid, "", "gpt-image-2", nil, maskedRequirements)
			require.NoError(t, err)
			require.Equal(t, other.ID, selection.Account.ID)
			selection.ReleaseFunc()
			_, _, _, err = svc.SelectAccountWithSchedulerForImageTask(ctx, &gid, "", "gpt-image-2", map[int64]struct{}{other.ID: {}}, maskedRequirements)
			require.Error(t, err)
			require.Zero(t, slots.active[shadow.ID])
			require.Zero(t, slots.active[parent.ID])

			for _, size := range []string{"1025x1024", "1600x1000"} {
				customSizeTask := *task
				customSizeTask.Size = size
				customRequirements := NewOpenAIImageSchedulingRequirements(&customSizeTask, "", false, nil)
				customCtx := WithOpenAIImageSchedulingDiagnostics(WithOpenAIImageGenerationIntent(context.Background()), &customSizeTask)
				attempts := len(slots.limits)
				selection, _, _, err = svc.SelectAccountWithSchedulerForImageTask(customCtx, &gid, "", "gpt-image-2", nil, customRequirements)
				require.NoError(t, err)
				require.Equal(t, shadow.ID, selection.Account.ID)
				require.Len(t, slots.limits, attempts+1)
				selection.ReleaseFunc()
				snapshot := OpenAIImageSchedulingDiagnosticSnapshot(customCtx)
				require.Zero(t, snapshot.Reasons["image_size_incompatible"], "%+v", snapshot)
				selection, _, _, err = svc.SelectAccountWithSchedulerForImageTask(customCtx, &gid, "", "gpt-image-2", map[int64]struct{}{other.ID: {}}, customRequirements)
				require.NoError(t, err)
				require.Equal(t, shadow.ID, selection.Account.ID)
				selection.ReleaseFunc()
			}

			repo.accounts[1].Priority = 20
			selection, _, _, err = svc.SelectAccountWithSchedulerForImageTask(ctx, &gid, "", "gpt-image-2", nil, requirements)
			require.NoError(t, err)
			require.Equal(t, other.ID, selection.Account.ID)
			selection.ReleaseFunc()
		})
	}
}

func TestImageSchedulingChannelMappedModelAdmission(t *testing.T) {
	task := excelImageTaskFixture()
	account := excelImageAccountFixture()
	plan, reason := EvaluateOpenAIImageAccount(NewOpenAIImageSchedulingRequirements(task, "gpt-image-2", false, nil), account)
	require.Empty(t, reason)
	require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
	_, reason = EvaluateOpenAIImageAccount(NewOpenAIImageSchedulingRequirements(task, "unsupported-image-model", false, nil), account)
	require.NotEmpty(t, reason)
	require.Equal(t, "gpt-image-2", task.RequestModel)
}

func TestImageSchedulingDiagnosticBudgetAndUserProjection(t *testing.T) {
	task := excelImageTaskFixture()
	task.Prompt = "private prompt sentinel"
	task.OutputFormat = "jpeg"
	ctx := WithOpenAIImageSchedulingDiagnostics(context.Background(), task)
	collector := imageDiagnosticCollector(ctx)
	for i := 1; i <= 200; i++ {
		account := &Account{ID: int64(i), Priority: i, Credentials: map[string]any{"api_key": "private credential sentinel"}}
		collector.account(account, "image_firefly_constraint", OpenAIImageRoutePlan{}, task)
		RecordOpenAIImageSchedulingAttempt(ctx, account, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages}, "selected")
	}
	snapshot := OpenAIImageSchedulingDiagnosticSnapshot(ctx)
	require.Equal(t, 200, snapshot.Total)
	require.Equal(t, 200, snapshot.Reasons["image_firefly_constraint"])
	require.Positive(t, snapshot.Omitted)
	for _, original := range []string{"", `{"error":{"message":"readable error"}}`, "readable error", strings.Repeat("readable error ", 2000), `{"rectifier_retry_count":3,"error":{"message":"` + strings.Repeat("readable error ", 600) + `"}}`, strings.Repeat("readable error ", 600) + "\n\nrectifier_retry_count=3"} {
		failure := &OpsOpenAIAccountSelectFailure{Layer: "load_balance", FailureReason: "no_available_accounts", ImageScheduling: snapshot}
		merged := MergeOpsOpenAIAccountSelectFailure(original, failure)
		require.LessOrEqual(t, len(merged), OpsErrorLogQueueBodyMaxBytes)
		stored, truncated := SanitizeOpsErrorBodyForQueue(merged)
		require.False(t, truncated)
		require.Contains(t, stored, "image_firefly_constraint")
		require.NotContains(t, stored, "private prompt sentinel")
		require.NotContains(t, stored, "private credential sentinel")
		projected := userVisibleOpsErrorBody(stored)
		require.NotContains(t, projected, "image_scheduling")
		require.NotContains(t, projected, "account_id")
		require.NotContains(t, projected, "priority")
		if original != "" {
			require.Contains(t, projected, "readable error")
		}
	}
}

func TestUserErrorProjectionHistoricalSchedulingForms(t *testing.T) {
	for _, body := range []string{
		`{"layer":"load_balance","failure_reason":"no_available_accounts","candidate_count":4}`,
		`{"layer":"load_balance","failure_reason":"no_available_accounts","failure_detail":"internal-selection","error":"internal scheduler","candidate_count":4,"image_scheduling":{},"rectifier_retry_count":1}`,
		`{"error":{"message":"safe","openai_account_select_failure":{"account_id":42}}}`,
		"safe\n\nopenai_account_select_failure={\"layer\":\"load_balance\",\"failure_reason\":\"no_available_accounts\"}",
	} {
		result := userVisibleOpsErrorBody(body)
		require.NotContains(t, result, "load_balance")
		require.NotContains(t, result, "account_id")
		require.NotContains(t, result, "candidate_count")
		require.NotContains(t, result, "internal-selection")
		require.NotContains(t, result, "internal scheduler")
		if strings.Contains(body, "safe") {
			require.Contains(t, result, "safe")
		}
	}
}
