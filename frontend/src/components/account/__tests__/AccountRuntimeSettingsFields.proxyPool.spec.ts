import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountRuntimeSettingsFields from '../AccountRuntimeSettingsFields.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'admin.accounts.proxyPool.effectiveConcurrency') {
          return `${key}:${String(params?.value)}`
        }
        if (key === 'admin.accounts.proxyPool.assigned') {
          return `${key}:${String(params?.assigned)}/${String(params?.desired)}`
        }
        return key
      }
    })
  }
})

const mountFields = (assignment: { assigned_count?: number; status?: string }, slots: Record<string, string> = {}) =>
  mount(AccountRuntimeSettingsFields, {
    slots,
    props: {
      proxies: [{ id: 9, name: 'pool', protocol: 'pool' }],
      proxyId: 9,
      proxyPoolConfig: { count: 8, concurrency: 8 },
      proxyPoolAssignment: assignment,
      concurrency: 100,
      loadFactor: null,
      priority: 1,
      rateMultiplier: 1,
      expiresAt: null,
      autoPauseOnExpired: true
    } as any,
    global: {
      stubs: {
        ProxySelector: true,
        ProxyAdBanner: true
      }
    }
  })

const expectEffectiveConcurrency = (
  wrapper: ReturnType<typeof mountFields>,
  value: number
) => {
  expect(wrapper.text()).toContain(`admin.accounts.proxyPool.effectiveConcurrency:${value}`)
}

describe('AccountRuntimeSettingsFields expiry fields', () => {
  it('preserves the default hint, local date editing and auto-pause without slots', async () => {
    const wrapper = mountFields({})
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')
    const expiry = input.element.parentElement!
    expect(expiry.querySelectorAll('.input-hint')).toHaveLength(1)
    expect(expiry.querySelector('.input-hint')?.textContent).toBe('admin.accounts.expiresAtHint')
    expect(expiry.querySelectorAll('button')).toHaveLength(0)
    expect(input.element.value).toBe('')
    await wrapper.setProps({ expiresAt: new Date('2030-04-15T09:20:00').getTime() / 1000 })
    expect(input.element.value).toBe('2030-04-15T09:20')
    await input.setValue('2030-05-16T10:30')
    expect(wrapper.emitted('update:expiresAt')?.at(-1)).toEqual([new Date('2030-05-16T10:30:00').getTime() / 1000])
    await input.setValue('')
    expect(wrapper.emitted('update:expiresAt')?.at(-1)).toEqual([null])
    expiry.nextElementSibling!.querySelector('button')!.click()
    expect(wrapper.emitted('update:autoPauseOnExpired')?.at(-1)).toEqual([false])
    wrapper.unmount()
  })

  it('supports an after-proxy field and separate expiry while allowing external auto-pause', async () => {
    const wrapper = mountFields({}, {
      'after-proxy': '<div data-testid="after-proxy-field">Upstream header</div>',
    })
    const expiry = wrapper.get('input[type="datetime-local"]').element.parentElement!
    expect(expiry.classList.contains('border-t')).toBe(false)
    await wrapper.setProps({ separateExpiry: true, showAutoPauseOnExpired: false })
    const inserted = wrapper.get('[data-testid="after-proxy-field"]').element
    expect(inserted.previousElementSibling!.querySelector('proxy-selector-stub')).not.toBeNull()
    expect(inserted.nextElementSibling!.querySelector('label')?.textContent).toBe('admin.accounts.concurrency')
    expect(inserted.nextElementSibling!.nextElementSibling).toBe(expiry)
    expect(Array.from(expiry.classList)).toEqual(expect.arrayContaining(['border-t', 'border-gray-200', 'pt-4', 'dark:border-dark-600']))
    expect(wrapper.findAll('label').filter((label) => label.text() === 'admin.accounts.autoPauseOnExpired')).toHaveLength(0)
    expect(wrapper.findAll('input[type="datetime-local"]')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps expiry actions and the replacement hint with the input before auto-pause', () => {
    const wrapper = mountFields({}, {
      'expiry-actions': '<button type="button">Preset</button>',
      'expiry-hint': '<span>Local timezone hint</span>',
    })
    const expiry = wrapper.get('input[type="datetime-local"]').element.parentElement!
    expect(Array.from(expiry.children).map((element) => element.tagName)).toEqual(['LABEL', 'INPUT', 'BUTTON', 'P'])
    expect(expiry.querySelectorAll('.input-hint')).toHaveLength(1)
    expect(expiry.querySelector('.input-hint')?.textContent).toBe('Local timezone hint')
    expect(wrapper.text()).not.toContain('admin.accounts.expiresAtHint')
    expect(expiry.nextElementSibling!.querySelector('label')?.textContent).toBe('admin.accounts.autoPauseOnExpired')
    wrapper.unmount()
  })
})

describe('AccountRuntimeSettingsFields proxy pool capacity', () => {
  it('uses the actual assigned proxy count', () => {
    const wrapper = mountFields({ assigned_count: 2 })

    expectEffectiveConcurrency(wrapper, 16)
    expect(wrapper.get('[data-testid="proxy-pool-assignment-summary"]').text()).toBe(
      'admin.accounts.proxyPool.assigned:2/8'
    )
  })

  it('falls back to the target count for an invalid assignment', () => {
    const wrapper = mountFields({ assigned_count: Number.NaN, status: 'degraded' })

    expectEffectiveConcurrency(wrapper, 64)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-status"]').exists()).toBe(false)
  })

  it('clamps proxy pool inputs to the backend maximum', async () => {
    const wrapper = mountFields({ assigned_count: 2 })
    const [countInput, concurrencyInput] = wrapper.findAll<HTMLInputElement>('input[type="number"]')

    expect(countInput?.attributes('max')).toBe('256')
    expect(concurrencyInput?.attributes('max')).toBe('256')

    await countInput!.setValue('257')
    expect(wrapper.emitted('update:proxyPoolConfig')?.at(-1)?.[0]).toEqual({
      count: 256,
      concurrency: 8
    })

    await concurrencyInput!.setValue('999')
    expect(wrapper.emitted('update:proxyPoolConfig')?.at(-1)?.[0]).toEqual({
      count: 8,
      concurrency: 256
    })
  })
})
