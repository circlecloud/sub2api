package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// AntigravityHiddenQuotaWindow identifies an exact quota group and window to hide.
type AntigravityHiddenQuotaWindow struct {
	GroupKey string `json:"group_key"`
	Window   string `json:"window"`
}

// GoogleSettings controls the catalogs inherited by Antigravity accounts and quota presentation.
type GoogleSettings struct {
	AntigravityModelIDs           []string                             `json:"antigravity_model_ids"`
	AntigravityFreeModelIDs       *[]string                            `json:"antigravity_free_model_ids"`
	AntigravityPaidModelIDs       *[]string                            `json:"antigravity_paid_model_ids"`
	AntigravityFreeModelCatalog   *AntigravityModelCatalog             `json:"antigravity_free_model_catalog"`
	AntigravityPaidModelCatalog   *AntigravityModelCatalog             `json:"antigravity_paid_model_catalog"`
	AntigravityHiddenQuotaWindows []AntigravityHiddenQuotaWindow       `json:"antigravity_hidden_quota_windows"`
	AntigravityQuotaTagPrefixes   []AntigravityQuotaTagPrefix          `json:"antigravity_quota_tag_prefixes"`
	AntigravityQuotaBucketCatalog []AntigravityQuotaBucketCatalogEntry `json:"antigravity_quota_bucket_catalog"`
	ModelSyncWarnings             []GoogleModelSyncWarning             `json:"model_sync_warnings,omitempty"`
}

type AntigravityQuotaTagPrefix struct {
	GroupKey  string `json:"group_key"`
	Window    string `json:"window"`
	TagPrefix string `json:"tag_prefix"`
}

type AntigravityQuotaBucketCatalogEntry struct {
	GroupKey         string   `json:"group_key"`
	Window           string   `json:"window"`
	GroupName        string   `json:"group_name"`
	GroupDescription string   `json:"group_description"`
	BucketIDs        []string `json:"bucket_ids"`
}

// GoogleSettingsPatch preserves omitted fields. Tier fields use an outer pointer
// for presence and an inner nil pointer for restoring the public catalog.
type GoogleSettingsPatch struct {
	AntigravityModelIDs           *[]string                             `json:"antigravity_model_ids,omitempty"`
	AntigravityFreeModelIDs       **[]string                            `json:"antigravity_free_model_ids,omitempty"`
	AntigravityPaidModelIDs       **[]string                            `json:"antigravity_paid_model_ids,omitempty"`
	AntigravityFreeModelSource    *string                               `json:"antigravity_free_model_source,omitempty"`
	AntigravityPaidModelSource    *string                               `json:"antigravity_paid_model_source,omitempty"`
	AntigravityHiddenQuotaWindows *[]AntigravityHiddenQuotaWindow       `json:"antigravity_hidden_quota_windows,omitempty"`
	AntigravityQuotaTagPrefixes   *[]AntigravityQuotaTagPrefix          `json:"antigravity_quota_tag_prefixes,omitempty"`
	AntigravityQuotaBucketCatalog *[]AntigravityQuotaBucketCatalogEntry `json:"antigravity_quota_bucket_catalog,omitempty"`
}

