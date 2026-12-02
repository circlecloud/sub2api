import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import ProxySelector from '../ProxySelector.vue'
import type { Proxy } from '@/types'

vi.mock('@/api/admin', () => ({
  adminAPI: {
    proxies: {
      testProxy: vi.fn()
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'admin.proxies.poolAddress') return `Proxy pool / ${params?.count} links`
        return key
      }
    })
  }
})

const Host = defineComponent({
  components: { ProxySelector },
  setup() {
    const proxyId = ref<number | null>(null)
    const proxies = [
      { id: 9, name: 'OAuth Proxy', protocol: 'http', host: 'proxy.local', port: 8080, enabled: true }
    ]
    return { proxyId, proxies }
  },
  template: `
    <div>
      <ProxySelector v-model="proxyId" :proxies="proxies" null-label="Use account proxy" />
      <button type="button" data-testid="outside" @pointerdown.stop>outside</button>
    </div>
  `
})

const proxyFixtures = [
  { id: 9, name: 'OAuth Proxy', protocol: 'http', host: 'proxy.local', port: 8080 },
  { id: 10, name: 'Proxy Pool', protocol: 'pool', host: '', port: 0, pool_links: 'http://pool.local:8080' },
  { id: 11, name: 'Direct', protocol: 'direct', host: '', port: 0 }
] as Proxy[]

const setViewport = (width = 390, height = 800) => {
  vi.stubGlobal('innerWidth', width)
  vi.stubGlobal('innerHeight', height)
  vi.stubGlobal('visualViewport', null)
}

const openPositionedSelector = async (rect: DOMRect) => {
  const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(rect)
  const wrapper = mount(ProxySelector, {
    props: { modelValue: 9, proxies: proxyFixtures, nullLabel: 'Use account proxy' },
    attachTo: document.body,
    global: { stubs: { Icon: true, Transition: true } }
  })
  try {
    await wrapper.get('button.select-trigger').trigger('click')
    await flushPromises()
    await nextTick()
    const dropdown = document.body.querySelector<HTMLElement>('[data-testid="proxy-selector-dropdown"]')!
    expect(dropdown).not.toBeNull()
    return { wrapper, dropdown, measure }
  } catch (error) {
    wrapper.unmount()
    throw error
  }
}

