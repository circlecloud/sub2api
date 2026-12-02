import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'

import DateRangePicker from '../DateRangePicker.vue'

enableAutoUnmount(afterEach)
afterEach(() => {
  document.body.innerHTML = ''
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const messages: Record<string, string> = {
  'dates.today': 'Today',
  'dates.yesterday': 'Yesterday',
  'dates.last24Hours': 'Last 24 Hours',
  'dates.last7Days': 'Last 7 Days',
  'dates.last14Days': 'Last 14 Days',
  'dates.last30Days': 'Last 30 Days',
  'dates.thisMonth': 'This Month',
  'dates.lastMonth': 'Last Month',
  'dates.startDate': 'Start Date',
  'dates.endDate': 'End Date',
  'dates.startDateTime': 'Start Date and Time',
  'dates.endDateTime': 'End Date and Time',
  'dates.invalidDateRange': 'Enter a valid date range',
  'dates.invalidDateTimeRange': 'Enter a valid date and time range',
  'dates.apply': 'Apply',
  'dates.selectDateRange': 'Select date range',
  'dates.selectDateTimeRange': 'Select date and time range'
}

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => messages[key] ?? key,
    locale: ref('en')
  })
}))

const formatLocalDate = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

describe('DateRangePicker', () => {
  it('uses last 24 hours as the default recognized preset', () => {
    const now = new Date()
    const yesterday = new Date(now.getTime() - 24 * 60 * 60 * 1000)

    const wrapper = mount(DateRangePicker, {
      props: {
        startDate: formatLocalDate(yesterday),
        endDate: formatLocalDate(now)
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true
        }
      }
    })

    expect(wrapper.text()).toContain('Last 24 Hours')
  })

  it('continues emitting an automatically recognized date-only preset without selecting it again', async () => {
    const today = formatLocalDate(new Date())
    const wrapper = mount(DateRangePicker, {
      props: { startDate: today, endDate: today, inline: true },
      global: { stubs: { Icon: true } }
    })
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate: today, endDate: today, preset: 'today' }]])
  })

  it('emits range updates with last24Hours preset when applied', async () => {
    const now = new Date()
    const today = formatLocalDate(now)

    const wrapper = mount(DateRangePicker, {
      props: {
        startDate: today,
        endDate: today
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true
        }
      }
    })

    await wrapper.find('.date-picker-trigger').trigger('click')
    const presetButton = wrapper.findAll('.date-picker-preset').find((node) =>
      node.text().includes('Last 24 Hours')
    )
    expect(presetButton).toBeDefined()

    await presetButton!.trigger('click')
    await wrapper.find('.date-picker-apply').trigger('click')

    const nowAfterClick = new Date()
    const yesterdayAfterClick = new Date(nowAfterClick.getTime() - 24 * 60 * 60 * 1000)
    const expectedStart = formatLocalDate(yesterdayAfterClick)
    const expectedEnd = formatLocalDate(nowAfterClick)

    expect(wrapper.emitted('update:startDate')?.[0]).toEqual([expectedStart])
    expect(wrapper.emitted('update:endDate')?.[0]).toEqual([expectedEnd])
    expect(wrapper.emitted('change')?.[0]).toEqual([
      {
        startDate: expectedStart,
        endDate: expectedEnd,
        preset: 'last24Hours'
      }
    ])
  })
})

