import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

import MailServicesView from '../MailServicesView.vue'
import type {
  MailMessage,
  MailMessageSummary,
  MailProvider,
  Mailbox,
  MailboxImportResult,
} from '@/api/admin/mailServices'

const {
  listProviders,
  createProvider,
  updateProvider,
  deleteProvider,
  testProvider,
  testMailbox,
  setDefaultProvider,
  listMailboxes,
  createMailbox,
  importMailboxes,
  updateMailbox,
  deleteMailbox,
  listMessages,
  getMessage,
  showSuccess,
  showError,
} = vi.hoisted(() => ({
  listProviders: vi.fn(),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  testProvider: vi.fn(),
  testMailbox: vi.fn(),
  setDefaultProvider: vi.fn(),
  listMailboxes: vi.fn(),
  createMailbox: vi.fn(),
  importMailboxes: vi.fn(),
  updateMailbox: vi.fn(),
  deleteMailbox: vi.fn(),
  listMessages: vi.fn(),
  getMessage: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/admin/mailServices', () => ({
  listProviders,
  createProvider,
  updateProvider,
  deleteProvider,
  testProvider,
  testMailbox,
  setDefaultProvider,
  listMailboxes,
  createMailbox,
  importMailboxes,
  updateMailbox,
  deleteMailbox,
  listMessages,
  getMessage,
  default: {
    listProviders,
    createProvider,
    updateProvider,
    deleteProvider,
    testProvider,
    testMailbox,
    setDefaultProvider,
    listMailboxes,
    createMailbox,
    importMailboxes,
    updateMailbox,
    deleteMailbox,
    listMessages,
    getMessage,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => params ? `__${key}:${JSON.stringify(params)}__` : `__${key}__`,
    }),
  }
})

const AppLayoutStub = { template: '<div><slot /></div>' }

const BaseDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false },
    title: { type: String, default: '' },
  },
  emits: ['close'],
  setup(props, { slots }) {
    return () => (props.show
      ? h('div', { 'data-test': 'base-dialog' }, [
          h('h2', props.title),
          slots.default?.(),
          slots.footer?.(),
        ])
      : null)
  },
})

const DataTableStub = defineComponent({
  props: {
    columns: { type: Array, default: () => [] },
    data: { type: Array, default: () => [] },
    loading: { type: Boolean, default: false },
  },
  setup(props, { slots }) {
    return () => {
      const rows = props.data as Array<Record<string, unknown>>
      const columns = props.columns as Array<{ key: string; label: string }>
      if (props.loading) {
        return h('div', { 'data-test': 'data-table-loading' }, 'loading')
      }
      const headers = h('div', { 'data-test': 'data-table-headers' }, columns.map(column => h('span', column.label)))
      if (rows.length === 0) {
        return h('div', { 'data-test': 'data-table-empty' }, [headers, slots.empty?.()])
      }
      return h('div', { 'data-test': 'data-table' }, [headers, rows.map(row => h('div', { 'data-test': `row-${String(row.id)}` }, columns.map(column => {
        const slot = slots[`cell-${column.key}`]
        return h('div', { 'data-test': `cell-${column.key}-${String(row.id)}` }, slot
          ? slot({ row, value: row[column.key] })
          : String(row[column.key] ?? ''))
      })))])
    }
  },
})

const InputStub = defineComponent({
  inheritAttrs: false,
  props: {
    modelValue: { type: [String, Number], default: '' },
    label: { type: String, default: '' },
    type: { type: String, default: 'text' },
    placeholder: { type: String, default: '' },
  },
  emits: ['update:modelValue'],
  setup(props, { attrs, emit }) {
    return () => h('label', [
      props.label,
      h('input', {
        ...attrs,
        type: props.type,
        value: props.modelValue,
        placeholder: props.placeholder,
        onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value),
      }),
    ])
  },
})

const TextAreaStub = defineComponent({
  inheritAttrs: false,
  props: {
    modelValue: { type: String, default: '' },
    label: { type: String, default: '' },
    placeholder: { type: String, default: '' },
  },
  emits: ['update:modelValue'],
  setup(props, { attrs, emit }) {
    return () => h('label', [
      props.label,
      h('textarea', {
        ...attrs,
        value: props.modelValue,
        placeholder: props.placeholder,
        onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLTextAreaElement).value),
      }),
    ])
  },
})

