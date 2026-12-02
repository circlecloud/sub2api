import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import type { IntelligenceModelStatus, IntelligenceStatus, IntelligenceTaskSnapshot, LMDetectorResult } from '@/types'
import zh from '@/i18n/locales/zh/admin/accounts'
import en from '@/i18n/locales/en/admin/accounts'
import { preserveIntelligenceHistory } from '@/utils/intelligenceHistory'
import { intelligencePolicyAppearance, intelligenceModelSummary, intelligenceConclusion, intelligenceTaskSourceLabel, intelligenceDiagnostic, intelligenceModelCooldowns, intelligenceResultAppearance, intelligenceResultView, intelligenceTooltipRows, intelligenceTaskReason } from '@/utils/intelligencePresentation'

vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
const result = (patch: Partial<LMDetectorResult> = {}): LMDetectorResult => ({
  engine: 'lm-detector', round_id: 'round', checked_at: '2026-01-01T00:00:00Z', request_model: 'alias', upstream_model: 'upstream', expected_model_id: 'alias', prediction: 'alias',
  execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: 0.9 }, comparison: { status: 'match' }, policy: { applied: false }, source: {}, ...patch,
})
const snapshot = (patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', task_id: 'task', version: 1, source: 'manual', account_id: 1, request_model: 'alias', upstream_model: 'upstream', expected_model_id: 'alias', mode: 'observe', total: 3, status: 'completed', samples: [], saved: true, started_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:10Z', ...patch })

