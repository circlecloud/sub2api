package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProxyPoolDefaultsAndNormalize(t *testing.T) {
	t.Parallel()

	proxy := &Proxy{
		Protocol: ProxyProtocolPool,
		Host:     "old.example.com",
		Port:     8080,
		Username: "user",
		Password: "pass",
	}
	if !proxy.IsPool() {
		t.Fatal("IsPool() = false, want true")
	}
	proxy.NormalizePool()
	if proxy.Host != ProxyPoolHost || proxy.Port != ProxyPoolPort || proxy.Username != "" || proxy.Password != "" {
		t.Fatalf("NormalizePool mismatch: %+v", proxy)
	}
	if proxy.PoolStrategy != PoolStrategyStickyAccount || proxy.PoolEngine != PoolEngineNative || proxy.PoolFailThreshold != 3 || proxy.PoolRecoverySeconds != 60 {
		t.Fatalf("pool defaults mismatch: %+v", proxy)
	}
	if !IsValidProxyProtocol(ProxyProtocolPool) {
		t.Fatal("pool should be a valid proxy protocol")
	}
	if !IsValidProxyProtocol(ProxyProtocolSS) {
		t.Fatal("shadowsocks protocol should be valid")
	}
	if IsValidProxyProtocol("ss2022") {
		t.Fatal("ss2022 must remain unsupported until the 2022 protocol is implemented")
	}
}

func TestProxyPoolSelector(t *testing.T) {
	t.Parallel()

	now := time.Now()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, Weight: 1, Priority: 20, LatencyMs: proxyPoolIntPtr(30)},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, Weight: 3, Priority: 10, LatencyMs: proxyPoolIntPtr(10)},
		{ID: 3, ProxyID: 9, NormalizedURL: "socks5://c:1080", Status: ProxyPoolMemberStatusInactive, Enabled: true, Weight: 1, Priority: 1, LatencyMs: proxyPoolIntPtr(1)},
		{ID: 4, ProxyID: 9, NormalizedURL: "socks5://d:1080", Status: ProxyPoolMemberStatusActive, Enabled: false, Weight: 1, Priority: 1, LatencyMs: proxyPoolIntPtr(1)},
		{ID: 5, ProxyID: 9, NormalizedURL: "socks5://e:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: proxyPoolPtrTime(now.Add(time.Hour)), Weight: 1, Priority: 1, LatencyMs: proxyPoolIntPtr(1)},
	}
	selector := NewProxyPoolSelector()

	sticky1, err := selector.Select(PoolStrategyStickyAccount, 9, 123, "api.example.com", members)
	if err != nil {
		t.Fatalf("sticky select failed: %v", err)
	}
	sticky2, err := selector.Select(PoolStrategyStickyAccount, 9, 123, "api.example.com", members)
	if err != nil {
		t.Fatalf("sticky select failed: %v", err)
	}
	if sticky1.ID != sticky2.ID {
		t.Fatalf("sticky not stable: %d != %d", sticky1.ID, sticky2.ID)
	}

	rr1, _ := selector.Select(PoolStrategyRoundRobin, 9, 0, "", members)
	rr2, _ := selector.Select(PoolStrategyRoundRobin, 9, 0, "", members)
	if rr1.ID == rr2.ID {
		t.Fatalf("round robin did not advance: %d", rr1.ID)
	}

	random, err := selector.Select(PoolStrategyRandom, 9, 0, "", members)
	if err != nil || (random.ID != 1 && random.ID != 2) {
		t.Fatalf("random selected unavailable member: member=%+v err=%v", random, err)
	}

	failover, _ := selector.Select(PoolStrategyFailover, 9, 0, "", members)
	if failover.ID != 2 {
		t.Fatalf("failover selected ID %d, want 2", failover.ID)
	}
	latency, _ := selector.Select(PoolStrategyLatency, 9, 0, "", members)
	if latency.ID != 2 {
		t.Fatalf("latency selected ID %d, want 2", latency.ID)
	}
}

func TestProxyPoolDefaultsAutoDisableOnFailureDefaultFalse(t *testing.T) {
	t.Parallel()

	proxy := &Proxy{Protocol: ProxyProtocolPool}
	proxy.NormalizePool()

	if proxy.PoolAutoDisableOnFailure {
		t.Fatal("PoolAutoDisableOnFailure default = true, want false")
	}
}

func TestProxyPoolStickyAccountPrefersOneIPPerAccount(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	first, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("first select failed: %v", err)
	}
	second, err := selector.Select(PoolStrategyStickyAccount, 9, 202, "chatgpt.com", members)
	if err != nil {
		t.Fatalf("second select failed: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("sticky account reused member %d while an unused member exists", first.ID)
	}

	firstOtherHost, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.another.example", members)
	if err != nil {
		t.Fatalf("cross-host select failed: %v", err)
	}
	if firstOtherHost.ID != first.ID {
		t.Fatalf("same account should keep member across hosts: got %d want %d", firstOtherHost.ID, first.ID)
	}
}

