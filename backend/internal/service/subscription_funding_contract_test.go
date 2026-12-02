package service


func TestSubscriptionFundingPreChargeThreshold(t *testing.T) {
	limit := 10.0
	group := &Group{DailyLimitUSD: &limit, WeeklyLimitUSD: &limit, MonthlyLimitUSD: &limit}
	sub := &UserSubscription{DailyUsageUSD: 9, WeeklyUsageUSD: 9, MonthlyUsageUSD: 9}
	if d, w, m := sub.CheckAllLimits(group, 100); !d || !w || !m {
		t.Fatal("an available subscription must accept an entire request")
	}
	sub.DailyUsageUSD = 10
	if sub.CheckDailyLimit(group, 0) {
		t.Fatal("exactly 100 percent must reject the next charge")
	}
	sub.WeeklyUsageUSD, sub.MonthlyUsageUSD = 11, 10
	if sub.CheckWeeklyLimit(group, 0) || sub.CheckMonthlyLimit(group, 0) {
		t.Fatal("all limited dimensions use a strict precharge threshold")
	}
}
