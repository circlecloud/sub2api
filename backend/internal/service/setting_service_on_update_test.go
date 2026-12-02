package service

import (
	"context"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSettingServiceOnUpdateCallbacksRunInRegistrationOrder(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})

	var mu sync.Mutex
	calls := make([]string, 0, 2)
	record := func(name string) func() {
		return func() {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, name)
		}
	}

	svc.SetOnUpdateCallback(record("first"))
	svc.SetOnUpdateCallback(record("second"))

	err := svc.UpdateOpenAIModelListSettings(context.Background(), &OpenAIModelListSettings{
		FreeModelIDs: []string{"gpt-5-mini"},
		PaidModelIDs: []string{"gpt-5"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"first", "second"}, calls)
}

func TestSettingServiceOnUpdateLaterRegistrationKeepsGatewayCallback(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})

	var mu sync.Mutex
	calls := make([]string, 0, 2)
	record := func(name string) func() {
		return func() {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, name)
		}
	}

	// GatewayService registers cache invalidation via the internal append helper.
	svc.appendOnUpdateCallback(record("gateway-cache-invalidation"))
	// Router/frontend registers later via the public API; it must not replace Gateway's callback.
	svc.SetOnUpdateCallback(record("frontend-cache-invalidation"))

	err := svc.UpdateOpenAIModelListSettings(context.Background(), &OpenAIModelListSettings{
		FreeModelIDs: []string{"gpt-5-mini"},
		PaidModelIDs: []string{"gpt-5"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"gateway-cache-invalidation", "frontend-cache-invalidation"}, calls)
}

func TestSettingServiceOnUpdateNilCallbackDoesNotResetChain(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})

	var mu sync.Mutex
	calls := make([]string, 0, 2)
	record := func(name string) func() {
		return func() {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, name)
		}
	}

	svc.SetOnUpdateCallback(record("first"))
	svc.SetOnUpdateCallback(nil)
	svc.SetOnUpdateCallback(record("second"))

	err := svc.UpdateOpenAIModelListSettings(context.Background(), &OpenAIModelListSettings{
		FreeModelIDs: []string{"gpt-5-mini"},
		PaidModelIDs: []string{"gpt-5"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"first", "second"}, calls)
}

func TestSettingServiceOnUpdateConcurrentRegisterAndTriggerIsRaceSafe(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.SetOnUpdateCallback(func() {})
		}()
	}
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.triggerOnUpdate()
		}()
	}
	wg.Wait()
}

func TestSettingServiceOpenAISnapshotNilContextUsesBackground(t *testing.T) {
	gatewayForwardingSF.Forget("gateway_forwarding")
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))

	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyEnableOpenAIStreamRectifier: "false",
	}}
	svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{OpenAIStreamRectifierEnabled: true}})

	require.NotPanics(t, func() {
		require.False(t, svc.IsOpenAIStreamRectifierEnabled(nil))
	})
}
