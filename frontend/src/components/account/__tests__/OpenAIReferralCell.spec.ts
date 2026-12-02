import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpenAIReferralCell from '../OpenAIReferralCell.vue'
import type { Account } from '@/types'
import type { OpenAIReferralEligibility, OpenAIReferralRefreshResult } from '@/types/openaiReferrals'
import { refreshOpenAIQuota, refreshOpenAIReferrals, sendOpenAIReferralInvite } from '@/api/admin/accounts'

vi.mock('@/api/admin/accounts', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/admin/accounts')>(),
  refreshOpenAIQuota: vi.fn(), refreshOpenAIReferrals: vi.fn(), sendOpenAIReferralInvite: vi.fn()
}))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${Object.values(params).join(',')}` : key })
}))

const eligibility: OpenAIReferralEligibility = {
  should_show: true, remaining_send_capacity: 3, remaining_reward_capacity: 2,
  requires_explicit_confirmation: true, program_id: 'codex_referral_consumer', available_invites: 2,
  fetched_at: 1770000000, title: 'Test offer', rules: ['Test eligibility rule'],
}
const account = (overrides: Partial<Account> = {}) => ({
  id: 1, name: 'Test account', platform: 'openai', type: 'oauth',
  ...overrides,
}) as Account
const mountCell = (value = account()) => mount(OpenAIReferralCell, {
  props: { account: value }, global: { stubs: { teleport: true } },
})
const openWithoutRefresh = async (wrapper: ReturnType<typeof mountCell>) => {
  await wrapper.get('[data-testid="referral-open"]').trigger('click')
  await flushPromises()
}
const open = async (wrapper: ReturnType<typeof mountCell>) => {
  await openWithoutRefresh(wrapper)
  await wrapper.get('[data-testid="referral-refresh"]').trigger('click')
  await flushPromises()
}
const completeForm = async (wrapper: ReturnType<typeof mountCell>) => {
  await wrapper.get('[data-testid="referral-email"]').setValue('friend@example.com')
  await wrapper.get('[data-testid="referral-consent"]').setValue(true)
}

beforeEach(() => {
  vi.mocked(refreshOpenAIQuota).mockReset()
  vi.mocked(refreshOpenAIReferrals).mockReset().mockResolvedValue({ eligibility: { ...eligibility }, cache_persisted: true })
  vi.mocked(sendOpenAIReferralInvite).mockReset()
})

describe('OpenAIReferralCell live queries and lifecycle', () => {
  const cached = (balance: string) => account({ extra: { codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance }, fetched_at: 1 } } })
  const value = (wrapper: ReturnType<typeof mountCell>) => wrapper.get('[data-testid="codex-credits-value"]').text()

  it('rehydrates same-id points while keeping invitation state intact', async () => {
    const wrapper = mountCell(cached('100'))
    await openWithoutRefresh(wrapper)
    await wrapper.setProps({ account: cached('80') })
    expect(value(wrapper)).toContain('80')
    expect(wrapper.find('[data-testid="referral-refresh"]').exists()).toBe(true)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(refreshOpenAIReferrals).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('preserves unpersisted live points and warning against old props', async () => {
    const wrapper = mountCell(cached('100'))
    await openWithoutRefresh(wrapper)
    const live = { fetched_at: 2, cache_persisted: true, credits_cache_persisted: false, credits: { has_credits: true, unlimited: false, balance: '90' } }
    vi.mocked(refreshOpenAIQuota).mockResolvedValue(live)
    await wrapper.get('[data-testid="codex-credits"]').trigger('click')
    await flushPromises()
    await wrapper.setProps({ account: cached('100') })
    expect(value(wrapper)).toContain('90')
    expect(wrapper.text()).toContain('admin.accounts.openaiQuotaReset.pointsCachePersistFailed')
    wrapper.unmount()
  })

  it.each(['resolve', 'reject'])('ignores late points %s across A to B to A', async outcome => {
    let resolve!: (value: Awaited<ReturnType<typeof refreshOpenAIQuota>>) => void
    let reject!: (reason: Error) => void
    vi.mocked(refreshOpenAIQuota).mockImplementationOnce(() => new Promise((yes, no) => { resolve = yes; reject = no }))
    const wrapper = mountCell(cached('100'))
    await openWithoutRefresh(wrapper)
    await wrapper.get('[data-testid="codex-credits"]').trigger('click')
    await wrapper.setProps({ account: { ...cached('80'), id: 2 } })
    await wrapper.setProps({ account: cached('70') })
    await openWithoutRefresh(wrapper)
    if (outcome === 'resolve') resolve({ fetched_at: 1, cache_persisted: true, credits_cache_persisted: true, credits: { has_credits: true, unlimited: false, balance: '999' } })
    else reject(new Error('stale points error'))
    await flushPromises()
    expect(value(wrapper)).toContain('70')
    expect(wrapper.text()).not.toContain('stale points error')
    wrapper.unmount()
  })
})

describe('OpenAIReferralCell', () => {
  it.each([
    { type: 'web' },
    { type: 'oauth' },
    { type: 'oauth', parent_account_id: 100, upstream_protocol: 'excel' }
  ] as const)('$type hydrates canonical invitation and credits', async (identity) => {
    const prefix = ''
    const other = 'openai_oauth_'
    const make = (count: number, balance: string) => account({ ...identity, extra: {
      [`${prefix}codex_referral_snapshot`]: { ...eligibility, available_invites: count },
      [`${prefix}codex_credits_snapshot`]: { credits: { has_credits: true, unlimited: false, balance }, fetched_at: 1 },
      [`${other}codex_referral_snapshot`]: { ...eligibility, available_invites: 99 },
      [`${other}codex_credits_snapshot`]: { credits: { has_credits: true, unlimited: false, balance: '999' }, fetched_at: 1 }
    } })
    const initial = make(2, '73')
    const original = JSON.stringify(initial)
    const wrapper = mountCell(initial)
    await openWithoutRefresh(wrapper)
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available 2')
    expect(wrapper.get('[data-testid="codex-credits-value"]').text()).toContain('73')
    const updated = make(3, '81')
    await wrapper.setProps({ account: updated })
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available 3')
    expect(wrapper.get('[data-testid="codex-credits-value"]').text()).toContain('81')
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    expect(JSON.stringify(initial)).toBe(original)
    wrapper.unmount()
    const reloaded = mountCell(updated)
    await openWithoutRefresh(reloaded)
    expect(reloaded.text()).toContain('admin.accounts.openaiReferral.available 3')
    expect(reloaded.get('[data-testid="codex-credits-value"]').text()).toContain('81')
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(refreshOpenAIReferrals).not.toHaveBeenCalled()
    reloaded.unmount()
  })

  it.each(['web', 'oauth'] as const)('%s treats historical-only resources as unknown', async (type) => {
    const wrapper = mountCell(account({ type, extra: {
      openai_oauth_codex_referral_snapshot: eligibility,
      openai_oauth_codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance: '999' }, fetched_at: 1 }
    } }))
    await openWithoutRefresh(wrapper)
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available —')
    expect(wrapper.get('[data-testid="codex-credits-value"]').text()).toContain('—')
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('Web keeps live responses over older canonical snapshots', async () => {
    const type = 'web'
    const snapshot = account({ type, extra: {
      codex_referral_snapshot: { ...eligibility, available_invites: 9 },
      codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance: '999' }, fetched_at: 1 }
    } })
    const wrapper = mountCell(snapshot)
    await open(wrapper)
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({ fetched_at: 2, cache_persisted: true, credits: { has_credits: true, unlimited: false, balance: '80' } })
    await wrapper.get('[data-testid="codex-credits"]').trigger('click')
    await flushPromises()
    await wrapper.setProps({ account: JSON.parse(JSON.stringify(snapshot)) })
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available 2')
    expect(wrapper.get('[data-testid="codex-credits-value"]').text()).toContain('80')
    wrapper.unmount()
  })

  it('Web uses existing referral resources with explicit consent', async () => {
    const type = 'web'
    const value = account({ id: 8, type, extra: { codex_referral_snapshot: { ...eligibility } } })
    const original = JSON.stringify(value)
    const wrapper = mountCell(value)
    expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    expect(refreshOpenAIReferrals).not.toHaveBeenCalled()
    await openWithoutRefresh(wrapper)
    expect(refreshOpenAIReferrals).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="referral-refresh"]').trigger('click')
    await flushPromises()
    expect(refreshOpenAIReferrals).toHaveBeenCalledWith(8)
    await wrapper.get('[data-testid="referral-email"]').setValue('friend@example.com')
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form').trigger('submit')
    expect(sendOpenAIReferralInvite).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="referral-consent"]').setValue(true)
    await wrapper.get('form').trigger('submit')
    expect(sendOpenAIReferralInvite).toHaveBeenCalledWith(8, { email: 'friend@example.com', confirmed: true, program_id: eligibility.program_id })
    expect(JSON.stringify(value)).toBe(original)
    wrapper.unmount()
  })
  it('Excel影子通过自身ID查询发送邀请并保留显式确认', async () => {
    const wrapper = mountCell(account({ id: 7, parent_account_id: 100, upstream_protocol: 'excel' }))
    await open(wrapper)
    expect(refreshOpenAIReferrals).toHaveBeenCalledWith(7)
    expect(wrapper.text()).not.toContain('admin.accounts.excelSharedResourceHint')
    await wrapper.get('[data-testid="referral-email"]').setValue('friend@example.com')
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    await completeForm(wrapper)
    await wrapper.get('form').trigger('submit')
    expect(sendOpenAIReferralInvite).toHaveBeenCalledWith(7, expect.objectContaining({ confirmed: true, email: 'friend@example.com' }))
    wrapper.unmount()
  })
  it('shows and refreshes Codex points inside the invitation dialog', async () => {
    vi.mocked(refreshOpenAIQuota).mockResolvedValue({
      credits: { has_credits: true, unlimited: false, balance: '123.45' },
      fetched_at: 1770000000, cache_persisted: true, credits_cache_persisted: true,
    })
    const wrapper = mountCell()
    await open(wrapper)
    const points = wrapper.get('[data-testid="codex-credits"]')
    expect(wrapper.get('[data-testid="codex-credits-value"]').text()).toContain('—')
    await points.trigger('click')
    await flushPromises()
    expect(refreshOpenAIQuota).toHaveBeenCalledWith(1)
    expect(wrapper.get('[data-testid="codex-credits-value"]').text()).toContain('123.45')
    wrapper.unmount()
  })
  it('shows cached capacity without refreshing when opening the form', async () => {
    const wrapper = mountCell(account({ extra: { codex_referral_snapshot: eligibility } }))
    expect(wrapper.find('[data-testid="referral-count"]').exists()).toBe(false)
    expect(refreshOpenAIReferrals).not.toHaveBeenCalled()
    await openWithoutRefresh(wrapper)
    expect(refreshOpenAIReferrals).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available 2')
    expect(wrapper.text()).toContain('Test account')
    expect(wrapper.text()).toContain('Test eligibility rule')
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    expect(sendOpenAIReferralInvite).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('requires a valid email and consent, and clears consent when the recipient changes', async () => {
    const wrapper = mountCell()
    await open(wrapper)
    await wrapper.get('[data-testid="referral-email"]').setValue('invalid')
    await wrapper.get('[data-testid="referral-consent"]').setValue(true)
    await wrapper.get('form').trigger('submit')
    expect(sendOpenAIReferralInvite).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="referral-email"]').setValue('friend@example.com')
    expect((wrapper.get('[data-testid="referral-consent"]').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="referral-consent"]').setValue(true)
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it.each([0, null])('blocks sends when remaining capacity is %s', async (capacity) => {
    vi.mocked(refreshOpenAIReferrals).mockResolvedValue({ eligibility: { ...eligibility, available_invites: capacity }, cache_persisted: true })
    const wrapper = mountCell()
    await open(wrapper)
    await completeForm(wrapper)
    await wrapper.get('form').trigger('submit')
    expect(sendOpenAIReferralInvite).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.unavailable')
    wrapper.unmount()
  })

  it('sends once and displays the recipient and refreshed count', async () => {
    vi.mocked(sendOpenAIReferralInvite).mockResolvedValue({
      sent: true, email: 'friend@example.com', eligibility: { ...eligibility, available_invites: 1 }, cache_persisted: true, refresh_failed: false,
    })
    const wrapper = mountCell()
    await open(wrapper)
    await completeForm(wrapper)
    await wrapper.get('form').trigger('submit')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(sendOpenAIReferralInvite).toHaveBeenCalledTimes(1)
    expect(sendOpenAIReferralInvite).toHaveBeenCalledWith(1, { email: 'friend@example.com', program_id: 'codex_referral_consumer', confirmed: true })
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.sent:friend@example.com')
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available 1')
    expect((wrapper.get('[data-testid="referral-email"]').element as HTMLInputElement).value).toBe('')
    wrapper.unmount()
  })

  it('keeps send success when the capacity refresh fails and disables another send', async () => {
    vi.mocked(sendOpenAIReferralInvite).mockResolvedValue({ sent: true, email: 'friend@example.com', eligibility: null, cache_persisted: true, refresh_failed: true })
    const wrapper = mountCell()
    await open(wrapper)
    await completeForm(wrapper)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.sent:friend@example.com')
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.refreshFailed')
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.available —')
    await completeForm(wrapper)
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('does not automatically retry an uncertain send', async () => {
    vi.mocked(sendOpenAIReferralInvite).mockRejectedValue({ reason: 'OPENAI_REFERRAL_SEND_UNKNOWN' })
    const wrapper = mountCell()
    await open(wrapper)
    await completeForm(wrapper)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.openaiReferral.sendUnknown')
    expect(sendOpenAIReferralInvite).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="referral-send"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('prevents sending from a shadow account', () => {
    const wrapper = mountCell(account({ parent_account_id: 100 }))
    expect(wrapper.get('[data-testid="referral-open"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="referral-open"]').attributes('title')).toContain('shadowHint')
    wrapper.unmount()
  })

  it('does not apply a pending query to a different account', async () => {
    let resolve!: (value: OpenAIReferralRefreshResult) => void
    vi.mocked(refreshOpenAIReferrals).mockReturnValue(new Promise((done) => { resolve = done }))
    const wrapper = mountCell()
    await wrapper.get('[data-testid="referral-open"]').trigger('click')
    await wrapper.setProps({ account: account({ id: 2 }) })
    resolve({ eligibility, cache_persisted: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="referral-count"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="referral-open"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
