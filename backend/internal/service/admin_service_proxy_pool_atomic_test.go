package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type adminProxyAtomicRepoStub struct {
	createCalled            bool
	createWithMembersCalled bool
	updateCalled            bool
	updateWithMembersCalled bool
	deleteCalls             []int64
	accountCount            int64
	getByIDResult           *Proxy
}

func (s *adminProxyAtomicRepoStub) Create(_ context.Context, proxy *Proxy) error {
	s.createCalled = true
	proxy.ID = 101
	return nil
}

func (s *adminProxyAtomicRepoStub) CreateWithPoolMembers(_ context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	s.createWithMembersCalled = true
	if !proxy.IsPool() {
		return errors.New("CreateWithPoolMembers called for non-pool proxy")
	}
	if len(members) == 0 {
		return errors.New("CreateWithPoolMembers called without members")
	}
	proxy.ID = 102
	return nil
}

func (s *adminProxyAtomicRepoStub) GetByID(_ context.Context, id int64) (*Proxy, error) {
	if s.getByIDResult != nil {
		cp := *s.getByIDResult
		cp.ID = id
		return &cp, nil
	}
	return &Proxy{ID: id, Name: "pool", Protocol: ProxyProtocolPool, Status: StatusActive}, nil
}

func (s *adminProxyAtomicRepoStub) ListByIDs(context.Context, []int64) ([]Proxy, error) {
	panic("unexpected ListByIDs call")
}

func (s *adminProxyAtomicRepoStub) Update(_ context.Context, _ *Proxy) error {
	s.updateCalled = true
	return nil
}

func (s *adminProxyAtomicRepoStub) UpdateWithPoolMembers(_ context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	s.updateWithMembersCalled = true
	if !proxy.IsPool() {
		return errors.New("UpdateWithPoolMembers called for non-pool proxy")
	}
	if len(members) == 0 {
		return errors.New("UpdateWithPoolMembers called without members")
	}
	return nil
}