describe('DateRangePicker minute-precision mode', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 8, 13, 12, 34, 56, 789))
  })
  afterEach(() => vi.useRealTimers())

  const mountTimePicker = (startDate = '2026-09-10T09:05', endDate = '2026-09-11T18:45', inline = true) => mount(DateRangePicker, {
    props: { startDate, endDate, inline, showTime: true },
    global: { stubs: { Icon: true, Teleport: true } }
  })

  it('uses labeled native datetime-local inputs with one-minute steps and keeps the event shape', async () => {
    const wrapper = mountTimePicker()
    const inputs = wrapper.findAll<HTMLInputElement>('input')
    expect(inputs.map(input => input.attributes('type'))).toEqual(['datetime-local', 'datetime-local'])
    expect(inputs.map(input => input.attributes('step'))).toEqual(['60', '60'])
    expect(wrapper.findAll('label').map(label => label.text())).toEqual(['Start Date and Time', 'End Date and Time'])
    expect(inputs[0]!.attributes('max')).toBe('2026-09-11T18:45')
    expect(inputs[1]!.attributes('min')).toBe('2026-09-10T09:05')
    await inputs[0]!.setValue('2026-09-11T10:05')
    await inputs[1]!.setValue('2026-09-11T10:06')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('update:startDate')).toEqual([['2026-09-11T10:05']])
    expect(wrapper.emitted('update:endDate')).toEqual([['2026-09-11T10:06']])
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-09-11T10:05', endDate: '2026-09-11T10:06', preset: null }]])
    expect(wrapper.find('.date-picker-dropdown-inline').exists()).toBe(true)
  })

  it('shows full custom datetime endpoints as separate unbroken spans in the trigger', () => {
    const wrapper = mountTimePicker(undefined, undefined, false)
    expect(wrapper.findAll('.date-picker-value-endpoint').map(endpoint => endpoint.text()))
      .toEqual(['2026-09-10 09:05', '- 2026-09-11 18:45'])
  })

  it('recognizes and emits a rolling 24 hours rounded down to the current minute', async () => {
    const wrapper = mountTimePicker('2026-09-12T12:34', '2026-09-13T12:34', false)
    expect(wrapper.get('.date-picker-trigger').text()).toContain('Last 24 Hours')
    await wrapper.get('.date-picker-trigger').trigger('click')
    vi.setSystemTime(new Date(2026, 8, 13, 12, 39, 12))
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-09-12T12:39', endDate: '2026-09-13T12:39', preset: 'last24Hours' }]])
  })

  it('keeps auto-recognized datetime presets as highlights until the user explicitly selects one', async () => {
    // In New York these local values also describe a known 25-hour range across the repeated hour.
    vi.setSystemTime(new Date(2026, 10, 2, 1, 30))
    const wrapper = mountTimePicker('2026-11-01T01:30', '2026-11-02T01:30', false)
    expect(wrapper.get('.date-picker-trigger').text()).toContain('Last 24 Hours')
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.classes()).toContain('date-picker-preset-active')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-11-01T01:30', endDate: '2026-11-02T01:30', preset: null }]])
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')![1]).toEqual([{ startDate: '2026-11-01T01:30', endDate: '2026-11-02T01:30', preset: 'last24Hours' }])
  })

  it('clears an explicit preset after manual input even when the values match the preset again', async () => {
    const wrapper = mountTimePicker()
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.trigger('click')
    const start = wrapper.findAll('input')[0]!
    await start.setValue('2026-09-12T12:33')
    await start.setValue('2026-09-12T12:34')
    expect(wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.classes()).toContain('date-picker-preset-active')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')![0]).toEqual([{ startDate: '2026-09-12T12:34', endDate: '2026-09-13T12:34', preset: null }])
  })

  it('consumes an explicit inline preset on Apply and clears it on parent synchronization', async () => {
    const wrapper = mountTimePicker()
    const chooseRolling = () => wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.trigger('click')
    await chooseRolling()
    await wrapper.get('.date-picker-apply').trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect((wrapper.emitted('change')![0]![0] as { preset: string | null }).preset).toBe('last24Hours')
    expect((wrapper.emitted('change')![1]![0] as { preset: string | null }).preset).toBeNull()
    await chooseRolling()
    await wrapper.setProps({ startDate: '2026-09-12T12:34', endDate: '2026-09-13T12:34' })
    await wrapper.get('.date-picker-apply').trigger('click')
    expect((wrapper.emitted('change')![2]![0] as { preset: string | null }).preset).toBeNull()
  })

  it.each([
    ['Today', '2026-09-13T00:00', '2026-09-14T00:00', 'today'],
    ['Yesterday', '2026-09-12T00:00', '2026-09-13T00:00', 'yesterday'],
    ['Last 7 Days', '2026-09-07T00:00', '2026-09-14T00:00', '7days'],
    ['Last 14 Days', '2026-08-31T00:00', '2026-09-14T00:00', '14days'],
    ['Last 30 Days', '2026-08-15T00:00', '2026-09-14T00:00', '30days'],
    ['This Month', '2026-09-01T00:00', '2026-09-14T00:00', 'thisMonth'],
    ['Last Month', '2026-08-01T00:00', '2026-09-01T00:00', 'lastMonth']
  ])('converts %s into an end-exclusive local calendar range', async (label, startDate, endDate, preset) => {
    const wrapper = mountTimePicker()
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === label)!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate, endDate, preset }]])
  })

  it.each([
    ['', '2026-09-13T12:34'],
    ['2026-09-12T12:34', ''],
    ['2026-09-13T12:34', '2026-09-13T12:34'],
    ['2026-09-13T12:35', '2026-09-13T12:34'],
    ['2026-02-30T12:00', '2026-03-02T12:00'],
    ['2026-09-12T24:00', '2026-09-14T12:00'],
    ['2026-09-12T12:00:01', '2026-09-14T12:00'],
    ['2026-09-12T12:00Z', '2026-09-14T12:00'],
    ['2026-09-12', '2026-09-14']
  ])('does not apply invalid or incomplete datetime endpoints %s / %s', async (start, end) => {
    const wrapper = mountTimePicker(start, end)
    expect(wrapper.get('.date-picker-apply').attributes('disabled')).toBeDefined()
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toBeUndefined()
    expect(wrapper.emitted('update:startDate')).toBeUndefined()
    if (start && end) expect(wrapper.get('[role="alert"]').text()).toBe('Enter a valid date and time range')
  })

  it('retains the inclusive same-day date-only contract without a time step', async () => {
    const wrapper = mount(DateRangePicker, {
      props: { inline: true, startDate: '2026-09-11', endDate: '2026-09-11' },
      global: { stubs: { Icon: true } }
    })
    expect(wrapper.findAll('input').map(input => input.attributes('type'))).toEqual(['date', 'date'])
    expect(wrapper.findAll('input').map(input => input.attributes('step'))).toEqual([undefined, undefined])
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-09-11', endDate: '2026-09-11', preset: null }]])
    await wrapper.setProps({ startDate: '2026-02-30' })
    expect(wrapper.get('.date-picker-apply').attributes('disabled')).toBeDefined()
  })

  it.each([[2026, 2, 8], [2026, 10, 1]])('uses local calendar days across the %i-%i-%i DST boundary', async (year, month, day) => {
    vi.setSystemTime(new Date(year, month, day, 12, 34))
    const wrapper = mountTimePicker()
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Today')!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    const range = wrapper.emitted('change')![0]![0] as { startDate: string; endDate: string }
    const midnight = new Date(year, month, day)
    const nextMidnight = new Date(year, month, day + 1)
    expect(range).toMatchObject({ startDate: `${formatLocalDate(midnight)}T00:00`, endDate: `${formatLocalDate(nextMidnight)}T00:00` })
    expect(new Date(range.endDate).getTime() - new Date(range.startDate).getTime()).toBe(nextMidnight.getTime() - midnight.getTime())
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'Last 24 Hours')!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    const rolling = wrapper.emitted('change')![1]![0] as { startDate: string; endDate: string }
    expect(new Date(rolling.endDate).getTime() - new Date(rolling.startDate).getTime()).toBe(24 * 60 * 60 * 1000)
  })

  it('rejects a nonexistent local wall-clock minute during a DST gap', () => {
    const gap = new Date('2026-03-08T02:30:00')
    const wrapper = mountTimePicker('2026-03-08T02:30', '2026-03-08T04:00')
    // This assertion also runs in UTC; the New York regression run exercises the gap.
    expect(wrapper.get('.date-picker-apply').attributes('disabled') !== undefined).toBe(gap.getHours() !== 2)
  })
})