func TestProxyPoolStickyAccountRebalancesSharedAssignmentsWhenNewMemberAvailable(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	initialMembers := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	fullMembers := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 3, ProxyID: 9, NormalizedURL: "socks5://c:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	selectedByAccount := map[int64]int64{}
	for _, accountID := range []int64{101, 202, 303} {
		selected, err := selector.Select(PoolStrategyStickyAccount, 9, accountID, "api.openai.com", initialMembers)
		if err != nil {
			t.Fatalf("initial select account %d failed: %v", accountID, err)
		}
		selectedByAccount[accountID] = selected.ID
	}
	owners := map[int64]int{}
	var sharedAccount int64
	for accountID, memberID := range selectedByAccount {
		owners[memberID]++
		if owners[memberID] > 1 {
			sharedAccount = accountID
		}
	}
	if sharedAccount == 0 {
		t.Fatalf("initial two-member pool should force one shared assignment, got %v", selectedByAccount)
	}

	seenAfterRefill := map[int64]struct{}{}
	for _, accountID := range []int64{101, 202, 303} {
		selected, err := selector.Select(PoolStrategyStickyAccount, 9, accountID, "api.openai.com", fullMembers)
		if err != nil {
			t.Fatalf("refill select account %d failed: %v", accountID, err)
		}
		if _, exists := seenAfterRefill[selected.ID]; exists {
			t.Fatalf("shared sticky assignments should rebalance when unused member is available: member %d reused after refill", selected.ID)
		}
		seenAfterRefill[selected.ID] = struct{}{}
	}
	if len(seenAfterRefill) != len(fullMembers) {
		t.Fatalf("expected all refilled members to be used, got %v", seenAfterRefill)
	}
}

func TestProxyPoolStickyAccountReusesLeastOwnedWhenMembersInsufficient(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	owners := map[int64]int{}
	for _, accountID := range []int64{101, 202, 303, 404} {
		selected, err := selector.Select(PoolStrategyStickyAccount, 9, accountID, "api.openai.com", members)
		if err != nil {
			t.Fatalf("select account %d failed: %v", accountID, err)
		}
		owners[selected.ID]++
	}
	if len(owners) != 2 {
		t.Fatalf("expected both members to be used, got owners=%v", owners)
	}
	if diff := owners[1] - owners[2]; diff < -1 || diff > 1 {
		t.Fatalf("expected least-owned reuse to keep distribution balanced, got owners=%v", owners)
	}
}

func TestProxyPoolStickyAccountReservationSurvivesRequestEnd(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	first, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("first select failed: %v", err)
	}
	second, err := selector.Select(PoolStrategyStickyAccount, 9, 202, "api.openai.com", members)
	if err != nil {
		t.Fatalf("second select failed: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("second account reused member %d while first account reservation should survive request end", first.ID)
	}
	firstAgain, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "chatgpt.com", members)
	if err != nil {
		t.Fatalf("first account reselect failed: %v", err)
	}
	if firstAgain.ID != first.ID {
		t.Fatalf("first account reservation was not stable after request end: got %d want %d", firstAgain.ID, first.ID)
	}
}

func TestProxyPoolStickyAccountReservationExpiresAfterTTL(t *testing.T) {
	t.Parallel()

	base := time.Now()
	selector := NewProxyPoolSelector()
	selector.now = func() time.Time { return base }
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	first, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("first select failed: %v", err)
	}
	selector.now = func() time.Time { return base.Add(time.Hour) }
	second, err := selector.Select(PoolStrategyStickyAccount, 9, 202, "api.openai.com", members)
	if err != nil {
		t.Fatalf("second select failed: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("second account reused member %d before reservation TTL expired", first.ID)
	}

	selector.now = func() time.Time { return base.Add(DefaultProxyPoolAssignmentTTL + time.Second) }
	third, err := selector.Select(PoolStrategyStickyAccount, 9, 303, "api.openai.com", members[:1])
	if err != nil {
		t.Fatalf("third select failed: %v", err)
	}
	if third.ID != first.ID {
		t.Fatalf("expired reservation did not release member: got %d want %d", third.ID, first.ID)
	}
}

func TestProxyPoolStickyAccountSwitchNextReassigns(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 3, ProxyID: 9, NormalizedURL: "socks5://c:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	first, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("first select failed: %v", err)
	}
	selector.SwitchNext(9, 101, "api.openai.com")
	second, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "chatgpt.com", members)
	if err != nil {
		t.Fatalf("second select failed: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("SwitchNext did not reassign sticky member: %d", first.ID)
	}
	third, err := selector.Select(PoolStrategyStickyAccount, 9, 202, "api.openai.com", members)
	if err != nil {
		t.Fatalf("third select failed: %v", err)
	}
	if third.ID == second.ID {
		t.Fatalf("new account reused switched account member %d while another member was available", second.ID)
	}
}