describe('intelligence presentation', () => {
  it('labels condition-triggered tasks independently of scheduled and manual tasks', () => {
    expect(intelligenceTaskSourceLabel('condition')).toBe('progressCondition')
    expect(intelligenceTaskSourceLabel('background')).toBe('progressBackground')
    expect(intelligenceTaskSourceLabel('manual')).toBe('progressManual')
  })

  it('selects active model cooldowns without mutating state', () => {
    const model = (patch: Partial<IntelligenceModelStatus> = {}): IntelligenceModelStatus => ({ model: 'upstream', request_model: 'alias', blocked: true, cooldown_reason: 'intelligence_degraded', cooldown_until: '2026-01-01T01:00:00Z', history: [], ...patch })
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [model(), model({ blocked: false }), model({ cooldown_until: undefined })] }
    const original = structuredClone(value)
    expect(intelligenceModelCooldowns(value, Date.parse('2026-01-01T00:00:00Z'))).toHaveLength(1)
    expect(intelligenceModelCooldowns(value, Date.parse('2026-01-01T02:00:00Z'))).toEqual([])
    expect(value).toEqual(original)
  })

  it.each([-1, 0, 1])('keeps the current cooldown deadline at expiry offset %s when restoring unreadable policy evidence', offset => {
    const now = Date.now()
    const latest = result({ checked_at: new Date(now - 1000).toISOString(), evidence_key: 'target', comparison: { status: 'mismatch' } })
    const previous: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 1, models: [{ model: 'upstream', request_model: 'alias', blocked: true, evidence_key: 'target', history: [latest], latest, cooldown_reason: 'intelligence_degraded', cooldown_until: new Date(now + 60000).toISOString() }] }
    const until = new Date(now + offset).toISOString()
    const next: IntelligenceStatus = { ...previous, history_available: true, runtime_available: false, models: [{ model: 'upstream', request_model: 'alias', blocked: true, evidence_key: 'target', history: [], latest_available: false, latest_attempt_available: true, cooldown_reason: 'intelligence_degraded', cooldown_until: until }] }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models[0]!.latest).toBe(latest)
    expect(merged.models[0]!.cooldown_until).toBe(until)
    expect(intelligenceModelCooldowns(merged, now)).toHaveLength(offset > 0 ? 1 : 0)
  })

  it.each([
    ['match', 'bg-emerald-100'], ['mismatch', 'bg-red-100'], ['prediction_only', 'bg-gray-100'], ['unknown', 'bg-yellow-100'],
  ] as const)('colors the detector comparison %s', (comparison, color) => {
    const value = result({ comparison: { status: comparison } })
    expect(intelligenceResultAppearance(value).color).toContain(color)
  })

  it.each([undefined, 'block', 'warn'] as const)('renders mismatch in red for saved action %s without changing evidence or consulting applied policy', mismatch_action => {
    for (const applied of [false, true]) {
      const value = result({ comparison: { status: 'mismatch', ...(mismatch_action ? { mismatch_action } : {}) }, prediction: 'actual-model', policy: { applied } })
      const before = structuredClone(value)
      expect(intelligenceResultView(value)).toMatchObject({ conclusion: 'mismatch', label: 'lmDetector.mismatch' })
      expect(intelligenceResultAppearance(value)).toEqual({ symbol: '×', color: 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400' })
      expect(intelligenceTooltipRows(value, 'alias', 'en')).toContainEqual({ key: 'prediction', value: 'actual-model' })
      expect(value).toEqual(before)
    }
  })
  it('prioritizes detector execution reason and task reason', () => {
    expect(intelligenceTaskReason(snapshot({ reason: 'lease_lost', result: undefined }))).toBe('lease_lost')
    expect(intelligenceTaskReason(snapshot({ result: { result: result({ execution: { status: 'failed', completed_samples: 0, total_samples: 3, requests: 1, reason: 'sample_timeout' } }), saved: false } }))).toBe('sample_timeout')
  })

  it.each(['cooldown_apply_failed', 'cooldown_context_done', 'target_changed', 'superseded', 'evidence_expired', 'policy_unconfirmed'])('prioritizes saved policy diagnostic %s without changing the native comparison', reason => {
    const native = result({ comparison: { status: 'mismatch' }, execution: { ...result().execution, reason: 'timeout' } })
    for (const source of ['task', 'envelope']) {
      const task = snapshot({ saved: true, reason: source === 'task' ? reason : undefined, result: { result: native, saved: true, reason: source === 'envelope' ? reason : undefined } })
      expect(intelligenceConclusion(task)).toBe(native)
      expect(intelligenceTaskReason(task)).toBe(reason)
      expect(native.execution.reason).toBe('timeout')
    }
  })

  it('retains successful analysis and readable diagnostics when the saved policy update is unconfirmed', () => {
    const native = result({ policy: { applied: false, reason: 'policy_unconfirmed' } })
    const task = snapshot({ status: 'completed', saved: true, result: { result: native, saved: true } })
    expect(intelligenceConclusion(task)).toBe(native)
    expect(intelligenceResultView(native)).toMatchObject({ conclusion: 'match', reason: 'policy_unconfirmed', confidence: '90%' })
    expect(intelligenceTaskReason(task)).toBe('policy_unconfirmed')
  })

  it.each(['timeout', 'http_500', 'cancelled'])('retains execution diagnostic %s before saving', reason => {
    const task = snapshot({ saved: false, reason: 'cooldown_apply_failed', result: { result: result({ execution: { ...result().execution, reason } }), saved: false } })
    expect(intelligenceTaskReason(task)).toBe(reason)
  })

  it.each((['normal', 'observation', 'unknown', undefined, 'blocked'] as const).flatMap(schedulingState =>
    (['match', 'mismatch', 'unknown', undefined] as const).map(comparison => ({ schedulingState, comparison }))))('presents $comparison with server $schedulingState from the same result', ({ schedulingState, comparison }) => {
    const displayed = comparison ? result({ comparison: { status: comparison } }) : undefined
    const state = schedulingState === 'blocked' ? 'blocked' : comparison === 'match' ? 'normal' : comparison === 'mismatch' ? 'degraded' : 'unknown'
    const appearance = intelligencePolicyAppearance(schedulingState, displayed)
    expect(appearance).toMatchObject({ state, label: state === 'degraded' ? 'degraded' : `policyStates.${state}` })
    expect(appearance.color).toContain(`bg-${state === 'blocked' ? 'red' : state === 'degraded' ? 'yellow' : state === 'normal' ? 'emerald' : 'gray'}-100`)
  })

  it.each((['failed', 'cancelled'] as const).flatMap(execution => (['match', 'mismatch'] as const).map(comparison => ({ execution, comparison }))))('uses valid partial $comparison despite $execution execution and a newer unscorable failure', ({ execution, comparison }) => {
    const scored = result({ round_id: 'partial', execution: { ...result().execution, status: execution }, analysis: { ...result().analysis, status: 'partial', valid_samples: 1 }, comparison: { status: comparison } })
    const failed = result({ round_id: 'failed', checked_at: '2026-01-02T00:00:00Z', execution: { ...result().execution, status: 'failed' }, analysis: { ...result().analysis, valid_samples: 0 }, comparison: { status: 'unknown' } })
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [{ model: 'upstream', request_model: 'alias', blocked: false, scheduling_state: 'normal', latest_attempt: failed, history: [failed, scored] }] }
    const summary = intelligenceModelSummary(value, 'alias').rows[0]!
    expect(summary.displayResult).toBe(scored)
    expect(summary.view?.conclusion).toBe(comparison)
    expect(summary.appearance.state).toBe(comparison === 'match' ? 'normal' : 'degraded')
  })

  it.each(['match', 'mismatch'] as const)('uses the latest archived %s across old evidence and dates instead of five-round voting', comparison => {
    const history = Array.from({ length: 5 }, (_, index) => result({ round_id: `round-${index}`, checked_at: `2025-01-0${index + 1}T00:00:00Z`, evidence_key: 'old-target', comparison: { status: index === 4 ? comparison : comparison === 'match' ? 'mismatch' : 'match' } }))
    const model: IntelligenceModelStatus = { model: 'upstream', request_model: 'alias', blocked: false, scheduling_state: 'observation', evidence_key: 'current-target', latest_available: false, latest_attempt_available: false, paused_reason: 'configuration_unavailable', history }
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: false, applicable: true, history_count: 5, models: [model, structuredClone(model)] }
    const before = structuredClone(value)
    const summary = intelligenceModelSummary(value, 'alias')
    expect(summary.rows).toHaveLength(1)
    expect(summary.rows[0]?.displayResult).toBe(history[4])
    expect(summary.rows[0]?.appearance.state).toBe(comparison === 'match' ? 'normal' : 'degraded')
    expect(summary.historyCounts).toContainEqual({ label: `lmDetector.${comparison}`, count: 1 })
    expect(value).toEqual(before)
  })

  it.each((['independent', 'shared-origin', 'shared-reference'] as const).flatMap(target => (['match', 'mismatch'] as const).map(comparison => ({ target, comparison }))))('uses the sole $target latest $comparison as the displayed result', ({ target, comparison }) => {
    const latest = result({ evidence_key: 'old-evidence', execution: { ...result().execution, status: 'failed' }, analysis: { ...result().analysis, status: 'partial', valid_samples: 1 }, comparison: { status: comparison }, policy: { applied: false, reason: 'storage_error' } })
    const failed = result({ round_id: 'failed', checked_at: '2026-01-02T00:00:00Z', execution: { ...result().execution, status: 'failed' }, analysis: { ...result().analysis, valid_samples: 0 }, comparison: { status: 'unknown' } })
    const source = { group_id: 'group', request_model: 'alias', upstream_model: 'upstream', is_member: true, blocked: false, latest: target === 'shared-reference' ? latest : undefined }
    const origin: IntelligenceModelStatus = { request_model: 'alias', model: 'upstream', blocked: false, evidence_key: 'current-evidence', latest: target === 'shared-reference' ? undefined : latest, history: [failed], linked_sources: target === 'independent' ? [] : [source] }
    const member: IntelligenceModelStatus = { request_model: 'member', model: 'member-upstream', blocked: false, scheduling_state: 'normal', history: [], linked_sources: [source] }
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: target === 'independent' ? [origin] : [origin, member] }
    const summary = intelligenceModelSummary(value, target === 'independent' ? 'alias' : 'member').rows[0]!
    expect(summary.displayResult).toBe(latest)
    expect(summary.view?.conclusion).toBe(comparison)
    expect(summary.appearance.state).toBe(comparison === 'match' ? 'normal' : 'degraded')
    expect(summary.request).toBe('alias')
  })

  it.each([{ request_model: 'other' }, { upstream_model: 'other' }, { engine: 'foreign' }, { require_compact: true }])('keeps foreign latest facts out of an independent summary: %j', patch => {
    const latest = { ...result(), ...patch } as LMDetectorResult
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [{ model: 'upstream', request_model: 'alias', blocked: false, scheduling_state: 'normal', latest, history: [] }] }
    expect(intelligenceModelSummary(value, 'alias').rows[0]).toMatchObject({ displayResult: undefined, appearance: { state: 'unknown' } })
  })

  it.each(['failed', 'prediction_only', 'unknown', 'empty'] as const)('retains the latest %s diagnostic with unknown summary state when no comparison exists', scenario => {
    const diagnostic = scenario === 'empty' ? undefined : result({ execution: { ...result().execution, status: scenario === 'failed' ? 'failed' : 'completed', reason: 'sample_timeout' }, comparison: { status: scenario === 'prediction_only' ? 'prediction_only' : 'unknown' } })
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [{ model: 'upstream', request_model: 'alias', blocked: false, scheduling_state: 'normal', history: diagnostic ? [diagnostic] : [] }] }
    const summary = intelligenceModelSummary(value, 'alias').rows[0]!
    expect(summary.displayResult).toBe(diagnostic)
    expect(summary.appearance.state).toBe('unknown')
    expect(summary.view?.reason).toBe(diagnostic ? 'sample_timeout' : undefined)
  })

  it.each(['valid', 'unavailable', 'conflicting-group', 'conflicting-source'] as const)('keeps confirmed shared history isolated from independent routes with %s source', scenario => {
    const mismatch = result({ comparison: { status: 'mismatch' }, evidence_key: 'old-source-evidence' })
    const own = result({ request_model: 'member', upstream_model: 'independent-route', comparison: { status: 'match' } })
    const source = { group_id: 'group', request_model: 'alias', upstream_model: 'upstream', is_member: true, blocked: false, latest_attempt_available: scenario !== 'unavailable' }
    const origin: IntelligenceModelStatus = { request_model: 'alias', model: 'upstream', evidence_key: 'current-source-evidence', blocked: false, history: [mismatch], linked_sources: [source] }
    const member: IntelligenceModelStatus = { request_model: 'member', model: 'member-upstream', blocked: false, scheduling_state: 'normal', history: [result({ request_model: 'member', upstream_model: 'member-upstream' })], linked_sources: [source] }
    if (scenario === 'conflicting-group') member.linked_sources!.push({ ...source, group_id: 'other-group' })
    if (scenario === 'conflicting-source') member.linked_sources!.push({ ...source, request_model: 'other-source', upstream_model: 'other-route' })
    const independent: IntelligenceModelStatus = { request_model: 'member', model: 'independent-route', blocked: false, scheduling_state: 'unknown', history: [own] }
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [origin, member, independent] }
    const rows = intelligenceModelSummary(value, 'member').rows
    const confirmed = scenario === 'valid' || scenario === 'unavailable'
    expect(rows[0]?.displayResult).toBe(confirmed ? mismatch : undefined)
    expect(rows[0]?.appearance.state).toBe(confirmed ? 'degraded' : 'unknown')
    expect(rows[1]?.displayResult).toBe(own)
    expect(rows[1]?.appearance.state).toBe('normal')
  })

  it.each([{ request_model: 'other' }, { upstream_model: 'other' }, { engine: 'foreign' }, { require_compact: true }])('keeps foreign history out of an independent summary: %j', patch => {
    const foreign = { ...result({ comparison: { status: 'mismatch' } }), ...patch } as LMDetectorResult
    const value: IntelligenceStatus = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [{ model: 'upstream', request_model: 'alias', blocked: false, scheduling_state: 'normal', history: [foreign] }] }
    expect(intelligenceModelSummary(value, 'alias').rows[0]).toMatchObject({ displayResult: undefined, appearance: { state: 'unknown' } })
  })

  it('does not infer a result from an absent or running task', () => {
    expect(intelligenceConclusion()).toBeUndefined()
    expect(intelligenceConclusion(snapshot({ status: 'running' }))).toBeUndefined()
  })
})

