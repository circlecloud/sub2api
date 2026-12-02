package dto

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserSubscriptionFromService_UsableGroupSummary(t *testing.T) {
	group := &service.Group{ID: 1, Name: "Origin", Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1.4}
	sub := &service.UserSubscription{ID: 4, GroupID: group.ID, Group: group}
	legacy := UserSubscriptionFromService(sub)
	require.Equal(t, []int64{}, legacy.UsableGroupIDs)
	require.Equal(t, []service.SubscriptionUsableGroup{{ID: 1, Name: "Origin", Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: &group.RateMultiplier}}, legacy.UsableGroups)
	group.RateMultiplier = 0
	zeroRate := UserSubscriptionFromService(sub)
	require.NotNil(t, zeroRate.UsableGroups[0].RateMultiplier)
	require.Zero(t, *zeroRate.UsableGroups[0].RateMultiplier)
	group.Extra.Subscription = &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2, 3}}
	targetRate := 0.25
	group.UsableGroups = []service.SubscriptionUsableGroup{{ID: 2, Name: "Target", Status: service.StatusActive, RateMultiplier: &targetRate}}
	configured := UserSubscriptionFromService(sub)
	require.Equal(t, []int64{2, 3}, configured.UsableGroupIDs)
	require.Equal(t, []service.SubscriptionUsableGroup{{ID: 2, Name: "Target", Status: service.StatusActive, RateMultiplier: &targetRate}, {ID: 3, Status: "unavailable"}}, configured.UsableGroups)
	configured.UsableGroupIDs[0] = 99
	configured.UsableGroups[0].Name = "changed"
	require.Equal(t, int64(2), group.Extra.Subscription.UsableGroupIDs[0])
	require.Equal(t, "Target", group.UsableGroups[0].Name)
	group.UsableGroups = nil
	require.Equal(t, []service.SubscriptionUsableGroup{{ID: 2, Status: "unavailable"}, {ID: 3, Status: "unavailable"}}, UserSubscriptionFromService(sub).UsableGroups)
	sub.Group = nil
	missing := UserSubscriptionFromService(sub)
	require.Equal(t, []int64{}, missing.UsableGroupIDs)
	require.Equal(t, []service.SubscriptionUsableGroup{}, missing.UsableGroups)
}

func TestUsageLogFromService_SubscriptionPaymentGroup(t *testing.T) {
	subID := int64(42)
	log := &service.UsageLog{
		BillingType:    service.BillingTypeSubscription,
		SubscriptionID: &subID,
		Group:          &service.Group{ID: 2, Name: "Consumed B"},
		Subscription:   &service.UserSubscription{ID: subID, GroupID: 1, Group: &service.Group{ID: 1, Name: "Paid A"}},
	}
	require.Equal(t, "Paid A", UsageLogFromService(log).SubscriptionGroupName)
	require.Equal(t, "Paid A", UsageLogFromServiceAdmin(log).SubscriptionGroupName)
	log.Subscription.Group = nil
	require.Empty(t, UsageLogFromService(log).SubscriptionGroupName)
	require.Equal(t, &subID, UsageLogFromService(log).SubscriptionID)
	log.Subscription.Group = &service.Group{Name: "Paid A"}
	log.BillingType = service.BillingTypeBalance
	require.Empty(t, UsageLogFromService(log).SubscriptionGroupName)
}