func (p *GoogleSettingsPatch) UnmarshalJSON(data []byte) error {
	var raw struct {
		ModelIDs     json.RawMessage `json:"antigravity_model_ids"`
		FreeIDs      json.RawMessage `json:"antigravity_free_model_ids"`
		PaidIDs      json.RawMessage `json:"antigravity_paid_model_ids"`
		Hidden       json.RawMessage `json:"antigravity_hidden_quota_windows"`
		Prefixes     json.RawMessage `json:"antigravity_quota_tag_prefixes"`
		FreeSource   json.RawMessage `json:"antigravity_free_model_source"`
		PaidSource   json.RawMessage `json:"antigravity_paid_model_source"`
		FreeCatalog  json.RawMessage `json:"antigravity_free_model_catalog"`
		PaidCatalog  json.RawMessage `json:"antigravity_paid_model_catalog"`
		QuotaCatalog json.RawMessage `json:"antigravity_quota_bucket_catalog"`
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("google settings payload cannot be null")
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.FreeCatalog != nil || raw.PaidCatalog != nil {
		return errors.New("upstream model catalogs are read-only")
	}
	var patch GoogleSettingsPatch
	for _, field := range []struct {
		raw  json.RawMessage
		dest **string
	}{
		{raw.FreeSource, &patch.AntigravityFreeModelSource},
		{raw.PaidSource, &patch.AntigravityPaidModelSource},
	} {
		if field.raw != nil {
			var source string
			if err := json.Unmarshal(field.raw, &source); err != nil || (source != "recommended" && source != "all") {
				return errors.New("model source must be recommended or all")
			}
			*field.dest = &source
		}
	}
	if raw.Prefixes != nil {
		prefixes, err := decodeGoogleSettingsArray[AntigravityQuotaTagPrefix](raw.Prefixes)
		if err != nil {
			return fmt.Errorf("antigravity_quota_tag_prefixes: %w", err)
		}
		patch.AntigravityQuotaTagPrefixes = &prefixes
	}
	if raw.QuotaCatalog != nil {
		catalog, err := decodeGoogleSettingsArray[AntigravityQuotaBucketCatalogEntry](raw.QuotaCatalog)
		if err != nil {
			return fmt.Errorf("antigravity_quota_bucket_catalog: %w", err)
		}
		patch.AntigravityQuotaBucketCatalog = &catalog
	}
	if raw.ModelIDs != nil {
		ids, err := decodeGoogleSettingsArray[string](raw.ModelIDs)
		if err != nil {
			return fmt.Errorf("antigravity_model_ids: %w", err)
		}
		patch.AntigravityModelIDs = &ids
	}
	for _, field := range []struct {
		name string
		raw  json.RawMessage
		dest ***[]string
	}{
		{"antigravity_free_model_ids", raw.FreeIDs, &patch.AntigravityFreeModelIDs},
		{"antigravity_paid_model_ids", raw.PaidIDs, &patch.AntigravityPaidModelIDs},
	} {
		if field.raw == nil {
			continue
		}
		var value *[]string
		if !bytes.Equal(bytes.TrimSpace(field.raw), []byte("null")) {
			ids, err := decodeGoogleSettingsArray[string](field.raw)
			if err != nil {
				return fmt.Errorf("%s: %w", field.name, err)
			}
			value = &ids
		}
		*field.dest = &value
	}
	if raw.Hidden != nil {
		hidden, err := decodeGoogleSettingsArray[AntigravityHiddenQuotaWindow](raw.Hidden)
		if err != nil {
			return fmt.Errorf("antigravity_hidden_quota_windows: %w", err)
		}
		patch.AntigravityHiddenQuotaWindows = &hidden
	}
	*p = patch
	return nil
}

// GetGoogleSettings preserves legacy field fallbacks. Tier overrides inherit only
// when absent or null; malformed overrides and repository errors are propagated.
func (s *SettingService) GetGoogleSettings(ctx context.Context) (*GoogleSettings, error) {
	out := defaultGoogleSettings()
	if s == nil || s.settingRepo == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyAntigravityModelIDs,
		SettingKeyAntigravityFreeModelIDs,
		SettingKeyAntigravityPaidModelIDs,
		SettingKeyAntigravityFreeModelCatalog,
		SettingKeyAntigravityPaidModelCatalog,
		SettingKeyAntigravityQuotaTagPrefixes,
		SettingKeyAntigravityQuotaBucketCatalog,
		SettingKeyAntigravityHiddenQuotaWindows,
	})
	if err != nil {
		return nil, fmt.Errorf("get google settings: %w", err)
	}
	if ids, err := decodeGoogleSettingsArray[string]([]byte(values[SettingKeyAntigravityModelIDs])); err == nil {
		if ids, err = normalizeAntigravityModelIDs(ids); err == nil {
			out.AntigravityModelIDs = ids
		}
	}
	for _, field := range []struct {
		key  string
		dest **[]string
	}{
		{SettingKeyAntigravityFreeModelIDs, &out.AntigravityFreeModelIDs},
		{SettingKeyAntigravityPaidModelIDs, &out.AntigravityPaidModelIDs},
	} {
		raw, exists := values[field.key]
		if !exists || bytes.Equal(bytes.TrimSpace([]byte(raw)), []byte("null")) {
			continue
		}
		ids, err := decodeGoogleSettingsArray[string]([]byte(raw))
		if err == nil {
			ids, err = normalizeAntigravityTierModelIDs(ids)
		}
		if err != nil {
			return nil, fmt.Errorf("get google settings %s: %w", field.key, err)
		}
		*field.dest = &ids
	}
	if hidden, err := decodeGoogleSettingsArray[AntigravityHiddenQuotaWindow]([]byte(values[SettingKeyAntigravityHiddenQuotaWindows])); err == nil {
		if hidden, err = normalizeAntigravityHiddenQuotaWindows(hidden); err == nil {
			out.AntigravityHiddenQuotaWindows = hidden
		}
	}
	for _, field := range []struct {
		key  string
		dest **AntigravityModelCatalog
	}{
		{SettingKeyAntigravityFreeModelCatalog, &out.AntigravityFreeModelCatalog},
		{SettingKeyAntigravityPaidModelCatalog, &out.AntigravityPaidModelCatalog},
	} {
		catalog, err := decodeGoogleModelCatalog(values[field.key])
		if err != nil {
			return nil, fmt.Errorf("get google settings %s: %w", field.key, err)
		}
		*field.dest = catalog
	}
	if raw, exists := values[SettingKeyAntigravityQuotaTagPrefixes]; exists {
		prefixes, err := decodeGoogleSettingsArray[AntigravityQuotaTagPrefix]([]byte(raw))
		if err == nil {
			prefixes, err = normalizeAntigravityQuotaTagPrefixes(prefixes)
		}
		if err != nil {
			return nil, fmt.Errorf("get google quota tag prefixes: %w", err)
		}
		out.AntigravityQuotaTagPrefixes = prefixes
	}
	if raw, exists := values[SettingKeyAntigravityQuotaBucketCatalog]; exists {
		catalog, err := decodeGoogleSettingsArray[AntigravityQuotaBucketCatalogEntry]([]byte(raw))
		if err == nil {
			catalog, err = normalizeAntigravityQuotaBucketCatalog(catalog)
		}
		if err != nil {
			return nil, fmt.Errorf("get google quota bucket catalog: %w", err)
		}
		out.AntigravityQuotaBucketCatalog = catalog
	}
	return out, nil
}

