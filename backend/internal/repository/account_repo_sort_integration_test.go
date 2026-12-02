//go:build integration

package repository

import (
	"fmt"
	"sort"
	"time"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (s *AccountRepoSuite) TestListWithFilters_SortUsage7dCanonicalExcelResources() {
	type expectedRow struct {
		id        int64
		remaining *float64
	}
	var expected []expectedRow
	for _, parentType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		for _, tc := range []struct {
			name      string
			used      any
			present   bool
			remaining *float64
		}{
			{name: "high-usage", used: 85.0, present: true, remaining: float64Pointer(15)},
			{name: "low-usage", used: 20.0, present: true, remaining: float64Pointer(80)},
			{name: "zero-usage", used: 0.0, present: true, remaining: float64Pointer(100)},
			{name: "missing-canonical"},
			{name: "null-canonical", present: true},
		} {
			// Historical fields deliberately disagree with the canonical value.
			extra := map[string]any{
				"openai_oauth_codex_7d_used_percent": 99.0,
				"openai_oauth_7d_used_percent":       98.0,
			}
			if tc.present {
				extra["codex_7d_used_percent"] = tc.used
			}
			parent := mustCreateAccount(s.T(), s.client, &service.Account{
				Name: parentType + "-" + tc.name, Platform: service.PlatformOpenAI, Type: parentType, Extra: extra,
			})
			// Parent linkage and Excel protocol must satisfy the database constraint atomically.
			shadow, err := s.client.Account.Create().
				SetName("excel-" + parent.Name).SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).
				SetParentAccountID(parent.ID).SetUpstreamProtocol(dbaccount.UpstreamProtocolExcel).
				SetQuotaDimension(dbaccount.QuotaDimensionGlobal).SetCredentials(map[string]any{}).
				SetExtra(map[string]any{"codex_7d_used_percent": 97.0, "openai_oauth_codex_7d_used_percent": 96.0}).
				Save(s.ctx)
			s.Require().NoError(err)
			parentRemaining := tc.remaining
			if parentType == service.AccountTypeWeb {
				// The Web row represents ChatGPT; only its Excel projection uses Codex.
				parentRemaining = nil
			}
			expected = append(expected, expectedRow{parent.ID, parentRemaining}, expectedRow{shadow.ID, tc.remaining})
		}
	}

	for _, order := range []string{"asc", "desc"} {
		want := append([]expectedRow(nil), expected...)
		sort.Slice(want, func(i, j int) bool {
			a, b := want[i], want[j]
			if a.remaining == nil || b.remaining == nil {
				if a.remaining != nil {
					return true
				}
				if b.remaining != nil {
					return false
				}
			} else if *a.remaining != *b.remaining {
				if order == "desc" {
					return *a.remaining > *b.remaining
				}
				return *a.remaining < *b.remaining
			}
			return a.id > b.id // Existing deterministic secondary order.
		})
		for _, pageSize := range []int{3, len(want)} {
			var gotIDs []int64
			for page := 1; page <= (len(want)+pageSize-1)/pageSize; page++ {
				accounts, result, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{
					Page: page, PageSize: pageSize, SortBy: "usage_7d_remaining", SortOrder: order,
				}, service.AccountListFilters{})
				s.Require().NoError(err, "%s page=%d size=%d", order, page, pageSize)
				s.Require().Equal(int64(len(want)), result.Total)
				for _, account := range accounts {
					gotIDs = append(gotIDs, account.ID)
				}
			}
			wantIDs := make([]int64, len(want))
			for i, row := range want {
				wantIDs[i] = row.id
			}
			s.Require().Equal(wantIDs, gotIDs, "%s size=%d: sorting must precede pagination; NULL stays last and zero stays numeric", order, pageSize)
		}
	}
}

func float64Pointer(value float64) *float64 { return &value }

func (s *AccountRepoSuite) TestList_DefaultSortByNameAsc() {
	mustCreateAccount(s.T(), s.client, &service.Account{Name: "z-account"})
	mustCreateAccount(s.T(), s.client, &service.Account{Name: "a-account"})

	accounts, _, err := s.repo.List(s.ctx, pagination.PaginationParams{Page: 1, PageSize: 10})
	s.Require().NoError(err)
	s.Require().Len(accounts, 2)
	s.Require().Equal("a-account", accounts[0].Name)
	s.Require().Equal("z-account", accounts[1].Name)
}

