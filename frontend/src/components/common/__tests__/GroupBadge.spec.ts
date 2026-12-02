import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

import GroupBadge from '../GroupBadge.vue'
import type { GroupPlatform } from '@/types'

const messages: Record<string, string> = {
  'admin.users.daysRemaining': '{days}天',
  'admin.users.remainingDuration': '{days}天{hours}小时',
  'admin.users.remainingHoursMinutes': '{hours}小时{minutes}分钟',
  'admin.users.remainingMinutes': '{minutes}分钟',
  'admin.users.expired': '已过期',
  'groups.subscription': '订阅',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const template = messages[key] ?? key
        return Object.entries(params ?? {}).reduce(
          (text, [name, value]) => text.replaceAll(`{${name}}`, String(value)),
          template,
        )
      },
    }),
  }
})

describe('GroupBadge', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-05-16T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it.each([
    { name: 'subscription', props: { subscriptionType: 'subscription' as const }, values: ['订阅'] },
    { name: 'remaining duration', props: { subscriptionType: 'subscription' as const, daysRemaining: 5 }, values: ['5天'] },
    { name: 'standard rate', props: { rateMultiplier: 2 }, values: ['2x'] },
    { name: 'custom rate', props: { rateMultiplier: 2, userRateMultiplier: 0.6 }, values: ['2x', '0.6x'] },
    { name: 'subscription rate', props: { subscriptionType: 'subscription' as const, rateMultiplier: 2, alwaysShowRate: true }, values: ['2x'] },
    { name: 'unavailable rate', props: { rateMultiplier: 2, unavailable: true }, values: ['2x'] }
  ])('keeps the $name label unshrinkable and on one line', ({ props, values }) => {
    const wrapper = mount(GroupBadge, { props: { name: 'A long group name', ...props } })
    const label = wrapper.get('span.font-semibold')

    expect(label.classes()).toEqual(expect.arrayContaining(['shrink-0', 'whitespace-nowrap']))
    for (const value of values) {
      expect(label.text()).toContain(value)
    }
    wrapper.unmount()
  })

  it('preserves truncated and wrapping group-name modes independently of the label', async () => {
    const name = 'A group name long enough to wrap on narrow screens'
    const wrapper = mount(GroupBadge, {
      props: { name, subscriptionType: 'subscription' }
    })

    expect(wrapper.get('span.truncate').text()).toBe(name)
    expect(wrapper.find('span.whitespace-normal').exists()).toBe(false)

    await wrapper.setProps({ truncate: false })

    expect(wrapper.find('span.truncate').exists()).toBe(false)
    const groupName = wrapper.get('span.whitespace-normal')
    expect(groupName.text()).toBe(name)
    expect(groupName.classes()).toEqual(expect.arrayContaining(['min-w-0', '[overflow-wrap:anywhere]']))
    expect(wrapper.get('span.font-semibold').classes()).toEqual(expect.arrayContaining(['shrink-0', 'whitespace-nowrap']))
    wrapper.unmount()
  })

  it('keeps platform and peak colors unchanged unless unavailable styling is explicitly enabled', () => {
    const wrapper = mount(GroupBadge, {
      props: {
        name: 'OpenAI', platform: 'openai', rateMultiplier: 2,
        peakRateEnabled: true, peakStart: '18:00', peakEnd: '22:00', peakRateMultiplier: 1.5
      }
    })
    expect(wrapper.props('unavailable')).toBe(false)
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['bg-green-50', 'text-green-700', 'dark:bg-green-900/20', 'dark:text-green-400']))
    expect(wrapper.findAll('span.font-semibold')[0]!.classes()).toEqual(expect.arrayContaining(['bg-black/10', 'dark:bg-white/10']))
    expect(wrapper.findAll('span.font-semibold')[1]!.classes()).toEqual(expect.arrayContaining(['bg-amber-100', 'text-amber-700', 'dark:text-amber-300']))
    expect(wrapper.text()).toContain('2x')
    expect(wrapper.classes()).not.toContain('bg-red-100')
    wrapper.unmount()
  })

  it.each(['openai', 'anthropic', 'gemini', 'composite', 'kiro'] as GroupPlatform[])('uses red ordinary badge colors instead of %s platform colors', (platform) => {
    const wrapper = mount(GroupBadge, { props: { name: 'Unavailable group', platform, rateMultiplier: 2, unavailable: true } })
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['bg-red-100', 'text-red-800', 'dark:bg-red-900/30', 'dark:text-red-300']))
    const label = wrapper.get('span.font-semibold')
    expect(label.classes()).toEqual(expect.arrayContaining(['bg-red-200/80', 'text-red-900', 'dark:bg-red-800/50', 'dark:text-red-200']))
    expect(wrapper.text()).toContain('Unavailable group')
    expect(label.text()).toBe('2x')
    const icon = wrapper.get('svg')
    expect(icon.attributes(platform === 'composite' ? 'stroke' : 'fill')).toBe(platform === 'kiro' ? 'none' : 'currentColor')
    expect(icon.classes().some(value => value.startsWith('text-'))).toBe(false)
    if (platform === 'kiro') expect(icon.get('[data-testid="kiro-puppet-body"]').attributes('fill')).toBe('currentColor')
    wrapper.unmount()
  })

  it.each([null, 5, 30])('keeps unavailable subscription labels red with %s days remaining', (daysRemaining) => {
    const wrapper = mount(GroupBadge, {
      props: { name: 'Subscription group', platform: 'openai', subscriptionType: 'subscription', daysRemaining, unavailable: true }
    })
    expect(wrapper.classes()).toContain('text-red-800')
    expect(wrapper.get('span.font-semibold').classes()).toEqual(expect.arrayContaining(['bg-red-200/80', 'text-red-900', 'dark:bg-red-800/50', 'dark:text-red-200']))
    expect(wrapper.text()).toContain(daysRemaining === null ? '订阅' : `${daysRemaining}天`)
    expect(wrapper.find('[class*="emerald"]').exists()).toBe(false)
    expect(wrapper.find('[class*="amber"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('uses red for custom and peak rate labels without dropping their values or tooltip', async () => {
    const wrapper = mount(GroupBadge, {
      props: {
        name: 'Rated subscription', platform: 'anthropic', subscriptionType: 'subscription',
        rateMultiplier: 2, userRateMultiplier: 0.6, alwaysShowRate: true,
        peakRateEnabled: true, peakStart: '18:00', peakEnd: '22:00', peakRateMultiplier: 1.5,
        unavailable: true
      }
    })
    expect(wrapper.get('.line-through').text()).toBe('2x')
    expect(wrapper.get('.font-bold').text()).toBe('0.6x')
    const labels = wrapper.findAll('span.font-semibold')
    expect(labels).toHaveLength(2)
    for (const label of labels) {
      expect(label.classes()).toEqual(expect.arrayContaining(['bg-red-200/80', 'text-red-900', 'dark:bg-red-800/50', 'dark:text-red-200']))
    }
    expect(labels[1]!.text()).toBe('18:00-22:00 ×1.5')
    expect(labels[1]!.attributes('title')).toBe('common.peakRateTooltip')
    await wrapper.setProps({ unavailable: false })
    expect(wrapper.classes()).toContain('bg-orange-100')
    expect(labels[0]!.classes()).toContain('bg-orange-200/60')
    expect(labels[1]!.classes()).toContain('bg-amber-100')
    wrapper.unmount()
  })

  it('keeps the existing rate visibility behavior for unavailable badges', () => {
    const wrapper = mount(GroupBadge, {
      props: { name: 'Unavailable group', platform: 'openai', rateMultiplier: 2, unavailable: true, showRate: false, peakRateEnabled: true, peakStart: '18:00', peakEnd: '22:00' }
    })
    expect(wrapper.text()).toBe('Unavailable group')
    expect(wrapper.find('span.font-semibold').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows minutes for subscription badges expiring within 24 hours', () => {
    const wrapper = mount(GroupBadge, {
      props: {
        name: 'OpenAI Pro',
        platform: 'openai',
        subscriptionType: 'subscription',
        rateMultiplier: 1,
        expiresAt: '2026-05-16T05:30:00Z',
      },
      global: {
        stubs: {
          PlatformIcon: true,
        },
      },
    })

    expect(wrapper.text()).toContain('5小时30分钟')
    expect(wrapper.text()).not.toContain('1天')
  })
})
