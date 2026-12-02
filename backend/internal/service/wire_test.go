//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/zeromicro/go-zero/core/collection"
)

func TestProvideTimingWheelService_ReturnsError(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, _ collection.Execute) (*collection.TimingWheel, error) {
		return nil, errors.New("boom")
	}

	svc, err := ProvideTimingWheelService()
	if err == nil {
		t.Fatalf("期望返回 error，但得到 nil")
	}
	if svc != nil {
		t.Fatalf("期望返回 nil svc，但得到非空")
	}
}

func TestProvideTimingWheelService_Success(t *testing.T) {
	svc, err := ProvideTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}
	svc.Stop()
}

func TestProvideGroupCapacityService_WiresProviders(t *testing.T) {
	t.Parallel()

	accountRepo := &groupCapacityAccountRepoStub{}
	groupRepo := &groupCapacityGroupRepoStub{}
	snapshotAccountRepo := &groupCapacitySnapshotAccountRepoStub{}
	snapshotGroupRepo := &groupCapacitySnapshotGroupRepoStub{}
	concurrencyService := NewConcurrencyService(&stubConcurrencyCacheForTest{})
	sessionCache := &groupCapacitySessionLimitCacheStub{}
	rpmCache := &groupCapacityRPMCacheStub{}
	projector := NewGroupCapacitySnapshotProjector()
	snapshotProvider := newGroupCapacitySnapshotProviderService(snapshotAccountRepo, snapshotGroupRepo, projector, time.Minute)
	runtimeProvider := NewGroupCapacityRuntimeProviderService(concurrencyService, sessionCache, rpmCache, time.Second, 8)

	svc := ProvideGroupCapacityService(accountRepo, groupRepo, concurrencyService, sessionCache, rpmCache, snapshotProvider, runtimeProvider)
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}
	if svc.snapshotProvider != snapshotProvider {
		t.Fatalf("期望注入 snapshotProvider")
	}
	if svc.runtimeProvider != runtimeProvider {
		t.Fatalf("期望注入 runtimeProvider")
	}
}

func TestProvideSchedulerSnapshotService_WiresSnapshotObservers(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{}
	accountRepo := &groupCapacityAccountRepoStub{}
	opsRealtimeCache := &stubOpsRealtimeCache{}
	groupCapacityProjector := NewGroupCapacitySnapshotProjector()

	svc := ProvideSchedulerSnapshotService(nil, nil, accountRepo, nil, cfg, opsRealtimeCache, groupCapacityProjector)
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}
	defer svc.Stop()
	if len(svc.observers) != 2 {
		t.Fatalf("期望注册 group capacity 与 ops realtime observers，实际 observer 数 %d", len(svc.observers))
	}
	if svc.observers[0] != groupCapacityProjector && svc.observers[1] != groupCapacityProjector {
		t.Fatalf("期望注册 group capacity projector observer")
	}
}

func TestProvideAPIKeyService_WiresGroupRouteRepository(t *testing.T) {
	t.Parallel()

	groupRouteRepo := &groupRouteRepoStub{}
	svc := ProvideAPIKeyService(
		&apiKeyRepoStubForGroupRoute{},
		&userRepoStubForGroupRoute{},
		&groupRepoStubForGroupRoute{},
		nil,
		nil,
		groupRouteRepo,
		nil,
		&config.Config{},
		nil,
		nil,
	)
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}
	if svc.groupRouteRepo != groupRouteRepo {
		t.Fatalf("期望注入 API key group route repository")
	}
}

func TestProvideSubscriptionService_WiresConcurrencyDependencies(t *testing.T) {
	t.Parallel()

	userRepo := newSubscriptionConcurrencyUserRepoStub()
	settingService := &SettingService{}
	invalidator := &authCacheInvalidatorStub{}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}

	svc := ProvideSubscriptionService(nil, nil, nil, nil, &config.Config{}, userRepo, settingService, invalidator, redeemRepo)
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}
	if svc.userRepo != userRepo {
		t.Fatalf("期望注入 subscription user repository")
	}
	if svc.settingService != settingService {
		t.Fatalf("期望注入 subscription setting service")
	}
	if svc.authCacheInvalidator != invalidator {
		t.Fatalf("期望注入 subscription auth cache invalidator")
	}
	if svc.redeemRepo != redeemRepo {
		t.Fatalf("期望注入 subscription redeem repository")
	}
}

func TestProvideConcurrencyService_DoesNotWireGroupRuntimeCounter(t *testing.T) {
	t.Parallel()

	cache := &stubConcurrencyCacheForTest{acquireResult: true}
	accountRepo := &groupCapacityRuntimeAccountRepoStub{}

	svc := ProvideConcurrencyService(cache, accountRepo, nil)
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}

	result, err := svc.AcquireAccountSlot(context.Background(), 42, 1)
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	if !result.Acquired {
		t.Fatalf("期望成功获取 slot")
	}
	if got := accountRepo.getByIDCalls.Load(); got != 0 {
		t.Fatalf("期望生产 wiring 不再查询 group runtime counter，实际调用 %d 次", got)
	}
	result.ReleaseFunc()
}
