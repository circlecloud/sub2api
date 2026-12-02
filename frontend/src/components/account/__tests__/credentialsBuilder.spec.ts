import { normalizePlanType, openAIPlanTypeKey, openAIPlanTypeLabel, openAIPlanTypes } from '@/utils/planType'
import { describe, it, expect } from 'vitest'
import {
  ANTIGRAVITY_PROJECT_ID_CREDENTIAL_KEY,
  HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY,
  HEADER_OVERRIDES_CREDENTIAL_KEY,
  OPENCODE_GO_PROTOCOL_RULES_KEY,
  applyAntigravityProjectID,
  applyHeaderOverride,
  applyInterceptWarmup,
  applyOpenCodeGoProtocolRules,
  applyPlanType,
  buildHeaderOverridesObject,
  getHeaderOverrideRowErrors,
  headerOverrideVariableToken,
  parseHeaderOverrideTemplate,
  buildPlanTypeOptions,
  clearHeaderOverride,
  cloneOpenCodeGoProtocolRules,
  cnQuotaCellVisible,
  defaultCNBaseUrl,
  defaultOpenCodeProtocolRules,
  isCustomGrokBaseUrl,
  resolveOpenCodeAccountMode,
  isHeaderOverrideCapable,
  GROK_BASE_URL_PRESETS,
  parseHeaderOverridesJson,
  parseOpenCodeGoProtocolRules,
  planTypeDisplayLabel,
  protocolRuleSet,
  readPlanType,
  serializeHeaderOverrideRows,
  serializeOpenAIEndpointCapabilities,
  resolveOpenAIEndpointCapabilities,
  resolveOpenAIImageAccountRoute,
  normalizeOpenAIEndpointCapabilities,
  enableOpenAIEndpointCapability,
  isOpenAITextAsImageEligible,
  splitHeaderOverridesObject,
  validateHeaderOverrideRows
} from '../credentialsBuilder'

describe('OpenAI image account route', () => {
  it.each([
    { type: 'apikey', expected: 'images' },
    { type: 'web', expected: 'backend' },
    { type: 'web', plan: 'plus', expected: 'backend' },
    { type: 'oauth', plan: ' Plus ', expected: 'codex' },
    { type: 'oauth', plan: 'team', expected: 'codex' },
    { type: 'oauth', plan: 'SELF_SERVE_BUSINESS_PROLITE', expected: 'codex' },
    { type: 'oauth', legacyPlan: 'chatgptprolite', expected: 'codex' },
    { type: 'oauth', plan: 'plus', extra: { openai_oauth_web_backend_enabled: true }, expected: 'codex' },
    { type: 'oauth', plan: 'free', extra: { openai_oauth_web_backend_enabled: true }, expected: 'backend' },
    { type: 'oauth', extra: { openai_oauth_images_backend_enabled: true }, expected: 'backend' },
    { type: 'oauth', extra: { openai_oauth_web_backend_enabled: false, openai_oauth_images_backend_enabled: true }, expected: undefined },
    { type: 'oauth', extra: { openai_oauth_web_backend_enabled: 'true', openai_oauth_images_backend_enabled: true }, expected: undefined },
    { type: 'oauth', plan: 'free', legacyPlan: 'pro', expected: undefined },
    { type: 'oauth', plan: 'business', expected: undefined },
    { type: 'setup-token', plan: 'plus', expected: undefined },
    { type: 'firefly', expected: undefined },
    { type: 'web', upstream_protocol: 'excel', expected: undefined },
    { type: 'oauth', plan: 'plus', upstream_protocol: 'excel', expected: undefined }
  ])('resolves the actual route without assuming all OAuth accounts use WebBackend: %j', ({ type, plan, legacyPlan, extra, upstream_protocol, expected }) => {
    expect(resolveOpenAIImageAccountRoute({
      platform: 'openai', type, upstream_protocol, credentials: { plan_type: plan, chatgpt_plan_type: legacyPlan }, extra
    } as any)).toBe(expected)
  })
})

describe('explicit OpenAI endpoint capability serialization', () => {
  it.each([
    ['images_generations'],
    ['images_edits'],
    ['images_generations', 'images_edits'],
    ['chat_completions', 'embeddings'],
    ['images_generations', 'seedance'],
    ['embeddings', 'images_edits'],
    ['chat_completions', 'embeddings', 'images_generations', 'images_edits', 'seedance']
  ].map(values => ({ values })))('serializes exact explicit sets regardless of length: %j', ({ values }) => {
    expect(serializeOpenAIEndpointCapabilities(values)).toEqual(values)
    expect(resolveOpenAIEndpointCapabilities(serializeOpenAIEndpointCapabilities(values))).toEqual(values)
  })

  it.each([['seedance'], ['seedance', 'future_endpoint']].map(values => ({ values })))('keeps extension-only selections explicitly disabled for known endpoints: %j', ({ values }) => {
    const original = [...values]
    const serialized = serializeOpenAIEndpointCapabilities(values)
    expect(serialized).toEqual({
      ...Object.fromEntries(values.map(value => [value, true])),
      chat_completions: false, embeddings: false, images_generations: false, images_edits: false
    })
    expect(resolveOpenAIEndpointCapabilities(serialized)).toEqual(['seedance'])
    expect(isOpenAITextAsImageEligible('openai', 'apikey', serialized)).toBe(false)
    expect(values).toEqual(original)
  })

  it.each([['chat_completions', 'seedance'], ['embeddings', 'future_endpoint'], ['seedance', ' IMAGES_EDITS ']].map(values => ({ values })))('preserves configured subsets and image permissions: %j', ({ values }) => {
    const serialized = serializeOpenAIEndpointCapabilities(values)
    expect(serialized).toEqual(values)
    expect(resolveOpenAIEndpointCapabilities(serialized)).toEqual(resolveOpenAIEndpointCapabilities(values))
    expect(serialized).not.toBe(values)
  })

  it.each([['seedance'], { seedance: true }, { seedance: true, images_edits: false }].map(raw => ({ raw })))('recognizes explicit stored Seedance without inheriting defaults: %j', ({ raw }) => {
    expect(resolveOpenAIEndpointCapabilities(raw)).toEqual(['seedance'])
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw)).toBe(false)
  })

  it('preserves explicit Seedance disablement', () => {
    expect(resolveOpenAIEndpointCapabilities({ seedance: false })).toEqual([])
  })

  it('keeps the backend four-capability defaults and explicit all-false map distinct', () => {
    const defaults = ['chat_completions', 'embeddings', 'images_generations', 'images_edits']
    expect(resolveOpenAIEndpointCapabilities(undefined)).toEqual(defaults)
    expect(resolveOpenAIEndpointCapabilities(['future_endpoint'])).toEqual(defaults)
    expect(resolveOpenAIEndpointCapabilities(serializeOpenAIEndpointCapabilities([]))).toEqual([])
  })
})

