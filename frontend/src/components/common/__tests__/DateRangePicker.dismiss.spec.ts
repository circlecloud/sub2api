import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import DateRangePicker from '../DateRangePicker.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: ref('en') }) }))
let wrapper: ReturnType<typeof mount<typeof DateRangePicker>>
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date(2026, 8, 13, 12)) })
afterEach(() => { wrapper?.unmount(); vi.useRealTimers() })

async function chooseDraft() {
  wrapper = mount(DateRangePicker, {
    props: {
      startDate: '2026-09-13', endDate: '2026-09-13',
      'onUpdate:startDate': (startDate: string) => { void wrapper.setProps({ startDate }) },
      'onUpdate:endDate': (endDate: string) => { void wrapper.setProps({ endDate }) },
    },
    global: { stubs: { Teleport: true } },
  })
  await wrapper.get('.date-picker-trigger').trigger('click')
  await wrapper.findAll('.date-picker-preset').find(node => node.text() === 'dates.last7Days')!.trigger('click')
}

describe('DateRangePicker unapplied changes', () => {
  it.each(['outside', 'escape', 'toggle'])('discards draft dates when dismissed with %s', async (method) => {
    await chooseDraft()
    if (method === 'outside') document.body.click()
    else if (method === 'escape') document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    else await wrapper.get('.date-picker-trigger').trigger('click')
    await nextTick()
    expect(wrapper.emitted('change')).toBeUndefined()
    expect(wrapper.get('.date-picker-trigger').text()).toContain('dates.today')
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(wrapper.findAll<HTMLInputElement>('input[type="date"]').map(input => input.element.value))
      .toEqual(['2026-09-13', '2026-09-13'])
  })

  it.each(['outside', 'escape', 'toggle'])('discards minute-precision drafts on %s while retaining parent values', async method => {
    wrapper = mount(DateRangePicker, {
      props: { showTime: true, startDate: '2026-09-10T09:05', endDate: '2026-09-11T18:45' },
      global: { stubs: { Teleport: true } }
    })
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.findAll('input')[0]!.setValue('2026-09-10T10:30')
    if (method === 'outside') document.body.click()
    else if (method === 'escape') document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    else await wrapper.get('.date-picker-trigger').trigger('click')
    await nextTick()
    expect(wrapper.emitted('change')).toBeUndefined()
    expect(wrapper.get('.date-picker-trigger').text()).toContain('2026-09-10 09:05')
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(wrapper.findAll<HTMLInputElement>('input').map(input => input.element.value))
      .toEqual(['2026-09-10T09:05', '2026-09-11T18:45'])
  })

  it.each(['outside', 'escape', 'toggle'])('clears an explicit datetime preset after %s dismissal and reopening', async method => {
    wrapper = mount(DateRangePicker, {
      props: { showTime: true, startDate: '2026-09-12T12:00', endDate: '2026-09-13T12:00' },
      global: { stubs: { Teleport: true } }
    })
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'dates.last24Hours')!.trigger('click')
    if (method === 'outside') document.body.click()
    else if (method === 'escape') document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    else await wrapper.get('.date-picker-trigger').trigger('click')
    await nextTick()
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(wrapper.get('.date-picker-trigger').text()).toContain('dates.last24Hours')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-09-12T12:00', endDate: '2026-09-13T12:00', preset: null }]])
  })

  it('synchronizes both datetime endpoints from the parent while editing and after Apply', async () => {
    wrapper = mount(DateRangePicker, {
      props: {
        showTime: true, startDate: '2026-09-10T09:05', endDate: '2026-09-11T18:45',
        'onUpdate:startDate': (startDate: string) => { void wrapper.setProps({ startDate }) },
        'onUpdate:endDate': (endDate: string) => { void wrapper.setProps({ endDate }) }
      },
      global: { stubs: { Teleport: true } }
    })
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.setProps({ startDate: '2026-09-13T00:00', endDate: '2026-09-14T00:00' })
    expect(wrapper.get('.date-picker-trigger').text()).toContain('dates.today')
    await wrapper.findAll('input')[0]!.setValue('2026-09-13T12:30')
    await wrapper.findAll('input')[1]!.setValue('2026-09-13T12:31')
    await wrapper.get('.date-picker-apply').trigger('click')
    await nextTick()
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-09-13T12:30', endDate: '2026-09-13T12:31', preset: null }]])
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(wrapper.findAll<HTMLInputElement>('input').map(input => input.element.value))
      .toEqual(['2026-09-13T12:30', '2026-09-13T12:31'])
    await wrapper.setProps({ showTime: false, startDate: '2026-09-13', endDate: '2026-09-13' })
    expect(wrapper.findAll('input[type="date"]')).toHaveLength(2)
    expect(wrapper.get('.date-picker-trigger').text()).toContain('dates.today')
  })

  it('retains a newly applied range after the parent accepts both updates', async () => {
    await chooseDraft()
    await wrapper.get('.date-picker-apply').trigger('click')
    await nextTick()
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-09-07', endDate: '2026-09-13', preset: '7days' }]])
    expect(wrapper.get('.date-picker-trigger').text()).toContain('dates.last7Days')
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(wrapper.findAll<HTMLInputElement>('input[type="date"]').map(input => input.element.value))
      .toEqual(['2026-09-07', '2026-09-13'])
  })
})