const SelectStub = defineComponent({
  inheritAttrs: false,
  props: {
    modelValue: { type: [String, Number, Boolean], default: '' },
    options: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    return () => h('select', {
      ...attrs,
      value: props.modelValue,
      onChange: (event: Event) => {
        const value = (event.target as HTMLSelectElement).value
        emit('update:modelValue', value)
        emit('change', value, null)
      },
    }, (props.options as Array<{ value: string | number | boolean; label: string }>).map(option => h('option', { value: String(option.value) }, option.label)))
  },
})

const ToggleStub = defineComponent({
  inheritAttrs: false,
  props: {
    modelValue: { type: Boolean, default: false },
  },
  emits: ['update:modelValue'],
  setup(props, { attrs, emit }) {
    return () => h('input', {
      ...attrs,
      type: 'checkbox',
      checked: props.modelValue,
      onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).checked),
    })
  },
})

const EmptyStateStub = defineComponent({
  props: {
    title: { type: String, default: '' },
    description: { type: String, default: '' },
    actionText: { type: String, default: '' },
  },
  emits: ['action'],
  setup(props, { emit }) {
    return () => h('div', [
      h('p', props.title),
      h('p', props.description),
      props.actionText ? h('button', { onClick: () => emit('action') }, props.actionText) : null,
    ])
  },
})

const StatusBadgeStub = defineComponent({
  props: {
    label: { type: String, default: '' },
  },
  setup(props) {
    return () => h('span', props.label)
  },
})

const PaginationStub = defineComponent({
  props: {
    page: { type: Number, default: 1 },
    total: { type: Number, default: 0 },
    pageSize: { type: Number, default: 10 },
  },
  emits: ['update:page'],
  setup(props, { emit }) {
    return () => h('div', { 'data-test': 'mailbox-pagination' }, [
      h('button', { 'data-test': 'mailbox-next-page', onClick: () => emit('update:page', props.page + 1) }, 'next'),
      h('span', `${props.page}/${Math.ceil(props.total / props.pageSize)}`),
    ])
  },
})

const providerFixture = (overrides: Partial<MailProvider> = {}): MailProvider => ({
  id: 1,
  name: 'Default Inbucket',
  type: 'inbucket',
  enabled: true,
  is_default: true,
  config: {
    base_url: 'https://inbucket.example/api?token=secret',
    timeout_seconds: 30,
    poll_interval_seconds: 2,
    max_wait_seconds: 60,
    delete_after_fetch: false,
  },
  created_at: '2026-05-01T00:00:00Z',
  updated_at: '2026-05-01T00:00:00Z',
  ...overrides,
})

const mailboxFixture = (overrides: Partial<Mailbox> = {}): Mailbox => ({
  id: 10,
  provider_id: 1,
  email: 'alpha@example.com',
  mailbox: 'alpha',
  status: 'active',
  credentials_configured: false,
  bound_account_id: null,
  bound_account: null,
  last_seen_at: '2026-05-01T01:00:00Z',
  notes: 'ready',
  metadata: {},
  created_at: '2026-05-01T00:00:00Z',
  updated_at: '2026-05-01T00:00:00Z',
  ...overrides,
})

const messageSummaryFixture = (overrides: Partial<MailMessageSummary> = {}): MailMessageSummary => ({
  id: 'msg-1',
  from: 'sender@example.com',
  to: ['alpha@example.com'],
  subject: 'Verify your account',
  date: '2026-05-01T02:00:00Z',
  seen: false,
  size: 128,
  raw: {},
  ...overrides,
})

const messageFixture = (overrides: Partial<MailMessage> = {}): MailMessage => ({
  ...messageSummaryFixture(),
  text: 'Your verification code is 123456',
  html: '<strong>Your verification code is 123456</strong>',
  raw_message: {},
  ...overrides,
})

function mountView() {
  return mount(MailServicesView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        BaseDialog: BaseDialogStub,
        DataTable: DataTableStub,
        EmptyState: EmptyStateStub,
        Input: InputStub,
        LoadingSpinner: true,
        Select: SelectStub,
        StatusBadge: StatusBadgeStub,
        Pagination: PaginationStub,
        TextArea: TextAreaStub,
        Toggle: ToggleStub,
      },
    },
  })
}