describe('Seedream endpoint capabilities', () => {
  it.each([['seedream'], { seedream: true }, { ' SEEDREAM ': true, images_edits: false }].map(raw => ({ raw })))('loads explicit Seedream without defaults: %j', ({ raw }) => {
    expect(resolveOpenAIEndpointCapabilities(raw)).toEqual(['seedream'])
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw)).toBe(true)
  })

  it('preserves explicit disablement and extension-only selections', () => {
    expect(resolveOpenAIEndpointCapabilities({ seedream: false })).toEqual([])
    const serialized = serializeOpenAIEndpointCapabilities(['seedance', 'seedream', 'future_endpoint'])
    expect(serialized).toEqual({ seedance: true, seedream: true, future_endpoint: true, chat_completions: false, embeddings: false, images_generations: false, images_edits: false })
    expect(resolveOpenAIEndpointCapabilities(serialized)).toEqual(['seedance', 'seedream'])
  })

  it.each(['images_generations', 'images_edits'] as const)('lets the newly enabled %s replace Seedream', capability => {
    const original = ['chat_completions', 'seedance', 'seedream'] as const
    expect(enableOpenAIEndpointCapability(original, capability)).toEqual(['chat_completions', capability, 'seedance'])
    expect(original).toEqual(['chat_completions', 'seedance', 'seedream'])
  })

  it('replaces both standard image routes while retaining other capabilities', () => {
    expect(enableOpenAIEndpointCapability(['chat_completions', 'embeddings', 'images_generations', 'images_edits', 'seedance'], 'seedream')).toEqual(['chat_completions', 'embeddings', 'seedance', 'seedream'])
    expect(normalizeOpenAIEndpointCapabilities(['images_edits', 'seedream', 'images_generations'])).toEqual(['seedream'])
  })

  it.each([
    ['images_generations', 'seedream', 'images_edits'],
    { images_generations: true, seedream: true, images_edits: true },
    { ' SEEDREAM ': true, ' IMAGES_EDITS ': true }
  ].map(raw => ({ raw })))('resolves stored conflicts without treating Seedream as mask edits: %j', ({ raw }) => {
    const original = structuredClone(raw)
    expect(resolveOpenAIEndpointCapabilities(raw)).toEqual(['seedream'])
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw)).toBe(true)
    expect(raw).toEqual(original)
  })

  it('removes image conflicts on serialization without dropping extensions', () => {
    const raw = ['chat_completions', 'seedream', ' IMAGES_EDITS ', 'images_generations', 'future_endpoint']
    expect(serializeOpenAIEndpointCapabilities(raw)).toEqual(['chat_completions', 'seedream', 'future_endpoint'])
    expect(raw).toHaveLength(5)
    expect(resolveOpenAIEndpointCapabilities(serializeOpenAIEndpointCapabilities(['seedream', 'images_edits']))).toEqual(['seedream'])
  })

  it.each(['auto', 'force_responses', 'force_chat_completions'])('allows Seedream independently of Responses mode %s', mode => {
    const extra = { openai_responses_mode: mode, openai_responses_supported: false }
    for (const raw of [['seedream'], ['chat_completions', 'seedream'], serializeOpenAIEndpointCapabilities(['seedream'])]) {
      expect(isOpenAITextAsImageEligible('openai', 'apikey', raw, extra)).toBe(true)
      expect(isOpenAITextAsImageEligible('openai', 'oauth', raw, extra)).toBe(false)
      expect(isOpenAITextAsImageEligible('anthropic', 'apikey', raw, extra)).toBe(false)
    }
    expect(extra).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it.each([
    { seedream: false },
    { seedream: 'true', images_edits: false },
    { seedream: false, seedance: true },
    ['images_generations'],
    ['embeddings'],
    ['seedance']
  ].map(raw => ({ raw })))('rejects capabilities without an eligible route: %j', ({ raw }) => {
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw)).toBe(false)
  })

  it('retains the native Responses qualification rules without Seedream', () => {
    const raw = ['chat_completions']
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw, { openai_responses_mode: 'force_responses', openai_responses_supported: false })).toBe(true)
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw, { openai_responses_mode: 'force_chat_completions' })).toBe(false)
    expect(isOpenAITextAsImageEligible('openai', 'apikey', raw, { openai_responses_supported: false })).toBe(false)
  })
})

describe('model-scoped header overrides', () => {
  it('preserves model casing while normalizing header names', () => {
    const rows = [
      { name: ' X-Custom-Header : Model-A ', value: ' state ' },
      { name: 'x-custom-header:model-a', value: 'other' }
    ]
    expect(validateHeaderOverrideRows(rows)).toBeNull()
    expect(buildHeaderOverridesObject(rows)).toEqual({
      'x-custom-header:Model-A': 'state',
      'x-custom-header:model-a': 'other'
    })
    expect(parseHeaderOverridesJson(serializeHeaderOverrideRows(rows))).toEqual([
      { name: 'X-Custom-Header : Model-A', value: 'state' },
      { name: 'x-custom-header:model-a', value: 'other' }
    ].sort((a, b) => a.name.localeCompare(b.name)))
  })

  it('validates the actual header and requires a nonempty model suffix', () => {
    for (const name of ['x-state:', 'x-state:  ', ':Model-A']) {
      expect(validateHeaderOverrideRows([{ name, value: 'value' }])).toBe('invalidName')
    }
    for (const name of ['Authorization:Model-A', 'Cookie:Model-A', 'Session_ID:Model-A', 'X-Codex-Turn-Metadata:Model-A']) {
      expect(validateHeaderOverrideRows([{ name, value: 'value' }])).toBe('blockedName')
    }
    expect(validateHeaderOverrideRows([
      { name: 'X-Test:Model-A', value: 'a' },
      { name: 'x-test: Model-A ', value: 'b' }
    ])).toBe('duplicateName')
  })
})

