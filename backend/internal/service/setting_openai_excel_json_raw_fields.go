package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// OpenAIExcelJSONRawFieldGroups replaces all three groups for a matched tool.
type OpenAIExcelJSONRawFieldGroups struct {
	Code            []string `json:"code"`
	References      []string `json:"references"`
	ExtendedSummary []string `json:"extended_summary"`
}

// OpenAIExcelJSONRawFieldsConfig routes exact, case-sensitive parameter names.
type OpenAIExcelJSONRawFieldsConfig struct {
	Code            []string                                 `json:"code"`
	References      []string                                 `json:"references"`
	ExtendedSummary []string                                 `json:"extended_summary"`
	Methods         map[string]OpenAIExcelJSONRawFieldGroups `json:"methods"`
	invalid         bool
}

func DefaultOpenAIExcelJSONRawFieldsConfig() OpenAIExcelJSONRawFieldsConfig {
	return OpenAIExcelJSONRawFieldsConfig{
		Code:            []string{"code", "content", "command", "cmd", "query", "pattern"},
		References:      []string{},
		ExtendedSummary: []string{"explanation", "description", "path", "cwd", "workdir"},
		Methods:         map[string]OpenAIExcelJSONRawFieldGroups{},
	}
}

func cloneOpenAIExcelJSONRawNames(names []string) []string {
	if names == nil {
		return nil
	}
	return append([]string{}, names...)
}

func (g OpenAIExcelJSONRawFieldGroups) Clone() OpenAIExcelJSONRawFieldGroups {
	return OpenAIExcelJSONRawFieldGroups{
		Code:            cloneOpenAIExcelJSONRawNames(g.Code),
		References:      cloneOpenAIExcelJSONRawNames(g.References),
		ExtendedSummary: cloneOpenAIExcelJSONRawNames(g.ExtendedSummary),
	}
}

func (c OpenAIExcelJSONRawFieldsConfig) Clone() OpenAIExcelJSONRawFieldsConfig {
	groups := c.groups().Clone()
	c.Code, c.References, c.ExtendedSummary = groups.Code, groups.References, groups.ExtendedSummary
	if c.Methods != nil {
		methods := make(map[string]OpenAIExcelJSONRawFieldGroups, len(c.Methods))
		for name, groups := range c.Methods {
			methods[name] = groups.Clone()
		}
		c.Methods = methods
	}
	return c
}

func (c OpenAIExcelJSONRawFieldsConfig) groups() OpenAIExcelJSONRawFieldGroups {
	return OpenAIExcelJSONRawFieldGroups{Code: c.Code, References: c.References, ExtendedSummary: c.ExtendedSummary}
}

func lowerOpenAIExcelJSONRawMethod(name string) string {
	return cases.Lower(language.Und).String(name)
}

// Resolve prefers the complete tool name, then an unqualified leaf name.
// Both matching and returned slices are request-local; validate before use.
func (c OpenAIExcelJSONRawFieldsConfig) Resolve(toolName string) OpenAIExcelJSONRawFieldGroups {
	lowered := lowerOpenAIExcelJSONRawMethod(toolName)
	for method, groups := range c.Methods {
		if lowerOpenAIExcelJSONRawMethod(method) == lowered {
			return groups.Clone()
		}
	}
	leaf := toolName[strings.LastIndex(toolName, ".")+1:]
	for method, groups := range c.Methods {
		if !strings.Contains(method, ".") && lowerOpenAIExcelJSONRawMethod(method) == lowerOpenAIExcelJSONRawMethod(leaf) {
			return groups.Clone()
		}
	}
	return c.groups().Clone()
}

func invalidOpenAIExcelJSONRawFields() error {
	return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel JSON RAW fields require complete, bounded field groups and unique method names")
}

func (g OpenAIExcelJSONRawFieldGroups) Validate() error {
	seen := make(map[string]struct{})
	for index, names := range [][]string{g.Code, g.References, g.ExtendedSummary} {
		if names == nil || len(names) > 64 {
			return invalidOpenAIExcelJSONRawFields()
		}
		for _, name := range names {
			length := utf8.RuneCountInString(name)
			if !utf8.ValidString(name) || length < 1 || length > 128 || (index != 2 && strings.Contains(name, "/")) {
				return invalidOpenAIExcelJSONRawFields()
			}
			if _, duplicate := seen[name]; duplicate {
				return invalidOpenAIExcelJSONRawFields()
			}
			seen[name] = struct{}{}
		}
	}
	return nil
}

