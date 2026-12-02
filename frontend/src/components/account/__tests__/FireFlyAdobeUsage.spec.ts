import { describe, it, expect, vi, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import FireFlyAdobeUsage from '../FireFlyAdobeUsage.vue'
import zh from '@/i18n/locales/zh'
import type { FireFlyAdobeUsage as Usage } from '@/types'
const snapshot = (extra: Partial<Usage> = {}): Usage => ({ total: 100, used: 120, available: 0, used_percent: 120, plan_cap: 'Pro', credit_pools: [{ name: 'Bonus', total: null, used: 0, available: 0 }], available_until: '2026-09-20T00:00:00Z', resets_at: null, updated_at: '2026-09-18T00:00:00Z', attempted_at: null, stale: false, needs_reauth: false, ...extra })
vi.mock('vue-i18n', () => ({ useI18n: () => ({ locale: ref('zh'), t: (key: string, params?: { count: number }) => {
  const message = key.split('.').reduce<unknown>((value, part) => (value as Record<string, unknown>)?.[part], zh)
  return String(message ?? key).replace('{count}', String(params?.count ?? ''))
} }) }))
const render = (usage: Usage) => mount(FireFlyAdobeUsage, { props: { usage, active: true } })
afterEach(() => vi.useRealTimers())
describe('FireFlyAdobeUsage', () => {
  it('distinguishes missing values and zero, caps only bar width, and keeps errors with credits', async () => {
    const wrapper = render(snapshot({ stale: true, needs_reauth: true, error_code: 'needs_reauth', error: 'Authentication expired' }))
    expect(wrapper.text()).toContain('可用: 0')
    expect(wrapper.text()).toContain('总额度: 未知')
    expect(wrapper.text()).toContain('120%')
    expect(wrapper.get('[data-testid="firefly-progress"]').attributes('style')).toContain('100%')
    expect(wrapper.text()).toContain('重置时间: 未知')
    expect(wrapper.text()).toContain('额度有效至:')
    expect(wrapper.text()).toContain('Authentication expired')
    expect(wrapper.text()).toContain('登录已失效')
    await wrapper.get('[data-testid="firefly-refresh"]').trigger('click')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })
  it('uses one minute clock for multiple rows and never refreshes at expiration', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-18T00:00:00Z'))
    const first = render(snapshot())
    const second = render(snapshot())
    expect(vi.getTimerCount()).toBe(1)
    await vi.advanceTimersByTimeAsync(60000)
    expect(first.text()).toContain('1 分钟前')
    expect(first.emitted('refresh')).toBeUndefined()
    first.unmount()
    second.unmount()
    expect(vi.getTimerCount()).toBe(0)
  })
})
