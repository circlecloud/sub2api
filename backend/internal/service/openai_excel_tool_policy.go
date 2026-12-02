package service

import (
	"strings"
	"unicode/utf8"
)

// excelToolPolicy is frozen before request normalization removes client controls.
// History uses its own format and correlation checks, never this output allowlist.
type excelToolPolicy struct {
	choice             string
	name               string
	kind               string
	requestedName      string
	requestedNamespace string
	parallel           bool
	filter             OpenAIExcelToolFilterConfig
	catalog            excelToolCatalog
}

func newExcelToolPolicy(raw map[string]any, filters ...OpenAIExcelToolFilterConfig) (*excelToolPolicy, error) {
	p := &excelToolPolicy{choice: "auto", parallel: excelAllowsMultipleToolCalls(raw), filter: DefaultOpenAIExcelToolFilterConfig()}
	if len(filters) > 0 {
		p.filter = filters[0].Clone()
	}
	if err := p.filter.Validate(); err != nil {
		return nil, err
	}
	if raw["tool_choice"] == nil {
		return p, nil
	}
	switch choice := raw["tool_choice"].(type) {
	case string:
		if strings.EqualFold(strings.TrimSpace(choice), "none") {
			choice = "none"
		}
		switch choice {
		case "auto", "none", "required":
			p.choice = choice
		default:
			return nil, excelToolError("invalid_tool_choice")
		}
	case map[string]any:
		typ, _ := choice["type"].(string)
		if strings.EqualFold(strings.TrimSpace(typ), "none") {
			typ = "none"
		}
		switch typ {
		case "auto", "none", "required":
			p.choice = typ
		case "any":
			p.choice = "required"
		case "function", "custom", "tool":
			name, _ := choice["name"].(string)
			namespace, _ := choice["namespace"].(string)
			if value, present := choice["namespace"]; present {
				if _, ok := value.(string); !ok {
					return nil, excelToolError("invalid_tool_choice")
				}
			}
			if f, ok := choice["function"].(map[string]any); ok {
				innerName, _ := f["name"].(string)
				if typ != "function" || name != "" && name != innerName {
					return nil, excelToolError("invalid_tool_choice")
				}
				name = innerName
				if value, present := f["namespace"]; present {
					ns, ok := value.(string)
					if !ok || namespace != "" && namespace != ns {
						return nil, excelToolError("invalid_tool_choice")
					}
					namespace = ns
				}
			}
			if !excelOutputNameValid(name) || namespace != "" && !excelOutputNameValid(namespace) {
				return nil, excelToolError("invalid_tool_choice")
			}
			p.choice, p.name, p.kind = "specific", excelQualifiedToolName(name, namespace), typ
			p.requestedName, p.requestedNamespace = name, namespace
			if typ == "tool" {
				p.kind = "function"
			}
		case "web_search", "web_search_preview":
			p.choice, p.name, p.kind = "specific", typ, "web_search_call"
		default:
			return nil, excelToolError("invalid_tool_choice")
		}
	default:
		return nil, excelToolError("invalid_tool_choice")
	}
	return p, nil
}

// Resolve request controls against the same declaration identities used by output
// decoding. Names outside the catalog retain their exact requested identity.
func (p *excelToolPolicy) resolveDeclaredChoice(catalog excelToolCatalog) error {
	p.catalog = make(excelToolCatalog, len(catalog))
	for key, spec := range catalog {
		p.catalog[key] = spec
	}
	if p.choice != "specific" || p.kind == "web_search_call" {
		return nil
	}
	name, namespace := p.requestedName, p.requestedNamespace
	selectDeclared := func(key string, spec excelToolSpec) error {
		if spec.kind != p.kind {
			return excelToolError("tool_choice_mismatch")
		}
		p.name = key
		return nil
	}
	if spec, exists := catalog[name]; exists && (namespace == "" || spec.namespace == namespace) {
		return selectDeclared(name, spec)
	}
	if namespace != "" {
		key := excelQualifiedToolName(name, namespace)
		if spec, exists := catalog[key]; exists {
			return selectDeclared(key, spec)
		}
		return nil
	}
	compatible := strings.TrimPrefix(name, "codex_client__")
	if compatible != name {
		if spec, exists := catalog[compatible]; exists {
			return selectDeclared(compatible, spec)
		}
	}
	if strings.Contains(compatible, ".") {
		return nil
	}
	key := ""
	for candidate, spec := range catalog {
		if spec.name != compatible {
			continue
		}
		if key != "" {
			return excelToolError("tool_choice_mismatch")
		}
		key = candidate
	}
	if key != "" {
		return selectDeclared(key, catalog[key])
	}
	return nil
}

func (p *excelPreparedTools) freezePolicy(raw map[string]any, filter OpenAIExcelToolFilterConfig) error {
	if p.policyFrozen {
		return nil
	}
	policy, err := newExcelToolPolicy(raw, filter)
	if err != nil {
		return err
	}
	if err := policy.resolveDeclaredChoice(p.catalog); err != nil {
		return err
	}
	p.options.policy = policy
	p.options.parallel = policy.parallel
	p.options.toolsDisabled = policy.choice == "none"
	p.policyFrozen = true
	return nil
}

