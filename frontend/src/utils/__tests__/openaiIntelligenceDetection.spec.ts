import { describe, expect, it } from 'vitest'
import { defaultIntelligenceDetection, intelligenceExpectedFingerprint, intelligenceInputModel, intelligenceModelOptions, intelligenceDetectionPayload, normalizeIntelligenceDetection, validateIntelligenceDetection, intelligenceAccountMode, intelligenceAccountPayload, intelligenceAccountEffective, isIntelligenceEligible, validateIntelligenceAccount, type IntelligenceAccountRule } from '../openaiIntelligenceDetection'

const valid = () => ({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'alias', mode: 'observe' as const }] })
describe('fingerprint settings', () => {
  it('clones condition rules and saves only the condition contract', () => {
    const rule = { error_code: 429, keywords: [' Rate limit exceeded '], scope: 'model' as const, duration_minutes: 30, window_minutes: 5, threshold: 10, on_trigger: 'pause' as const, description: ' rule ', server_only: true }
    const config = normalizeIntelligenceDetection({ ...valid(), trigger_mode: 'condition', condition_rules: [rule] })
    expect(config.condition_rules![0]).not.toBe(rule)
    expect(config.condition_rules![0]!.keywords).not.toBe(rule.keywords)
    expect(intelligenceDetectionPayload(config)).toMatchObject({ trigger_mode: 'condition', condition_rules: [{ error_code: 429, keywords: ['Rate limit exceeded'], scope: 'model', duration_minutes: 30, window_minutes: 5, threshold: 10, on_trigger: 'pause', description: 'rule' }] })
    expect(intelligenceDetectionPayload(config).condition_rules![0]).not.toHaveProperty('server_only')
    expect(validateIntelligenceDetection(config)).toBeNull()
    expect(validateIntelligenceDetection({ ...config, condition_rules: [] })).toBe('invalidConditions')
    expect(validateIntelligenceDetection({ ...config, trigger_mode: 'interval', condition_rules: [] })).toBeNull()
  })

  it('roundtrips linked IDs and exact ordered names while requiring a source rule only for the first model', () => {
    const linked = { id: 'stable-group', request_models: [' alias ', 'custom/B-high', 'alias', ''], blocked_request_models: [' custom/B-high ', 'target', 'target'] }
    const source = { ...valid(), linked_model_rules: [linked] }
    const expected = [{ id: 'stable-group', request_models: ['alias', 'custom/B-high'], blocked_request_models: ['alias', 'custom/B-high'] }]
    const loaded = normalizeIntelligenceDetection(source)
    expect(loaded.linked_model_rules).toEqual(expected)
    expect(intelligenceDetectionPayload(loaded).linked_model_rules).toEqual(expected)
    expect(loaded.linked_model_rules![0]!.request_models).not.toBe(linked.request_models)
    expect(validateIntelligenceDetection(loaded, ['alias'])).toBeNull()
    expect(validateIntelligenceDetection({ ...loaded, linked_model_rules: [{ ...expected[0]!, request_models: ['custom/B-high', 'alias'] }] })).toBe('invalidLinkedSource')
    expect(validateIntelligenceDetection({ ...loaded, linked_model_rules: [...expected, { id: 'another', request_models: ['alias'], blocked_request_models: ['target'] }] })).toBe('duplicateLinkedRequest')
    expect(normalizeIntelligenceDetection({ ...valid(), linked_model_rules: undefined }).linked_model_rules).toEqual([])
  })
  it.each([undefined, null, [], ['legacy-only'], ['x'.repeat(257)]].map(legacy => ({ legacy })))('mirrors linked members through load and save regardless of the legacy blocked list: $legacy', ({ legacy }) => {
    const members = [' alias ', 'custom/B-high', 'alias']
    const source = { ...valid(), linked_model_rules: [{ id: ' group ', request_models: members, blocked_request_models: legacy as string[] }] }
    const expected = [{ id: 'group', request_models: ['alias', 'custom/B-high'], blocked_request_models: ['alias', 'custom/B-high'] }]
    const loaded = normalizeIntelligenceDetection(source)
    const payload = intelligenceDetectionPayload(source)
    expect(loaded.linked_model_rules).toEqual(expected)
    expect(payload.linked_model_rules).toEqual(expected)
    expect(validateIntelligenceDetection(source)).toBeNull()
    expect(normalizeIntelligenceDetection(JSON.parse(JSON.stringify(payload))).linked_model_rules).toEqual(expected)
    for (const config of [loaded, payload]) {
      const rule = config.linked_model_rules![0]!
      expect(rule.request_models).not.toBe(members)
      expect(rule.blocked_request_models).not.toBe(rule.request_models)
      expect(rule.blocked_request_models).not.toBe(legacy)
    }
    expect(source.linked_model_rules[0]!.request_models).toBe(members)
    expect(source.linked_model_rules[0]!.blocked_request_models).toBe(legacy)
  })
  it('validates linked member limits and unique group IDs independently of the compatibility field', () => {
    const group = (request_models = ['alias'], id = 'group') => ({ id, request_models, blocked_request_models: [] })
    const config = (rules = [group()]) => ({ ...valid(), linked_model_rules: rules })
    expect(validateIntelligenceDetection(config())).toBeNull()
    expect(validateIntelligenceDetection(config([group([])]))).toBe('invalidLinkedModels')
    expect(validateIntelligenceDetection(config([group(['alias', '中'.repeat(86)])]))).toBe('invalidLinkedRules')
    const members = ['alias', ...Array.from({ length: 19 }, (_, index) => `member-${index}`)]
    expect(validateIntelligenceDetection(config([group(members)]))).toBeNull()
    expect(validateIntelligenceDetection(config([group([...members, 'extra'])]))).toBe('invalidLinkedRules')
    expect(validateIntelligenceDetection(config([group(['alias'], '')]))).toBe('invalidLinkedRules')
    expect(validateIntelligenceDetection(config([group(['alias'], 'g'.repeat(129))]))).toBe('invalidLinkedRules')
    expect(validateIntelligenceDetection(config([group(), group(['other'])]))).toBe('invalidLinkedRules')
    expect(validateIntelligenceDetection(config(Array.from({ length: 21 }, (_, index) => group(['alias'], `group-${index}`))))).toBe('invalidLinkedRules')
  })
  it('defaults both participation and automatic updates off', () => {
    expect(defaultIntelligenceDetection()).toEqual({ engine: 'lm-detector', enabled: false, global_default_enabled: false, bank_auto_update_enabled: false, parallel_requests: false, loose_mode: false, match_pass_rate: 60, mismatch_pass_rate: 95, request_error_retry_count: 1, auto_max_accounts: 4, auto_max_tasks_per_account: 2, interval_minutes: 20, trigger_mode: 'interval', condition_rules: [], history_count: 5, rules: [], model_mappings: [], degraded_model_rules: [], linked_model_rules: [], linked_model_rules_oauth_only: true })
  })
  it('defaults linked rules to OAuth accounts and preserves an explicit false through payloads and reloads', () => {
    expect(defaultIntelligenceDetection().linked_model_rules_oauth_only).toBe(true)
    for (const value of [undefined, true, false]) {
      const source = { ...valid(), linked_model_rules_oauth_only: value, server_only: true }
      const expected = value === undefined ? true : value
      expect(normalizeIntelligenceDetection(source).linked_model_rules_oauth_only).toBe(expected)
      const payload = intelligenceDetectionPayload(source)
      expect(payload.linked_model_rules_oauth_only).toBe(expected)
      expect(payload).not.toHaveProperty('server_only')
      expect(normalizeIntelligenceDetection(JSON.parse(JSON.stringify(payload))).linked_model_rules_oauth_only).toBe(expected)
      expect(validateIntelligenceDetection(source)).toBeNull()
      expect(source.linked_model_rules_oauth_only).toBe(value)
    }
    for (const value of [null, '', 'false', 0, 1]) {
      const source = { ...valid(), linked_model_rules_oauth_only: value as unknown as boolean }
      expect(validateIntelligenceDetection(source)).toBe('invalidLinkedOAuthOnly')
      expect(normalizeIntelligenceDetection(source).linked_model_rules_oauth_only).toBe(value)
      expect(intelligenceDetectionPayload(source).linked_model_rules_oauth_only).toBe(value)
    }
  })
  it('defaults missing sampling fields and preserves explicit zeroes and decimal percentages on roundtrip', () => {
    for (const [source, expected] of [
      [{ match_pass_rate: undefined, mismatch_pass_rate: undefined, request_error_retry_count: undefined }, { match_pass_rate: 60, mismatch_pass_rate: 95, request_error_retry_count: 1 }],
      [{ match_pass_rate: 0, mismatch_pass_rate: 0, request_error_retry_count: 0 }, { match_pass_rate: 0, mismatch_pass_rate: 0, request_error_retry_count: 0 }],
      [{ match_pass_rate: 62.125, mismatch_pass_rate: 98.75, request_error_retry_count: 2 }, { match_pass_rate: 62.125, mismatch_pass_rate: 98.75, request_error_retry_count: 2 }],
    ] as const) {
      const config = { ...valid(), ...source, server_only: true }
      const normalized = normalizeIntelligenceDetection(config)
      const payload = intelligenceDetectionPayload(config)
      expect(normalized).toMatchObject(expected)
      expect(payload).toMatchObject(expected)
      expect(payload).not.toHaveProperty('server_only')
      expect(normalized).not.toHaveProperty('server_only')
      expect(validateIntelligenceDetection(config)).toBeNull()
      expect(normalizeIntelligenceDetection(JSON.parse(JSON.stringify(payload)))).toMatchObject(expected)
      expect(config.match_pass_rate).toBe(source.match_pass_rate)
    }
  })
  it.each([
    ['match_pass_rate', 'invalidMatchPassRate'],
    ['mismatch_pass_rate', 'invalidMismatchPassRate'],
  ] as const)('requires a finite percentage in %s while retaining invalid drafts', (key, message) => {
    for (const value of [null, '', '60', -1, 100.01, NaN, Infinity, -Infinity]) {
      const config = { ...valid(), [key]: value as number }
      expect(validateIntelligenceDetection(config)).toBe(message)
      expect(normalizeIntelligenceDetection(config)[key]).toBe(value)
      expect(intelligenceDetectionPayload(config)[key]).toBe(value)
    }
    for (const value of [0, 1.25, 100]) expect(validateIntelligenceDetection({ ...valid(), [key]: value })).toBeNull()
  })
  it('requires integer retry counts with a safe total request budget', () => {
    const max = Math.floor(Number.MAX_SAFE_INTEGER / 3) - 1
    for (const value of [null, '', '1', -1, 0.5, NaN, Infinity, max + 1, Number.MAX_SAFE_INTEGER]) {
      const config = { ...valid(), request_error_retry_count: value as number }
      expect(validateIntelligenceDetection(config)).toBe('invalidRequestErrorRetryCount')
      expect(normalizeIntelligenceDetection(config).request_error_retry_count).toBe(value)
      expect(intelligenceDetectionPayload(config).request_error_retry_count).toBe(value)
    }
    for (const value of [0, 1, 2, max]) {
      expect(validateIntelligenceDetection({ ...valid(), request_error_retry_count: value })).toBeNull()
      expect(Number.isSafeInteger(3 * (1 + value))).toBe(true)
    }
  })
  it.each([undefined, 0])('loads legacy automatic limits %s as four accounts and two model tasks', value => {
    const source = { ...valid(), auto_max_accounts: value, auto_max_tasks_per_account: value }
    const normalized = normalizeIntelligenceDetection(source)
    expect(normalized).toMatchObject({ auto_max_accounts: 4, auto_max_tasks_per_account: 2 })
    expect(validateIntelligenceDetection(normalized)).toBeNull()
    expect(intelligenceDetectionPayload(normalized)).toMatchObject({ auto_max_accounts: 4, auto_max_tasks_per_account: 2 })
    expect(source.auto_max_accounts).toBe(value)
    expect(source.auto_max_tasks_per_account).toBe(value)
  })
  it.each([
    ['auto_max_accounts', 64, 'invalidAutoMaxAccounts'],
    ['auto_max_tasks_per_account', 20, 'invalidAutoMaxTasksPerAccount'],
  ] as const)('validates %s without replacing edited drafts in the payload', (key, max, message) => {
    for (const value of [undefined, null, '', '2', 0, -1, 1.5, max + 1, NaN, Infinity]) {
      const config = { ...valid(), [key]: value as number }
      expect(validateIntelligenceDetection(config)).toBe(message)
      expect(intelligenceDetectionPayload(config)[key]).toBe(value)
    }
    for (const value of [1, max]) {
      const config = { ...valid(), [key]: value }
      expect(validateIntelligenceDetection(config)).toBeNull()
      expect(intelligenceDetectionPayload(normalizeIntelligenceDetection(config))[key]).toBe(value)
    }
    for (const value of [-1, 1.5, max + 1]) expect(normalizeIntelligenceDetection({ ...valid(), [key]: value })[key]).toBe(value)
  })
  it('preserves both independently configured automatic limits on roundtrip', () => {
    const config = { ...valid(), auto_max_accounts: 7, auto_max_tasks_per_account: 3 }
    expect(intelligenceDetectionPayload(normalizeIntelligenceDetection(config))).toEqual(config)
  })
  it('defaults to an isolated empty degradation rule list', () => {
    const source = { ...valid(), degraded_model_rules: undefined }
    expect(normalizeIntelligenceDetection(source).degraded_model_rules).toEqual([])
    expect(intelligenceDetectionPayload(source).degraded_model_rules).toEqual([])
    const defaults = defaultIntelligenceDetection()
    defaults.degraded_model_rules!.push({ request_models: ['custom'], target_models: [] })
    expect(defaultIntelligenceDetection().degraded_model_rules).toEqual([])
    expect(validateIntelligenceDetection(valid())).toBeNull()
  })
  it('roundtrips multiple request and exact target tags, retaining empty targets and deep copies', () => {
    const source = [
      { request_models: [' GPT-6.1-Sol-high ', 'gpt-6.1-sol', ' custom/Request-ID '], target_models: [' GPT-5.6-Luna-high ', 'custom/Exact-ID', 'GPT-5.6-Luna-high', 'gpt-5.6-luna-high', ' '], server_only: true },
      { request_models: ['models/Gemini-4-Hydrogen-xhigh', 'another-model'], target_models: [] },
    ]
    const config = { ...valid(), degraded_model_rules: source, server_only: true }
    const expected = [
      { request_models: ['gpt-6.1-sol', 'custom/Request-ID'], target_models: ['GPT-5.6-Luna-high', 'custom/Exact-ID', 'gpt-5.6-luna-high'] },
      { request_models: ['gemini-4-hydrogen', 'another-model'], target_models: [] },
    ]
    const normalized = normalizeIntelligenceDetection(config)
    const payload = intelligenceDetectionPayload(config)
    expect(normalized.degraded_model_rules).toEqual(expected)
    expect(payload.degraded_model_rules).toEqual(expected)
    expect(payload).not.toHaveProperty('server_only')
    expect(normalized).not.toHaveProperty('server_only')
    for (const copy of [normalized, payload]) {
      expect(copy.degraded_model_rules).not.toBe(source)
      for (let index = 0; index < source.length; index++) {
        expect(copy.degraded_model_rules![index]).not.toBe(source[index])
        expect(copy.degraded_model_rules![index]!.request_models).not.toBe(source[index]!.request_models)
        expect(copy.degraded_model_rules![index]!.target_models).not.toBe(source[index]!.target_models)
      }
    }
    normalized.degraded_model_rules![0]!.request_models.push('new-request')
    normalized.degraded_model_rules![1]!.target_models.push('new-target')
    expect(payload.degraded_model_rules).toEqual(expected)
    expect(source[0]!.request_models[0]).toBe(' GPT-6.1-Sol-high ')
    expect(source[1]!.target_models).toEqual([])
    expect(normalizeIntelligenceDetection(payload).degraded_model_rules).toEqual(expected)
    expect(validateIntelligenceDetection(config, ['unrelated-bank-model'])).toBeNull()
  })
  it('requires request models and rejects normalized duplicates across rows', () => {
    for (const request_models of [[], [' ']]) expect(validateIntelligenceDetection({ ...valid(), degraded_model_rules: [{ request_models, target_models: [] }] })).toBe('invalidDegradedRequest')
    expect(validateIntelligenceDetection({ ...valid(), degraded_model_rules: [
      { request_models: ['GPT-6.1-Sol-high'], target_models: [] },
      { request_models: ['gpt-6.1-sol'], target_models: ['custom-target'] },
    ] })).toBe('duplicateDegradedRequest')
    expect(validateIntelligenceDetection({ ...valid(), degraded_model_rules: [{ request_models: ['GPT-6.1-Sol-high', 'gpt-6.1-sol'], target_models: [] }] })).toBeNull()
  })
  it('validates row and per-side tag limits after deduplication without truncating UTF-8 IDs', () => {
    const rows = Array.from({ length: 20 }, (_, index) => ({ request_models: [`request-${index}`], target_models: [] }))
    expect(validateIntelligenceDetection({ ...valid(), degraded_model_rules: rows })).toBeNull()
    expect(validateIntelligenceDetection({ ...valid(), degraded_model_rules: [...rows, { request_models: ['extra'], target_models: [] }] })).toBe('invalidDegradedRules')
    for (const side of ['request_models', 'target_models'] as const) {
      const check = (models: string[]) => validateIntelligenceDetection({ ...valid(), degraded_model_rules: [{ request_models: ['request'], target_models: [], [side]: models }] })
      expect(check(Array.from({ length: 21 }, (_, index) => `model-${index}`))).toBe('invalidDegradedRules')
      expect(check(Array(21).fill('same'))).toBeNull()
      expect(check(['a'.repeat(256), '测'.repeat(85)])).toBeNull()
      expect(check(['测'.repeat(86)])).toBe('invalidDegradedRules')
      expect(check(['a'.repeat(257)])).toBe('invalidDegradedRules')
    }
  })
  it('reads legacy settings but only saves fingerprint fields', () => {
    const config = normalizeIntelligenceDetection({ ...valid(), rules: [{ model: 'alias', expected_model_id: 'custom-candidate', question: 'legacy', expected_answer: 'answer', attachments: [] }] })
    expect(config.rules[0].question).toBe('legacy')
    const payload = intelligenceDetectionPayload(config)
    expect(config.rules[0].expected_model_id).toBe('custom-candidate')
    expect(payload.rules[0]).toEqual({ model: 'alias', mode: 'enable' })
    expect(validateIntelligenceDetection(config)).toBeNull()
  })
  it.each(['observe', 'enable', 'disabled'] as const)('roundtrips mode %s and defaults', mode => {
    const config = { ...valid(), global_default_enabled: true, bank_auto_update_enabled: true, rules: [{ ...valid().rules[0], mode }] }
    expect(intelligenceDetectionPayload(normalizeIntelligenceDetection(config))).toEqual(config)
  })
  it('validates structural limits independently of retired question fields', () => {
    expect(validateIntelligenceDetection({ ...valid(), interval_minutes: 0 })).toBe('invalidInterval')
    expect(validateIntelligenceDetection({ ...valid(), history_count: 11 })).toBe('invalidHistory')
    expect(validateIntelligenceDetection({ ...valid(), rules: [] })).toBe('invalidRules')
    expect(validateIntelligenceDetection({ ...valid(), rules: [valid().rules[0], valid().rules[0]] })).toBe('invalidModel')
    expect(validateIntelligenceDetection({ ...valid(), rules: [{ ...valid().rules[0], mode: 'unknown' as 'observe' }] })).toBe('invalidMode')
  })
})
describe('account fingerprint policy', () => {
  it('defaults missing to inherit and treats unknown mode conservatively', () => {
    expect(intelligenceAccountMode()).toBe('inherit')
    expect(intelligenceAccountMode({ mode: 'invalid' })).toBe('disabled')
    expect(intelligenceAccountPayload({ mode: 'enabled', activation_revision: 'server' } as { mode: unknown })).toEqual({ mode: 'enabled' })
  })
  it('preserves omitted, inherited and replacement rules while stripping server metadata', () => {
    expect(intelligenceAccountPayload({ mode: 'enabled' })).toEqual({ mode: 'enabled' })
    expect(intelligenceAccountPayload({ mode: 'inherit', rules: null })).toEqual({ mode: 'inherit', rules: null })
    const rules = [{ model: ' custom ', mode: 'disabled' as const, activation_revision: 'server' }]
    expect(intelligenceAccountPayload({ mode: 'enabled', rules })).toEqual({ mode: 'enabled', rules: [{ model: 'custom', mode: 'disabled' }] })
    expect(rules[0].model).toBe(' custom ')
  })
  it('validates account replacement lists independently of account participation', () => {
    for (const rules of [undefined, null]) expect(validateIntelligenceAccount({ mode: 'disabled', rules })).toBeNull()
    for (const rules of [[], Array.from({ length: 21 }, (_, i) => ({ model: `${i}`, mode: 'observe' as const }))]) expect(validateIntelligenceAccount({ mode: 'disabled', rules })).toBe('invalidRules')
    for (const models of [[' '], ['a', ' a '], ['测'.repeat(86)]]) expect(validateIntelligenceAccount({ mode: 'inherit', rules: models.map(model => ({ model, mode: 'disabled' })) })).toBe('invalidModel')
    expect(validateIntelligenceAccount({ mode: 'enabled', rules: [{ model: 'a', mode: 'enabled' } as unknown as IntelligenceAccountRule] })).toBe('invalidMode')
    expect(validateIntelligenceAccount({ mode: 'disabled', rules: [{ model: '测'.repeat(85), mode: 'disabled' }] })).toBeNull()
  })
  it('resolves the full master/default/mode matrix', () => {
    for (const master of [false, true]) for (const globalDefault of [false, true]) for (const mode of ['inherit', 'enabled', 'disabled'] as const) {
      expect(intelligenceAccountEffective({ mode }, master, globalDefault)).toBe(master && (mode === 'enabled' || (mode === 'inherit' && globalDefault)))
    }
  })
  it.each(['oauth', 'web', 'apikey', 'setup-token', 'bedrock', 'service_account', 'firefly'])('supports every account type %s across platforms', type => {
    for (const platform of ['openai', 'anthropic', 'gemini', 'antigravity', 'grok', 'kiro', 'deepseek']) {
      expect(isIntelligenceEligible({ platform, type })).toBe(true)
    }
  })
  it.each(['global', undefined])('supports Excel OAuth shadows with quota dimension %s', quota_dimension => {
    expect(isIntelligenceEligible({ platform: 'openai', type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension })).toBe(true)
  })
  it.each([
    { parent_account_id: 1, quota_dimension: 'excel' },
    { parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'excel' },
    { parent_account_id: 1 },
    { parent_account_id: 1, upstream_protocol: 'default', quota_dimension: 'global' },
    { parent_account_id: 1, upstream_protocol: 'default', quota_dimension: 'spark' },
    { parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'spark' },
    { quota_dimension: 'spark' },
    ...['apikey', 'setup-token', 'web'].map(type => ({ type, parent_account_id: 1, upstream_protocol: 'excel' })),
    ...['anthropic', 'gemini', 'antigravity', 'grok'].map(platform => ({ platform, type: 'apikey' })),
    { type: 'setup-token' },
    { platform: 'grok', parent_account_id: 1, upstream_protocol: 'excel' },
    { platform: 'anthropic' },
    { platform: 'anthropic', parent_account_id: 1, upstream_protocol: 'excel' }
  ])('supports account identity %j', identity => {
    expect(isIntelligenceEligible({ platform: 'openai', type: 'oauth', ...identity })).toBe(true)
  })
  it('rejects missing accounts', () => {
    expect(isIntelligenceEligible()).toBe(false)
    expect(isIntelligenceEligible(null)).toBe(false)
  })
})