describe('applyInterceptWarmup', () => {
  it('create + enabled=true: should set intercept_warmup_requests to true', () => {
    const creds: Record<string, unknown> = { access_token: 'tok' }
    applyInterceptWarmup(creds, true, 'create')
    expect(creds.intercept_warmup_requests).toBe(true)
  })

  it('create + enabled=false: should not add the field', () => {
    const creds: Record<string, unknown> = { access_token: 'tok' }
    applyInterceptWarmup(creds, false, 'create')
    expect('intercept_warmup_requests' in creds).toBe(false)
  })

  it('edit + enabled=true: should set intercept_warmup_requests to true', () => {
    const creds: Record<string, unknown> = { api_key: 'sk' }
    applyInterceptWarmup(creds, true, 'edit')
    expect(creds.intercept_warmup_requests).toBe(true)
  })

  it('edit + enabled=false + field exists: should delete the field', () => {
    const creds: Record<string, unknown> = { api_key: 'sk', intercept_warmup_requests: true }
    applyInterceptWarmup(creds, false, 'edit')
    expect('intercept_warmup_requests' in creds).toBe(false)
  })

  it('edit + enabled=false + field absent: should not throw', () => {
    const creds: Record<string, unknown> = { api_key: 'sk' }
    applyInterceptWarmup(creds, false, 'edit')
    expect('intercept_warmup_requests' in creds).toBe(false)
  })

  it('should not affect other fields', () => {
    const creds: Record<string, unknown> = {
      api_key: 'sk',
      base_url: 'url',
      intercept_warmup_requests: true
    }
    applyInterceptWarmup(creds, false, 'edit')
    expect(creds.api_key).toBe('sk')
    expect(creds.base_url).toBe('url')
    expect('intercept_warmup_requests' in creds).toBe(false)
  })
})

describe('applyAntigravityProjectID', () => {
  it('create + project id: trims and stores configured project fallback', () => {
    const creds: Record<string, unknown> = { access_token: 'tok' }
    applyAntigravityProjectID(creds, '  configured-project  ', 'create')
    expect(creds[ANTIGRAVITY_PROJECT_ID_CREDENTIAL_KEY]).toBe('configured-project')
  })

  it('create + empty project id: should not add the field', () => {
    const creds: Record<string, unknown> = { access_token: 'tok' }
    applyAntigravityProjectID(creds, '   ', 'create')
    expect(ANTIGRAVITY_PROJECT_ID_CREDENTIAL_KEY in creds).toBe(false)
  })

  it('edit + empty project id: deletes existing fallback', () => {
    const creds: Record<string, unknown> = {
      access_token: 'tok',
      [ANTIGRAVITY_PROJECT_ID_CREDENTIAL_KEY]: 'old-project'
    }
    applyAntigravityProjectID(creds, '', 'edit')
    expect(ANTIGRAVITY_PROJECT_ID_CREDENTIAL_KEY in creds).toBe(false)
  })

  it('does not affect onboard project_id or other credentials', () => {
    const creds: Record<string, unknown> = {
      project_id: 'onboard-project',
      model_mapping: { 'gemini-*': 'gemini-2.5-flash' }
    }
    applyAntigravityProjectID(creds, 'configured-project', 'edit')
    expect(creds.project_id).toBe('onboard-project')
    expect(creds.model_mapping).toEqual({ 'gemini-*': 'gemini-2.5-flash' })
    expect(creds[ANTIGRAVITY_PROJECT_ID_CREDENTIAL_KEY]).toBe('configured-project')
  })
})

