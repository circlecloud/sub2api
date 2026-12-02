import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import DateRangePicker from '../DateRangePicker.vue'
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: ref('en') }) }))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date(2026, 8, 30, 23, 59)) })
afterEach(() => vi.useRealTimers())
async function reopenNextDay() {
  const w = mount(DateRangePicker, { props: { startDate: '2026-09-30', endDate: '2026-09-30' }, global: { stubs: { Icon: true, Teleport: true } } })
  await w.get('.date-picker-trigger').trigger('click')
  expect(w.findAll('input[type="date"]')[1].attributes('max')).toBe('2026-10-01')
  await w.get('.date-picker-trigger').trigger('click')
  vi.setSystemTime(new Date(2026, 9, 1, 0, 1))
  await w.get('.date-picker-trigger').trigger('click')
  return w
}
describe('date presets after midnight', () => {
  it.each([
    ['dates.today', '2026-10-01'],
    ['dates.last7Days', '2026-09-25'],
    ['dates.thisMonth', '2026-10-01'],
  ])('refreshes %s when the page stays mounted overnight', async (label, startDate) => {
    const w = await reopenNextDay()
    await w.findAll('.date-picker-preset').find(b => b.text() === label)!.trigger('click')
    await w.get('.date-picker-apply').trigger('click')
    expect(w.emitted('change')?.[0]?.[0]).toMatchObject({ startDate, endDate: '2026-10-01' })
  })
  it('updates both inline date maxima after midnight and retains the start-date minimum', async () => {
    const w = mount(DateRangePicker, {
      props: { inline: true, startDate: '2026-09-30', endDate: '' },
      global: { stubs: { Icon: true, Teleport: true } },
    })
    const inputs = () => w.findAll('input[type="date"]')
    expect(inputs()).toHaveLength(2)
    expect(inputs().map(input => input.attributes('max'))).toEqual(['2026-10-01', '2026-10-01'])
    expect(inputs()[1].attributes('min')).toBe('2026-09-30')

    vi.setSystemTime(new Date(2026, 9, 1, 0, 1))
    await w.setProps({ startDate: '2026-10-01' })
    expect(inputs().map(input => input.attributes('max'))).toEqual(['2026-10-02', '2026-10-02'])
    expect(inputs()[1].attributes('min')).toBe('2026-10-01')

    await w.setProps({ endDate: '2026-10-01' })
    expect(inputs()[0].attributes('max')).toBe('2026-10-01')
    expect(inputs()[1].attributes('max')).toBe('2026-10-02')
    expect(inputs()[1].attributes('min')).toBe('2026-10-01')
  })

  it.each([false, true])('refreshes an inline calendar at local midnight without parent updates (showTime=%s)', async showTime => {
    const suffix = showTime ? 'T00:00' : ''
    const w = mount(DateRangePicker, {
      props: { inline: true, showTime, startDate: `2026-09-30${suffix}`, endDate: '' },
      global: { stubs: { Icon: true } }
    })
    expect(w.findAll('input')[1]!.attributes('max')).toBe(showTime ? '2026-10-01T23:59' : '2026-10-01')
    await vi.advanceTimersByTimeAsync(60_001)
    expect(w.findAll('input')[1]!.attributes('max')).toBe(showTime ? '2026-10-02T23:59' : '2026-10-02')
    await w.findAll('.date-picker-preset').find(button => button.text() === 'dates.today')!.trigger('click')
    await w.get('.date-picker-apply').trigger('click')
    expect(w.emitted('change')?.[0]?.[0]).toEqual({
      startDate: `2026-10-01${suffix}`,
      endDate: showTime ? '2026-10-02T00:00' : '2026-10-01',
      preset: 'today'
    })
  })

  it('recognizes yesterday after an applied full-day time range crosses midnight', async () => {
    const w = mount(DateRangePicker, {
      props: { showTime: true, startDate: '2026-09-30T00:00', endDate: '2026-10-01T00:00' },
      global: { stubs: { Icon: true, Teleport: true } }
    })
    expect(w.get('.date-picker-trigger').text()).toContain('dates.today')
    await vi.advanceTimersByTimeAsync(60_001)
    expect(w.get('.date-picker-trigger').text()).toContain('dates.yesterday')
    await w.get('.date-picker-trigger').trigger('click')
    await w.findAll('.date-picker-preset').find(button => button.text() === 'dates.thisMonth')!.trigger('click')
    await w.get('.date-picker-apply').trigger('click')
    expect(w.emitted('change')?.[0]?.[0]).toEqual({ startDate: '2026-10-01T00:00', endDate: '2026-10-02T00:00', preset: 'thisMonth' })
  })

  it('clears its midnight refresh timer on unmount', () => {
    const clear = vi.spyOn(globalThis, 'clearTimeout')
    const w = mount(DateRangePicker, {
      props: { inline: true, startDate: '', endDate: '' },
      global: { stubs: { Icon: true } }
    })
    w.unmount()
    expect(clear).toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(0)
    clear.mockRestore()
  })

  it('updates the maximum selectable date when reopened', async () => {
    const w = await reopenNextDay()
    expect(w.findAll('input[type="date"]')[1].attributes('max')).toBe('2026-10-02')
  })
})