func TestUsageLogFromService_LatencyDetails(t *testing.T) {
	t.Parallel()
	auth, routing, prepare, upstream := 3, 17, 29, 1130
	zero := 0
	for _, tt := range []struct {
		name string
		log  *service.UsageLog
	}{
		{name: "recorded", log: &service.UsageLog{
			AuthLatencyMs: &auth, RoutingLatencyMs: &routing,
			GatewayPrepareLatencyMs: &prepare, UpstreamLatencyMs: &upstream,
		}},
		{name: "zero", log: &service.UsageLog{
			AuthLatencyMs: &zero, RoutingLatencyMs: &zero,
			GatewayPrepareLatencyMs: &zero, UpstreamLatencyMs: &zero,
		}},
		{name: "missing", log: &service.UsageLog{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for name, mapped := range map[string]any{
				"user":  UsageLogFromService(tt.log),
				"admin": UsageLogFromServiceAdmin(tt.log),
			} {
				t.Run(name, func(t *testing.T) {
					encoded, err := json.Marshal(mapped)
					require.NoError(t, err)
					var fields map[string]json.RawMessage
					require.NoError(t, json.Unmarshal(encoded, &fields))
					for key, expected := range map[string]*int{
						"auth_latency_ms":            tt.log.AuthLatencyMs,
						"routing_latency_ms":         tt.log.RoutingLatencyMs,
						"gateway_prepare_latency_ms": tt.log.GatewayPrepareLatencyMs,
						"upstream_latency_ms":        tt.log.UpstreamLatencyMs,
					} {
						require.Contains(t, fields, key)
						var actual *int
						require.NoError(t, json.Unmarshal(fields[key], &actual))
						require.Equal(t, expected, actual, key)
					}
				})
			}
		})
	}
}

func TestUsageLogFromServiceAdmin_DisplayActualCostSemantics(t *testing.T) {
	t.Parallel()

	groupWithMultiplier := func(multiplier float64) *service.Group {
		return &service.Group{Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
			ActualCostMultiplier: &multiplier,
		}}}
	}

	const originalActualCost = 17.25
	cases := []struct {
		name     string
		log      *service.UsageLog
		expected *float64
	}{
		{
			name: "subscription multiplier without subscription ID",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       groupWithMultiplier(1.5),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
			expected: f64Ptr(3),
		},
		{
			name: "explicit zero multiplier",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       groupWithMultiplier(0),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
			expected: f64Ptr(0),
		},
		{
			name: "balance billing",
			log: &service.UsageLog{
				BillingType: service.BillingTypeBalance,
				Group:       groupWithMultiplier(1.5),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
		{
			name: "missing group",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
		{
			name: "missing multiplier",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       &service.Group{},
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
		{
			name: "negative multiplier",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       groupWithMultiplier(-0.5),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
		{
			name: "NaN multiplier",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       groupWithMultiplier(math.NaN()),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
		{
			name: "positive infinity multiplier",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       groupWithMultiplier(math.Inf(1)),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
		{
			name: "negative infinity multiplier",
			log: &service.UsageLog{
				BillingType: service.BillingTypeSubscription,
				Group:       groupWithMultiplier(math.Inf(-1)),
				TotalCost:   2,
				ActualCost:  originalActualCost,
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			dto := UsageLogFromServiceAdmin(tt.log)
			require.Equal(t, originalActualCost, tt.log.ActualCost, "mapping display cost must not mutate the service log")
			require.Equal(t, originalActualCost, dto.ActualCost)

			if tt.expected == nil {
				require.Nil(t, dto.DisplayActualCost)
				return
			}
			require.NotNil(t, dto.DisplayActualCost)
			require.InDelta(t, *tt.expected, *dto.DisplayActualCost, 1e-12)
		})
	}
}

func TestUsageLogFromServiceAdmin_DisplayActualCostUsesSubscriptionGroup(t *testing.T) {
	t.Parallel()

	groupWithMultiplier := func(id int64, multiplier *float64) *service.Group {
		return &service.Group{ID: id, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
			ActualCostMultiplier: multiplier,
		}}}
	}
	requestGroup := groupWithMultiplier(2, f64Ptr(4))
	requestGroup.SubscriptionType = service.SubscriptionTypeStandard
	subscription := func(group *service.Group) *service.UserSubscription {
		groupID := int64(1)
		if group != nil {
			groupID = group.ID
		}
		return &service.UserSubscription{ID: 42, GroupID: groupID, Group: group}
	}
	cases := []struct {
		name         string
		group        *service.Group
		subscription *service.UserSubscription
		billingType  int8
		expected     *float64
	}{
		{"payer multiplier overrides request multiplier", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(1.5))), service.BillingTypeSubscription, f64Ptr(3)},
		{"payer explicit zero", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(0))), service.BillingTypeSubscription, f64Ptr(0)},
		{"payer fractional multiplier", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(0.25))), service.BillingTypeSubscription, f64Ptr(0.5)},
		{"payer null multiplier", requestGroup, subscription(groupWithMultiplier(1, nil)), service.BillingTypeSubscription, nil},
		{"payer missing group", requestGroup, subscription(nil), service.BillingTypeSubscription, nil},
		{"payer negative multiplier", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(-1))), service.BillingTypeSubscription, nil},
		{"payer NaN multiplier", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(math.NaN()))), service.BillingTypeSubscription, nil},
		{"payer infinite multiplier", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(math.Inf(1)))), service.BillingTypeSubscription, nil},
		{"missing subscription relationship", requestGroup, nil, service.BillingTypeSubscription, f64Ptr(8)},
		{"same payer and request group", requestGroup, subscription(requestGroup), service.BillingTypeSubscription, f64Ptr(8)},
		{"missing request group", nil, subscription(groupWithMultiplier(1, f64Ptr(1.5))), service.BillingTypeSubscription, f64Ptr(3)},
		{"balance ignores payer multiplier", requestGroup, subscription(groupWithMultiplier(1, f64Ptr(1.5))), service.BillingTypeBalance, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			subscriptionID := int64(42)
			log := &service.UsageLog{
				BillingType: tc.billingType, Group: tc.group, SubscriptionID: &subscriptionID,
				Subscription: tc.subscription, TotalCost: 2, ActualCost: 17.25,
			}
			mapped := UsageLogFromServiceAdmin(log)
			require.Equal(t, 17.25, log.ActualCost)
			require.Equal(t, 17.25, mapped.ActualCost)
			if tc.expected == nil {
				require.Nil(t, mapped.DisplayActualCost)
				return
			}
			require.NotNil(t, mapped.DisplayActualCost)
			require.InDelta(t, *tc.expected, *mapped.DisplayActualCost, 1e-12)
		})
	}
}