describe('admin MailServicesView', () => {
  beforeEach(() => {
    vi.resetAllMocks()

    const provider = providerFixture()
    const mailbox = mailboxFixture()

    listProviders.mockResolvedValue([provider])
    listMailboxes.mockResolvedValue([mailbox])
    createProvider.mockResolvedValue(provider)
    updateProvider.mockResolvedValue(provider)
    deleteProvider.mockResolvedValue({ message: 'ok' })
    testProvider.mockResolvedValue({ success: true, message: 'ok' })
    testMailbox.mockResolvedValue({ success: true })
    setDefaultProvider.mockResolvedValue(provider)
    createMailbox.mockResolvedValue(mailbox)
    importMailboxes.mockResolvedValue({ created: 0, skipped: 0, mailboxes: [] } satisfies MailboxImportResult)
    updateMailbox.mockResolvedValue(mailbox)
    deleteMailbox.mockResolvedValue({ message: 'ok' })
    listMessages.mockResolvedValue([])
    getMessage.mockResolvedValue(messageFixture())
  })

  it('loads providers and selected provider mailboxes on mount', async () => {
    const wrapper = mountView()

    await flushPromises()

    expect(listProviders).toHaveBeenCalledTimes(1)
    expect(listMailboxes).toHaveBeenCalledWith(1)
    expect(wrapper.text()).toContain('__admin.mailServices.actions.manageProviders__')
    expect(wrapper.text()).toContain('__admin.mailServices.actions.openImportMailboxes__')
    expect(wrapper.text()).toContain('__admin.mailServices.mailboxes.allTitle__')
    expect(wrapper.text()).toContain('Default Inbucket')
    expect(wrapper.text()).toContain('alpha@example.com')
    expect(wrapper.find('[data-test="provider-base-url-1"]').exists()).toBe(false)
  })

  it('renders mail service chrome through i18n keys instead of hardcoded copy', async () => {
    listProviders.mockResolvedValue([])

    const wrapper = mountView()
    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('__admin.mailServices.title__')
    expect(text).toContain('__admin.mailServices.description__')
    expect(text).toContain('__admin.mailServices.actions.refresh__')
    expect(text).toContain('__admin.mailServices.actions.manageProviders__')
    expect(text).toContain('__admin.mailServices.actions.openImportMailboxes__')
    expect(text).toContain('__admin.mailServices.actions.createProvider__')
    expect(text).not.toContain('邮件服务')
    expect(text).not.toContain('新建 Provider')
    expect(text).not.toContain('暂无邮件 Provider')
  })

  it('opens provider management in a dialog and masks provider base URLs', async () => {
    const wrapper = mountView()

    await flushPromises()
    expect(wrapper.find('[data-test="provider-base-url-1"]').exists()).toBe(false)

    await wrapper.get('[data-test="manage-providers-button"]').trigger('click')

    const baseUrlCell = wrapper.get('[data-test="provider-base-url-1"]')
    expect(baseUrlCell.text()).toContain('token=***')
    expect(baseUrlCell.attributes('title') ?? '').not.toContain('secret')
  })

  it('renders provider form labels through i18n keys instead of raw config names', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="manage-providers-button"]').trigger('click')
    await wrapper.get('[data-test="create-provider-button"]').trigger('click')

    const formText = wrapper.get('[data-test="provider-form"]').text()
    expect(formText).toContain('__admin.mailServices.form.nameLabel__')
    expect(formText).toContain('__admin.mailServices.form.typeLabel__')
    expect(formText).toContain('__admin.mailServices.form.baseUrlLabel__')
    expect(formText).toContain('__admin.mailServices.form.timeoutSecondsLabel__')
    expect(formText).toContain('__admin.mailServices.form.pollIntervalSecondsLabel__')
    expect(formText).toContain('__admin.mailServices.form.maxWaitSecondsLabel__')
    expect(formText).not.toContain('timeout_seconds')
  })

  it('uses localized feedback for provider test success', async () => {
    testProvider.mockResolvedValue({ success: true, message: 'Provider test passed' })

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="manage-providers-button"]').trigger('click')
    await wrapper.get('[data-test="test-provider-1"]').trigger('click')
    await flushPromises()

    expect(showSuccess).toHaveBeenCalledWith('__admin.mailServices.feedback.providerTestPassed__')
    expect(showSuccess).not.toHaveBeenCalledWith('Provider test passed')
  })

  it('creates a provider from the provider form', async () => {
    const created = providerFixture({
      id: 2,
      name: 'Local Inbucket',
      is_default: false,
      config: {
        base_url: 'http://127.0.0.1:9000',
        timeout_seconds: 45,
        poll_interval_seconds: 3,
        max_wait_seconds: 90,
        delete_after_fetch: true,
      },
    })

    listProviders
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([created])
    listMailboxes.mockResolvedValue([])
    createProvider.mockResolvedValue(created)

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="manage-providers-button"]').trigger('click')
    await wrapper.get('[data-test="create-provider-button"]').trigger('click')
    await wrapper.get('[data-test="provider-name-input"]').setValue('Local Inbucket')
    await wrapper.get('[data-test="provider-base-url-input"]').setValue('http://127.0.0.1:9000')
    await wrapper.get('[data-test="provider-timeout-input"]').setValue('45')
    await wrapper.get('[data-test="provider-poll-interval-input"]').setValue('3')
    await wrapper.get('[data-test="provider-max-wait-input"]').setValue('90')
    const toggles = wrapper.findAll('input[type="checkbox"]')
    await toggles[2].setValue(true)
    await wrapper.get('[data-test="provider-form"]').trigger('submit')
    await flushPromises()

    expect(createProvider).toHaveBeenCalledWith({
      name: 'Local Inbucket',
      type: 'inbucket',
      enabled: true,
      is_default: false,
      config: {
        base_url: 'http://127.0.0.1:9000',
        timeout_seconds: 45,
        poll_interval_seconds: 3,
        max_wait_seconds: 90,
        delete_after_fetch: true,
      },
    })
    expect(showSuccess).toHaveBeenCalledWith('__admin.mailServices.feedback.providerCreated__')
    expect(listProviders).toHaveBeenCalledTimes(2)
    expect(listMailboxes).toHaveBeenCalledWith(2)
  })

  it('imports mailboxes for the provider selected in the batch import dialog', async () => {
    const defaultProvider = providerFixture({ id: 1, name: 'Default Inbucket', type: 'inbucket' })
    const secondaryProvider = providerFixture({ id: 2, name: 'Mail.tm', type: 'mailtm', is_default: false })
    const importedMailbox = mailboxFixture({ id: 11, provider_id: 2, email: 'beta@example.com', mailbox: 'beta' })
    listProviders.mockResolvedValue([defaultProvider, secondaryProvider])
    listMailboxes
      .mockResolvedValueOnce([mailboxFixture()])
      .mockResolvedValueOnce([importedMailbox])
    importMailboxes.mockResolvedValue({
      created: 1,
      skipped: 1,
      updated: 0,
      mailboxes: [importedMailbox],
      errors: [{ email: 'bad@example.com', error: 'invalid email' }],
    } satisfies MailboxImportResult)

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="open-import-mailboxes-button"]').trigger('click')
    expect(wrapper.find('[data-test="mailbox-add-form"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="mailbox-import-textarea"]').attributes('placeholder')).toBe('__admin.mailServices.form.importMailboxesPlaceholderByType.inbucket__')

    await wrapper.get('[data-test="mailbox-import-provider-select"]').setValue('2')
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue('beta@example.com\n\nbad@example.com\n')
    expect(wrapper.get('[data-test="mailbox-import-textarea"]').attributes('placeholder')).toBe('__admin.mailServices.form.importMailboxesPlaceholderByType.default__')
    await wrapper.get('[data-test="mailbox-import-form"]').trigger('submit')
    await flushPromises()

    expect(importMailboxes).toHaveBeenCalledWith(2, {
      items: [{ email: 'beta@example.com' }, { email: 'bad@example.com' }],
    })
    expect(listMailboxes).toHaveBeenLastCalledWith(2)
    expect(wrapper.get('[data-test="import-result"]').text()).toContain('__admin.mailServices.feedback.importCreated__: 1')
    expect(wrapper.get('[data-test="import-result"]').text()).toContain('__admin.mailServices.feedback.importSkipped__: 1')
    expect(wrapper.text()).toContain('bad@example.com: invalid email')
    expect(showSuccess).toHaveBeenCalledWith('__admin.mailServices.feedback.importSuccess:{"created":1,"skipped":1}__')
  })

  it('imports Inbucket addresses with single-label domains', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-import-mailboxes-button"]').trigger('click')
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue('alice@inbucket')
    expect(wrapper.find('[data-test="import-validation-errors"]').exists()).toBe(false)
    expect((wrapper.get('[data-test="import-mailboxes-button"]').element as HTMLButtonElement).disabled).toBe(false)
    await wrapper.get('[data-test="mailbox-import-form"]').trigger('submit')
    await flushPromises()
    expect(importMailboxes).toHaveBeenCalledWith(1, { items: [{ email: 'alice@inbucket' }] })
  })

  it('switches the mailbox pool provider from the mailbox section', async () => {
    const defaultProvider = providerFixture({ id: 1, name: 'Default Inbucket' })
    const secondaryProvider = providerFixture({ id: 2, name: 'Mail.tm', type: 'mailtm', is_default: false })
    const defaultMailbox = mailboxFixture({ id: 10, provider_id: 1, email: 'alpha@example.com', mailbox: 'alpha' })
    const secondaryMailbox = mailboxFixture({ id: 20, provider_id: 2, email: 'beta@example.com', mailbox: 'beta' })
    listProviders.mockResolvedValue([defaultProvider, secondaryProvider])
    listMailboxes.mockImplementation(async (providerId: number) => (providerId === 2 ? [secondaryMailbox] : [defaultMailbox]))

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).toContain('alpha@example.com')
    await wrapper.get('[data-test="mailbox-provider-select"]').setValue('2')
    await flushPromises()

    expect(listMailboxes).toHaveBeenLastCalledWith(2)
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).toContain('beta@example.com')
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).not.toContain('alpha@example.com')
  })

  it('renders compact email-only mailbox rows with click and context action menus', async () => {
    const mailbox = mailboxFixture({
      id: 10,
      email: 'full-address@example.com',
      mailbox: 'internal-mailbox-name',
      notes: 'ready note',
    })
    listMailboxes.mockResolvedValue([mailbox])

    const wrapper = mountView()
    await flushPromises()

    const panel = wrapper.get('[data-test="mailbox-list-panel"]')
    expect(panel.text()).toContain('full-address@example.com')
    expect(panel.text()).not.toContain('internal-mailbox-name')
    expect(panel.text()).not.toContain('ready note')
    expect(wrapper.find('[data-test="mailbox-actions-menu-10"]').exists()).toBe(false)

    expect(wrapper.get('[data-test="mailbox-three-column-layout"]').classes()).toContain('items-stretch')
    expect(panel.classes()).toContain('flex')
    expect(panel.classes()).toContain('flex-col')
    expect(wrapper.get('[data-test="mailbox-scroll-list"]').classes()).toContain('flex-1')

    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    expect(wrapper.get('[data-test="mailbox-actions-menu-10"]').classes()).toContain('fixed')
    expect(wrapper.get('[data-test="mailbox-actions-menu-10"]').text()).toContain('__admin.mailServices.actions.disable__')
    expect(wrapper.get('[data-test="mailbox-actions-menu-10"]').text()).toContain('__admin.mailServices.actions.delete__')

    await wrapper.get('[data-test="mailbox-list-row-10"]').trigger('contextmenu')
    expect(wrapper.get('[data-test="mailbox-actions-menu-10"]').exists()).toBe(true)

    document.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flushPromises()
    expect(wrapper.find('[data-test="mailbox-actions-menu-10"]').exists()).toBe(false)
  })

  it.each(['outlook', 'imap'])('creates a %s provider with only applicable connection fields', async type => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="manage-providers-button"]').trigger('click')
    await wrapper.get('[data-test="create-provider-button"]').trigger('click')
    await wrapper.get('[data-test="provider-type-select"]').setValue(type)
    await wrapper.get('[data-test="provider-name-input"]').setValue('Public mail')
    expect(wrapper.find('[data-test="provider-base-url-input"]').exists()).toBe(false)
    expect(wrapper.findAll('input[type="checkbox"]')).toHaveLength(2)
    if (type === 'imap') {
      await wrapper.get('[data-test="provider-imap-host-input"]').setValue('imap.example.com')
      expect((wrapper.get('[data-test="provider-imap-port-input"]').element as HTMLInputElement).value).toBe('993')
    } else expect(wrapper.find('[data-test="provider-imap-host-input"]').exists()).toBe(false)
    await wrapper.get('[data-test="provider-form"]').trigger('submit')
    await flushPromises()
    expect(createProvider).toHaveBeenCalledWith({
      name: 'Public mail', type, enabled: true, is_default: false,
      config: { timeout_seconds: 30, poll_interval_seconds: 2, max_wait_seconds: 60, ...(type === 'imap' ? { host: 'imap.example.com', port: 993 } : {}) }
    })
  })

  it('keeps an existing provider type fixed while editing', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="manage-providers-button"]').trigger('click')
    await wrapper.get('[data-test="edit-provider-1"]').trigger('click')
    expect((wrapper.get('[data-test="provider-type-select"]').element as HTMLSelectElement).disabled).toBe(true)
  })

  it('keeps pending Outlook mailboxes visible and edits only public credential fields', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'outlook', config: {} })])
    listMailboxes.mockResolvedValue([
      mailboxFixture({ credentials_configured: true, oauth_client_id: 'public-client' }),
      mailboxFixture({ id: 11, email: 'pending@example.com', credentials_configured: false })
    ])
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.get('[data-test="mailbox-credentials-status-11"]').text()).toContain('credentialsMissing')
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    expect((wrapper.get('[data-test="mailbox-client-id-input"]').element as HTMLInputElement).value).toBe('public-client')
    expect((wrapper.get('[data-test="mailbox-refresh-token-input"]').element as HTMLInputElement).value).toBe('')
    expect(wrapper.get('[data-test="mailbox-refresh-token-input"]').attributes('type')).toBe('password')
    await wrapper.get('[data-test="mailbox-credentials-form"]').trigger('submit')
    await flushPromises()
    expect(updateMailbox).toHaveBeenCalledWith(1, 10, { credentials: { client_id: 'public-client' } })
    expect(wrapper.find('[data-test="mailbox-credentials-form"]').exists()).toBe(false)
    await wrapper.get('[data-test="mailbox-actions-button-11"]').trigger('click')
    expect((wrapper.get('[data-test="test-mailbox-11"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('requires a paired new Refresh Token when changing Client ID and clears secrets after saving', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'outlook', config: {} })])
    listMailboxes.mockResolvedValue([mailboxFixture({ credentials_configured: true, oauth_client_id: 'old-client' })])
    updateMailbox.mockResolvedValue(mailboxFixture({ credentials_configured: true, oauth_client_id: 'new-client' }))
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    await wrapper.get('[data-test="mailbox-client-id-input"]').setValue('new-client')
    await wrapper.get('[data-test="mailbox-credentials-form"]').trigger('submit')
    expect(updateMailbox).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('__admin.mailServices.errors.outlookCredentialsRequired__')
    await wrapper.get('[data-test="mailbox-refresh-token-input"]').setValue('fake-refresh-token')
    await wrapper.get('[data-test="mailbox-credentials-form"]').trigger('submit')
    await flushPromises()
    expect(updateMailbox).toHaveBeenCalledWith(1, 10, { credentials: { client_id: 'new-client', refresh_token: 'fake-refresh-token' } })
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    expect((wrapper.get('[data-test="mailbox-refresh-token-input"]').element as HTMLInputElement).value).toBe('')
  })

  it('defaults IMAP username to email, preserves a blank password, and hides secret-bearing save errors', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'imap', config: { host: 'imap.example.com', port: 993 } })])
    listMailboxes.mockResolvedValue([mailboxFixture({ credentials_configured: true })])
    updateMailbox.mockRejectedValue({ response: { data: { message: 'echo fake-password' } } })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    expect((wrapper.get('[data-test="mailbox-username-input"]').element as HTMLInputElement).value).toBe('alpha@example.com')
    expect((wrapper.get('[data-test="mailbox-password-input"]').element as HTMLInputElement).value).toBe('')
    await wrapper.get('[data-test="mailbox-credentials-form"]').trigger('submit')
    await flushPromises()
    expect(updateMailbox).toHaveBeenCalledWith(1, 10, { credentials: { username: 'alpha@example.com' } })
    await wrapper.get('[data-test="mailbox-username-input"]').setValue('custom-user')
    await wrapper.get('[data-test="mailbox-password-input"]').setValue('fake-password')
    await wrapper.get('[data-test="mailbox-credentials-form"]').trigger('submit')
    await flushPromises()
    expect(updateMailbox).toHaveBeenLastCalledWith(1, 10, { credentials: { username: 'custom-user', password: 'fake-password' } })
    expect(showError).toHaveBeenLastCalledWith('__admin.mailServices.errors.saveCredentials__')
    expect((wrapper.get('[data-test="mailbox-password-input"]').element as HTMLInputElement).value).toBe('')
    expect(wrapper.text()).not.toContain('fake-password')
  })

  it.each([
    ['outlook', 'mailbox-refresh-token-input'], ['imap', 'mailbox-password-input']
  ])('clears %s secret inputs on dialog close and provider changes', async (type, secretInput) => {
    listProviders.mockResolvedValue([providerFixture({ type, config: {} }), providerFixture({ id: 2 })])
    listMailboxes.mockResolvedValue([mailboxFixture({ credentials_configured: true, oauth_client_id: 'public-client', imap_username: 'public-user' })])
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    if (type === 'imap') expect((wrapper.get('[data-test="mailbox-username-input"]').element as HTMLInputElement).value).toBe('public-user')
    await wrapper.get(`[data-test="${secretInput}"]`).setValue('temporary-secret')
    await wrapper.findAll('button').find(button => button.text() === '__admin.mailServices.actions.cancel__')!.trigger('click')
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    expect((wrapper.get(`[data-test="${secretInput}"]`).element as HTMLInputElement).value).toBe('')
    await wrapper.get(`[data-test="${secretInput}"]`).setValue('temporary-secret')
    await wrapper.get('[data-test="mailbox-provider-select"]').setValue('2')
    await flushPromises()
    expect(wrapper.find('[data-test="mailbox-credentials-form"]').exists()).toBe(false)
    await wrapper.get('[data-test="mailbox-provider-select"]').setValue('1')
    await flushPromises()
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    expect((wrapper.get(`[data-test="${secretInput}"]`).element as HTMLInputElement).value).toBe('')
  })

  it('requires a password when configuring a pending IMAP mailbox', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'imap', config: {} })])
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="edit-mailbox-credentials-10"]').trigger('click')
    await wrapper.get('[data-test="mailbox-credentials-form"]').trigger('submit')
    expect(updateMailbox).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('__admin.mailServices.errors.imapPasswordRequired__')
  })

  it('tests a configured mailbox without listing messages or consuming a code', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'outlook', config: {} })])
    listMailboxes.mockResolvedValue([mailboxFixture({ credentials_configured: true })])
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="mailbox-actions-button-10"]').trigger('click')
    await wrapper.get('[data-test="test-mailbox-10"]').trigger('click')
    await flushPromises()
    expect(testMailbox).toHaveBeenCalledWith(1, 10)
    expect(testProvider).not.toHaveBeenCalled()
    expect(listMessages).not.toHaveBeenCalled()
    expect(getMessage).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('__admin.mailServices.feedback.mailboxTestPassed__')
  })

  it.each(['outlook', 'imap'])('imports structured %s credentials with public-only previews and clears successful input', async type => {
    const clientId = '11111111-2222-3333-4444-555555555555'
    listProviders.mockResolvedValue([providerFixture({ type, config: {} })])
    importMailboxes.mockResolvedValue({ created: 1, skipped: 1, mailboxes: [], errors: [{ error: 'echo fake-secret fake-password' }] })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-import-mailboxes-button"]').trigger('click')
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue(type === 'outlook'
      ? `alpha@example.com---- fake-password ----${clientId}----fake-secret` : 'alpha@example.com----fake-secret')
    const preview = wrapper.get('[data-test="import-preview"]').text()
    expect(preview).toContain('alpha@example.com')
    expect(preview).not.toContain('fake-secret')
    expect(preview).not.toContain('fake-password')
    await wrapper.get('[data-test="mailbox-import-form"]').trigger('submit')
    await flushPromises()
    expect(importMailboxes).toHaveBeenCalledWith(1, { items: [{ email: 'alpha@example.com', credentials: type === 'outlook'
      ? { client_id: clientId, refresh_token: 'fake-secret', password: ' fake-password ' } : { username: 'alpha@example.com', password: 'fake-secret' } }] })
    expect((wrapper.get('[data-test="mailbox-import-textarea"]').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.find('[data-test="import-preview"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="import-result"]').text()).not.toContain('fake-secret')
    expect(wrapper.get('[data-test="import-result"]').text()).not.toContain('fake-password')
    expect(wrapper.text()).not.toContain('fake-password')
  })

  it('reports only line numbers and fixed reasons for ambiguous Outlook imports', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'outlook', config: {} })])
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-import-mailboxes-button"]').trigger('click')
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue('\nalpha@example.com----fake-secret----other-secret')
    expect(wrapper.get('[data-test="import-validation-errors"]').text()).toContain('"line":2')
    expect(wrapper.get('[data-test="import-validation-errors"]').text()).not.toContain('fake-secret')
    expect(wrapper.get('[data-test="import-validation-errors"]').text()).not.toContain('alpha@example.com')
    await wrapper.get('[data-test="mailbox-import-form"]').trigger('submit')
    expect(importMailboxes).not.toHaveBeenCalled()
  })

  it('clears import secrets and results on provider changes and dialog close without browser persistence', async () => {
    listProviders.mockResolvedValue([providerFixture({ type: 'imap', config: {} }), providerFixture({ id: 2, type: 'outlook', config: {} })])
    const storageSpy = vi.spyOn(Storage.prototype, 'setItem')
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-import-mailboxes-button"]').trigger('click')
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue('alpha@example.com----fake-secret')
    await wrapper.get('[data-test="mailbox-import-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-test="import-result"]').exists()).toBe(true)
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue('alpha@example.com----fake-secret')
    await wrapper.get('[data-test="mailbox-import-provider-select"]').setValue('2')
    expect((wrapper.get('[data-test="mailbox-import-textarea"]').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.find('[data-test="import-result"]').exists()).toBe(false)
    await wrapper.get('[data-test="mailbox-import-textarea"]').setValue('temporary-secret')
    await wrapper.findAll('button').find(button => button.text() === '__admin.mailServices.actions.cancel__')!.trigger('click')
    await wrapper.get('[data-test="open-import-mailboxes-button"]').trigger('click')
    expect((wrapper.get('[data-test="mailbox-import-textarea"]').element as HTMLTextAreaElement).value).toBe('')
    expect(storageSpy).not.toHaveBeenCalled()
    storageSpy.mockRestore()
  })

  it('searches and paginates the mailbox list', async () => {
    const manyMailboxes = Array.from({ length: 12 }, (_, index) => {
      const n = index + 1
      return mailboxFixture({
        id: n,
        email: `user${String(n).padStart(2, '0')}@example.com`,
        mailbox: `mailbox-${n}`,
      })
    })
    listMailboxes.mockResolvedValue(manyMailboxes)

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).toContain('user01@example.com')
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).not.toContain('user12@example.com')

    await wrapper.get('[data-test="mailbox-next-page"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).toContain('user12@example.com')
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).not.toContain('user01@example.com')

    await wrapper.get('[data-test="mailbox-search-input"]').setValue('user03')
    await flushPromises()
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).toContain('user03@example.com')
    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).not.toContain('user12@example.com')
  })

  it('selects a mailbox on the left, then shows message list and selected message detail', async () => {
    const summary = messageSummaryFixture()
    const fullMessage = messageFixture()
    listMessages.mockResolvedValue([summary])
    getMessage.mockResolvedValue(fullMessage)

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-test="mailbox-list-panel"]').text()).toContain('alpha@example.com')
    expect(wrapper.get('[data-test="message-list-panel"]').text()).toContain('__admin.mailServices.messages.selectMailbox__')
    expect(wrapper.get('[data-test="message-detail-panel"]').text()).toContain('__admin.mailServices.messages.selectMessage__')

    await wrapper.get('[data-test="mailbox-list-item-10"]').trigger('click')
    await flushPromises()

    expect(listMessages).toHaveBeenCalledWith(1, 10)
    expect(getMessage).not.toHaveBeenCalled()
    expect(wrapper.get('[data-test="message-list-panel"]').text()).toContain('Verify your account')

    await wrapper.get('[data-test="message-item-msg-1"]').trigger('click')
    await flushPromises()

    expect(getMessage).toHaveBeenCalledWith(1, 10, 'msg-1')
    expect(wrapper.get('[data-test="message-subject"]').text()).toBe('Verify your account')
    expect(wrapper.get('[data-test="message-from"]').text()).toBe('sender@example.com')
    expect(wrapper.get('[data-test="message-text"]').text()).toContain('123456')
    expect(wrapper.get('[data-test="message-html"]').text()).toContain('<strong>Your verification code is 123456</strong>')
  })
})