describe('openCodeGo protocol rules', () => {
  it('resolves missing OpenCode account_mode as GO and zen as Zen', () => {
    expect(resolveOpenCodeAccountMode(undefined)).toBe('go')
    expect(resolveOpenCodeAccountMode('coding')).toBe('go')
    expect(resolveOpenCodeAccountMode('zen')).toBe('zen')
    expect(resolveOpenCodeAccountMode('go')).toBe('go')
  })

  it('uses Zen vs GO default endpoints and protocol rules', () => {
    expect(defaultCNBaseUrl('opencode_go', 'zen', 'adaptive')).toBe('https://opencode.ai/zen/v1')
    expect(defaultCNBaseUrl('opencode_go', 'zen', 'anthropic')).toBe('https://opencode.ai/zen')
    expect(defaultCNBaseUrl('opencode_go', 'go', 'adaptive')).toBe('https://opencode.ai/zen/go/v1')
    expect(defaultCNBaseUrl('opencode_go', 'go', 'anthropic')).toBe('https://opencode.ai/zen/go')
    expect(defaultOpenCodeProtocolRules('zen').some(rule => rule.pattern === 'claude-*')).toBe(true)
    expect(defaultOpenCodeProtocolRules('go').some(rule => rule.pattern === 'minimax-*')).toBe(true)
    const openCodeAccount = (account_mode?: string) => ({ platform: 'opencode_go', type: 'apikey', credentials: { account_mode } })
    expect(cnQuotaCellVisible(openCodeAccount('zen'))).toBe(false)
    expect(cnQuotaCellVisible(openCodeAccount('go'))).toBe(true)
    expect(cnQuotaCellVisible(openCodeAccount())).toBe(true)
  })

  it('parses stored rules and skips invalid entries', () => {
    expect(parseOpenCodeGoProtocolRules(null)).toBeNull()
    expect(parseOpenCodeGoProtocolRules([])).toEqual([])
    expect(
      parseOpenCodeGoProtocolRules([
        { pattern: 'grok-*', protocol: 'responses' },
        { pattern: '', protocol: 'anthropic' },
        { pattern: 'qwen*', protocol: 'adaptive' },
        { pattern: 'minimax-*', protocol: 'anthropic' }
      ])
    ).toEqual([
      { pattern: 'grok-*', protocol: 'responses' },
      { pattern: 'minimax-*', protocol: 'anthropic' }
    ])
  })

  it('round-trips protocol sets with the preferred protocol first', () => {
    const parsed = parseOpenCodeGoProtocolRules([
      { pattern: 'gpt-*', protocol: 'responses', protocols: ['responses', 'chat_completions', 'adaptive', 'chat_completions'] },
      { pattern: 'glm-*', protocols: ['anthropic', 'chat_completions'] },
      { pattern: 'kimi-*', protocol: 'chat_completions', protocols: ['chat_completions'] }
    ])
    expect(parsed).toEqual([
      { pattern: 'gpt-*', protocol: 'responses', extraProtocols: ['chat_completions'] },
      { pattern: 'glm-*', protocol: 'anthropic', extraProtocols: ['chat_completions'] },
      { pattern: 'kimi-*', protocol: 'chat_completions' }
    ])
    expect(protocolRuleSet(parsed![0])).toEqual(['responses', 'chat_completions'])

    const cloned = cloneOpenCodeGoProtocolRules(parsed!)
    expect(cloned).toEqual(parsed)
    expect(cloned[0].extraProtocols).not.toBe(parsed![0].extraProtocols)

    const credentials: Record<string, unknown> = {}
    applyOpenCodeGoProtocolRules(credentials, [{ pattern: ' GPT-* ', protocol: 'responses', extraProtocols: ['chat_completions', 'responses'] }, ...parsed!.slice(2)], 'create')
    expect(credentials[OPENCODE_GO_PROTOCOL_RULES_KEY]).toEqual([
      { pattern: 'gpt-*', protocol: 'responses', protocols: ['responses', 'chat_completions'] },
      { pattern: 'kimi-*', protocol: 'chat_completions' }
    ])
  })

  it('writes lowercase patterns on create and keeps an empty list on edit', () => {
    const created: Record<string, unknown> = {}
    applyOpenCodeGoProtocolRules(created, cloneOpenCodeGoProtocolRules(), 'create')
    expect(created[OPENCODE_GO_PROTOCOL_RULES_KEY]).toEqual(cloneOpenCodeGoProtocolRules())

    const edited: Record<string, unknown> = { api_key: 'sk' }
    applyOpenCodeGoProtocolRules(edited, [], 'edit')
    expect(edited[OPENCODE_GO_PROTOCOL_RULES_KEY]).toEqual([])
  })
})

describe('isHeaderOverrideCapable', () => {
  it('anthropic/openai only support apikey accounts', () => {
    expect(isHeaderOverrideCapable('anthropic', 'apikey')).toBe(true)
    expect(isHeaderOverrideCapable('openai', 'apikey')).toBe(true)
    expect(isHeaderOverrideCapable('anthropic', 'oauth')).toBe(false)
    expect(isHeaderOverrideCapable('openai', 'oauth')).toBe(true)
  })

  it('kimi/zhipu/deepseek only support apikey accounts', () => {
    for (const platform of ['kimi', 'zhipu', 'deepseek', 'minimax', 'opencode_go']) {
      expect(isHeaderOverrideCapable(platform, 'apikey')).toBe(true)
      expect(isHeaderOverrideCapable(platform, 'oauth')).toBe(false)
    }
  })

  it('grok supports both apikey and oauth accounts', () => {
    expect(isHeaderOverrideCapable('grok', 'apikey')).toBe(true)
    expect(isHeaderOverrideCapable('grok', 'oauth')).toBe(true)
    expect(isHeaderOverrideCapable('grok', 'bedrock')).toBe(false)
  })

  it('other platforms are not supported', () => {
    expect(isHeaderOverrideCapable('gemini', 'apikey')).toBe(false)
    expect(isHeaderOverrideCapable('antigravity', 'apikey')).toBe(false)
    expect(isHeaderOverrideCapable('', 'apikey')).toBe(false)
  })
})

describe('parseHeaderOverridesJson', () => {
  it('parses a flat object and normalizes values to trimmed strings', () => {
    expect(
      parseHeaderOverridesJson('{"User-Agent": " my-client/1.0 ", "x-num": 3, "x-flag": true}')
    ).toEqual([
      { name: 'User-Agent', value: 'my-client/1.0' },
      { name: 'x-flag', value: 'true' },
      { name: 'x-num', value: '3' }
    ])
  })

  it('drops entries with blank names', () => {
    expect(parseHeaderOverridesJson('{"  ": "v", "x-app": "cli"}')).toEqual([
      { name: 'x-app', value: 'cli' }
    ])
  })

  it('rejects invalid JSON, arrays, primitives and nested values', () => {
    expect(parseHeaderOverridesJson('not json')).toBeNull()
    expect(parseHeaderOverridesJson('[1,2]')).toBeNull()
    expect(parseHeaderOverridesJson('"str"')).toBeNull()
    expect(parseHeaderOverridesJson('null')).toBeNull()
    expect(parseHeaderOverridesJson('{"a": {"b": 1}}')).toBeNull()
    expect(parseHeaderOverridesJson('{"a": null}')).toBeNull()
  })

  it('parses an empty object to an empty row list', () => {
    expect(parseHeaderOverridesJson('{}')).toEqual([])
  })
})

describe('serializeHeaderOverrideRows', () => {
  it('serializes named rows and skips empty placeholder rows', () => {
    const text = serializeHeaderOverrideRows([
      { name: ' user-agent ', value: ' my-client/1.0 ' },
      { name: '', value: 'ignored' },
      { name: 'x-app', value: '' }
    ])
    expect(JSON.parse(text)).toEqual({ 'user-agent': 'my-client/1.0', 'x-app': '' })
  })

  it('round-trips with parseHeaderOverridesJson', () => {
    const rows = [
      { name: 'a-header', value: '1' },
      { name: 'b-header', value: '2' }
    ]
    expect(parseHeaderOverridesJson(serializeHeaderOverrideRows(rows))).toEqual(rows)
  })
})