describe.each([{ locale: 'zh', messages: zh }, { locale: 'en', messages: en }] as const)('safe intelligence diagnostics in $locale', ({ locale, messages }) => {
  const i18n = createI18n({ legacy: false, locale, messages: { [locale]: { admin: messages } } })
  const text = (key: string) => i18n.global.t(`admin.accounts.intelligence.${key}`)
  const diagnostic = (reason?: string) => intelligenceDiagnostic(reason, text, key => i18n.global.te(`admin.accounts.intelligence.${key}`))

  it.each([
    ['cancelled', '检测已取消，已接收内容保留。', 'Detection cancelled; received content retained.'],
    ['timeout', '检测超时。', 'Detection timed out.'],
    ['output_tokens_exhausted', '上游输出达到长度上限（MAX_TOKENS）。', 'Upstream output reached the token limit (MAX_TOKENS).'],
    ['upstream_error', '上游响应包含错误。', 'Upstream response contains an error.'],
    ['model_blocked', '上游响应被模型策略拦截。', 'Upstream response was blocked by model policy.'],
    ['http_429_retry_exhausted', '上游限流（HTTP 429），重试次数已耗尽。', 'Upstream rate limited (HTTP 429); retry limit exhausted.'],
    ['http_529_retry_exhausted', '上游过载（HTTP 529），重试次数已耗尽。', 'Upstream overloaded (HTTP 529); retry limit exhausted.'],
    ['service_stopped', '检测执行器已停止，本轮中断；已取得的有效结果保留，未记录更深层的停止原因。', 'Detection executor stopped, interrupting this round; valid results already obtained are retained. No further stop reason was recorded.'],
    ['stream_error', '上游响应流发生错误。', 'Upstream response stream failed.'],
    ['response_error', '上游响应失败。', 'Upstream response failed.'],
    ['response_incomplete', '上游响应未完整完成。', 'Upstream response did not complete.'],
    ['version_changed', '检测引擎版本已变化，本轮已停止。', 'Detection engine version changed; this round stopped.'],
    ['stream_read_error', '读取上游响应流失败。', 'Unable to read the upstream stream.'],
    ['configuration_error', '检测配置或凭证不可用。', 'Detection configuration or credentials unavailable.'],
    ['test_failed', '检测执行失败，未记录更详细的原因。', 'Detection failed; no further reason was recorded.'],
    ['upstream_http_error', '上游返回非成功 HTTP 状态。', 'Upstream returned an unsuccessful HTTP status.'],
    ['request_cancelled', '采样请求被取消。', 'The sample request was cancelled.'],
    ['upstream_cancelled', '上游取消了响应。', 'The upstream cancelled its response.'],
    ['lease_lost', '检测执行租约已丢失，本次已取得的有效结果保留。', 'Detection execution lease lost; valid results already obtained are retained.'],
    ['lease_check_failed', '检测执行租约核验失败，本次已取得的有效结果保留。', 'Detection execution lease verification failed; valid results already obtained are retained.'],
    ['sample_timeout', '单次采样超时。', 'An individual sample timed out.'],
    ['unknown', '检测已中止，未记录详细原因。', 'Detection stopped; no detailed reason was recorded.'],
    ['invalidated', '配置或身份已变化，本次结果已失效。', 'Configuration or identity changed; this result is stale.'],
    ['storage_error', '检测结果保存未确认，已取得的分析保留显示。', 'Result saving is unconfirmed; obtained analysis remains visible.'],
    ['policy_error', '检测结果已保存，但策略更新失败；请刷新查看当前限制状态。', 'Detection result saved, but the policy update failed. Refresh to check the current restriction status.'],
    ['policy_unconfirmed', '检测结果已保存，策略更新尚未确认；请刷新查看当前限制状态。', 'Detection result saved; the policy update is unconfirmed. Refresh to check the current restriction status.'],
    ['cooldown_apply_failed', '检测结果已保存，但模型冷却应用失败；请刷新并检查当前限制状态。', 'Detection result saved, but model cooldown could not be applied. Refresh and check the current restriction status.'],
    ['cooldown_context_done', '检测结果已保存，但冷却应用已中止；请刷新查看当前限制状态。', 'Detection result saved, but cooldown application was interrupted. Refresh and check the current restriction status.'],
    ['target_changed', '检测结果已保存，但检测目标已变化，本次结果未更新模型冷却。', 'Detection result saved, but the detection target changed. This result did not update model cooldown.'],
    ['superseded', '检测结果已保存，但当前检测记录已变化，本次结果未更新模型冷却。', 'Detection result saved, but the current detection record changed. This result did not update model cooldown.'],
    ['evidence_expired', '检测结果已保存，但用于冷却的证据已过期，本次结果未更新模型冷却。', 'Detection result saved, but its cooldown evidence expired. This result did not update model cooldown.'],
  ])('renders the allowlisted %s cause', (reason, chinese, english) => {
    expect(diagnostic(reason)).toBe(locale === 'zh' ? chinese : english)
  })

  it('renders allowlisted causes and safe generic HTTP statuses', () => {
    expect(diagnostic('cancelled')).toBe(locale === 'zh' ? '检测已取消，已接收内容保留。' : 'Detection cancelled; received content retained.')
    expect(diagnostic('timeout')).toBe(locale === 'zh' ? '检测超时。' : 'Detection timed out.')
    expect(diagnostic('http_418')).toContain('HTTP 418')
    expect(diagnostic('disabled')).toBe(text('reasons.disabled'))
    for (const reason of [undefined, '', 'unrecognized', 'http_418 Bearer secret upstream body', '__proto__']) expect(diagnostic(reason)).toBe(locale === 'zh' ? '未记录详细原因。' : 'No detailed reason was recorded.')
  })
})