func (c OpenAIExcelJSONRawFieldsConfig) Validate() error {
	if c.invalid {
		return infraerrors.InternalServer("OPENAI_EXCEL_CONFIG", "Stored Excel JSON RAW field configuration is invalid")
	}
	if err := c.groups().Validate(); err != nil {
		return err
	}
	if c.Methods == nil || len(c.Methods) > 32 {
		return invalidOpenAIExcelJSONRawFields()
	}
	seen := make(map[string]struct{}, len(c.Methods))
	for name, groups := range c.Methods {
		length := utf8.RuneCountInString(name)
		if !utf8.ValidString(name) || length < 1 || length > 128 || strings.ContainsAny(name, "*?") {
			return invalidOpenAIExcelJSONRawFields()
		}
		lowered := lowerOpenAIExcelJSONRawMethod(name)
		if _, duplicate := seen[lowered]; duplicate {
			return invalidOpenAIExcelJSONRawFields()
		}
		seen[lowered] = struct{}{}
		if err := groups.Validate(); err != nil {
			return err
		}
	}
	// Match compact UTF-8 JSON, including literal HTML and Unicode separators.
	var compact bytes.Buffer
	encoder := json.NewEncoder(&compact)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(c); err != nil {
		return invalidOpenAIExcelJSONRawFields()
	}
	size := compact.Len() - 1 // Encoder appends a newline.
	countSeparators := func(names []string) {
		for _, name := range names {
			size -= 3 * (strings.Count(name, "\u2028") + strings.Count(name, "\u2029"))
		}
	}
	countGroups := func(groups OpenAIExcelJSONRawFieldGroups) {
		countSeparators(groups.Code)
		countSeparators(groups.References)
		countSeparators(groups.ExtendedSummary)
	}
	countGroups(c.groups())
	for name, groups := range c.Methods {
		countSeparators([]string{name})
		countGroups(groups)
	}
	if size > 128*1024 {
		return invalidOpenAIExcelJSONRawFields()
	}
	return nil
}

func decodeOpenAIExcelJSONRawGroups(fields map[string]json.RawMessage) (OpenAIExcelJSONRawFieldGroups, error) {
	var groups OpenAIExcelJSONRawFieldGroups
	if len(fields) != 3 || fields["code"] == nil || fields["references"] == nil || fields["extended_summary"] == nil {
		return groups, invalidOpenAIExcelJSONRawFields()
	}
	for name, target := range map[string]*[]string{"code": &groups.Code, "references": &groups.References, "extended_summary": &groups.ExtendedSummary} {
		if err := json.Unmarshal(fields[name], target); err != nil {
			return groups, invalidOpenAIExcelJSONRawFields()
		}
	}
	return groups, groups.Validate()
}

func (c *OpenAIExcelJSONRawFieldsConfig) UnmarshalJSON(data []byte) error {
	// The strict decoder preserves duplicate-key and invalid-Unicode evidence.
	var fields map[string]json.RawMessage
	if err := decodeExcelToolJSON(data, &fields); err != nil || fields == nil {
		return invalidOpenAIExcelJSONRawFields()
	}
	methods, hasMethods := fields["methods"]
	delete(fields, "methods")
	groups, err := decodeOpenAIExcelJSONRawGroups(fields)
	if err != nil {
		return err
	}
	result := OpenAIExcelJSONRawFieldsConfig{
		Code: groups.Code, References: groups.References, ExtendedSummary: groups.ExtendedSummary,
		Methods: map[string]OpenAIExcelJSONRawFieldGroups{},
	}
	if hasMethods {
		var rawMethods map[string]json.RawMessage
		if err := json.Unmarshal(methods, &rawMethods); err != nil || rawMethods == nil {
			return invalidOpenAIExcelJSONRawFields()
		}
		for name, raw := range rawMethods {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return invalidOpenAIExcelJSONRawFields()
			}
			groups, err := decodeOpenAIExcelJSONRawGroups(fields)
			if err != nil {
				return err
			}
			result.Methods[name] = groups
		}
	}
	if err := result.Validate(); err != nil {
		return err
	}
	*c = result
	return nil
}

// OpenAIExcelJSONRawFieldsInput distinguishes omission, null reset and replacement.
type OpenAIExcelJSONRawFieldsInput struct {
	Config *OpenAIExcelJSONRawFieldsConfig
}

func (input *OpenAIExcelJSONRawFieldsInput) UnmarshalJSON(data []byte) error {
	if input.Config != nil {
		return invalidOpenAIExcelJSONRawFields()
	}
	config := DefaultOpenAIExcelJSONRawFieldsConfig()
	if !bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		if err := json.Unmarshal(data, &config); err != nil {
			return err
		}
	}
	input.Config = &config
	return nil
}

func parseOpenAIExcelJSONRawFields(values map[string]string) OpenAIExcelJSONRawFieldsConfig {
	raw, exists := values[SettingKeyOpenAIExcelJSONRawFields]
	if !exists {
		return DefaultOpenAIExcelJSONRawFieldsConfig()
	}
	var config OpenAIExcelJSONRawFieldsConfig
	if json.Unmarshal([]byte(raw), &config) != nil {
		return OpenAIExcelJSONRawFieldsConfig{invalid: true}
	}
	return config
}