func TestUsageLogFromService_IncludesOpenAIWSMode(t *testing.T) {
	t.Parallel()

	wsLog := &service.UsageLog{
		RequestID:    "req_1",
		Model:        "gpt-5.3-codex",
		OpenAIWSMode: true,
	}
	httpLog := &service.UsageLog{
		RequestID:    "resp_1",
		Model:        "gpt-5.3-codex",
		OpenAIWSMode: false,
	}

	require.True(t, UsageLogFromService(wsLog).OpenAIWSMode)
	require.False(t, UsageLogFromService(httpLog).OpenAIWSMode)
	require.True(t, UsageLogFromServiceAdmin(wsLog).OpenAIWSMode)
	require.False(t, UsageLogFromServiceAdmin(httpLog).OpenAIWSMode)
}

func TestUsageLogFromService_PreservesNativeCompactionAndStream(t *testing.T) {
	t.Parallel()

	log := &service.UsageLog{
		RequestID:          "resp_compaction",
		Model:              "gpt-5.6-sol",
		RequestType:        service.RequestTypeStream,
		Stream:             true,
		NativeCompactionV2: true,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)
	require.Equal(t, "stream", userDTO.RequestType)
	require.True(t, userDTO.Stream)
	require.True(t, userDTO.NativeCompactionV2)
	require.Equal(t, "stream", adminDTO.RequestType)
	require.True(t, adminDTO.Stream)
	require.True(t, adminDTO.NativeCompactionV2)
}

