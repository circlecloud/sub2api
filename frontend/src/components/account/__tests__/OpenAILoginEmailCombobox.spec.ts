import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import OpenAILoginEmailCombobox from '../OpenAILoginEmailCombobox.vue'
import type { Mailbox } from '@/api/admin/mailServices'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

const Host = defineComponent({
  components: { OpenAILoginEmailCombobox },
  setup() {
    const email = ref('')
    const mailboxId = ref<number | null>(null)
    const mailboxes: Mailbox[] = [
      { id: 10, provider_id: 1, email: 'login@example.com', mailbox: 'login', status: 'active', credentials_configured: false, created_at: '', updated_at: '' }
    ]
    return { email, mailboxId, mailboxes }
  },
  template: `
    <div>
      <OpenAILoginEmailCombobox
        v-model="email"
        v-model:selected-mailbox-id="mailboxId"
        :mailboxes="mailboxes"
        input-test-id="email-combobox-input"
      />
      <button type="button" data-testid="outside" @pointerdown.stop>outside</button>
    </div>
  `
})

describe('OpenAILoginEmailCombobox', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('emits open when the mailbox picker is first opened', async () => {
    const wrapper = mount(OpenAILoginEmailCombobox, {
      props: {
        modelValue: 'login@example.com',
        selectedMailboxId: null,
        mailboxes: [],
        inputTestId: 'email-combobox-input'
      }
    })

    await wrapper.get('[data-testid="email-combobox-input"]').trigger('focus')

    expect(wrapper.emitted('open')).toHaveLength(1)
  })

  it.each(['outlook', 'imap'])('searches only configured %s mailboxes and resolves complete addresses', async providerType => {
    const mailbox: Mailbox = { id: 10, provider_id: 1, email: 'login+tag@example.com', mailbox: 'login+tag@example.com', status: 'active', credentials_configured: true, created_at: '', updated_at: '' }
    const wrapper = mount(OpenAILoginEmailCombobox, {
      props: {
        modelValue: '', selectedMailboxId: null, providerType,
        mailboxes: [mailbox, { ...mailbox, id: 11, email: 'pending@example.com', credentials_configured: false }, { ...mailbox, id: 12, email: 'disabled@example.com', status: 'disabled' }],
        inputTestId: 'email-combobox-input'
      }
    })
    expect(wrapper.text()).toContain('configuredMailboxSearchHint')
    await wrapper.get('input').trigger('focus')
    expect(wrapper.find('[data-testid="openai-login-mailbox-option-10"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="openai-login-mailbox-option-11"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-login-mailbox-option-12"]').exists()).toBe(false)
    await wrapper.get('input').setValue('unknown@example.com')
    expect(wrapper.emitted('update:selectedMailboxId')?.at(-1)).toEqual([null])
    await wrapper.setProps({ modelValue: 'unknown@example.com' })
    expect(wrapper.get('input').attributes('aria-invalid')).toBe('true')
    await wrapper.get('input').setValue('LOGIN+TAG@EXAMPLE.COM')
    expect(wrapper.emitted('update:selectedMailboxId')?.at(-1)).toEqual([10])
    await wrapper.setProps({ modelValue: 'LOGIN+TAG@EXAMPLE.COM' })
    expect(wrapper.get('input').attributes('aria-invalid')).toBe('false')
    await wrapper.get('input').setValue('login@example.com')
    expect(wrapper.emitted('update:selectedMailboxId')?.at(-1)).toEqual([null])
  })

  it('retains arbitrary-email entry and its hint for Inbucket', async () => {
    const wrapper = mount(OpenAILoginEmailCombobox, { props: { modelValue: '', selectedMailboxId: null, mailboxes: [] } })
    expect(wrapper.text()).toContain('mailboxSearchHint')
    expect(wrapper.text()).not.toContain('configuredMailboxSearchHint')
    await wrapper.get('input').setValue('new@example.com')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['new@example.com'])
    expect(wrapper.emitted('update:selectedMailboxId')?.at(-1)).toEqual([null])
    await wrapper.setProps({ modelValue: 'new@example.com' })
    expect(wrapper.get('input').attributes('aria-invalid')).toBe('false')
  })

  it('selects an existing mailbox and clears the dropdown when clicking outside', async () => {
    const wrapper = mount(Host, { attachTo: document.body })

    await wrapper.get('[data-testid="email-combobox-input"]').trigger('focus')
    await flushPromises()
    expect(wrapper.text()).toContain('login@example.com')

    await wrapper.get('[data-testid="openai-login-mailbox-option-10"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="email-combobox-input"]').element as HTMLInputElement).value).toBe('login@example.com')
    expect((wrapper.vm as unknown as { mailboxId: number | null }).mailboxId).toBe(10)

    await wrapper.get('[data-testid="email-combobox-input"]').trigger('focus')
    await flushPromises()
    await wrapper.get('[data-testid="email-combobox-outside-overlay"]').trigger('pointerdown')
    await flushPromises()

    expect(wrapper.find('[data-testid="openai-login-mailbox-option-10"]').exists()).toBe(false)
  })
})
