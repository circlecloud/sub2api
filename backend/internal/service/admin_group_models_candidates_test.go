package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type groupModelsCandidatesAccountRepoStub struct {
	AccountRepository
	accounts []Account
}

func (s *groupModelsCandidatesAccountRepoStub) ListSchedulableByGroupID(_ context.Context, _ int64) ([]Account, error) {
	return s.accounts, nil
}

type groupModelsCandidatesGroupRepoStub struct {
	GroupRepository
	groups map[int64]*Group
}

func (s *groupModelsCandidatesGroupRepoStub) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	group, ok := s.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	return group, nil
}

func TestAdminService_ModelsListCandidatesKiroConfiguredCatalog(t *testing.T) {
	ctx := context.Background()
	settings := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settings.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.04, DefaultRegion: "us-east-1", FreeModelIDs: []string{"auto"}, PaidModelIDs: []string{"claude-sonnet-5.5"},
	}))
	for _, platform := range []string{PlatformKiro, PlatformAnthropic, PlatformOpenAI, PlatformComposite} {
		t.Run(platform, func(t *testing.T) {
			svc := &adminServiceImpl{
				settingService: settings,
				accountRepo:    &groupModelsCandidatesAccountRepoStub{accounts: []Account{{ID: 1, Platform: PlatformKiro}}},
				groupRepo:      &groupModelsCandidatesGroupRepoStub{groups: map[int64]*Group{99: {ID: 99, Platform: platform}}},
			}
			models, err := svc.GetGroupModelsListCandidates(ctx, 99, platform)
			require.NoError(t, err)
			if platform == PlatformOpenAI || platform == PlatformAnthropic {
				require.ElementsMatch(t, defaultModelsListCandidateIDs(platform), models)
				require.NotContains(t, models, "claude-sonnet-5.5")
				return
			}
			require.Contains(t, models, "claude-sonnet-5.5")
			if platform == PlatformKiro {
				require.ElementsMatch(t, []string{"auto", "claude-sonnet-5.5"}, models)
			}
		})
	}
}

func TestDefaultModelsListCandidateIDsCompositeIncludesKiroDefaults(t *testing.T) {
	candidates := defaultModelsListCandidateIDs(PlatformComposite)

	require.Contains(t, candidates, "claude-sonnet-4.6")
}

func TestAdminService_OpenAIModelsListCandidatesUseNativeMappings(t *testing.T) {
	ctx := context.Background()
	settingService := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingService.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.08,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"kiro-free-a", "kiro-free-b"},
		PaidModelIDs:  []string{"kiro-explicit-upstream"},
	}))

	accountRepo := &groupModelsCandidatesAccountRepoStub{
		accounts: []Account{
			{
				ID:       1,
				Platform: PlatformKiro,
				Extra:    map[string]any{"kiro_subscription_title": "KIRO POWER"},
				Credentials: map[string]any{
					"model_mapping": map[string]any{"kiro-explicit": "kiro-explicit-upstream"},
				},
			},
			{
				ID:          2,
				Platform:    PlatformKiro,
				Extra:       map[string]any{"kiro_subscription_title": "KIRO FREE"},
				Credentials: map[string]any{},
			},
			{
				ID:       3,
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"openai-native-custom": "gpt-upstream"},
				},
			},
			{
				ID:       4,
				Platform: PlatformAnthropic,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"anthropic-incompatible": "claude-upstream"},
				},
			},
			{
				ID:       5,
				Platform: PlatformOpenAI,
				Type:     AccountTypeFireFly,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"firefly-image-only": "gpt-image"},
				},
			},
			{
				ID:       6,
				Platform: PlatformOpenAI,
				Type:     AccountTypeWeb,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"web-image-only": "gpt-image"},
				},
			},
		},
	}
	groupRepo := &groupModelsCandidatesGroupRepoStub{
		groups: map[int64]*Group{99: {ID: 99, Platform: PlatformOpenAI}},
	}
	svc := &adminServiceImpl{accountRepo: accountRepo, groupRepo: groupRepo, settingService: settingService}

	candidates, err := svc.GetGroupModelsListCandidates(ctx, 99, PlatformOpenAI)

	require.NoError(t, err)
	defaultCount := len(defaultModelsListCandidateIDs(PlatformOpenAI))
	require.Equal(t, []string{"openai-native-custom"}, candidates[defaultCount:])
	require.NotContains(t, candidates, "anthropic-incompatible")
	require.NotContains(t, candidates, "firefly-image-only")
	require.NotContains(t, candidates, "web-image-only")
}

func TestAdminService_NonOpenAIModelsListCandidatesKeepStrictPlatformMatching(t *testing.T) {
	accountRepo := &groupModelsCandidatesAccountRepoStub{
		accounts: []Account{
			{
				ID:       1,
				Platform: PlatformAnthropic,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"anthropic-native-custom": "claude-upstream"},
				},
			},
			{
				ID:       2,
				Platform: PlatformKiro,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"kiro-cross-compatible": "claude-upstream"},
				},
			},
		},
	}
	groupRepo := &groupModelsCandidatesGroupRepoStub{
		groups: map[int64]*Group{99: {ID: 99, Platform: PlatformAnthropic}},
	}
	svc := &adminServiceImpl{accountRepo: accountRepo, groupRepo: groupRepo}

	candidates, err := svc.GetGroupModelsListCandidates(context.Background(), 99, PlatformAnthropic)

	require.NoError(t, err)
	require.Contains(t, candidates, "anthropic-native-custom")
	require.NotContains(t, candidates, "kiro-cross-compatible")
}

func TestAdminService_CompositeModelsListCandidatesPreserveConcreteAccountMappings(t *testing.T) {
	accountRepo := &groupModelsCandidatesAccountRepoStub{
		accounts: []Account{
			{
				ID:       1,
				Platform: PlatformOpenAI,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"gpt-custom": "gpt-upstream"},
				},
			},
			{
				ID:       2,
				Platform: PlatformGemini,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"gemini-custom": "gemini-upstream"},
				},
			},
			{
				ID:       3,
				Platform: PlatformKiro,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"kiro-custom": "claude-sonnet-4.6"},
				},
			},
			{
				ID:       4,
				Platform: PlatformComposite,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"nested-composite": "ignored"},
				},
			},
		},
	}
	groupRepo := &groupModelsCandidatesGroupRepoStub{
		groups: map[int64]*Group{99: {ID: 99, Platform: PlatformComposite}},
	}
	svc := &adminServiceImpl{accountRepo: accountRepo, groupRepo: groupRepo}

	candidates, err := svc.GetGroupModelsListCandidates(context.Background(), 99, PlatformComposite)

	require.NoError(t, err)
	require.Contains(t, candidates, "gpt-custom")
	require.Contains(t, candidates, "gemini-custom")
	require.Contains(t, candidates, "kiro-custom")
	require.NotContains(t, candidates, "nested-composite")
}