func (s *AccountRepoSuite) TestListWithFilters_SortByPriorityDesc() {
	mustCreateAccount(s.T(), s.client, &service.Account{Name: "low-priority", Priority: 10})
	mustCreateAccount(s.T(), s.client, &service.Account{Name: "high-priority", Priority: 90})

	accounts, _, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  10,
		SortBy:    "priority",
		SortOrder: "desc",
	}, service.AccountListFilters{})
	s.Require().NoError(err)
	s.Require().Len(accounts, 2)
	s.Require().Equal("high-priority", accounts[0].Name)
	s.Require().Equal("low-priority", accounts[1].Name)
}

func (s *AccountRepoSuite) TestListWithFilters_SortByUpstreamBillingRateWithMissingLast() {
	makeAccount := func(name, status string, rate any) {
		extra := map[string]any{}
		if rate != nil {
			extra[service.UpstreamBillingProbeExtraKey] = map[string]any{
				"status": status,
				"data":   map[string]any{"effective_rate_multiplier": rate},
			}
		}
		mustCreateAccount(s.T(), s.client, &service.Account{Name: name, Extra: extra})
	}
	makeAccount("high-rate", service.UpstreamBillingProbeStatusOK, 0.8)
	makeAccount("low-rate", service.UpstreamBillingProbeStatusOK, 0.03)
	makeAccount("missing-rate", "", nil)
	makeAccount("unsupported-with-retained-rate", service.UpstreamBillingProbeStatusUnsupported, 0.01)

	for _, tc := range []struct {
		order string
		want  []string
	}{
		{order: "asc", want: []string{"low-rate", "high-rate", "missing-rate", "unsupported-with-retained-rate"}},
		{order: "desc", want: []string{"high-rate", "low-rate", "unsupported-with-retained-rate", "missing-rate"}},
	} {
		accounts, _, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{
			Page: 1, PageSize: 10, SortBy: "upstream_billing_rate", SortOrder: tc.order,
		}, service.AccountListFilters{})
		s.Require().NoError(err)
		s.Require().Len(accounts, 4)
		for i, name := range tc.want {
			s.Require().Equal(name, accounts[i].Name)
		}
	}
}

func (s *AccountRepoSuite) TestListWithFilters_SortByCurrentUpstreamBillingRateDuringPeak() {
	now := time.Now()
	locations := []string{"UTC", "Asia/Shanghai", "America/New_York", "Europe/London"}
	var timezone string
	var minute int
	for _, name := range locations {
		location, err := time.LoadLocation(name)
		s.Require().NoError(err)
		local := now.In(location)
		candidate := local.Hour()*60 + local.Minute()
		if candidate >= 2 && candidate <= 1436 {
			timezone = name
			minute = candidate
			break
		}
	}
	s.Require().NotEmpty(timezone)

	peakStart := fmt.Sprintf("%02d:%02d", (minute-2)/60, (minute-2)%60)
	peakEnd := fmt.Sprintf("%02d:%02d", (minute+3)/60, (minute+3)%60)
	mustCreateAccount(s.T(), s.client, &service.Account{
		Name: "current-peak-rate",
		Extra: map[string]any{
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status": service.UpstreamBillingProbeStatusOK,
				"data": map[string]any{
					"billing_scope":             "token",
					"resolved_rate_multiplier":  1.0,
					"effective_rate_multiplier": 1.0,
					"peak_rate_enabled":         true,
					"peak_start":                peakStart,
					"peak_end":                  peakEnd,
					"peak_rate_multiplier":      10.0,
					"timezone":                  timezone,
				},
			},
		},
	})
	mustCreateAccount(s.T(), s.client, &service.Account{
		Name: "current-off-peak-rate",
		Extra: map[string]any{
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status": service.UpstreamBillingProbeStatusOK,
				"data": map[string]any{
					"effective_rate_multiplier": 5.0,
				},
			},
		},
	})

	for _, tc := range []struct {
		order string
		want  []string
	}{
		{order: "asc", want: []string{"current-off-peak-rate", "current-peak-rate"}},
		{order: "desc", want: []string{"current-peak-rate", "current-off-peak-rate"}},
	} {
		accounts, _, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{
			Page: 1, PageSize: 10, SortBy: "upstream_billing_rate", SortOrder: tc.order,
		}, service.AccountListFilters{})
		s.Require().NoError(err)
		s.Require().Len(accounts, 2)
		for i, name := range tc.want {
			s.Require().Equal(name, accounts[i].Name)
		}
	}
}