func TestUsageLogFromService_PrefersRequestTypeForLegacyFields(t *testing.T) {
	t.Parallel()

	log := &service.UsageLog{
		RequestID:    "req_2",
		Model:        "gpt-5.3-codex",
		RequestType:  service.RequestTypeWSV2,
		Stream:       false,
		OpenAIWSMode: false,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.Equal(t, "ws_v2", userDTO.RequestType)
	require.True(t, userDTO.Stream)
	require.True(t, userDTO.OpenAIWSMode)
	require.Equal(t, "ws_v2", adminDTO.RequestType)
	require.True(t, adminDTO.Stream)
	require.True(t, adminDTO.OpenAIWSMode)
}

func TestUsageCleanupTaskFromService_RequestTypeMapping(t *testing.T) {
	t.Parallel()

	requestType := int16(service.RequestTypeStream)
	task := &service.UsageCleanupTask{
		ID:     1,
		Status: service.UsageCleanupStatusPending,
		Filters: service.UsageCleanupFilters{
			RequestType: &requestType,
		},
	}

	dtoTask := UsageCleanupTaskFromService(task)
	require.NotNil(t, dtoTask)
	require.NotNil(t, dtoTask.Filters.RequestType)
	require.Equal(t, "stream", *dtoTask.Filters.RequestType)
}

func TestRequestTypeStringPtrNil(t *testing.T) {
	t.Parallel()
	require.Nil(t, requestTypeStringPtr(nil))
}

func TestUsageLogFromService_IncludesServiceTierForUserAndAdmin(t *testing.T) {
	t.Parallel()

	serviceTier := "priority"
	inboundEndpoint := "/v1/chat/completions"
	upstreamEndpoint := "/v1/responses"
	log := &service.UsageLog{
		RequestID:             "req_3",
		Model:                 "gpt-5.4",
		ServiceTier:           &serviceTier,
		InboundEndpoint:       &inboundEndpoint,
		UpstreamEndpoint:      &upstreamEndpoint,
		AccountRateMultiplier: f64Ptr(1.5),
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.NotNil(t, userDTO.ServiceTier)
	require.Equal(t, serviceTier, *userDTO.ServiceTier)
	require.NotNil(t, userDTO.InboundEndpoint)
	require.Equal(t, inboundEndpoint, *userDTO.InboundEndpoint)
	require.Nil(t, userDTO.UpstreamEndpoint)
	require.NotNil(t, adminDTO.ServiceTier)
	require.Equal(t, serviceTier, *adminDTO.ServiceTier)
	require.NotNil(t, adminDTO.InboundEndpoint)
	require.Equal(t, inboundEndpoint, *adminDTO.InboundEndpoint)
	require.NotNil(t, adminDTO.UpstreamEndpoint)
	require.Equal(t, upstreamEndpoint, *adminDTO.UpstreamEndpoint)
	require.NotNil(t, adminDTO.AccountRateMultiplier)
	require.InDelta(t, 1.5, *adminDTO.AccountRateMultiplier, 1e-12)
}

func TestUsageLogFromService_IncludesTokenBreakdownForUserAndAdmin(t *testing.T) {
	t.Parallel()

	log := &service.UsageLog{
		RequestID:         "req_img_tokens",
		Model:             "gpt-image-2",
		TextInputTokens:   120,
		ImageInputTokens:  30,
		TextOutputTokens:  42,
		ImageOutputTokens: 1756,
		ThinkingTokens:    88,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.Equal(t, 120, userDTO.TextInputTokens)
	require.Equal(t, 30, userDTO.ImageInputTokens)
	require.Equal(t, 42, userDTO.TextOutputTokens)
	require.Equal(t, 1756, userDTO.ImageOutputTokens)
	require.Equal(t, 88, userDTO.ThinkingTokens)
	require.Equal(t, 120, adminDTO.TextInputTokens)
	require.Equal(t, 30, adminDTO.ImageInputTokens)
	require.Equal(t, 42, adminDTO.TextOutputTokens)
	require.Equal(t, 1756, adminDTO.ImageOutputTokens)
	require.Equal(t, 88, adminDTO.ThinkingTokens)
}

func TestUsageLogFromService_IncludesInputMediaCountsForUserAndAdmin(t *testing.T) {
	t.Parallel()

	log := &service.UsageLog{
		RequestID:       "req_input_media_counts",
		Model:           "gpt-image-2",
		ImageInputCount: 10,
		FileInputCount:  3,
		ImageCount:      2,
		InputTokens:     123,
		OutputTokens:    456,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.Equal(t, 10, userDTO.ImageInputCount)
	require.Equal(t, 3, userDTO.FileInputCount)
	require.Equal(t, 10, adminDTO.ImageInputCount)
	require.Equal(t, 3, adminDTO.FileInputCount)
}

func TestUsageLogFromService_UsesRequestedModelAndKeepsUpstreamAdminOnly(t *testing.T) {
	t.Parallel()

	upstreamModel := "claude-sonnet-4-20250514"
	upstreamResponseModel := "claude-sonnet-4-20250513"
	upstreamModelMismatch := true
	log := &service.UsageLog{
		RequestID:             "req_4",
		Model:                 upstreamModel,
		RequestedModel:        "claude-sonnet-4",
		UpstreamModel:         &upstreamModel,
		UpstreamResponseModel: &upstreamResponseModel,
		UpstreamModelMismatch: &upstreamModelMismatch,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.Equal(t, "claude-sonnet-4", userDTO.Model)
	require.Equal(t, "claude-sonnet-4", adminDTO.Model)

	userJSON, err := json.Marshal(userDTO)
	require.NoError(t, err)
	require.NotContains(t, string(userJSON), "upstream_model")
	require.NotContains(t, string(userJSON), "upstream_response_model")
	require.NotContains(t, string(userJSON), "upstream_model_mismatch")

	adminJSON, err := json.Marshal(adminDTO)
	require.NoError(t, err)
	require.Contains(t, string(adminJSON), `"upstream_model":"claude-sonnet-4-20250514"`)
	require.Contains(t, string(adminJSON), `"upstream_response_model":"claude-sonnet-4-20250513"`)
	require.Contains(t, string(adminJSON), `"upstream_model_mismatch":true`)
}

func TestUsageLogFromService_KeepsUserBillingAndIPWithoutAdminCostFields(t *testing.T) {
	t.Parallel()

	ipAddress := "203.0.113.10"
	accountRateMultiplier := 1.5
	accountStatsCost := 0.21
	log := &service.UsageLog{
		RequestID:             "req_user_visible_billing",
		Model:                 "gpt-5.4",
		InputCost:             0.01,
		OutputCost:            0.02,
		CacheCreationCost:     0.03,
		CacheReadCost:         0.04,
		TotalCost:             0.10,
		ActualCost:            0.08,
		RateMultiplier:        0.8,
		IPAddress:             &ipAddress,
		AccountRateMultiplier: &accountRateMultiplier,
		AccountStatsCost:      &accountStatsCost,
	}

	userDTO := UsageLogFromService(log)
	require.Equal(t, 0.01, userDTO.InputCost)
	require.Equal(t, 0.02, userDTO.OutputCost)
	require.Equal(t, 0.03, userDTO.CacheCreationCost)
	require.Equal(t, 0.04, userDTO.CacheReadCost)
	require.Equal(t, 0.10, userDTO.TotalCost)
	require.Equal(t, 0.08, userDTO.ActualCost)
	require.Equal(t, 0.8, userDTO.RateMultiplier)
	require.NotNil(t, userDTO.IPAddress)
	require.Equal(t, ipAddress, *userDTO.IPAddress)

	userJSON, err := json.Marshal(userDTO)
	require.NoError(t, err)
	require.NotContains(t, string(userJSON), "account_rate_multiplier")
	require.NotContains(t, string(userJSON), "account_stats_cost")
	require.NotContains(t, string(userJSON), "account_cost")
}

func TestUsageLogFromService_UsersSeeRequestedReasoningEffortOnly(t *testing.T) {
	t.Parallel()

	requested := "max"
	forwarded := "xhigh"
	log := &service.UsageLog{
		RequestID:                "req_effort",
		Model:                    "gpt-5.4",
		ReasoningEffort:          &forwarded,
		RequestedReasoningEffort: &requested,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.NotNil(t, userDTO.ReasoningEffort)
	require.Equal(t, requested, *userDTO.ReasoningEffort)
	require.NotNil(t, adminDTO.ReasoningEffort)
	require.Equal(t, requested, *adminDTO.ReasoningEffort)
	require.NotNil(t, adminDTO.UpstreamReasoningEffort)
	require.Equal(t, forwarded, *adminDTO.UpstreamReasoningEffort)

	userJSON, err := json.Marshal(userDTO)
	require.NoError(t, err)
	require.Contains(t, string(userJSON), `"reasoning_effort":"max"`)
	require.NotContains(t, string(userJSON), "upstream_reasoning_effort")
	require.NotContains(t, string(userJSON), "requested_reasoning_effort")

	adminJSON, err := json.Marshal(adminDTO)
	require.NoError(t, err)
	require.Contains(t, string(adminJSON), `"reasoning_effort":"max"`)
	require.Contains(t, string(adminJSON), `"upstream_reasoning_effort":"xhigh"`)

	requested = "auto"
	for _, forwarded := range []string{"none", "medium", "auto", ""} {
		t.Run("auto/"+forwarded, func(t *testing.T) {
			row := &service.UsageLog{RequestedReasoningEffort: &requested}
			if forwarded != "" {
				row.ReasoningEffort = &forwarded
			}
			userDTO := UsageLogFromService(row)
			adminDTO := UsageLogFromServiceAdmin(row)
			require.Equal(t, &requested, userDTO.ReasoningEffort)
			require.Equal(t, &requested, adminDTO.ReasoningEffort)
			if forwarded == "auto" || forwarded == "" {
				require.Nil(t, adminDTO.UpstreamReasoningEffort)
			} else {
				require.Equal(t, &forwarded, adminDTO.UpstreamReasoningEffort)
			}
		})
	}
}

func TestUsageLogFromService_OmitsUpstreamReasoningEffortWhenUnmapped(t *testing.T) {
	t.Parallel()

	effort := "high"
	log := &service.UsageLog{
		RequestID:                "req_effort_same",
		Model:                    "gpt-5.4",
		ReasoningEffort:          &effort,
		RequestedReasoningEffort: &effort,
	}

	adminDTO := UsageLogFromServiceAdmin(log)
	require.NotNil(t, adminDTO.ReasoningEffort)
	require.Equal(t, effort, *adminDTO.ReasoningEffort)
	require.Nil(t, adminDTO.UpstreamReasoningEffort)

	adminJSON, err := json.Marshal(adminDTO)
	require.NoError(t, err)
	require.NotContains(t, string(adminJSON), "upstream_reasoning_effort")

	for requested, forwarded := range map[string]string{" MAX ": "max", "x-high": "xhigh", " Auto ": "auto"} {
		log.RequestedReasoningEffort = &requested
		log.ReasoningEffort = &forwarded
		require.Nil(t, UsageLogFromServiceAdmin(log).UpstreamReasoningEffort)
	}
}

func TestUsageLogFromService_IncludesUpstreamUsageFields(t *testing.T) {
	t.Parallel()

	quantity := 2.5
	unit := "kiro_credit"
	usdPerUnit := 0.04
	source := "metering_event"
	log := &service.UsageLog{
		RequestID:               "req_upstream_usage",
		Model:                   "claude-sonnet-4-6",
		UpstreamUsageQuantity:   &quantity,
		UpstreamUsageUnit:       &unit,
		UpstreamUsageUSDPerUnit: &usdPerUnit,
		UpstreamUsageSource:     &source,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.NotNil(t, userDTO.UpstreamUsageQuantity)
	require.InDelta(t, quantity, *userDTO.UpstreamUsageQuantity, 1e-12)
	require.NotNil(t, userDTO.UpstreamUsageUnit)
	require.Equal(t, unit, *userDTO.UpstreamUsageUnit)
	require.NotNil(t, userDTO.UpstreamUsageUSDPerUnit)
	require.InDelta(t, usdPerUnit, *userDTO.UpstreamUsageUSDPerUnit, 1e-12)
	require.NotNil(t, userDTO.UpstreamUsageSource)
	require.Equal(t, source, *userDTO.UpstreamUsageSource)
	require.NotNil(t, adminDTO.UpstreamUsageQuantity)
	require.InDelta(t, quantity, *adminDTO.UpstreamUsageQuantity, 1e-12)
}

func TestUsageLogFromService_IncludesKiroContextUsagePercentage(t *testing.T) {
	t.Parallel()

	pct := 37.5
	log := &service.UsageLog{
		RequestID:              "req_kiro_context_pct",
		Model:                  "claude-sonnet-4.6",
		ContextUsagePercentage: &pct,
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.NotNil(t, userDTO.ContextUsagePercentage)
	require.InDelta(t, pct, *userDTO.ContextUsagePercentage, 1e-12)
	require.NotNil(t, adminDTO.ContextUsagePercentage)
	require.InDelta(t, pct, *adminDTO.ContextUsagePercentage, 1e-12)
}

func TestUsageLogFromService_FallsBackToLegacyModelWhenRequestedModelMissing(t *testing.T) {
	t.Parallel()

	log := &service.UsageLog{
		RequestID: "req_legacy",
		Model:     "claude-3",
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	require.Equal(t, "claude-3", userDTO.Model)
	require.Equal(t, "claude-3", adminDTO.Model)
}

func TestUsageLogFromService_IncludesImageBillingMetadataForUserAndAdmin(t *testing.T) {
	t.Parallel()

	imageSize := "4K"
	inputSize := "1024x1024"
	outputSize := "3840x2160"
	source := "output"
	log := &service.UsageLog{
		RequestID:          "req_image_metadata",
		Model:              "gpt-image-2",
		ImageCount:         2,
		ImageSize:          &imageSize,
		ImageInputSize:     &inputSize,
		ImageOutputSize:    &outputSize,
		ImageSizeSource:    &source,
		ImageSizeBreakdown: map[string]int{"4K": 2},
	}

	userDTO := UsageLogFromService(log)
	adminDTO := UsageLogFromServiceAdmin(log)

	for _, got := range []*UsageLog{userDTO, &adminDTO.UsageLog} {
		require.Equal(t, 2, got.ImageCount)
		require.NotNil(t, got.ImageSize)
		require.Equal(t, imageSize, *got.ImageSize)
		require.NotNil(t, got.ImageInputSize)
		require.Equal(t, inputSize, *got.ImageInputSize)
		require.NotNil(t, got.ImageOutputSize)
		require.Equal(t, outputSize, *got.ImageOutputSize)
		require.NotNil(t, got.ImageSizeSource)
		require.Equal(t, source, *got.ImageSizeSource)
		require.Equal(t, map[string]int{"4K": 2}, got.ImageSizeBreakdown)
	}
}

func TestUsageLogFromService_PreservesHistoricalMissingImageSize(t *testing.T) {
	t.Parallel()

	log := &service.UsageLog{
		RequestID:  "req_legacy_image_missing_size",
		Model:      "gpt-image-2",
		ImageCount: 1,
		ImageSize:  nil,
	}

	dto := UsageLogFromService(log)
	require.Equal(t, 1, dto.ImageCount)
	require.Nil(t, dto.ImageSize)
	require.Nil(t, dto.ImageInputSize)
	require.Nil(t, dto.ImageOutputSize)
	require.Nil(t, dto.ImageSizeSource)
	require.Nil(t, dto.ImageSizeBreakdown)

	body, err := json.Marshal(dto)
	require.NoError(t, err)
	require.Contains(t, string(body), `"image_size":null`)
	require.NotContains(t, string(body), `"image_size":"2K"`)
}

func f64Ptr(value float64) *float64 {
	return &value
}

func TestUsageLogApplyResponseModel(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }

	cases := []struct {
		name string
		log  service.UsageLog
		want *string
	}{
		{
			name: "prefers upstream response model and hides mapping chain",
			log: service.UsageLog{
				Model:                 "claude-sonnet-4-5",
				RequestedModel:        "claude-sonnet-4-5",
				UpstreamModel:         strPtr("mid-model"),
				UpstreamResponseModel: strPtr("final-model-20260101"),
				ModelMappingChain:     strPtr("claude-sonnet-4-5→mid-model→final-model"),
			},
			want: strPtr("final-model-20260101"),
		},
		{
			name: "falls back to upstream model",
			log: service.UsageLog{
				Model:          "gpt-5",
				RequestedModel: "gpt-5",
				UpstreamModel:  strPtr("gpt-5-mini"),
			},
			want: strPtr("gpt-5-mini"),
		},
		{
			name: "falls back to billing model when requested differs",
			log: service.UsageLog{
				Model:          "gpt-5-mini",
				RequestedModel: "gpt-5",
			},
			want: strPtr("gpt-5-mini"),
		},
		{
			name: "omitted when final equals requested",
			log: service.UsageLog{
				Model:                 "gpt-5",
				RequestedModel:        "gpt-5",
				UpstreamResponseModel: strPtr(" gpt-5 "),
			},
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := UsageLogFromService(&tc.log)
			require.Nil(t, out.ResponseModel, "response_model must be opt-in")

			out.ApplyResponseModel(&tc.log)
			require.Equal(t, tc.want, out.ResponseModel)

			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "model_mapping_chain")
			require.NotContains(t, string(raw), "upstream_model")
		})
	}
}
