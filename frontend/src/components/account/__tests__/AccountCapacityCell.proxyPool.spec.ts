import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { getById, getCapacity, testIntelligence } from '@/api/admin/accounts'

const toast = vi.hoisted(() => ({ showSuccess: vi.fn(), showInfo: vi.fn(), showError: vi.fn() }))
beforeEach(() => { toast.showSuccess.mockClear(); toast.showInfo.mockClear() })
vi.mock('@/stores/app', () => ({ useAppStore: () => toast }))
vi.mock('@/api/admin/accounts', () => ({ default: {}, getById: vi.fn(), testIntelligence: vi.fn(), getCapacity: vi.fn() }))
import AccountCapacityCell from '../AccountCapacityCell.vue'
import CapacityBadge from '../CapacityBadge.vue'
import AccountIntelligenceStatus from '../AccountIntelligenceStatus.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import type { Account, IntelligenceTaskSnapshot, ProxyPoolConcurrencySlot } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: { value: 'en' },
      te: () => false,
      t: (key: string, params?: Record<string, unknown>) => `${key} ${Object.values(params ?? {}).join(' | ')}`
    })
  }
})

const slot = (memberId: number, overrides: Partial<ProxyPoolConcurrencySlot> = {}): ProxyPoolConcurrencySlot => ({
  member_id: memberId,
  current_concurrency: 0,
  max_concurrency: 3,
  ...overrides,
})

const account = (slots: ProxyPoolConcurrencySlot[], effectiveConcurrency = 10): Account => ({
  id: 1,
  name: 'pool account',
  platform: 'openai',
  type: 'oauth',
  proxy_id: 9,
  concurrency: 10,
  current_concurrency: 3,
  priority: 1,
  status: 'active',
  error_message: null,
  last_used_at: null,
  expires_at: null,
  auto_pause_on_expired: true,
  created_at: '2026-08-25T00:00:00Z',
  updated_at: '2026-08-25T00:00:00Z',
  schedulable: true,
  rate_limited_at: null,
  rate_limit_reset_at: null,
  overload_until: null,
  temp_unschedulable_until: null,
  temp_unschedulable_reason: null,
  session_window_start: null,
  session_window_end: null,
  session_window_status: null,
  proxy_pool_assignment: {
    desired_count: slots?.length ?? 0,
    assigned_count: slots?.length ?? 0,
    available_count: slots?.length ?? 0,
    effective_concurrency: effectiveConcurrency,
    status: 'ready',
    proxy_concurrency_slots: slots
  }
})

describe('capacity intelligence eligibility', () => {
  it.each<[string, Partial<Account>, boolean]>([
    ['OAuth', { type: 'oauth' }, true],
    ['API key', { type: 'apikey' }, true],
    ['Web parent', { type: 'web' }, true],
    ['Excel shadow', { type: 'oauth', parent_account_id: 2, upstream_protocol: 'excel', quota_dimension: 'global' }, true],
    ['Excel shadow sharing Web credentials', { type: 'oauth', parent_account_id: 2, upstream_protocol: 'excel', credentials: { session_token: 'shared-web-session' } }, true],
    ['Spark shadow', { parent_account_id: 2, upstream_protocol: 'default', quota_dimension: 'spark' }, true],
    ['other shadow', { parent_account_id: 2, upstream_protocol: 'default' }, true],
    ['Web child', { type: 'web', parent_account_id: 2, upstream_protocol: 'excel' }, true],
    ['setup token', { type: 'setup-token' }, true],
    ['Grok OAuth', { platform: 'grok', type: 'oauth' }, true],
    ['Grok Excel identity', { platform: 'grok', parent_account_id: 2, upstream_protocol: 'excel' }, true],
    ['Anthropic API key', { platform: 'anthropic', type: 'apikey' }, true],
    ['Gemini API key', { platform: 'gemini', type: 'apikey' }, true],
    ['Antigravity OAuth', { platform: 'antigravity', type: 'oauth' }, true],
    ['Kiro API key', { platform: 'kiro', type: 'apikey' }, true],
    ['DeepSeek API key', { platform: 'deepseek', type: 'apikey' }, true]
  ])('%s visibility and refresh follow the same eligibility', async (_label, identity, eligible) => {
    const value: Account = { ...account([]), ...identity, intelligence_status: { engine: 'lm-detector',
      enabled: true, applicable: true, history_count: 5,
      models: [{ model: 'routed', request_model: 'requested',   blocked: false, history: [] }]
    } }
    vi.mocked(getById).mockClear().mockResolvedValue(value)
    vi.mocked(getCapacity).mockResolvedValue({ account_id: value.id, current_concurrency: 0 })
    const wrapper = mount(AccountCapacityCell, { props: { account: value }, global: { stubs: { teleport: true } } })
    expect(wrapper.find('[data-testid="intelligence-model-name"]').exists()).toBe(eligible)
    await wrapper.get('[data-testid="capacity-refresh"]').trigger('click')
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(eligible ? 1 : 0)
    expect(wrapper.emitted('merge-intelligence')?.length ?? 0).toBe(eligible ? 1 : 0)
    expect(testIntelligence).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('removes the intelligence row when every model loses support and restores it when support returns', async () => {
    const value = account([])
    value.intelligence_status = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5,
      models: [{ model: 'routed', request_model: 'requested', blocked: false, history: [{
        engine: 'lm-detector', round_id: 'round', checked_at: '2026-01-01T00:00:00Z',
        execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 },
        analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: null },
        comparison: { status: 'match' }, policy: { applied: false }, source: {},
      }] }],
    }
    const wrapper = mount(AccountCapacityCell, { props: { account: value }, global: { stubs: { teleport: true } } })
    try {
      expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(true)
      await wrapper.setProps({ account: { ...value, intelligence_status: { ...value.intelligence_status, models: value.intelligence_status.models.map(model => ({ ...model, paused_reason: 'unsupported_model', task_id: 'accepted-task' })) } } })
      expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="intelligence-model-tag"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="account-concurrency-row"]').exists()).toBe(true)
      await wrapper.setProps({ account: value })
      expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').text()).toBe('✓')
    } finally { wrapper.unmount() }
  })
})

