package service

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/unicode/rangetable"
)

// OpenAIExcelToolFilterConfig controls admission of undeclared tool names.
// Names are shared by all modes and do not declare tools or business schemas.
type OpenAIExcelToolFilterConfig struct {
	Mode  string   `json:"mode"`
	Names []string `json:"names"`
}

func DefaultOpenAIExcelToolFilterConfig() OpenAIExcelToolFilterConfig {
	return OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{}}
}

func (c OpenAIExcelToolFilterConfig) Clone() OpenAIExcelToolFilterConfig {
	if c.Names != nil {
		c.Names = append([]string{}, c.Names...)
	}
	return c
}

func invalidOpenAIExcelToolFilter() error {
	return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel tool filter requires mode whitelist, blacklist or off and a complete array of valid tool names")
}

func validOpenAIExcelToolFilterMode(mode string) bool {
	return mode == "whitelist" || mode == "blacklist" || mode == "off"
}

// The reference Bridge uses Python 3.12's Unicode 15.0 identifier tables.
// Bound the Go tables to that version so a Go upgrade cannot expand permission names.
var openAIExcelToolFilterAssigned = rangetable.Assigned("15.0.0")

func openAIExcelToolFilterIDStart(r rune) bool {
	if !unicode.Is(openAIExcelToolFilterAssigned, r) || unicode.Is(unicode.Pattern_Syntax, r) || unicode.Is(unicode.Pattern_White_Space, r) {
		return false
	}
	return r == '_' || unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) ||
		r == '\u1885' || r == '\u1886' || r == '\u2118' || r == '\u212e' || r == '\u309b' || r == '\u309c'
}

func openAIExcelToolFilterIDContinue(r rune) bool {
	if openAIExcelToolFilterIDStart(r) {
		return true
	}
	if !unicode.Is(openAIExcelToolFilterAssigned, r) || unicode.Is(unicode.Pattern_Syntax, r) || unicode.Is(unicode.Pattern_White_Space, r) {
		return false
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Nd, r) || unicode.Is(unicode.Pc, r) ||
		r == '\u00b7' || r == '\u0387' || r == '\u19da' || (r >= '\u1369' && r <= '\u1371')
}

func openAIExcelToolFilterIdentifier(name string) bool {
	if name == "" || !utf8.ValidString(name) || name[0] == '.' || name[0] == '-' {
		return false
	}
	// XID_Start/Continue are the ID sets closed under NFKC. Check each original
	// character as well as its expansion; keep the original exact name for matching.
	for index, r := range name {
		if r == '.' || r == '-' {
			r = '_'
		}
		if index == 0 {
			if !openAIExcelToolFilterIDStart(r) {
				return false
			}
		} else if !openAIExcelToolFilterIDContinue(r) {
			return false
		}
		if r < utf8.RuneSelf {
			continue
		}
		for normalizedIndex, normalized := range norm.NFKC.String(string(r)) {
			if index == 0 && normalizedIndex == 0 {
				if !openAIExcelToolFilterIDStart(normalized) {
					return false
				}
			} else if !openAIExcelToolFilterIDContinue(normalized) {
				return false
			}
		}
	}
	return true
}

func normalizeOpenAIExcelToolFilterNames(names []string) ([]string, error) {
	if names == nil {
		return nil, invalidOpenAIExcelToolFilter()
	}
	normalized := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		// Python str.strip also includes the four ASCII information separators.
		name = strings.TrimFunc(name, func(r rune) bool { return unicode.IsSpace(r) || (r >= '\u001c' && r <= '\u001f') })
		if !openAIExcelToolFilterIdentifier(name) {
			return nil, invalidOpenAIExcelToolFilter()
		}
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			normalized = append(normalized, name)
		}
	}
	return normalized, nil
}

func (c OpenAIExcelToolFilterConfig) Validate() error {
	if !validOpenAIExcelToolFilterMode(c.Mode) {
		return invalidOpenAIExcelToolFilter()
	}
	_, err := normalizeOpenAIExcelToolFilterNames(c.Names)
	return err
}