describe('shared detection input contract', () => {
  it('roundtrips per-engine switches with false defaults', () => {
    for (const engine of ['lm-detector'] as const) {
      expect(normalizeIntelligenceDetection({ ...valid(), engine, loose_mode: undefined, parallel_requests: undefined })).toMatchObject({ loose_mode: false, parallel_requests: false })
      expect(intelligenceDetectionPayload({ ...valid(), engine, loose_mode: true, parallel_requests: true })).toMatchObject({ engine, loose_mode: true, parallel_requests: true })
    }
  })
  it('deduplicates defined OpenAI thinking suffixes while retaining complete base names', () => {
    expect(intelligenceModelOptions(['gpt-5.5-codex-high', 'gpt-5.5-codex-low', 'gpt-5.5-codex', 'gpt-5.4-pro-high', 'gpt-5.1-codex-max', 'gpt-5.4-max'])).toEqual(['gpt-5.5-codex', 'gpt-5.4-pro', 'gpt-5.1-codex-max', 'gpt-5.4-max'])
    expect(intelligenceExpectedFingerprint('gpt-5.5-codex-high', ['gpt-5.5-codex'])).toBe('gpt-5.5-codex')
  })
  it.each([
    { name: 'kiro prefix', model: 'kiro/claude-opus-5.5', bank: ['claude-opus-5.5', 'other'], expected: 'claude-opus-5.5' },
    { name: 'dms prefix', model: 'dms/claude-opus-5.5', bank: ['claude-opus-5.5', 'other'], expected: 'claude-opus-5.5' },
    { name: 'nested prefix', model: 'custom/channel/claude-opus-5.5', bank: ['claude-opus-5.5', 'other'], expected: 'claude-opus-5.5' },
    { name: 'reasoning suffix', model: 'kiro/gpt-6.1-sol-high', bank: ['gpt-6.1-sol', 'other'], expected: 'gpt-6.1-sol' },
    { name: 'thinking suffix', model: 'dms/gemini-4-hydrogen-high', bank: ['gemini-4-hydrogen', 'other'], expected: 'gemini-4-hydrogen' },
    { name: 'complete bank ID', model: 'kiro/claude-opus-5.5', bank: ['claude-opus-5.5', 'kiro/claude-opus-5.5'], expected: 'kiro/claude-opus-5.5' },
    { name: 'complete normalized name', model: 'kiro/gpt-6.1-sol-high', bank: ['gpt-6.1-sol', 'kiro/gpt-6.1-sol'], expected: 'kiro/gpt-6.1-sol' },
    { name: 'bare exact ID', model: 'kiro/gpt-6.1-sol', bank: ['gpt-6.1-sol-high', 'gpt-6.1-sol'], expected: 'gpt-6.1-sol' },
    { name: 'normalized bank ID retained', model: 'kiro/gpt-6.1-sol-high', bank: ['gpt-6.1-sol-low', 'other'], expected: 'gpt-6.1-sol-low' },
    { name: 'ambiguous normalized IDs', model: 'kiro/gpt-6.1-sol-high', bank: ['gpt-6.1-sol-low', 'gpt-6.1-sol-medium'], expected: '' },
    { name: 'ambiguous reversed IDs', model: 'kiro/gpt-6.1-sol-high', bank: ['gpt-6.1-sol-medium', 'gpt-6.1-sol-low'], expected: '' },
    { name: 'missing fingerprint', model: 'dms/claude-opus-5.5', bank: ['claude-opus-4.6', 'other'], expected: '' },
  ])('resolves channel fingerprint: $name', ({ model, bank, expected }) => {
    expect(intelligenceExpectedFingerprint(model, bank)).toBe(expected)
  })
  it('prefers valid channel mappings and preserves channel names in linked configuration', () => {
    const model = 'kiro/claude-opus-5.5'
    const bank = [model, 'claude-opus-5.5', 'other']
    expect(intelligenceExpectedFingerprint(model, bank, [{ model, expected_model_id: 'other' }])).toBe('other')
    expect(intelligenceExpectedFingerprint(model, ['claude-opus-5.5'], [{ model, expected_model_id: 'gone' }])).toBe('claude-opus-5.5')
    const config = { ...valid(), rules: [{ model, mode: 'enable' as const }], linked_model_rules: [{ id: 'channel', request_models: [model, 'dms/claude-opus-5.5'], blocked_request_models: [model] }] }
    expect(intelligenceDetectionPayload(config).linked_model_rules).toEqual([{ id: 'channel', request_models: [model, 'dms/claude-opus-5.5'], blocked_request_models: [model, 'dms/claude-opus-5.5'] }])
    expect(intelligenceAccountPayload({ mode: 'enabled', rules: [{ model, mode: 'enable' }] }).rules).toEqual([{ model, mode: 'enable' }])
  })
  it('uses only defined Gemini thinking suffixes and deduplicates form options', () => {
    expect(intelligenceModelOptions(['gemini-4-hydrogen-low', 'gemini-4-hydrogen-high', 'gemini-4-hydrogen', 'gemini-4-hydrogen-pro', 'custom-high'])).toEqual(['gemini-4-hydrogen', 'gemini-4-hydrogen-pro', 'custom-high'])
    expect(intelligenceInputModel('models/Gemini-4-Hydrogen-xhigh')).toBe('gemini-4-hydrogen')
    const bank = ['gemini-4-hydrogen', 'other']
    expect(intelligenceExpectedFingerprint('gemini-4-hydrogen-low', bank)).toBe('gemini-4-hydrogen')
    expect(intelligenceExpectedFingerprint('gemini-4-hydrogen-low', bank, [{ model: 'gemini-4-hydrogen-low', expected_model_id: 'other' }])).toBe('other')
    expect(intelligenceExpectedFingerprint('gemini-4-hydrogen-pro', bank)).toBe('')
    expect(intelligenceExpectedFingerprint('alias', bank, [{ model: 'alias', expected_model_id: 'gone' }])).toBe('')
  })
})