describe('isCustomGrokBaseUrl', () => {
  it('treats only the default CLI gateway host as not customized', () => {
    expect(isCustomGrokBaseUrl('https://cli-chat-proxy.grok.com/v1')).toBe(false)
    expect(isCustomGrokBaseUrl('HTTPS://CLI-CHAT-PROXY.GROK.COM:443/')).toBe(false)
  })

  it('treats manually switched official/regional endpoints as customized (must echo back)', () => {
    expect(isCustomGrokBaseUrl('https://api.x.ai/v1')).toBe(true)
    expect(isCustomGrokBaseUrl('https://us-west-2.api.x.ai/v1')).toBe(true)
    expect(isCustomGrokBaseUrl('https://eu-west-1.api.x.ai/v1')).toBe(true)
  })

  it('treats empty, non-string and unparseable values as not customized', () => {
    expect(isCustomGrokBaseUrl('')).toBe(false)
    expect(isCustomGrokBaseUrl('   ')).toBe(false)
    expect(isCustomGrokBaseUrl(undefined)).toBe(false)
    expect(isCustomGrokBaseUrl(42)).toBe(false)
    expect(isCustomGrokBaseUrl('not a url')).toBe(false)
  })

  it('treats third-party hosts as customized', () => {
    expect(isCustomGrokBaseUrl('https://relay.example.com/v1')).toBe(true)
    expect(isCustomGrokBaseUrl('https://relay.example.com/xai/v1')).toBe(true)
    expect(isCustomGrokBaseUrl('http://relay.example.com/v1')).toBe(true)
  })
})

describe('GROK_BASE_URL_PRESETS', () => {
  it('covers the CLI gateway, official API and regional endpoints', () => {
    const urls = GROK_BASE_URL_PRESETS.map((p) => p.url)
    expect(urls).toEqual([
      'https://cli-chat-proxy.grok.com/v1',
      'https://api.x.ai/v1',
      'https://us-east-1.api.x.ai/v1',
      'https://us-west-2.api.x.ai/v1',
      'https://eu-west-1.api.x.ai/v1'
    ])
    for (const preset of GROK_BASE_URL_PRESETS) {
      // 每个预设要么有 i18n 标签键，要么有区域标识等字面标签
      expect(Boolean(preset.labelKey) || Boolean(preset.label)).toBe(true)
      if (preset.labelKey) {
        expect(['cli', 'official']).toContain(preset.labelKey)
      }
    }
    // 区域端点用区域标识作字面标签（us-east-1 这样的专有名词不做 i18n）
    expect(GROK_BASE_URL_PRESETS[2].label).toBe('us-east-1')
    expect(GROK_BASE_URL_PRESETS[3].label).toBe('us-west-2')
    expect(GROK_BASE_URL_PRESETS[4].label).toBe('eu-west-1')
  })
})

describe('validateHeaderOverrideRows', () => {
  it('accepts valid rows and empty placeholder rows', () => {
    expect(
      validateHeaderOverrideRows([
        { name: 'user-agent', value: 'my-agent/1.0' },
        { name: 'x-app', value: '' },
        { name: '', value: '' }
      ])
    ).toBeNull()
  })

  it('rejects empty name with non-empty value', () => {
    expect(validateHeaderOverrideRows([{ name: '', value: 'v' }])).toBe('invalidName')
  })

  it('rejects invalid header names', () => {
    expect(validateHeaderOverrideRows([{ name: 'bad name', value: '' }])).toBe('invalidName')
    expect(validateHeaderOverrideRows([{ name: 'bad:', value: '' }])).toBe('invalidName')
    expect(validateHeaderOverrideRows([{ name: '名称', value: '' }])).toBe('invalidName')
  })

  it('rejects blocked header names case-insensitively', () => {
    expect(validateHeaderOverrideRows([{ name: 'Authorization', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'X-Api-Key', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'host', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'Content-Length', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'Content-Type', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'Cookie', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'x-goog-api-key', value: '' }])).toBe('blockedName')
  })

  it('rejects duplicate names case-insensitively', () => {
    expect(
      validateHeaderOverrideRows([
        { name: 'User-Agent', value: 'a' },
        { name: 'user-agent', value: 'b' }
      ])
    ).toBe('duplicateName')
  })
})

describe('buildHeaderOverridesObject / splitHeaderOverridesObject', () => {
  it('lowercases names, trims values and drops empty-name rows', () => {
    expect(
      buildHeaderOverridesObject([
        { name: ' User-Agent ', value: ' my-agent ' },
        { name: 'X-App', value: '' },
        { name: '', value: 'ignored' }
      ])
    ).toEqual({ 'user-agent': 'my-agent', 'x-app': '' })
  })

  it('splits an object into sorted rows and ignores non-string values', () => {
    expect(
      splitHeaderOverridesObject({ 'x-app': 'cli', 'user-agent': 'ua', bogus: 42 })
    ).toEqual([
      { name: 'user-agent', value: 'ua' },
      { name: 'x-app', value: 'cli' }
    ])
    expect(splitHeaderOverridesObject(null)).toEqual([])
    expect(splitHeaderOverridesObject(['a'])).toEqual([])
    expect(splitHeaderOverridesObject('str')).toEqual([])
  })

  it('roundtrips through build and split', () => {
    const rows = [
      { name: 'user-agent', value: 'ua' },
      { name: 'x-app', value: 'cli' }
    ]
    expect(splitHeaderOverridesObject(buildHeaderOverridesObject(rows))).toEqual(rows)
  })
})