// GetAntigravityModelIDs returns a fresh discovery catalog; read errors are not default catalogs.
func (s *SettingService) GetAntigravityModelIDs(ctx context.Context) ([]string, error) {
	settings, err := s.GetGoogleSettings(ctx)
	if err != nil {
		return nil, err
	}
	return settings.AntigravityModelIDs, nil
}

// UpdateGoogleSettings validates the whole patch before persisting only supplied keys.
// The response reads the complete persisted settings after notifying update callbacks.
func (s *SettingService) UpdateGoogleSettings(ctx context.Context, patch *GoogleSettingsPatch) (*GoogleSettings, error) {
	if s == nil || s.settingRepo == nil {
		return nil, errors.New("setting service is not configured")
	}
	if patch == nil {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "google settings payload is nil")
	}
	updates := make(map[string]string, 4)
	if patch.AntigravityModelIDs != nil {
		ids, err := normalizeAntigravityModelIDs(*patch.AntigravityModelIDs)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "antigravity_model_ids: "+err.Error())
		}
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, fmt.Errorf("serialize antigravity model ids: %w", err)
		}
		updates[SettingKeyAntigravityModelIDs] = string(encoded)
	}
	for _, field := range []struct {
		key   string
		value **[]string
	}{
		{SettingKeyAntigravityFreeModelIDs, patch.AntigravityFreeModelIDs},
		{SettingKeyAntigravityPaidModelIDs, patch.AntigravityPaidModelIDs},
	} {
		if field.value == nil {
			continue
		}
		if *field.value == nil {
			updates[field.key] = "null"
			continue
		}
		ids, err := normalizeAntigravityTierModelIDs(**field.value)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", field.key+": "+err.Error())
		}
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, fmt.Errorf("serialize %s: %w", field.key, err)
		}
		updates[field.key] = string(encoded)
	}
	if patch.AntigravityHiddenQuotaWindows != nil {
		hidden, err := normalizeAntigravityHiddenQuotaWindows(*patch.AntigravityHiddenQuotaWindows)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "antigravity_hidden_quota_windows: "+err.Error())
		}
		encoded, err := json.Marshal(hidden)
		if err != nil {
			return nil, fmt.Errorf("serialize antigravity hidden quota windows: %w", err)
		}
		updates[SettingKeyAntigravityHiddenQuotaWindows] = string(encoded)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if patch.AntigravityQuotaTagPrefixes != nil {
		prefixes, err := normalizeAntigravityQuotaTagPrefixes(*patch.AntigravityQuotaTagPrefixes)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "antigravity_quota_tag_prefixes: "+err.Error())
		}
		encoded, _ := json.Marshal(prefixes)
		updates[SettingKeyAntigravityQuotaTagPrefixes] = string(encoded)
	}
	if patch.AntigravityQuotaBucketCatalog != nil {
		catalog, err := normalizeAntigravityQuotaBucketCatalog(*patch.AntigravityQuotaBucketCatalog)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_GOOGLE_SETTINGS", "antigravity_quota_bucket_catalog: "+err.Error())
		}
		encoded, _ := json.Marshal(catalog)
		updates[SettingKeyAntigravityQuotaBucketCatalog] = string(encoded)
	}
	if len(updates) == 0 && patch.AntigravityFreeModelSource == nil && patch.AntigravityPaidModelSource == nil {
		return s.GetGoogleSettings(ctx)
	}
	if err := s.persistGoogleModelPatch(ctx, updates, patch); err != nil {
		return nil, fmt.Errorf("persist google settings: %w", err)
	}
	return s.googleSettingsCommittedResponse(ctx)
}