describe('ProxySelector', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('preserves an unresolved proxy ID until the proxy list becomes available', async () => {
    const wrapper = mount(ProxySelector, { props: { modelValue: 91, proxies: [] }, global: { stubs: { Icon: true } } })
    expect(wrapper.text()).toContain('admin.accounts.unresolvedProxy')
    expect(wrapper.text()).not.toContain('admin.accounts.noProxy')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.setProps({ proxies: [{ id: 91, name: 'Recovered pool', protocol: 'pool', host: '', port: 0 } as any] })
    expect(wrapper.text()).toContain('Recovered pool')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.setProps({ proxies: [] })
    expect(wrapper.text()).toContain('admin.accounts.unresolvedProxy')
    await wrapper.setProps({ modelValue: null })
    expect(wrapper.text()).toContain('admin.accounts.noProxy')
    wrapper.unmount()
  })

  it('uses pool member count for pool proxy labels', async () => {
    const PoolHost = defineComponent({
      components: { ProxySelector },
      setup() {
        const proxyId = ref<number | null>(7)
        const proxies = [
          { id: 7, name: 'Proxy Pool', protocol: 'pool', host: 'pool', port: 0, pool_links: '', pool_member_count: 12 }
        ]
        return { proxyId, proxies }
      },
      template: '<ProxySelector v-model="proxyId" :proxies="proxies" />'
    })

    const wrapper = mount(PoolHost, {
      attachTo: document.body,
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('Proxy Pool (Proxy pool / 12 links)')
    expect(wrapper.text()).not.toContain('Proxy pool / 0 links')
    wrapper.unmount()
  })

  it('renders options outside the parent container and allows selecting a proxy', async () => {
    const wrapper = mount(Host, {
      attachTo: document.body,
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    await wrapper.get('button.select-trigger').trigger('click')
    await flushPromises()
    await nextTick()

    const dropdown = document.body.querySelector('[data-testid="proxy-selector-dropdown"]') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.textContent).toContain('OAuth Proxy')
    expect(wrapper.element.contains(dropdown)).toBe(false)

    const proxyOption = Array.from(dropdown?.querySelectorAll<HTMLElement>('.select-option') ?? [])
      .find((option) => option.textContent?.includes('OAuth Proxy'))
    expect(proxyOption).toBeTruthy()
    proxyOption?.click()
    await flushPromises()
    await new Promise((resolve) => setTimeout(resolve, 250))

    expect(wrapper.text()).toContain('OAuth Proxy (http://proxy.local:8080)')
    expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).toBeNull()
    wrapper.unmount()
  })

  it.each([
    { label: 'above a bottom trigger', height: 800, top: 700, expectedTop: 'auto', bottom: '108px', maxHeight: '560px' },
    { label: 'below a top trigger', height: 800, top: 20, expectedTop: '68px', bottom: 'auto', maxHeight: '560px' },
    { label: 'within limited space on both sides', height: 320, top: 170, expectedTop: 'auto', bottom: '158px', maxHeight: '154px' },
    { label: 'within less space than the search header', height: 80, top: 20, expectedTop: '68px', bottom: 'auto', maxHeight: '4px' }
  ])('positions the panel $label', async ({ height, top, expectedTop, bottom, maxHeight }) => {
    setViewport(390, height)
    const { wrapper, dropdown } = await openPositionedSelector(new DOMRect(30, top, 240, 40))
    try {
      expect(dropdown.style.position).toBe('fixed')
      expect(dropdown.style.top).toBe(expectedTop)
      expect(dropdown.style.bottom).toBe(bottom)
      expect(dropdown.style.maxHeight).toBe(maxHeight)
      expect(document.activeElement).toBe(dropdown.querySelector('input'))
      expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    } finally { wrapper.unmount() }
  })

  it.each([320, 375, 390, 1280].flatMap(width => [240, 700].flatMap(triggerWidth => [-100, width - 40].map(left => ({ width, triggerWidth, left })))))('keeps a $triggerWidth px trigger panel inside a $width px viewport at $left', async ({ width, triggerWidth, left }) => {
    setViewport(width)
    const rect = new DOMRect(left, 80, triggerWidth, 40)
    const { wrapper, dropdown } = await openPositionedSelector(rect)
    try {
      const panelWidth = Math.min(triggerWidth, width - 16)
      expect(dropdown.style.width).toBe(`${panelWidth}px`)
      expect(parseFloat(dropdown.style.left)).toBe(Math.max(8, Math.min(rect.right - panelWidth, width - panelWidth - 8)))
      expect(parseFloat(dropdown.style.left)).toBeGreaterThanOrEqual(8)
      expect(parseFloat(dropdown.style.left) + panelWidth).toBeLessThanOrEqual(width - 8)
    } finally { wrapper.unmount() }
  })

  it.each([-80, 900])('clamps an offscreen trigger at %i without losing the viewport height limit', async top => {
    setViewport()
    const { wrapper, dropdown } = await openPositionedSelector(new DOMRect(30, top, 240, 40))
    try {
      expect(top < 0 ? dropdown.style.top : dropdown.style.bottom).toBe('8px')
      expect(dropdown.style.maxHeight).toBe('560px')
    } finally { wrapper.unmount() }
  })

  it('uses visual viewport offsets and keyboard dimensions in layout-fixed coordinates', async () => {
    setViewport()
    const viewport = Object.assign(new EventTarget(), { width: 240, height: 300, offsetLeft: 50, offsetTop: 100 })
    vi.stubGlobal('visualViewport', viewport)
    // Spy on the accessor's owner so restoration preserves its inherited lookup.
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(900)
    const rect = new DOMRect(20, 120, 256, 32)
    const { wrapper, dropdown } = await openPositionedSelector(rect)
    try {
      expect(dropdown.style.left).toBe('58px')
      expect(dropdown.style.top).toBe('160px')
      expect(dropdown.style.width).toBe('224px')
      expect(dropdown.style.maxHeight).toBe('210px')
      viewport.width = 180
      viewport.height = 180
      viewport.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(dropdown.style.width).toBe('164px')
      expect(dropdown.style.maxHeight).toBe('112px')
      viewport.offsetLeft = 80
      viewport.offsetTop = 200
      viewport.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(dropdown.style.left).toBe('88px')
      expect(dropdown.style.top).toBe('208px')
      expect(dropdown.style.maxHeight).toBe('125px')
      rect.y = 900
      viewport.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(dropdown.style.top).toBe('auto')
      expect(dropdown.style.bottom).toBe('528px')
      expect(dropdown.style.maxHeight).toBe('125px')
    } finally { wrapper.unmount() }
  })

  it('tracks trigger and content resize, captured modal scroll and window resize with stable styles', async () => {
    setViewport()
    let notify = () => {}
    const observe = vi.fn()
    const disconnect = vi.fn()
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { notify = callback }
      observe = observe
      disconnect = disconnect
    })
    const rect = new DOMRect(30, 700, 240, 40)
    const { wrapper, dropdown, measure } = await openPositionedSelector(rect)
    const mutations: MutationRecord[] = []
    const styleObserver = new MutationObserver(records => mutations.push(...records))
    styleObserver.observe(dropdown, { attributes: true, attributeFilter: ['style'] })
    try {
      expect(observe).toHaveBeenCalledWith(wrapper.get('button.select-trigger').element)
      expect(observe).toHaveBeenCalledWith(dropdown)
      notify()
      await nextTick()
      expect(mutations).toHaveLength(0)
      rect.width = 280
      notify()
      await nextTick()
      expect(dropdown.style.width).toBe('280px')
      rect.y = 20
      wrapper.element.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(dropdown.style.top).toBe('68px')
      expect(dropdown.style.bottom).toBe('auto')
      vi.stubGlobal('innerWidth', 240)
      window.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(dropdown.style.width).toBe('224px')
      expect(dropdown.style.left).toBe('8px')
      const search = dropdown.querySelector<HTMLInputElement>('input')!
      search.value = 'OAuth'
      measure.mockClear()
      search.dispatchEvent(new Event('input', { bubbles: true }))
      await nextTick()
      expect(measure).toHaveBeenCalled()
      expect(search.value).toBe('OAuth')
      expect(dropdown.querySelectorAll('.select-option')).toHaveLength(2)
      expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    } finally {
      styleObserver.disconnect()
      wrapper.unmount()
    }
    expect(disconnect).toHaveBeenCalled()
    measure.mockClear()
    notify()
    window.dispatchEvent(new Event('resize'))
    window.dispatchEvent(new Event('scroll'))
    expect(measure).not.toHaveBeenCalled()
  })

  it('removes viewport listeners and observers on close and unmount, then reattaches on reopen', async () => {
    setViewport()
    const viewport = Object.assign(new EventTarget(), { width: 390, height: 800, offsetLeft: 0, offsetTop: 0 })
    vi.stubGlobal('visualViewport', viewport)
    const addViewport = vi.spyOn(viewport, 'addEventListener')
    const removeViewport = vi.spyOn(viewport, 'removeEventListener')
    const addWindow = vi.spyOn(window, 'addEventListener')
    const removeWindow = vi.spyOn(window, 'removeEventListener')
    const disconnect = vi.fn()
    let notify = () => {}
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { notify = callback }
      observe = vi.fn()
      disconnect = disconnect
    })
    const { wrapper, measure } = await openPositionedSelector(new DOMRect(30, 100, 240, 40))
    try {
      const disconnectCount = disconnect.mock.calls.length
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await nextTick()
      expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).toBeNull()
      expect(disconnect.mock.calls.length).toBeGreaterThan(disconnectCount)
      for (const event of ['resize', 'scroll']) {
        const listener = addViewport.mock.calls.find(([name]) => name === event)?.[1]
        expect(listener).toBeTypeOf('function')
        expect(removeViewport).toHaveBeenCalledWith(event, listener)
        const windowListener = addWindow.mock.calls.find(([name]) => name === event)?.[1]
        if (event === 'scroll') expect(removeWindow).toHaveBeenCalledWith(event, windowListener, true)
        else expect(removeWindow).toHaveBeenCalledWith(event, windowListener)
      }
      measure.mockClear()
      notify()
      viewport.dispatchEvent(new Event('resize'))
      viewport.dispatchEvent(new Event('scroll'))
      window.dispatchEvent(new Event('resize'))
      window.dispatchEvent(new Event('scroll'))
      expect(measure).not.toHaveBeenCalled()
      await wrapper.get('button.select-trigger').trigger('click')
      await nextTick()
      expect(addViewport.mock.calls.filter(([name]) => name === 'resize')).toHaveLength(2)
      expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).not.toBeNull()
    } finally { wrapper.unmount() }
    const unmountDisconnects = disconnect.mock.calls.length
    measure.mockClear()
    notify()
    viewport.dispatchEvent(new Event('resize'))
    viewport.dispatchEvent(new Event('scroll'))
    window.dispatchEvent(new Event('resize'))
    window.dispatchEvent(new Event('scroll'))
    expect(measure).not.toHaveBeenCalled()
    expect(unmountDisconnects).toBeGreaterThan(1)
  })

  it('preserves flat option order, filtering, selection and the no-proxy option while repositioning', async () => {
    setViewport()
    const rect = new DOMRect(30, 700, 240, 40)
    const { wrapper, dropdown } = await openPositionedSelector(rect)
    try {
      const options = () => Array.from(dropdown.querySelectorAll<HTMLElement>('.select-option'))
      expect(options().map(option => option.textContent?.trim())).toEqual([
        expect.stringContaining('Use account proxy'),
        expect.stringContaining('OAuth Proxy'),
        expect.stringContaining('Proxy Pool'),
        expect.stringContaining('Direct')
      ])
      const search = dropdown.querySelector<HTMLInputElement>('input')!
      search.value = 'pool.local'
      search.dispatchEvent(new Event('input', { bubbles: true }))
      await nextTick()
      expect(options()).toHaveLength(2)
      expect(options()[1].textContent).toContain('Proxy Pool')
      await wrapper.setProps({ proxies: [...proxyFixtures] })
      rect.y = 20
      window.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(search.value).toBe('pool.local')
      expect(wrapper.emitted('update:modelValue')).toBeUndefined()
      options()[1].click()
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toEqual([[10]])
      await wrapper.get('button.select-trigger').trigger('click')
      await nextTick()
      const reopened = document.body.querySelector<HTMLElement>('[data-testid="proxy-selector-dropdown"]')!
      expect(reopened.querySelector<HTMLInputElement>('input')?.value).toBe('')
      reopened.querySelector<HTMLElement>('.select-option')?.click()
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toEqual([[10], [null]])
    } finally { wrapper.unmount() }
  })

  it('keeps outside dismissal, toggling and disabling the trigger working', async () => {
    setViewport()
    const { wrapper } = await openPositionedSelector(new DOMRect(30, 100, 240, 40))
    try {
      document.body.querySelector('[data-testid="proxy-selector-outside-overlay"]')?.dispatchEvent(new Event('pointerdown'))
      await nextTick()
      expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).toBeNull()
      await wrapper.get('button.select-trigger').trigger('click')
      await wrapper.get('button.select-trigger').trigger('click')
      expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).toBeNull()
      await wrapper.get('button.select-trigger').trigger('click')
      await wrapper.setProps({ disabled: true })
      expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).toBeNull()
      await wrapper.get('button.select-trigger').trigger('click')
      expect(document.body.querySelector('[data-testid="proxy-selector-dropdown"]')).toBeNull()
      expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    } finally { wrapper.unmount() }
  })
})