func TestProxyPoolStickyAssignmentsSurviveOtherPoolSelection(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	poolA := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	poolB := []ProxyPoolMember{
		{ID: 11, ProxyID: 10, NormalizedURL: "socks5://c:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	first, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.openai.com", poolA)
	if err != nil {
		t.Fatalf("pool A first select failed: %v", err)
	}
	if _, err := selector.Select(PoolStrategyStickyAccount, 10, 303, "api.openai.com", poolB); err != nil {
		t.Fatalf("pool B select failed: %v", err)
	}
	second, err := selector.Select(PoolStrategyStickyAccount, 9, 202, "api.openai.com", poolA)
	if err != nil {
		t.Fatalf("pool A second select failed: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("selecting another pool discarded pool A ownership; reused member %d while another member was available", first.ID)
	}
}

func TestProxyPoolSelectorAssignmentSnapshotFiltersExpiresAndSorts(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	selector := NewProxyPoolSelector()
	selector.now = func() time.Time { return base }
	selector.assignments["9:300"] = proxyPoolAssignment{PoolID: 9, AccountID: 300, MemberID: 30, Updated: base}
	selector.assignments["9:100"] = proxyPoolAssignment{PoolID: 9, AccountID: 100, MemberID: 10, Updated: base}
	selector.assignments["9:200"] = proxyPoolAssignment{PoolID: 9, AccountID: 200, MemberID: 20, Updated: base}
	selector.assignments["9:150"] = proxyPoolAssignment{PoolID: 9, AccountID: 150, MemberID: 20, Updated: base}
	selector.assignments["10:400"] = proxyPoolAssignment{PoolID: 10, AccountID: 400, MemberID: 99, Updated: base}
	selector.assignments["9:500"] = proxyPoolAssignment{PoolID: 9, AccountID: 500, MemberID: 40, Updated: base.Add(-DefaultProxyPoolAssignmentTTL - time.Second)}

	snapshot := selector.AssignmentSnapshot(9, base.Add(time.Minute))
	require.Len(t, snapshot, 4)
	require.Equal(t, []int64{10, 20, 20, 30}, []int64{snapshot[0].MemberID, snapshot[1].MemberID, snapshot[2].MemberID, snapshot[3].MemberID})
	require.Equal(t, []int64{100, 150, 200, 300}, []int64{snapshot[0].AccountID, snapshot[1].AccountID, snapshot[2].AccountID, snapshot[3].AccountID})
	for _, item := range snapshot {
		require.Equal(t, int64(9), item.PoolID)
		require.Equal(t, base, item.Updated)
	}

	expired := selector.AssignmentSnapshot(9, base.Add(DefaultProxyPoolAssignmentTTL+time.Second))
	require.Empty(t, expired)
	require.Empty(t, selector.AssignmentSnapshot(10, base.Add(DefaultProxyPoolAssignmentTTL+time.Second)))
}

func TestProxyPoolFailoverSwitchNextWithTargetAdvancesOnce(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, Priority: 1},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, Priority: 2},
	}

	first, err := selector.Select(PoolStrategyFailover, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("first failover select failed: %v", err)
	}
	selector.SwitchNext(9, 101, "api.openai.com")
	second, err := selector.Select(PoolStrategyFailover, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("second failover select failed: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("SwitchNext with target did not advance failover member: got %d twice", first.ID)
	}
}

func TestProxyPoolFailoverGlobalSwitchAppliesToTargetSelection(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, Priority: 1},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, Priority: 2},
	}

	first, err := selector.Select(PoolStrategyFailover, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("first failover select failed: %v", err)
	}
	selector.SwitchNext(9, 101, "")
	second, err := selector.Select(PoolStrategyFailover, 9, 101, "api.openai.com", members)
	if err != nil {
		t.Fatalf("second failover select failed: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("global SwitchNext did not affect targeted failover selection: got %d twice", first.ID)
	}
}

func TestProxyPoolSelectorConsumeLastSelectionForPoolKeepsOtherSelections(t *testing.T) {
	t.Parallel()

	selector := NewProxyPoolSelector()
	poolA := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	poolB := []ProxyPoolMember{
		{ID: 11, ProxyID: 19, NormalizedURL: "socks5://b:1080", Status: ProxyPoolMemberStatusActive, Enabled: true},
	}

	if _, err := selector.Select(PoolStrategyStickyAccount, 19, 101, "api.openai.com", poolB); err != nil {
		t.Fatalf("pool B select failed: %v", err)
	}
	if _, err := selector.Select(PoolStrategyStickyAccount, 9, 101, "api.openai.com", poolA); err != nil {
		t.Fatalf("pool A select failed: %v", err)
	}

	memberID, ok := selector.ConsumeLastSelectionForPool(101, 9)
	if !ok || memberID != 1 {
		t.Fatalf("ConsumeLastSelectionForPool() = (%d, %v), want (1, true)", memberID, ok)
	}
	poolID, memberID, ok := selector.ConsumeLastSelection(101)
	if !ok || poolID != 19 || memberID != 11 {
		t.Fatalf("ConsumeLastSelection() = (%d, %d, %v), want (19, 11, true)", poolID, memberID, ok)
	}
}

func proxyPoolIntPtr(v int) *int              { return &v }
func proxyPoolPtrTime(v time.Time) *time.Time { return &v }