describe('clearHeaderOverride / applyHeaderOverride', () => {
  it('clears existing header override fields', () => {
    const creds: Record<string, unknown> = {
      api_key: 'sk',
      [HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY]: true,
      [HEADER_OVERRIDES_CREDENTIAL_KEY]: { 'user-agent': 'ua' }
    }
    clearHeaderOverride(creds)
    expect(HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY in creds).toBe(false)
    expect(HEADER_OVERRIDES_CREDENTIAL_KEY in creds).toBe(false)
    expect(creds.api_key).toBe('sk')
  })

  it('create + enabled: writes enabled flag and overrides object', () => {
    const creds: Record<string, unknown> = { api_key: 'sk' }
    applyHeaderOverride(creds, true, [{ name: 'User-Agent', value: 'ua' }], 'create')
    expect(creds[HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY]).toBe(true)
    expect(creds[HEADER_OVERRIDES_CREDENTIAL_KEY]).toEqual({ 'user-agent': 'ua' })
  })

  it('create + disabled: does not add fields', () => {
    const creds: Record<string, unknown> = { api_key: 'sk' }
    applyHeaderOverride(creds, false, [{ name: 'user-agent', value: 'ua' }], 'create')
    expect(HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY in creds).toBe(false)
    expect(HEADER_OVERRIDES_CREDENTIAL_KEY in creds).toBe(false)
  })

  it('edit + disabled: deletes existing fields', () => {
    const creds: Record<string, unknown> = {
      api_key: 'sk',
      [HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY]: true,
      [HEADER_OVERRIDES_CREDENTIAL_KEY]: { 'user-agent': 'ua' }
    }
    applyHeaderOverride(creds, false, [], 'edit')
    expect(HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY in creds).toBe(false)
    expect(HEADER_OVERRIDES_CREDENTIAL_KEY in creds).toBe(false)
    expect(creds.api_key).toBe('sk')
  })

  it('edit + enabled: replaces overrides object wholesale', () => {
    const creds: Record<string, unknown> = {
      [HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY]: true,
      [HEADER_OVERRIDES_CREDENTIAL_KEY]: { 'x-old': 'old' }
    }
    applyHeaderOverride(creds, true, [{ name: 'x-new', value: 'new' }], 'edit')
    expect(creds[HEADER_OVERRIDES_CREDENTIAL_KEY]).toEqual({ 'x-new': 'new' })
  })
})

describe('validateHeaderOverrideRows value/entry limits', () => {
  it('rejects websocket handshake headers', () => {
    expect(validateHeaderOverrideRows([{ name: 'Sec-WebSocket-Key', value: '' }])).toBe(
      'blockedName'
    )
  })

  it('rejects control characters in values', () => {
    expect(validateHeaderOverrideRows([{ name: 'x-app', value: 'a\x0bb' }])).toBe('invalidValue')
  })

  it('rejects oversized values', () => {
    expect(validateHeaderOverrideRows([{ name: 'x-app', value: 'a'.repeat(8193) }])).toBe(
      'invalidValue'
    )
  })

  it('measures value length in UTF-8 bytes to match backend', () => {
    // 3000 个 CJK 字符 = 3000 UTF-16 code units，但 9000 UTF-8 字节 > 8192
    expect(validateHeaderOverrideRows([{ name: 'x-app', value: '测'.repeat(3000) }])).toBe(
      'invalidValue'
    )
    expect(validateHeaderOverrideRows([{ name: 'x-app', value: '测'.repeat(2000) }])).toBeNull()
  })

  it('rejects too many entries', () => {
    const rows = Array.from({ length: 65 }, (_, i) => ({ name: `x-h-${i}`, value: 'v' }))
    expect(validateHeaderOverrideRows(rows)).toBe('tooManyEntries')
  })
})

describe('validateHeaderOverrideRows session isolation headers', () => {
  it('rejects per-request session headers', () => {
    expect(validateHeaderOverrideRows([{ name: 'session_id', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'Conversation_ID', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'x-codex-turn-state', value: '' }])).toBe('blockedName')
    expect(validateHeaderOverrideRows([{ name: 'X-Claude-Code-Session-Id', value: '' }])).toBe(
      'blockedName'
    )
    expect(validateHeaderOverrideRows([{ name: 'x-client-request-id', value: '' }])).toBe(
      'blockedName'
    )
  })

  it('allows tab inside value', () => {
    expect(validateHeaderOverrideRows([{ name: 'x-app', value: 'a\tb' }])).toBeNull()
  })

  it('rejects oversized names', () => {
    expect(validateHeaderOverrideRows([{ name: 'x'.repeat(201), value: 'v' }])).toBe('invalidName')
  })
})