describe('intelligence event forwarding', () => {
  it('forwards the exact terminal snapshot when opening an unsaved round', async () => {
    const value = account([])
    value.intelligence_status = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [{ model: 'routed', request_model: 'requested', blocked: false, history: [] }] }
    const initial: IntelligenceTaskSnapshot = { engine: 'lm-detector', account_id: value.id, task_id: 'unsaved-task', version: 2, request_model: 'requested', upstream_model: 'routed', expected_model_id: 'requested', mode: 'observe', total: 3, source: 'manual', status: 'failed', samples: [], saved: false, reason: 'storage_error', started_at: '', updated_at: '' }
    const wrapper = mount(AccountCapacityCell, { props: { account: value }, global: { stubs: { teleport: true } } })
    wrapper.getComponent(AccountIntelligenceStatus).vm.$emit('open-test', 'requested', undefined, 'routed', initial)
    await flushPromises()
    expect(wrapper.emitted('test-intelligence')).toEqual([[value, 'requested', undefined, 'routed', initial]])
    expect(wrapper.emitted('test-intelligence')?.[0]?.[4]).toBe(initial)
    expect(testIntelligence).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('forwards account and request model without starting a request', async () => {
    const value = account([])
    value.intelligence_status = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [{ model: 'routed', request_model: 'requested',   blocked: false, history: [] }] }
    const wrapper = mount(AccountCapacityCell, { attachTo: document.body, props: { account: value }, global: { stubs: { teleport: true } } })
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(wrapper.emitted('test-intelligence')).toBeUndefined()
    await wrapper.get('[data-testid="intelligence-view-details"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('test-intelligence')).toEqual([[value, 'requested', undefined, 'routed']])
    const round = { engine: 'lm-detector',  checked_at: '2026-01-01T00:00:00Z', request_model: 'requested', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: { status: "completed", completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: "match" } }
    const updated = { ...value, intelligence_status: { ...value.intelligence_status, models: value.intelligence_status.models.map(model => ({ ...model, history: [round] })) } }
    await wrapper.setProps({ account: updated })
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click')
    expect(wrapper.emitted('test-intelligence')).toHaveLength(1)
    await wrapper.get('[data-testid="intelligence-tip"]').get('[data-testid="intelligence-view-details"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('test-intelligence')?.[1]).toEqual([updated, 'requested', round, 'upstream'])
    wrapper.unmount()
  })
})

describe('capacity refresh intelligence snapshots', () => {
  const value = (): Account => ({ ...account([]), intelligence_status: { engine: 'lm-detector',
    enabled: true, applicable: true, history_count: 5,
    models: [{ model: 'requested',   blocked: false, history: [] }],
  } })
  beforeEach(() => { vi.mocked(getById).mockReset(); toast.showError.mockClear() })

  it.each([true, false])('reads and merges saved detection while capacity fails (automatic detection enabled=%s)', async enabled => {
    const original = value()
    const updated = value()
    for (const account of [original, updated]) {
      account.intelligence_status!.enabled = enabled
      if (!enabled) account.intelligence_status!.models[0]!.paused_reason = 'disabled'
    }
    updated.intelligence_status!.models[0]!.history = [{ engine: 'lm-detector', checked_at: '2026-01-01T00:00:00Z', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: {  completed_samples: 3, total_samples: 3, requests: 3, status: 'completed' }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: 'match' } }]
    let resolve!: (account: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    vi.mocked(getCapacity).mockRejectedValueOnce(new Error('capacity unavailable'))
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const wrapper = mount(AccountCapacityCell, { props: { account: original, snapshotScope: 2 } })
    const refresh = wrapper.get('[data-testid="capacity-refresh"]')
    await refresh.trigger('click')
    await refresh.trigger('click')
    expect(refresh.attributes('disabled')).toBeDefined()
    expect(getById).toHaveBeenCalledTimes(1)
    expect(getById).toHaveBeenCalledWith(1, expect.any(AbortSignal))
    resolve(updated)
    await flushPromises()
    expect(wrapper.emitted('merge-intelligence')).toEqual([[1, updated.intelligence_status, 2, original.intelligence_status]])
    await wrapper.setProps({ account: updated })
    expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').text()).toBe('✓')
    expect(refresh.attributes('disabled')).toBeUndefined()
    expect(wrapper.emitted('test-intelligence')).toBeUndefined()
    expect(testIntelligence).not.toHaveBeenCalled()
    wrapper.unmount()
    error.mockRestore()
  })

  it('preserves detection on failure while allowing capacity updates and retry', async () => {
    vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 1 })
    vi.mocked(getById).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = mount(AccountCapacityCell, { props: { account: value() } })
    await wrapper.get('[data-testid="capacity-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('merge-capacity')).toHaveLength(1)
    expect(wrapper.emitted('merge-intelligence')).toBeUndefined()
    expect(toast.showError).toHaveBeenCalledWith(expect.stringContaining('intelligence.refreshFailed'))
    expect(wrapper.get('[data-testid="capacity-refresh"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it.each(['scope', 'account', 'newer-status', 'unmount'])('ignores late detection after %s changes', async change => {
    let resolve!: (account: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const wrapper = mount(AccountCapacityCell, { props: { account: value(), snapshotScope: 1 } })
    await wrapper.get('[data-testid="capacity-refresh"]').trigger('click')
    if (change === 'scope') await wrapper.setProps({ snapshotScope: 2 })
    if (change === 'account') await wrapper.setProps({ account: { ...value(), id: 2 } })
    if (change === 'newer-status') await wrapper.setProps({ account: value() })
    if (change === 'unmount') wrapper.unmount()
    resolve(value())
    await flushPromises()
    expect(wrapper.emitted('merge-intelligence')).toBeUndefined()
    if (change !== 'unmount') wrapper.unmount()
  })

  it.each(['missing', 'inapplicable', 'hidden-model'])('skips detection reads for %s status', async kind => {
    const original = value()
    if (kind === 'missing') original.intelligence_status = undefined
    if (kind === 'inapplicable') original.intelligence_status!.applicable = false
    if (kind === 'hidden-model') original.intelligence_status!.models[0]!.require_compact = true
    const wrapper = mount(AccountCapacityCell, { props: { account: original } })
    await wrapper.get('[data-testid="capacity-refresh"]').trigger('click')
    await flushPromises()
    expect(getById).not.toHaveBeenCalled()
    expect(wrapper.emitted('test-intelligence')).toBeUndefined()
    expect(testIntelligence).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['pool', 'direct', 'config'])('discards the old Excel pool snapshot after a %s change', async change => {
    const original = { ...account([slot(77)]), parent_account_id: 42, upstream_protocol: 'excel' as const,
      proxy_pool_config: { count: 1, concurrency: 3 } }
    let finish!: (result: Awaited<ReturnType<typeof getCapacity>>) => void
    vi.mocked(getCapacity).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const wrapper = mount(AccountCapacityCell, { props: { account: original } })
    try {
      expect(wrapper.find('[data-testid="proxy-concurrency-slots"]').exists()).toBe(true)
      await wrapper.get('[data-testid="capacity-refresh"]').trigger('click')
      const signal = vi.mocked(getCapacity).mock.calls.at(-1)![1]!
      await wrapper.setProps({ account: { ...original, proxy_pool_assignment: null,
        ...(change === 'pool' ? { proxy_id: 10 } : change === 'direct' ? { proxy_id: null, proxy_pool_config: null } : { proxy_pool_config: { count: 2, concurrency: 0 } }) } })
      expect(signal.aborted).toBe(true)
      expect(wrapper.find('[data-testid="proxy-concurrency-slots"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="capacity-refresh"]').attributes('disabled')).toBeUndefined()
      finish({ current_concurrency: 9, proxy_pool_assignment: original.proxy_pool_assignment })
      await flushPromises()
      expect(wrapper.emitted('merge-capacity')).toBeUndefined()
      expect(wrapper.find('[data-testid="proxy-concurrency-slots"]').exists()).toBe(false)
    } finally { wrapper.unmount() }
  })
})

describe('AccountCapacityCell proxy pool slots', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('keeps account concurrency on an independent first row and renders all assigned slots', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          slot(101, { current_concurrency: 2, max_concurrency: 0 }),
          slot(102, { current_concurrency: 1, max_concurrency: 0 }),
        ])
      },
      global: { stubs: { QuotaBadge: true } }
    })

    const rows = Array.from(wrapper.get('[data-testid="account-concurrency-row"]').element.parentElement!.children)
    expect(rows[0]?.getAttribute('data-testid')).toBe('account-concurrency-row')
    expect(rows[0]?.textContent).toContain('3/10')
    expect(rows[1]?.getAttribute('data-testid')).toBe('proxy-concurrency-slots')
    const topRow = wrapper.get('[data-testid="account-concurrency-row"]')
    expect(topRow.classes()).toEqual(expect.arrayContaining(['flex', 'items-center', 'justify-center', 'gap-0.5']))
    expect(wrapper.classes()).toEqual([])
    expect(topRow.text()).not.toMatch(/\[\d+ IP\]/)
    expect(topRow.getComponent(CapacityBadge).props('suffix')).toBeUndefined()
    expect(wrapper.findAllComponents(HelpTooltip).map(tooltip => tooltip.props('content'))).toEqual([
      expect.stringContaining('101 |'),
      expect.stringContaining('102 |'),
    ])
    expect(wrapper.text()).toContain('2/∞')
    expect(wrapper.text()).toContain('1/∞')
    expect(wrapper.findAllComponents(HelpTooltip)).toHaveLength(2)
    wrapper.unmount()
  })

  it('includes country/region and latency in tooltip content with missing-value fallbacks', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          slot(101, {
            address: 'http://proxy-a.example:8080',
            protocol: 'http',
            country: 'US',
            region: 'Virginia',
            latency_ms: 42,
            health_status: 'healthy',
          }),
          slot(102),
        ])
      },
      global: { stubs: { QuotaBadge: true } }
    })

    const tooltips = wrapper.findAllComponents(HelpTooltip)
    expect(String(tooltips[0].props('content'))).toContain('US / Virginia')
    expect(String(tooltips[0].props('content'))).toContain('42 ms')
    expect(String(tooltips[1].props('content'))).toContain('102 | — | — | — | — | unknown')
    wrapper.unmount()
  })

  it.each([
    [1, 1, false], [2, 1, false], [3, 1, false], [4, 1, false], [5, 1, false],
    [6, 2, false], [7, 2, false], [8, 2, false], [9, 2, false], [10, 2, false],
    [11, 5, false], [25, 5, false], [26, 5, true], [50, 5, true],
    [51, 5, true],
  ] as const)('lays out %i slots in %i columns (scrollable: %s)', (count, columns, scrollable) => {
    const wrapper = mount(AccountCapacityCell, {
      props: { account: account(Array.from({ length: count }, (_, index) => slot(index + 1))) },
      global: { stubs: { QuotaBadge: true } }
    })

    const container = wrapper.get('[data-testid="proxy-concurrency-slots"]')
    const style = (container.element as HTMLElement).style
    expect(style.gridTemplateColumns).toBe(`repeat(${columns}, max-content)`)
    expect(style.gridAutoFlow).toBe(count <= 10 ? 'column' : 'row')
    expect(style.justifyContent).toBe('center')
    if (count <= 10) {
      const columnCounts = [[1], [2], [3], [4], [5], [3, 3], [4, 3], [4, 4], [5, 4], [5, 5]][count - 1]
      expect(style.gridTemplateRows).toBe(`repeat(${columnCounts[0]}, max-content)`)
      // jsdom does not perform layout: verify ordered items and the grid contract
      // that fills these balanced columns, rather than synthetic pixel coordinates.
      const rows = Number(style.gridTemplateRows.match(/^repeat\((\d+),/)?.[1])
      const tooltips = container.findAllComponents(HelpTooltip)
      expect(Array.from({ length: columns }, (_, column) =>
        tooltips.slice(column * rows, (column + 1) * rows).length
      )).toEqual(columnCounts)
      expect(tooltips.map(tooltip => tooltip.props('content'))).toEqual(
        Array.from({ length: count }, (_, index) => expect.stringContaining(` ${index + 1} |`))
      )
    } else {
      expect(style.gridTemplateRows).toBe('')
    }
    expect(container.classes()).toContain('grid')
    expect(container.classes().filter(name => name.startsWith('grid-cols-'))).toEqual([])
    for (const name of ['max-h-40', 'overflow-y-auto', 'pr-1']) {
      expect(container.classes().includes(name)).toBe(scrollable)
    }
    expect(wrapper.findAllComponents(HelpTooltip)).toHaveLength(count)
    expect(wrapper.get('[data-testid="account-concurrency-row"]').text()).not.toMatch(/\[\d+ IP\]/)
    wrapper.unmount()
  })

  it.each(['empty', 'missing slots', 'missing assignment'])('hides the IP area for %s', (state) => {
    const value = account([])
    if (state === 'missing slots') delete value.proxy_pool_assignment!.proxy_concurrency_slots
    if (state === 'missing assignment') delete value.proxy_pool_assignment
    const wrapper = mount(AccountCapacityCell, { props: { account: value } })

    expect(wrapper.find('[data-testid="proxy-concurrency-slots"]').exists()).toBe(false)
    expect(wrapper.findAllComponents(HelpTooltip)).toHaveLength(0)
    expect(wrapper.get('[data-testid="account-concurrency-row"]').text()).toBe('3/10')
    wrapper.unmount()
  })

  it('updates columns and removes scrolling styles when slot counts change', async () => {
    const wrapper = mount(AccountCapacityCell, { props: { account: account([]) } })
    for (const [count, columns, scrollable] of [
      [51, 5, true], [6, 2, false], [26, 5, true],
      [1, 1, false], [0, 0, false], [10, 2, false],
    ] as const) {
      await wrapper.setProps({ account: account(Array.from({ length: count }, (_, index) => slot(index + 1))) })
      const container = wrapper.find('[data-testid="proxy-concurrency-slots"]')
      expect(container.exists()).toBe(count > 0)
      expect(wrapper.findAllComponents(HelpTooltip)).toHaveLength(count)
      if (count === 0) continue
      expect((container.element as HTMLElement).style.gridTemplateColumns).toBe(`repeat(${columns}, max-content)`)
      expect((container.element as HTMLElement).style.gridAutoFlow).toBe(count <= 10 ? 'column' : 'row')
      expect((container.element as HTMLElement).style.gridTemplateRows).toBe(count <= 10 ? `repeat(${Math.ceil(count / columns)}, max-content)` : '')
      expect(container.classes()).toEqual(scrollable
        ? ['mt-0.5', 'grid', 'gap-0.5', 'max-h-40', 'overflow-y-auto', 'pr-1']
        : ['mt-0.5', 'grid', 'gap-0.5'])
      expect(wrapper.get('[data-testid="account-concurrency-row"]').classes()).toEqual(expect.arrayContaining(['flex', 'items-center', 'justify-center', 'gap-0.5']))
      expect(wrapper.get('[data-testid="account-concurrency-row"]').text()).toBe('3/10')
    }
    wrapper.unmount()
  })

  it.each([['sticky_exempt', '[S]'], ['tiered', '[T]']] as const)('preserves the RPM suffix for %s', (strategy, suffix) => {
    const value = account([slot(101), slot(102)])
    value.platform = 'anthropic'
    value.base_rpm = 20
    value.rpm_strategy = strategy
    const wrapper = mount(AccountCapacityCell, { props: { account: value } })

    const badges = wrapper.findAllComponents(CapacityBadge)
    expect(badges[0].props('suffix')).toBeUndefined()
    expect(badges[badges.length - 1].props('suffix')).toBe(suffix)
    expect(badges[badges.length - 1].text()).toContain(suffix)
    expect(wrapper.text()).not.toMatch(/\[\d+ IP\]/)
    wrapper.unmount()
  })

  it('colors each slot from its own concurrency usage', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          { member_id: 101, current_concurrency: 1, max_concurrency: 3 },
          { member_id: 102, current_concurrency: 0, max_concurrency: 3 }
        ])
      },
      global: { stubs: { QuotaBadge: true } }
    })
    const [, usedSlot, unusedSlot] = wrapper.findAllComponents(CapacityBadge)

    expect(String(usedSlot.props('colorClass'))).toContain('bg-yellow-100')
    expect(String(unusedSlot.props('colorClass'))).toContain('bg-gray-100')
    wrapper.unmount()
  })

  it('marks a slot at its positive limit as full', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          { member_id: 101, current_concurrency: 3, max_concurrency: 3 },
          { member_id: 102, current_concurrency: 0, max_concurrency: 3 }
        ])
      },
      global: { stubs: { QuotaBadge: true } }
    })
    const [, fullSlot, unusedSlot] = wrapper.findAllComponents(CapacityBadge)

    expect(String(fullSlot.props('colorClass'))).toContain('bg-red-100')
    expect(String(unusedSlot.props('colorClass'))).toContain('bg-gray-100')
    wrapper.unmount()
  })

  it('treats an unlimited used slot as warning instead of full', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          { member_id: 101, current_concurrency: 2, max_concurrency: 0 },
          { member_id: 102, current_concurrency: 0, max_concurrency: 0 }
        ])
      },
      global: { stubs: { QuotaBadge: true } }
    })
    const [, usedSlot, unusedSlot] = wrapper.findAllComponents(CapacityBadge)

    expect(String(usedSlot.props('colorClass'))).toContain('bg-yellow-100')
    expect(String(usedSlot.props('colorClass'))).not.toContain('bg-red-100')
    expect(String(unusedSlot.props('colorClass'))).toContain('bg-gray-100')
    wrapper.unmount()
  })

  it('keeps slots with unknown concurrency values gray', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          { member_id: 101, current_concurrency: Number.NaN, max_concurrency: 3 },
          { member_id: 102, current_concurrency: 1, max_concurrency: Number.NaN }
        ])
      },
      global: { stubs: { QuotaBadge: true } }
    })
    const [, unknownCurrentSlot, unknownMaxSlot] = wrapper.findAllComponents(CapacityBadge)

    expect(String(unknownCurrentSlot.props('colorClass'))).toContain('bg-gray-100')
    expect(String(unknownMaxSlot.props('colorClass'))).toContain('bg-gray-100')
    wrapper.unmount()
  })

  it('renders a single assigned slot', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([slot(101, { current_concurrency: 1, max_concurrency: 2 })])
      },
      global: { stubs: { QuotaBadge: true } }
    })

    expect(wrapper.get('[data-testid="proxy-concurrency-slots"]').text()).toContain('1/2')
    expect(wrapper.findAllComponents(HelpTooltip)).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps the original account concurrency badge while appending proxy rows', () => {
    const wrapper = mount(AccountCapacityCell, {
      props: {
        account: account([
          { member_id: 101, current_concurrency: 2, max_concurrency: 3 },
          { member_id: 102, current_concurrency: 1, max_concurrency: 3 }
        ], 6)
      },
      global: { stubs: { QuotaBadge: true } }
    })

    expect(wrapper.findComponent(CapacityBadge).props('max')).toBe(10)
    wrapper.unmount()
  })

  it('keeps unlimited account concurrency unchanged without a full-capacity color', () => {
    const unlimited = account([
      { member_id: 101, current_concurrency: 2, max_concurrency: 0 },
      { member_id: 102, current_concurrency: 1, max_concurrency: 0 }
    ], 0)
    unlimited.concurrency = 0

    const wrapper = mount(AccountCapacityCell, {
      props: { account: unlimited },
      global: { stubs: { QuotaBadge: true } }
    })
    const badge = wrapper.findComponent(CapacityBadge)

    expect(badge.props('max')).toBe(0)
    expect(String(badge.props('colorClass'))).not.toContain('bg-red-100')
    wrapper.unmount()
  })
})