describe('DateRangePicker floating panel', () => {
  const props = { startDate: '2026-01-10', endDate: '2026-01-20' }
  const mountPicker = (inline = false) => mount(DateRangePicker, {
    props: { ...props, inline },
    attachTo: document.body,
    global: { stubs: { Icon: true, Transition: true } }
  })
  const panel = () => new DOMWrapper(document.body.querySelector<HTMLElement>('.date-picker-dropdown')!)
  const openPicker = async (rect = new DOMRect(180, 80, 180, 40)) => {
    const wrapper = mountPicker()
    vi.spyOn(wrapper.get('.date-picker-trigger').element, 'getBoundingClientRect').mockReturnValue(rect)
    await wrapper.get('.date-picker-trigger').trigger('click')
    return { wrapper, dropdown: panel(), rect }
  }

  beforeEach(() => {
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 800)
    vi.stubGlobal('visualViewport', null)
  })

  it.each([320, 390, 430])('keeps an edge-triggered panel within a %ipx viewport', async width => {
    vi.stubGlobal('innerWidth', width)
    const { wrapper, dropdown } = await openPicker(new DOMRect(width - 180, 80, 180, 40))
    const style = dropdown.element.style
    expect(wrapper.find('.date-picker-dropdown').exists()).toBe(false)
    expect(document.body.contains(dropdown.element)).toBe(true)
    expect(style.left).toBe('16px')
    expect(style.width).toBe(`${Math.min(320, width - 32)}px`)
    expect(parseFloat(style.left) + parseFloat(style.width)).toBeLessThanOrEqual(width - 16)
    expect(style.top).toBe('128px')
  })

  it.each([[0, 16], [1200, 944]])('clamps a desktop trigger at x=%i to left=%i', async (x, left) => {
    vi.stubGlobal('innerWidth', 1280)
    const { dropdown } = await openPicker(new DOMRect(x, 80, 80, 40))
    expect(dropdown.element.style.left).toBe(`${left}px`)
    expect(dropdown.element.style.width).toBe('320px')
  })

  it('opens above a trigger near the bottom edge', async () => {
    const { dropdown } = await openPicker(new DOMRect(180, 740, 180, 40))
    expect(dropdown.element.style.top).toBe('auto')
    expect(dropdown.element.style.bottom).toBe('68px')
    expect(dropdown.element.style.maxHeight).toBe('560px')
  })

  it('uses the rendered panel height to flip above when 240px below is not enough', async () => {
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('date-picker-dropdown') ? 400 : 0
    })
    const { dropdown } = await openPicker(new DOMRect(180, 430, 180, 40))
    expect(dropdown.element.style.top).toBe('auto')
    expect(dropdown.element.style.bottom).toBe('378px')
    expect(dropdown.element.style.maxHeight).toBe('406px')
  })

  it('limits a taller panel to the larger available side for internal scrolling', async () => {
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('date-picker-dropdown') ? 700 : 0
    })
    const { dropdown } = await openPicker(new DOMRect(180, 360, 180, 40))
    expect(dropdown.element.style.top).toBe('408px')
    expect(dropdown.element.style.maxHeight).toBe('376px')
  })

  it('repositions on resize, captured scroll, and trigger resizing', async () => {
    let notify = () => {}
    const observe = vi.fn()
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { notify = callback }
      observe = observe
      disconnect = vi.fn()
    })
    const { wrapper, dropdown, rect } = await openPicker()
    expect(observe).toHaveBeenCalledWith(wrapper.get('.date-picker-trigger').element)
    expect(observe).toHaveBeenCalledWith(dropdown.element)
    vi.stubGlobal('innerWidth', 320)
    window.dispatchEvent(new Event('resize'))
    await nextTick()
    expect(dropdown.element.style.width).toBe('288px')
    rect.y = 40
    wrapper.element.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(dropdown.element.style.top).toBe('88px')
    rect.height = 50
    notify()
    await nextTick()
    expect(dropdown.element.style.top).toBe('98px')
    rect.y = -200
    wrapper.element.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(dropdown.element.style.top).toBe('16px')
  })

  it('tracks visual viewport offsets and keyboard-sized viewports', async () => {
    const viewport = Object.assign(new EventTarget(), { width: 320, height: 400, offsetLeft: 10, offsetTop: 100 })
    vi.stubGlobal('visualViewport', viewport)
    const { dropdown, rect } = await openPicker(new DOMRect(180, 140, 120, 40))
    expect(dropdown.element.style.left).toBe('26px')
    expect(dropdown.element.style.top).toBe('188px')
    expect(dropdown.element.style.width).toBe('288px')
    viewport.width = 240
    viewport.dispatchEvent(new Event('resize'))
    await nextTick()
    expect(dropdown.element.style.width).toBe('208px')
    rect.y = 430
    viewport.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(dropdown.element.style.top).toBe('auto')
    expect(dropdown.element.style.bottom).toBe('378px')
  })

  it('keeps teleported preset and custom input clicks inside, then applies the range', async () => {
    const { wrapper, dropdown } = await openPicker()
    await dropdown.findAll('button').find(button => button.text() === 'Last 7 Days')!.trigger('click')
    expect(panel().exists()).toBe(true)
    const inputs = dropdown.findAll<HTMLInputElement>('input[type="date"]')
    await inputs[0]!.trigger('click')
    await inputs[0]!.setValue('2026-01-02')
    await inputs[1]!.setValue('2026-01-06')
    expect(panel().exists()).toBe(true)
    await dropdown.get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toEqual([[{ startDate: '2026-01-02', endDate: '2026-01-06', preset: null }]])
    expect(document.body.querySelector('.date-picker-dropdown')).toBeNull()
  })

  it.each(['outside', 'escape'])('closes a teleported panel on %s and restores unapplied input', async method => {
    const { wrapper, dropdown } = await openPicker()
    await dropdown.find('input').setValue('2026-01-02')
    if (method === 'outside') document.body.click()
    else document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(document.body.querySelector('.date-picker-dropdown')).toBeNull()
    expect(wrapper.emitted('change')).toBeUndefined()
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(panel().findAll<HTMLInputElement>('input').map(input => input.element.value)).toEqual([props.startDate, props.endDate])
  })

  it('tracks only while open and cleans up viewport, dismissal listeners, and observers', async () => {
    const viewport = Object.assign(new EventTarget(), { width: 390, height: 800, offsetLeft: 0, offsetTop: 0 })
    vi.stubGlobal('visualViewport', viewport)
    const addWindow = vi.spyOn(window, 'addEventListener')
    const removeWindow = vi.spyOn(window, 'removeEventListener')
    const addViewport = vi.spyOn(viewport, 'addEventListener')
    const removeViewport = vi.spyOn(viewport, 'removeEventListener')
    const addDocument = vi.spyOn(document, 'addEventListener')
    const removeDocument = vi.spyOn(document, 'removeEventListener')
    const disconnect = vi.fn()
    vi.stubGlobal('ResizeObserver', class { observe = vi.fn(); disconnect = disconnect })
    const wrapper = mountPicker()
    expect(addWindow).not.toHaveBeenCalledWith('resize', expect.any(Function))
    for (const close of ['toggle', 'unmount']) {
      await wrapper.get('.date-picker-trigger').trigger('click')
      const updatePosition = addWindow.mock.calls.find(([event]) => event === 'resize')![1]
      expect(addWindow).toHaveBeenCalledWith('scroll', updatePosition, true)
      expect(addViewport).toHaveBeenCalledWith('resize', updatePosition)
      expect(addViewport).toHaveBeenCalledWith('scroll', updatePosition)
      const onClick = addDocument.mock.calls.find(([event]) => event === 'click')![1]
      const onKeydown = addDocument.mock.calls.find(([event]) => event === 'keydown')![1]
      disconnect.mockClear()
      if (close === 'toggle') await wrapper.get('.date-picker-trigger').trigger('click')
      else wrapper.unmount()
      expect(disconnect).toHaveBeenCalled()
      expect(removeWindow).toHaveBeenCalledWith('resize', updatePosition)
      expect(removeWindow).toHaveBeenCalledWith('scroll', updatePosition, true)
      expect(removeViewport).toHaveBeenCalledWith('resize', updatePosition)
      expect(removeViewport).toHaveBeenCalledWith('scroll', updatePosition)
      expect(removeDocument).toHaveBeenCalledWith('click', onClick)
      expect(removeDocument).toHaveBeenCalledWith('keydown', onKeydown)
    }
  })

  it('keeps inline editing in place and open after applying or outside dismissal', async () => {
    const addWindow = vi.spyOn(window, 'addEventListener')
    const wrapper = mountPicker(true)
    const dropdown = wrapper.get('.date-picker-dropdown-inline')
    expect(wrapper.find('.date-picker-trigger').exists()).toBe(false)
    expect(dropdown.attributes('style')).toBeUndefined()
    expect(dropdown.element.parentElement).toBe(wrapper.element)
    await dropdown.findAll('input')[0]!.setValue('2026-01-02')
    await dropdown.get('.date-picker-apply').trigger('click')
    document.body.click()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    window.dispatchEvent(new Event('resize'))
    await nextTick()
    expect(wrapper.emitted('change')?.[0]?.[0]).toEqual({ startDate: '2026-01-02', endDate: props.endDate, preset: null })
    expect(wrapper.find('.date-picker-dropdown-inline').exists()).toBe(true)
    expect(addWindow).not.toHaveBeenCalledWith('resize', expect.any(Function))
  })
})