describe('plan_type helpers', () => {
  describe('planTypeDisplayLabel', () => {
    it('maps all canonical and alias values to friendly labels', () => {
      expect(planTypeDisplayLabel('free')).toBe('Free')
      expect(planTypeDisplayLabel('k12')).toBe('K12')
      expect(planTypeDisplayLabel('team')).toBe('Team')
      expect(planTypeDisplayLabel('self_serve_business_prolite')).toBe('Team ProLite')
      expect(planTypeDisplayLabel('self_serve_business_pro')).toBe('Team Pro')
      expect(planTypeDisplayLabel('plus')).toBe('Plus')
      expect(planTypeDisplayLabel('pro')).toBe('Pro')
      expect(planTypeDisplayLabel('chatgptpro')).toBe('Pro')
      expect(planTypeDisplayLabel('prolite')).toBe('ProLite')
      expect(planTypeDisplayLabel('chatgptprolite')).toBe('ProLite')
    })
    it('normalizes case, separators and surrounding blanks', () => {
      expect(planTypeDisplayLabel('CHATGPTPRO')).toBe('Pro')
      expect(planTypeDisplayLabel('PROLITE')).toBe('ProLite')
      expect(planTypeDisplayLabel('  Pro Lite  ')).toBe('ProLite')
      expect(planTypeDisplayLabel('self-serve-business-pro-lite')).toBe('Team ProLite')
    })
    it('returns unknown values verbatim', () => {
      expect(planTypeDisplayLabel('self_serve_business')).toBe('self_serve_business')
    })
  })

  describe('readPlanType', () => {
    it('reads a string plan_type', () => {
      expect(readPlanType({ plan_type: 'plus' })).toBe('plus')
    })
    it('treats non-string / missing values as empty', () => {
      expect(readPlanType({ plan_type: 42 })).toBe('')
      expect(readPlanType({ plan_type: true })).toBe('')
      expect(readPlanType({})).toBe('')
      expect(readPlanType(undefined)).toBe('')
      expect(readPlanType(null)).toBe('')
    })
  })

  describe('buildPlanTypeOptions', () => {
    it('includes all current SKUs with their status labels', () => {
      const opts = buildPlanTypeOptions('', 'Clear')
      expect(opts[0]).toEqual({ value: '', label: 'Clear' })
      expect(opts).toContainEqual({ value: 'prolite', label: 'ProLite' })
      expect(opts).toContainEqual({ value: 'pro', label: 'Pro' })
      expect(opts).toContainEqual({ value: 'promax', label: 'ProMax' })
      expect(opts).toContainEqual({ value: 'edu_plus', label: 'Edu Plus' })
      expect(opts).toContainEqual({ value: 'edu_pro', label: 'Edu Pro' })
      expect(opts).toContainEqual({ value: 'enterprise_cbp_automation', label: 'Enterprise (Automation)' })
    })
    it.each(['promax', 'PROMAX', 'pro_max', ' pro-max '])('preserves the ProMax SKU %s through display and save', (raw) => {
      const value = raw.trim()
      const options = buildPlanTypeOptions(raw, 'Clear')
      expect(planTypeDisplayLabel(raw)).toBe('ProMax')
      expect(options.filter(option => option.label === 'ProMax')).toEqual([{ value, label: 'ProMax' }])
      expect(applyPlanType({ access_token: 'at' }, raw)).toEqual({ access_token: 'at', plan_type: value })
      expect(readPlanType({ plan_type: value })).toBe(value)
    })
    it.each([
      'self_serve_business_usage_based',
      'selfservebusinessusagebased',
      ' SELF-SERVE-BUSINESS-USAGE-BASED ',
      'Self Serve Business Usage Based'
    ])('preserves the Team Credit SKU %s with one normalized option', (raw) => {
      const key = 'selfservebusinessusagebased'
      const value = raw.trim()
      expect(normalizePlanType(raw)).toBe(key)
      expect(openAIPlanTypeKey(raw)).toBe(key)
      expect(planTypeDisplayLabel(raw)).toBe('Team Credit')
      expect(openAIPlanTypeLabel(raw, 'analytics')).toBe('Business')
      expect(openAIPlanTypes.filter(sku => openAIPlanTypeKey(sku) === key)).toHaveLength(1)
      expect(buildPlanTypeOptions(raw, 'Clear').filter(option => openAIPlanTypeKey(option.value) === key))
        .toEqual([{ value, label: 'Team Credit' }])
      expect(applyPlanType({ access_token: 'at' }, raw)).toEqual({ access_token: 'at', plan_type: value })
      expect(readPlanType({ plan_type: value })).toBe(value)
    })
    it('preserves aliases without duplicating the same SKU', () => {
      for (const [alias, canonical] of [['chatgpt_pro', 'pro'], ['pro_lite', 'prolite'], ['selfservebusinessprolite', 'self_serve_business_prolite']]) {
        const opts = buildPlanTypeOptions(alias, 'Clear')
        expect(opts.filter(option => option.value === alias)).toHaveLength(1)
        expect(opts.some(option => option.value === canonical)).toBe(false)
      }
    })
    it('keeps distinct SKUs that share the Enterprise label', () => {
      const opts = buildPlanTypeOptions('ent26', 'Clear')
      expect(opts.filter(option => option.label === 'Enterprise').map(option => option.value)).toEqual([
        'business', 'enterprise', 'ent26', 'enterprise_cbp_usage_based'
      ])
      for (const value of ['business', 'enterprise', 'ent26', 'enterprise_cbp_usage_based']) {
        expect(applyPlanType({}, value)).toEqual({ plan_type: value })
      }
    })
    it('keeps unknown values and exact presets without duplicates', () => {
      expect(buildPlanTypeOptions('future_sku', 'Clear').at(-1)).toEqual({ value: 'future_sku', label: 'future_sku' })
      for (const value of ['promax', 'team', 'ent26', 'edu_plus']) {
        expect(buildPlanTypeOptions(value, 'Clear').filter(option => option.value === value)).toHaveLength(1)
      }
    })

    const clear = 'Clear'
    it('returns clear plus upstream and local presets in strict display order', () => {
      expect(buildPlanTypeOptions('', clear)).toEqual([
        { value: '', label: clear },
        { value: 'free', label: 'Free' },
        { value: 'go', label: 'Go' },
        { value: 'plus', label: 'Plus' },
        { value: 'prolite', label: 'ProLite' },
        { value: 'pro', label: 'Pro' },
        { value: 'promax', label: 'ProMax' },
        { value: 'team', label: 'Team' },
        { value: 'self_serve_business_usage_based', label: 'Team Credit' },
        { value: 'self_serve_business_prolite', label: 'Team ProLite' },
        { value: 'business', label: 'Enterprise' },
        { value: 'enterprise', label: 'Enterprise' },
        { value: 'ent26', label: 'Enterprise' },
        { value: 'enterprise_cbp_usage_based', label: 'Enterprise' },
        { value: 'enterprise_cbp_automation', label: 'Enterprise (Automation)' },
        { value: 'edu', label: 'Edu' },
        { value: 'edu_plus', label: 'Edu Plus' },
        { value: 'edu_pro', label: 'Edu Pro' },
        { value: 'unknown', label: 'Unknown' },
        { value: 'k12', label: 'K12' },
        { value: 'self_serve_business_pro', label: 'Team Pro' }
      ])
    })
    it('keeps chatgptpro under a single friendly Pro option without rewriting the raw value', () => {
      const opts = buildPlanTypeOptions('chatgptpro', clear)
      const pros = opts.filter(o => o.label === 'Pro')
      expect(pros).toHaveLength(1)
      expect(pros[0].value).toBe('chatgptpro')
      expect(opts.map(o => o.value)).toEqual([
        '',
        ...openAIPlanTypes.map(value => value === 'pro' ? 'chatgptpro' : value)
      ])
    })
    it('keeps chatgptprolite under a single friendly ProLite option without rewriting the raw value', () => {
      const opts = buildPlanTypeOptions('chatgptprolite', clear)
      const proLite = opts.filter(o => o.label === 'ProLite')
      expect(proLite).toHaveLength(1)
      expect(proLite[0].value).toBe('chatgptprolite')
      expect(opts.map(o => o.value)).toEqual([
        '',
        ...openAIPlanTypes.map(value => value === 'prolite' ? 'chatgptprolite' : value)
      ])
    })
    it.each([
      [' self_serve_business_prolite ', 'Team ProLite'],
      ['self_serve_business_pro', 'Team Pro']
    ])('keeps the raw business plan value %s under its independent label', (raw, label) => {
      const trimmed = raw.trim()
      const opts = buildPlanTypeOptions(raw, clear)
      const businessOption = opts.find(o => o.label === label)

      expect(businessOption).toEqual({ value: trimmed, label })
      expect(opts.filter(o => o.label === label)).toHaveLength(1)
      expect(opts.some(o => o.value === (label === 'Team ProLite' ? 'prolite' : 'pro'))).toBe(true)
    })
    it('appends a fully custom value with a raw label', () => {
      const opts = buildPlanTypeOptions('weird_x', clear)
      expect(opts.at(-1)).toEqual({ value: 'weird_x', label: 'weird_x' })
    })
    it('does not duplicate an exact preset value', () => {
      const opts = buildPlanTypeOptions('team', clear)
      expect(opts.filter(o => o.value === 'team')).toHaveLength(1)
      expect(opts.map(o => o.value)).toEqual([
        '',
        ...openAIPlanTypes
      ])
    })
  })

  describe('preset compatibility', () => {
    const clear = 'Clear'
    it('does not duplicate a preset value that is the current one', () => {
      for (const preset of ['pro', 'prolite', 'self_serve_business_prolite']) {
        const opts = buildPlanTypeOptions(preset, clear)
        expect(opts.filter(o => o.value === preset)).toHaveLength(1)
      }
    })
    it('keeps a separator-free variant of a preset as its own value', () => {
      const opts = buildPlanTypeOptions('selfservebusinessprolite', clear)
      expect(opts.find(o => o.value === 'selfservebusinessprolite')).toEqual({
        value: 'selfservebusinessprolite',
        label: 'Team ProLite'
      })
    })
  })

  describe('applyPlanType', () => {
    it('sets plan_type and preserves all other credential keys', () => {
      const creds = {
        chatgpt_account_id: 'acc',
        email: 'a@b.c',
        subscription_expires_at: '2026-01-01',
        model_mapping: { x: 'y' }
      }
      const out = applyPlanType({ ...creds }, 'plus')
      expect(out).toEqual({ ...creds, plan_type: 'plus' })
    })
    it('trims the value', () => {
      expect(applyPlanType({}, '  pro  ')).toEqual({ plan_type: 'pro' })
    })
    it.each(['self_serve_business_prolite', 'self_serve_business_pro'])(
      'saves the independent business plan value %s without rewriting it',
      (planType) => {
        expect(applyPlanType({ access_token: 'at' }, ` ${planType} `)).toEqual({
          access_token: 'at',
          plan_type: planType
        })
      }
    )
    it('deletes the key when cleared (empty), keeping other keys', () => {
      const out = applyPlanType({ plan_type: 'pro', email: 'a@b.c' }, '')
      expect(out).toEqual({ email: 'a@b.c' })
      expect('plan_type' in out).toBe(false)
    })
  })
})