func defaultGoogleSettings() *GoogleSettings {
	models := antigravity.DefaultModels()
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return &GoogleSettings{
		AntigravityModelIDs:           ids,
		AntigravityHiddenQuotaWindows: []AntigravityHiddenQuotaWindow{},
		AntigravityQuotaTagPrefixes:   []AntigravityQuotaTagPrefix{},
		AntigravityQuotaBucketCatalog: []AntigravityQuotaBucketCatalogEntry{},
	}
}

func decodeGoogleSettingsArray[T any](raw []byte) ([]T, error) {
	var items []*T
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, errors.New("must be a non-null array")
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		if item == nil {
			return nil, errors.New("array entries cannot be null")
		}
		out = append(out, *item)
	}
	return out, nil
}

func containsInvalidGoogleIdentifierCharacters(value string) bool {
	return strings.ContainsRune(value, '\uFEFF') || strings.ContainsFunc(value, unicode.IsControl)
}

func normalizeAntigravityModelIDs(ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if containsInvalidGoogleIdentifierCharacters(id) {
			return nil, errors.New("model IDs cannot contain control characters or a byte order mark")
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if strings.Contains(id, "*") || strings.ContainsFunc(id, unicode.IsSpace) {
			return nil, errors.New("model IDs must be concrete identifiers without whitespace or wildcards")
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("model list cannot be empty")
	}
	return out, nil
}

func normalizeAntigravityTierModelIDs(ids []string) ([]string, error) {
	if ids == nil {
		return nil, errors.New("must be a non-null array")
	}
	if len(ids) == 0 {
		return []string{}, nil
	}
	return normalizeAntigravityModelIDs(ids)
}

func normalizeAntigravityQuotaBucketCatalog(items []AntigravityQuotaBucketCatalogEntry) ([]AntigravityQuotaBucketCatalogEntry, error) {
	if items == nil {
		return nil, errors.New("must be a non-null array")
	}
	out := make([]AntigravityQuotaBucketCatalogEntry, 0, len(items))
	indices := make(map[AntigravityHiddenQuotaWindow]int, len(items))
	for _, item := range items {
		keys, err := normalizeAntigravityHiddenQuotaWindows([]AntigravityHiddenQuotaWindow{{GroupKey: item.GroupKey, Window: item.Window}})
		if err != nil {
			return nil, err
		}
		key := keys[0]
		item.GroupKey, item.Window = key.GroupKey, key.Window
		if containsInvalidGoogleIdentifierCharacters(item.GroupName) || strings.ContainsAny(item.GroupName, "\u2028\u2029") {
			return nil, errors.New("group names cannot contain control characters, line breaks or a byte order mark")
		}
		item.GroupName = strings.TrimSpace(item.GroupName)
		if utf8.RuneCountInString(item.GroupName) > 128 {
			return nil, errors.New("group names cannot exceed 128 Unicode characters")
		}
		if err := validateAntigravityQuotaGroupDescription(item.GroupDescription); err != nil {
			return nil, err
		}
		if len(item.BucketIDs) == 0 {
			return nil, errors.New("catalog entries must contain at least one mappable bucket ID")
		}
		index, exists := indices[key]
		if !exists {
			index = len(out)
			indices[key] = index
			out = append(out, AntigravityQuotaBucketCatalogEntry{GroupKey: item.GroupKey, Window: item.Window, GroupName: item.GroupName, GroupDescription: item.GroupDescription, BucketIDs: []string{}})
		} else {
			if out[index].GroupName == "" {
				out[index].GroupName = item.GroupName
			}
			if out[index].GroupDescription == "" {
				out[index].GroupDescription = item.GroupDescription
			}
		}
		for _, rawID := range item.BucketIDs {
			if containsInvalidGoogleIdentifierCharacters(rawID) {
				return nil, errors.New("bucket IDs cannot contain control characters or a byte order mark")
			}
			id := normalizeAntigravityQuotaIdentifier(rawID)
			prefix, valid := strings.CutSuffix(id, "-"+item.Window)
			if !valid || normalizeAntigravityQuotaIdentifier(prefix) != item.GroupKey {
				return nil, errors.New("bucket ID must match its group key and complete window suffix")
			}
			if !slices.Contains(out[index].BucketIDs, id) {
				out[index].BucketIDs = append(out[index].BucketIDs, id)
			}
		}
	}
	return out, nil
}

func validateAntigravityQuotaGroupDescription(value string) error {
	if strings.ContainsRune(value, '\uFEFF') || strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) {
		return errors.New("group descriptions contain an unsupported control character")
	}
	if utf8.RuneCountInString(value) > 2048 {
		return errors.New("group descriptions cannot exceed 2048 Unicode characters")
	}
	return nil
}