func (p *excelToolPolicy) guidanceChoice() map[string]any {
	if p == nil || p.choice != "specific" {
		return nil
	}
	kind := p.kind
	if kind == "" {
		kind = "tool"
	}
	return map[string]any{"type": kind, "name": p.name}
}

func (p *excelToolPolicy) instructions() string {
	if p == nil {
		return ""
	}
	text := " Honor the downstream tool_choice exactly."
	switch p.choice {
	case "required":
		text += " At least one permitted tool call is required; a text-only response cannot satisfy this request."
	case "specific":
		text += " Invoke only the selected tool " + p.name + " with type " + p.kind + "; other tools and a text-only response cannot satisfy this request."
	case "none":
		text += " Do not invoke any tools, including native web search."
	}
	if !p.parallel {
		text += " Return at most one tool call in the entire response, including native web search."
	}
	return text
}

func excelOutputNameValid(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return false
	}
	return true
}

func excelToolDeclared(name string, catalog excelToolCatalog) bool {
	if _, ok := catalog[name]; ok {
		return true
	}
	if !strings.Contains(name, ".") {
		for key, spec := range catalog {
			if spec.name == name || strings.HasSuffix(key, "."+name) {
				return true
			}
		}
	}
	return false
}

func (p *excelToolPolicy) allowsExtra(name string) bool {
	if p == nil {
		return false
	}
	listed := false
	for _, candidate := range p.filter.Names {
		if candidate == name {
			listed = true
			break
		}
	}
	switch p.filter.Mode {
	case "off":
		return true
	case "blacklist":
		return !listed
	default:
		return listed
	}
}

func excelResolveOutputTool(name, kind string, catalog excelToolCatalog, opts excelToolOptions) (excelToolSpec, error) {
	if !excelOutputNameValid(name) || kind != "function" && kind != "custom" {
		return excelToolSpec{}, excelToolError("invalid_tool_name")
	}
	if spec, exists := catalog[name]; exists {
		if spec.kind != kind {
			return excelToolSpec{}, excelToolError("call_type_mismatch")
		}
		if err := opts.validateChoice(name, kind); err != nil {
			return excelToolSpec{}, err
		}
		return spec, nil
	}
	// Bare names of declared leaves cannot be used to evade declaration/schema checks.
	if excelToolDeclared(name, catalog) || excelTransportName(name) {
		return excelToolSpec{}, excelToolError("catalog_mismatch")
	}
	if !opts.history && !opts.policy.allowsExtra(name) {
		return excelToolSpec{}, excelUnknownWrapper(name)
	}
	if err := opts.validateChoice(name, kind); err != nil {
		return excelToolSpec{}, err
	}
	return excelToolSpec{kind: kind, name: name}, nil
}

func (opts excelToolOptions) validateChoice(name, kind string) error {
	if opts.history {
		return nil
	}
	if opts.toolsDisabled || opts.policy != nil && opts.policy.choice == "none" {
		return excelToolError("tool_choice_none")
	}
	p := opts.policy
	if p != nil && p.choice == "specific" {
		match := p.name == name && (p.kind == "" || p.kind == kind)
		if kind == "web_search_call" {
			match = p.kind == kind
		}
		if !match {
			return excelToolError("tool_choice_mismatch")
		}
	}
	return nil
}

func (opts excelToolOptions) validateBatch(output []any) error {
	if opts.history {
		return nil
	}
	count := 0
	for _, value := range output {
		item, ok := value.(map[string]any)
		if !ok || !excelToolOutput(item) {
			continue
		}
		count++
		kind := "function"
		if item["type"] == "custom_tool_call" {
			kind = "custom"
		}
		if item["type"] == "web_search_call" {
			kind = "web_search_call"
		}
		name := excelCallQualifiedName(item)
		// Transported custom calls already carry their exact declaration identity.
		// Native custom calls may retain a bare or redundantly qualified wire name.
		if kind == "custom" && opts.policy != nil && opts.policy.choice == "specific" && name != opts.policy.name && opts.policy.catalog != nil {
			var err error
			name, _, err = excelResolveNativeCustomTool(item, opts.policy.catalog, opts)
			if err != nil {
				return err
			}
		}
		if err := opts.validateChoice(name, kind); err != nil {
			return err
		}
	}
	if count > 1 && !opts.parallel {
		return excelToolError("multiple_calls")
	}
	if opts.policy != nil && (opts.policy.choice == "required" || opts.policy.choice == "specific") && count == 0 {
		return excelToolError("tool_choice_required")
	}
	return nil
}

// Ordinary extensions are response events without executable/tool semantics.
func excelOrdinaryExtensionEvent(typ string) bool {
	if !strings.HasPrefix(typ, "response.") || len(typ) == len("response.") {
		return false
	}
	for _, r := range typ {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '.') {
			return false
		}
	}
	switch typ {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return false
	}
	for _, part := range []string{"_call", "tool", "function", "custom", "search", "computer", "interpreter", "image_generation", "shell", "apply_patch", "mcp"} {
		if strings.Contains(typ, part) {
			return false
		}
	}
	return true
}
