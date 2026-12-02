package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// GoogleSettingsTransactionRepository serializes read/modify/write operations
// using database transaction-scoped tier locks, including the first snapshot.
type GoogleSettingsTransactionRepository interface {
	UpdateGoogleModelSettings(ctx context.Context, tiers []string, mutate func(map[string]string) (map[string]string, error)) error
}

type AntigravityModelCatalog struct {
	Recommended *[]string `json:"recommended"`
	All         []string  `json:"all"`
	Source      *string   `json:"source"`
}

type GoogleModelSyncWarning struct {
	Code  string `json:"code"`
	Count int    `json:"count,omitempty"`
}

func googleModelTierKeys(tier string) (ids, catalog string) {
	if tier == "free" {
		return SettingKeyAntigravityFreeModelIDs, SettingKeyAntigravityFreeModelCatalog
	}
	return SettingKeyAntigravityPaidModelIDs, SettingKeyAntigravityPaidModelCatalog
}

func decodeGoogleModelCatalog(raw string) (*AntigravityModelCatalog, error) {
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var catalog AntigravityModelCatalog
	if err := json.Unmarshal([]byte(raw), &catalog); err != nil {
		return nil, fmt.Errorf("invalid Google model catalog: %w", err)
	}
	var err error
	catalog.All, err = normalizeAntigravityModelIDs(catalog.All)
	if err != nil {
		return nil, fmt.Errorf("invalid complete model catalog: %w", err)
	}
	if catalog.Recommended != nil {
		ids, err := normalizeAntigravityModelIDs(*catalog.Recommended)
		if err != nil {
			return nil, fmt.Errorf("invalid recommended model catalog: %w", err)
		}
		available := make(map[string]bool, len(catalog.All))
		for _, id := range catalog.All {
			available[id] = true
		}
		for _, id := range ids {
			if !available[id] {
				return nil, errors.New("recommended model is absent from complete catalog")
			}
		}
		catalog.Recommended = &ids
	}
	if catalog.Source != nil {
		if *catalog.Source != "recommended" && *catalog.Source != "all" {
			return nil, errors.New("invalid Google model source")
		}
		if *catalog.Source == "recommended" && catalog.Recommended == nil {
			return nil, errors.New("recommended model catalog is unavailable")
		}
	}
	return &catalog, nil
}

func encodeGoogleModelCatalog(catalog *AntigravityModelCatalog) string {
	// The catalog contains only validated strings and slices, so marshaling cannot fail.
	encoded, _ := json.Marshal(catalog)
	return string(encoded)
}

func (s *SettingService) persistGoogleModelPatch(ctx context.Context, updates map[string]string, patch *GoogleSettingsPatch) error {
	tiers := make([]string, 0, 2)
	for _, field := range []struct {
		tier   string
		ids    **[]string
		source *string
	}{
		{"free", patch.AntigravityFreeModelIDs, patch.AntigravityFreeModelSource},
		{"paid", patch.AntigravityPaidModelIDs, patch.AntigravityPaidModelSource},
	} {
		if field.ids != nil && field.source != nil {
			return infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "model source and model IDs cannot be supplied together for the same tier")
		}
		if field.source != nil && *field.source != "recommended" && *field.source != "all" {
			return infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "model source must be recommended or all")
		}
		if field.ids != nil || field.source != nil {
			tiers = append(tiers, field.tier)
		}
	}
	if len(tiers) == 0 {
		return s.settingRepo.SetMultiple(ctx, updates)
	}
	repo, ok := s.settingRepo.(GoogleSettingsTransactionRepository)
	if !ok {
		return errors.New("Google model settings transactional repository is not configured")
	}
	return repo.UpdateGoogleModelSettings(ctx, tiers, func(current map[string]string) (map[string]string, error) {
		result := maps.Clone(updates)
		for _, tier := range tiers {
			idsKey, catalogKey := googleModelTierKeys(tier)
			catalog, err := decodeGoogleModelCatalog(current[catalogKey])
			if err != nil {
				return nil, err
			}
			source := patch.AntigravityFreeModelSource
			if tier == "paid" {
				source = patch.AntigravityPaidModelSource
			}
			if source != nil {
				if catalog == nil || (*source == "recommended" && catalog.Recommended == nil) {
					return nil, infraerrors.BadRequest("GOOGLE_MODEL_SOURCE_UNAVAILABLE", "requested upstream model catalog is unavailable")
				}
				ids := catalog.All
				if *source == "recommended" {
					ids = *catalog.Recommended
				}
				encoded, _ := json.Marshal(ids)
				result[idsKey] = string(encoded)
				value := *source
				catalog.Source = &value
			} else if catalog != nil {
				catalog.Source = nil
			}
			if catalog != nil {
				result[catalogKey] = encodeGoogleModelCatalog(catalog)
			}
		}
		return result, nil
	})
}

func (s *SettingService) saveGoogleUpstreamModelCatalog(ctx context.Context, tier string, fetched *GoogleUpstreamModelCatalog) (*GoogleSettings, error) {
	repo, ok := s.settingRepo.(GoogleSettingsTransactionRepository)
	if !ok {
		return nil, errors.New("Google model settings transactional repository is not configured")
	}
	idsKey, catalogKey := googleModelTierKeys(tier)
	err := repo.UpdateGoogleModelSettings(ctx, []string{tier}, func(current map[string]string) (map[string]string, error) {
		previous, err := decodeGoogleModelCatalog(current[catalogKey])
		if err != nil {
			return nil, err
		}
		catalog := &AntigravityModelCatalog{All: append([]string(nil), fetched.All...)}
		if len(fetched.Recommended) > 0 {
			ids := append([]string(nil), fetched.Recommended...)
			catalog.Recommended = &ids
		}
		updates := make(map[string]string, 2)
		var selected []string
		source := "recommended"
		if previous != nil && previous.Source != nil && *previous.Source == "all" {
			source = "all"
			selected = catalog.All
		} else if catalog.Recommended != nil {
			selected = *catalog.Recommended
		}
		if selected != nil {
			catalog.Source = &source
			encoded, _ := json.Marshal(selected)
			updates[idsKey] = string(encoded)
		}
		updates[catalogKey] = encodeGoogleModelCatalog(catalog)
		return updates, nil
	})
	if err != nil {
		return nil, fmt.Errorf("persist Google model catalog: %w", err)
	}
	return s.googleSettingsCommittedResponse(ctx)
}

func (s *SettingService) googleSettingsCommittedResponse(ctx context.Context) (*GoogleSettings, error) {
	s.triggerOnUpdate()
	settings, err := s.GetGoogleSettings(ctx)
	if err != nil {
		return nil, infraerrors.InternalServer("GOOGLE_SETTINGS_COMMITTED_READ_FAILED", "设置已保存，但读取结果失败").WithCause(err)
	}
	return settings, nil
}