func normalizeAntigravityQuotaTagPrefixes(items []AntigravityQuotaTagPrefix) ([]AntigravityQuotaTagPrefix, error) {
	if items == nil {
		return nil, errors.New("must be a non-null array")
	}
	out := make([]AntigravityQuotaTagPrefix, 0, len(items))
	seen := make(map[AntigravityHiddenQuotaWindow]bool, len(items))
	for _, item := range items {
		keys, err := normalizeAntigravityHiddenQuotaWindows([]AntigravityHiddenQuotaWindow{{GroupKey: item.GroupKey, Window: item.Window}})
		if err != nil {
			return nil, err
		}
		if containsInvalidGoogleIdentifierCharacters(item.TagPrefix) || strings.ContainsAny(item.TagPrefix, "\u2028\u2029") {
			return nil, errors.New("tag prefixes cannot contain control characters, line breaks or a byte order mark")
		}
		item.TagPrefix = strings.TrimSpace(item.TagPrefix)
		if utf8.RuneCountInString(item.TagPrefix) > 12 {
			return nil, errors.New("tag prefixes cannot exceed 12 Unicode characters")
		}
		key := keys[0]
		if seen[key] {
			continue
		}
		seen[key] = true
		if item.TagPrefix == "" {
			continue
		}
		item.GroupKey, item.Window = key.GroupKey, key.Window
		out = append(out, item)
	}
	return out, nil
}

func normalizeAntigravityHiddenQuotaWindows(items []AntigravityHiddenQuotaWindow) ([]AntigravityHiddenQuotaWindow, error) {
	if items == nil {
		return nil, errors.New("must be a non-null array")
	}
	out := make([]AntigravityHiddenQuotaWindow, 0, len(items))
	seen := make(map[AntigravityHiddenQuotaWindow]struct{}, len(items))
	lower := cases.Lower(language.Und)
	for _, item := range items {
		if containsInvalidGoogleIdentifierCharacters(item.GroupKey) || containsInvalidGoogleIdentifierCharacters(item.Window) {
			return nil, errors.New("group_key and window cannot contain control characters or a byte order mark")
		}
		item.GroupKey = lower.String(strings.TrimSpace(item.GroupKey))
		item.Window = lower.String(strings.TrimSpace(item.Window))
		if item.GroupKey == "" || item.Window == "" {
			return nil, errors.New("group_key and window must be non-empty identifiers")
		}
		if _, ok := seen[item]; !ok {
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	return out, nil
}