func (s *adminProxyAtomicRepoStub) Delete(_ context.Context, id int64) error {
	s.deleteCalls = append(s.deleteCalls, id)
	return nil
}
func (s *adminProxyAtomicRepoStub) List(context.Context, pagination.PaginationParams) ([]Proxy, *pagination.PaginationResult, error) {
	panic("unexpected List call")
}
func (s *adminProxyAtomicRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string) ([]Proxy, *pagination.PaginationResult, error) {
	panic("unexpected ListWithFilters call")
}
func (s *adminProxyAtomicRepoStub) ListWithFiltersAndAccountCount(context.Context, pagination.PaginationParams, string, string, string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	panic("unexpected ListWithFiltersAndAccountCount call")
}
func (s *adminProxyAtomicRepoStub) ListActive(context.Context) ([]Proxy, error) {
	panic("unexpected ListActive call")
}
func (s *adminProxyAtomicRepoStub) ListActiveWithAccountCount(context.Context) ([]ProxyWithAccountCount, error) {
	panic("unexpected ListActiveWithAccountCount call")
}
func (s *adminProxyAtomicRepoStub) ExistsByHostPortAuth(context.Context, string, int, string, string) (bool, error) {
	panic("unexpected ExistsByHostPortAuth call")
}
func (s *adminProxyAtomicRepoStub) CountAccountsByProxyID(context.Context, int64) (int64, error) {
	return s.accountCount, nil
}
func (s *adminProxyAtomicRepoStub) ListAccountSummariesByProxyID(context.Context, int64) ([]ProxyAccountSummary, error) {
	panic("unexpected ListAccountSummariesByProxyID call")
}
func (s *adminProxyAtomicRepoStub) SweepExpiredProxies(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (s *adminProxyAtomicRepoStub) ListAllForFallback(context.Context) ([]Proxy, error) {
	return nil, nil
}
func (s *adminProxyAtomicRepoStub) CountExpired(context.Context) (int64, error) { return 0, nil }
func (s *adminProxyAtomicRepoStub) CountExpiringSoon(context.Context, time.Time) (int64, error) {
	return 0, nil
}

type adminProxyAtomicMemberRepoStub struct {
	replaceCalled bool
	members       []ProxyPoolMember
}

func (s *adminProxyAtomicMemberRepoStub) ReplaceMembers(context.Context, int64, []ProxyPoolMember) error {
	s.replaceCalled = true
	return nil
}
func (s *adminProxyAtomicMemberRepoStub) ListAvailableMembers(context.Context, int64, time.Time) ([]ProxyPoolMember, error) {
	panic("unexpected ListAvailableMembers call")
}
func (s *adminProxyAtomicMemberRepoStub) ListMembersByProxyID(context.Context, int64) ([]ProxyPoolMember, error) {
	members := make([]ProxyPoolMember, len(s.members))
	copy(members, s.members)
	return members, nil
}

func TestGetProxyPoolBackfillsPoolLinksFromMembers(t *testing.T) {
	t.Parallel()

	proxyRepo := &adminProxyAtomicRepoStub{getByIDResult: &Proxy{Name: "pool", Protocol: ProxyProtocolPool, Status: StatusActive}}
	memberRepo := &adminProxyAtomicMemberRepoStub{members: []ProxyPoolMember{
		{RawURL: "socks5h://one.example.com:1080"},
		{RawURL: "http://two.example.com:8080"},
	}}
	svc := &adminServiceImpl{proxyRepo: proxyRepo, proxyPoolMemberRepo: memberRepo}

	proxy, err := svc.GetProxy(context.Background(), 7)
	if err != nil {
		t.Fatalf("GetProxy failed: %v", err)
	}
	if got, want := proxy.PoolLinks, "socks5h://one.example.com:1080\nhttp://two.example.com:8080"; got != want {
		t.Fatalf("PoolLinks = %q, want %q", got, want)
	}
}

func TestCreateProxyPoolUsesAtomicRepositoryWrite(t *testing.T) {
	t.Parallel()

	proxyRepo := &adminProxyAtomicRepoStub{}
	memberRepo := &adminProxyAtomicMemberRepoStub{}
	svc := &adminServiceImpl{proxyRepo: proxyRepo, proxyPoolMemberRepo: memberRepo}

	proxy, err := svc.CreateProxy(context.Background(), &CreateProxyInput{
		Name:      "pool",
		Protocol:  ProxyProtocolPool,
		PoolLinks: "socks5h://proxy.example.com:1080\n",
	})
	if err != nil {
		t.Fatalf("CreateProxy failed: %v", err)
	}
	if proxy.ID != 102 {
		t.Fatalf("proxy.ID = %d, want 102", proxy.ID)
	}
	if !proxyRepo.createWithMembersCalled {
		t.Fatal("CreateWithPoolMembers was not called")
	}
	if proxyRepo.createCalled {
		t.Fatal("Create was called for pool proxy")
	}
	if memberRepo.replaceCalled {
		t.Fatal("ReplaceMembers was called outside atomic repository write")
	}
}

func TestUpdateProxyPoolUsesAtomicRepositoryWrite(t *testing.T) {
	t.Parallel()

	proxyRepo := &adminProxyAtomicRepoStub{getByIDResult: &Proxy{Name: "pool", Protocol: ProxyProtocolPool, Status: StatusActive}}
	memberRepo := &adminProxyAtomicMemberRepoStub{}
	svc := &adminServiceImpl{proxyRepo: proxyRepo, proxyPoolMemberRepo: memberRepo}

	_, err := svc.UpdateProxy(context.Background(), 7, &UpdateProxyInput{
		Protocol:  ProxyProtocolPool,
		PoolLinks: "socks5h://proxy.example.com:1080\n",
	})
	if err != nil {
		t.Fatalf("UpdateProxy failed: %v", err)
	}
	if !proxyRepo.updateWithMembersCalled {
		t.Fatal("UpdateWithPoolMembers was not called")
	}
	if proxyRepo.updateCalled {
		t.Fatal("Update was called for pool proxy")
	}
	if memberRepo.replaceCalled {
		t.Fatal("ReplaceMembers was called outside atomic repository write")
	}
}

func TestAdminProxyPoolUpdateAndDeleteCleanObservabilityStatesBestEffort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		run  func(context.Context, *adminServiceImpl) error
	}{
		{
			name: "update",
			run: func(ctx context.Context, svc *adminServiceImpl) error {
				_, err := svc.UpdateProxy(ctx, 7, &UpdateProxyInput{Protocol: ProxyProtocolPool, PoolLinks: "socks5h://proxy.example.com:1080\n"})
				return err
			},
		},
		{
			name: "delete",
			run: func(ctx context.Context, svc *adminServiceImpl) error {
				return svc.DeleteProxy(ctx, 7)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxyRepo := &adminProxyAtomicRepoStub{getByIDResult: &Proxy{Name: "pool", Protocol: ProxyProtocolPool, Status: StatusActive}}
			memberRepo := &adminProxyAtomicMemberRepoStub{members: []ProxyPoolMember{{ID: 101, ProxyID: 7}, {ID: 102, ProxyID: 7}}}
			cache := &proxyPoolMemberObservabilityCacheStub{deleteErr: errors.New("redis unavailable")}
			resolver := NewProxyResolverWithObservabilityCache(memberRepo, nil, nil, cache)
			svc := &adminServiceImpl{proxyRepo: proxyRepo, proxyPoolMemberRepo: memberRepo, proxyResolver: resolver}

			require.NoError(t, tc.run(context.Background(), svc))
			deletes := cache.Deletes()
			require.Len(t, deletes, 1)
			require.Equal(t, int64(7), deletes[0].poolID)
			require.ElementsMatch(t, []int64{101, 102}, deletes[0].memberIDs)
		})
	}
}