func (c *OpenAIExcelToolFilterConfig) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := decodeExcelToolJSON(data, &fields); err != nil || len(fields) != 2 || fields["mode"] == nil || fields["names"] == nil {
		return invalidOpenAIExcelToolFilter()
	}
	var result OpenAIExcelToolFilterConfig
	if json.Unmarshal(fields["mode"], &result.Mode) != nil || json.Unmarshal(fields["names"], &result.Names) != nil {
		return invalidOpenAIExcelToolFilter()
	}
	if err := result.Validate(); err != nil {
		return err
	}
	result.Names, _ = normalizeOpenAIExcelToolFilterNames(result.Names)
	*c = result
	return nil
}

// OpenAIExcelToolFilterInput distinguishes omission, null reset and replacement.
type OpenAIExcelToolFilterInput struct {
	Config *OpenAIExcelToolFilterConfig
}

func (input *OpenAIExcelToolFilterInput) UnmarshalJSON(data []byte) error {
	if input.Config != nil {
		return invalidOpenAIExcelToolFilter()
	}
	config := DefaultOpenAIExcelToolFilterConfig()
	if !bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		if err := json.Unmarshal(data, &config); err != nil {
			return err
		}
	}
	input.Config = &config
	return nil
}

// Publish only a successfully written filter. Loaded snapshots never carry
// write presence, so an unrelated save cannot replace this fallback with old names.
func (s *SettingService) refreshOpenAIExcelToolFilterAfterWrite(ctx context.Context, updates map[string]string) {
	if _, written := updates[SettingKeyOpenAIExcelToolFilter]; !written {
		return
	}
	for {
		loaded := gatewayForwardingCache.Load()
		cached, _ := loaded.(*cachedGatewayForwardingSettings)
		next := cachedGatewayForwardingSettings{openAIExcel: defaultOpenAIExcelSettings()}
		// A cold cache has no trusted Excel settings snapshot until the batch read succeeds.
		next.openAIExcel.ConfigUnavailable = true
		if cached != nil {
			next = *cached
		}
		next.expiresAt = 0
		values := updates
		// Another explicit writer may have committed after this write returned.
		// Publish the stored object when readable, with the committed input as
		// the existing storage-error fallback. CAS also guards the read itself.
		if stored, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIExcelToolFilter); err == nil {
			values = map[string]string{SettingKeyOpenAIExcelToolFilter: stored}
		}
		next.openAIExcel.ToolFilter = parseOpenAIExcelToolFilter(values)
		if gatewayForwardingCache.CompareAndSwap(loaded, &next) {
			gatewayForwardingSF.Forget("gateway_forwarding")
			return
		}
	}
}

func parseOpenAIExcelToolFilter(values map[string]string) OpenAIExcelToolFilterConfig {
	result := DefaultOpenAIExcelToolFilterConfig()
	var fields map[string]json.RawMessage
	raw := []byte(values[SettingKeyOpenAIExcelToolFilter])
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return result
	}
	// Retain field-level recovery for malformed names, while treating duplicate
	// object keys as corrupt instead of turning a damaged blacklist into an empty one.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	_, _ = decoder.Token()
	seen := make(map[string]bool, len(fields))
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || seen[key.(string)] {
			return result
		}
		seen[key.(string)] = true
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return result
		}
	}
	var mode string
	if json.Unmarshal(fields["mode"], &mode) == nil && validOpenAIExcelToolFilterMode(mode) {
		result.Mode = mode
	}
	var names []string
	if json.Unmarshal(fields["names"], &names) == nil {
		if normalized, err := normalizeOpenAIExcelToolFilterNames(names); err == nil {
			result.Names = normalized
			return result
		}
	}
	// A broken blacklist must never become a valid empty blacklist. Off keeps
	// its explicit meaning, matching the Bridge's independent loading rules.
	if result.Mode == "blacklist" {
		result.Mode = "whitelist"
	}
	return result
}