describe('Codex subscription analytics labels', () => {
  it.each([
    ['prolite', 'ProLite'], ['pro', 'Pro'], ['team', 'Business'],
    ['business', 'Business'], ['self_serve_business_prolite', 'Business'],
    ['enterprise_cbp_automation', 'Enterprise'], ['ent26', 'Enterprise'],
    ['edu', 'Education'], ['edu_plus', 'Education'], ['edu_pro', 'Education'],
    ['unknown', 'Account'], ['promax', 'ProMax']
  ])('groups %s without changing its status label', (sku, label) => {
    expect(openAIPlanTypeLabel(sku, 'analytics')).toBe(label)
  })
})

describe('header override variables', () => {
  it('builds the placeholder token in code', () => {
    expect(headerOverrideVariableToken('user_id')).toBe('{{user_id}}')
  })

  it('parses known variables mixed with literals', () => {
    expect(parseHeaderOverrideTemplate('u={{ user_id }};k={{api_key_id}}')).toEqual([
      { kind: 'literal', text: 'u=' },
      { kind: 'variable', name: 'user_id' },
      { kind: 'literal', text: ';k=' },
      { kind: 'variable', name: 'api_key_id' }
    ])
    expect(parseHeaderOverrideTemplate('{"team":"a"}')).toEqual([
      { kind: 'literal', text: '{"team":"a"}' }
    ])
  })

  it('rejects unknown, mistyped and malformed placeholders like the backend', () => {
    for (const value of [
      '{{user_email}}',
      '{{userid}}',
      '{{}}',
      'id-{{user_id',
      '{{USER_ID}}',
      '{{ {{user_id}} }}',
      '{{{user_id}}}'
    ]) {
      expect(parseHeaderOverrideTemplate(value), value).toBeNull()
    }
  })

  it('reports per-row errors', () => {
    expect(
      getHeaderOverrideRowErrors([
        { name: 'x-user', value: '{{user_id}}' },
        { name: 'x-bad', value: '{{nope}}' },
        { name: 'X-USER', value: 'dup' },
        { name: 'authorization', value: 'x' },
        { name: '', value: '' },
        { name: '', value: 'orphan' }
      ])
    ).toEqual([null, 'invalidVariable', 'duplicateName', 'blockedName', null, 'invalidName'])
  })

  it('rejects variables on accounts that cannot report identity', () => {
    const rows = [
      { name: 'x-relay', value: 'fixed' },
      { name: 'x-user', value: '{{user_id}}' }
    ]
    expect(validateHeaderOverrideRows(rows)).toBeNull()
    expect(validateHeaderOverrideRows(rows, { allowVariables: true })).toBeNull()
    expect(validateHeaderOverrideRows(rows, { allowVariables: false })).toBe('variableNotAllowed')
    expect(validateHeaderOverrideRows([{ name: 'x-user', value: '{{nope}}' }])).toBe('invalidVariable')
  })
})
