package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelAdmissionChecksProxyPool(t *testing.T) {
	for _, mode := range []string{"excel", "unavailable", "ordinary"} {
		t.Run(mode, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			pool := adminAccountProxyPoolAccount(child.ID, 7, 1)
			child.Proxy, child.ProxyID, child.Extra = pool.Proxy, pool.ProxyID, pool.Extra
			selected, err := ComposeExcelShadowRuntimeAccount(child, parent)
			require.NoError(t, err)
			if mode == "unavailable" {
				selected = freezeExcelRequestSettings(selected, OpenAIExcelSettings{ConfigUnavailable: true})
			}
			if mode == "ordinary" {
				selected.UpstreamProtocol = UpstreamProtocolDefault
				selected.ParentAccountID = nil
			}
			cache := newAdminAccountProxyPoolCache()
			resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(7, 1)}, nil, cache)
			busyCtx, cancelBusy := context.WithCancel(t.Context())
			defer cancelBusy()
			_, acquired, busyRelease, err := resolver.PrepareAccountProxyPoolRequest(busyCtx, selected)
			require.NoError(t, err)
			require.True(t, acquired)
			defer busyRelease()
			svc := &OpenAIGatewayService{cfg: &config.Config{}, proxyResolver: resolver, settingService: excelSettingsWithLegacyRows(t)}
			released := 0
			selectionCtx, cancelSelection := context.WithCancel(t.Context())
			defer cancelSelection()
			_, err = svc.newSelectionResult(selectionCtx, selected, true, func() { released++ }, nil, false)
			require.ErrorIs(t, err, ErrProxyPoolAssignedMembersExhausted)
			require.Equal(t, 1, released)
		})
	}
}

func TestExcelAdmissionFreezesSettingsAndRechecksAccount(t *testing.T) {
	for _, change := range []string{"none", "proxy", "disabled", "group", "capacity", "quota"} {
		t.Run(change, func(t *testing.T) {
			repo := newExcelAdmissionRepo()
			child := &repo.accounts[1]
			child.Proxy = &Proxy{ID: 7, Protocol: "http", Host: "old-proxy.invalid", Port: 8080, Status: StatusActive}
			child.ProxyID = &child.Proxy.ID
			svc := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
			selected, err := svc.resolveOpenAIExcelSchedulingAccount(t.Context(), child)
			require.NoError(t, err)
			settings := OpenAIExcelSettings{ConfigUnavailable: true, ToolFilter: OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{"original"}}}
			selected = freezeExcelRequestSettings(selected, settings)
			plan := &AccountWaitPlan{AccountID: selected.ID, MaxConcurrency: selected.Concurrency, Timeout: time.Second}
			selection, err := svc.newSelectionResult(t.Context(), selected, false, nil, plan)
			require.NoError(t, err)
			settings.ToolFilter.Names[0] = "changed source"
			snapshot := excelRequestSettings(t.Context(), nil, selection.Account)
			require.Equal(t, []string{"original"}, snapshot.ToolFilter.Names)
			snapshot.ToolFilter.Names[0] = "changed returned snapshot"
			latest, err := svc.recheckExcelSelectionForAdmission(t.Context(), selection.Account, plan.MaxConcurrency)
			require.NoError(t, err)
			require.True(t, latest.excelSettings.ConfigUnavailable)
			require.Equal(t, []string{"original"}, latest.excelSettings.ToolFilter.Names)
			require.Equal(t, selected.Concurrency, selection.WaitPlan.MaxConcurrency)
			switch change {
			case "proxy":
				child.Proxy = &Proxy{ID: 8, Protocol: "http", Host: "changed.invalid", Port: 8081, Status: StatusActive}
				child.ProxyID = &child.Proxy.ID
			case "disabled":
				child.Status = StatusDisabled
			case "group":
				child.GroupIDs = []int64{1}
			case "capacity":
				child.Concurrency = 1
			case "quota":
				until := time.Now().Add(time.Hour)
				child.RateLimitResetAt = &until
			}
			err = selection.WaitPlan.Validate(t.Context())
			if change == "none" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
