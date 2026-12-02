import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick } from 'vue'

import ChannelsView from '../ChannelsView.vue'

const {
  listChannels,
  getAllGroups,
  importModelMapping,
  getWebSearchEmulationConfig,
  showError,
  showSuccess,
} = vi.hoisted(() => ({
  listChannels: vi.fn(),
  getAllGroups: vi.fn(),
  importModelMapping: vi.fn(),
  getWebSearchEmulationConfig: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    channels: {
      list: listChannels,
      update: vi.fn(),
      create: vi.fn(),
      remove: vi.fn(),
      importModelMapping,
    },
    groups: {
      getAll: getAllGroups,
    },
    settings: {
      getWebSearchEmulationConfig,
    },
    accounts: {
      list: vi.fn(),
      getById: vi.fn(),
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (_key: string, arg2?: unknown, arg3?: unknown) => {
        if (typeof arg3 === 'string') return arg3
        if (typeof arg2 === 'string') return arg2
        return _key
      },
    }),
  }
})

const makeChannel = (overrides: Record<string, unknown> = {}) => ({
  id: 1,
  name: 'Channel 1',
  description: '',
  status: 'active',
  billing_model_source: 'channel_mapped',
  restrict_models: false,
  features_config: {},
  group_ids: [101],
  model_pricing: [],
  model_mapping: {},
  apply_pricing_to_account_stats: false,
  account_stats_pricing_rules: [],
  created_at: '2026-05-01T00:00:00Z',
  updated_at: '2026-05-01T00:00:00Z',
  ...overrides,
})

const groups = [
  {
    id: 101,
    name: 'Anthropic Group',
    platform: 'anthropic',
    rate_multiplier: 1,
    account_count: 2,
  },
]

const PricingEntryCardStub = defineComponent({
  name: 'PricingEntryCard',
  props: ['entry', 'platform', 'suggestedModels', 'suggestedModelsLoading'],
  emits: ['update', 'remove', 'openModelSuggestions'],
  setup(props, { emit }) {
    return () => h('div', { 'data-testid': 'pricing-entry' }, [
      h('span', { 'data-testid': 'pricing-models' }, props.entry.models.join(',')),
      h('span', { 'data-testid': 'pricing-mode' }, props.entry.billing_mode),
      h('span', { 'data-testid': `pricing-suggestions-${props.platform}` }, (props.suggestedModels || []).join(',')),
      h('button', { 'data-testid': `request-pricing-suggestions-${props.platform}`, onClick: () => emit('openModelSuggestions') }, 'request suggestions'),
      h('button', { 'data-testid': `remove-${props.entry.models[0]}`, onClick: () => emit('remove') }, 'remove'),
    ])
  },
})

const ModelTagInputStub = defineComponent({
  name: 'ModelTagInput',
  props: ['models', 'platform'],
  emits: ['update:models'],
  setup(props, { emit }) {
    return () => h('div', { 'data-testid': `channel-mapping-whitelist-${props.platform}` }, [
      h('span', { 'data-testid': `channel-mapping-whitelist-value-${props.platform}` }, props.models.join(',')),
      h('button', {
        'data-testid': `channel-mapping-whitelist-update-${props.platform}`,
        onClick: () => emit('update:models', ['new-model'])
      }, 'update whitelist')
    ])
  },
})

function mountView(channel = makeChannel()) {
  listChannels.mockResolvedValue({ items: [channel], total: 1 })
  getAllGroups.mockResolvedValue(groups)
  getWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] })

  return mount(ChannelsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        DataTable: { template: '<div><slot name="cell-actions" :row="data[0]" /></div>', props: ['data'] },
        Pagination: true,
        BaseDialog: { template: '<div v-if="show"><slot /><slot name="footer" /></div>', props: ['show'] },
        ConfirmDialog: true,
        EmptyState: true,
        Select: { template: '<select />', props: ['modelValue', 'options'] },
        Icon: { template: '<span />' },
        PlatformIcon: { template: '<span />' },
        Toggle: { template: '<input type="checkbox" />' },
        PricingEntryCard: PricingEntryCardStub,
        ModelTagInput: ModelTagInputStub,
      },
    },
  })
}

async function openAnthropicTab(wrapper: ReturnType<typeof mount>) {
  await flushPromises()
  await (wrapper.vm as unknown as { openEditDialog: (channel: unknown) => Promise<void> }).openEditDialog((wrapper.vm as unknown as { channels: unknown[] }).channels[0])
  ;(wrapper.vm as unknown as { activeTab: string }).activeTab = 'anthropic'
  await nextTick()
}

describe('ChannelsView model mapping import and pricing suggestions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('disables import button when current section has no group selected', async () => {
    const wrapper = mountView(makeChannel({ group_ids: [], model_mapping: { anthropic: {} } }))

    await openAnthropicTab(wrapper)

    expect(wrapper.get('[data-testid="import-model-mapping-anthropic"]').attributes('disabled')).toBeDefined()
  })

  it('imports selected group model mapping and updates current section mapping', async () => {
    importModelMapping.mockResolvedValue({
      mapping: { 'claude-sonnet-4': 'claude-sonnet-4-20250514', existing: 'kept' },
      imported_count: 1,
      skipped_count: 1,
      source_account_count: 2,
    })
    const wrapper = mountView(makeChannel({
      group_ids: [101],
      model_mapping: { anthropic: { existing: 'kept' } },
    }))

    await openAnthropicTab(wrapper)
    await wrapper.get('[data-testid="import-model-mapping-anthropic"]').trigger('click')
    await flushPromises()

    expect(importModelMapping).toHaveBeenCalledWith({
      platform: 'anthropic',
      group_ids: [101],
      existing_mapping: { existing: 'kept' },
      mode: 'fill_missing',
    })
    const section = (wrapper.vm as unknown as { form: { platforms: Array<{ model_mapping: Record<string, string> }> } }).form.platforms[0]
    expect(section.model_mapping).toEqual({ 'claude-sonnet-4': 'claude-sonnet-4-20250514', existing: 'kept' })
    expect(showSuccess).toHaveBeenCalledWith(expect.stringContaining('Imported 1 model mappings'))
  })

  it('shows identity channel model mapping as whitelist mode and edits it as identity mappings', async () => {
    const wrapper = mountView(makeChannel({
      group_ids: [101],
      model_mapping: { anthropic: { 'claude-sonnet-4': 'claude-sonnet-4' } },
    }))

    await openAnthropicTab(wrapper)

    expect(wrapper.get('[data-testid="channel-mapping-mode-whitelist-anthropic"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="channel-mapping-mode-mapping-anthropic"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="channel-mapping-whitelist-value-anthropic"]').text()).toBe('claude-sonnet-4')

    await wrapper.get('[data-testid="channel-mapping-whitelist-update-anthropic"]').trigger('click')

    const section = (wrapper.vm as unknown as { form: { platforms: Array<{ model_mapping: Record<string, string> }> } }).form.platforms[0]
    expect(section.model_mapping).toEqual({ 'new-model': 'new-model' })
  })

  it('shows non-identity channel model mapping in mapping mode', async () => {
    const wrapper = mountView(makeChannel({
      group_ids: [101],
      model_mapping: { anthropic: { 'client-model': 'upstream-model' } },
    }))

    await openAnthropicTab(wrapper)

    expect(wrapper.find('[data-testid="channel-mapping-whitelist-anthropic"]').exists()).toBe(false)
    const values = wrapper.findAll('input').map(input => (input.element as HTMLInputElement).value)
    expect(values).toContain('client-model')
    expect(values).toContain('upstream-model')
  })

  it('loads current section group models as pricing model suggestions', async () => {
    importModelMapping.mockResolvedValue({
      mapping: { 'claude-alpha': 'claude-alpha', 'kiro-sonnet': 'kiro-sonnet' },
      imported_count: 2,
      skipped_count: 0,
      source_account_count: 2,
    })
    const wrapper = mountView(makeChannel({
      group_ids: [101],
      model_pricing: [
        { platform: 'anthropic', models: [], billing_mode: 'token', input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, image_output_price: null, per_request_price: null, intervals: [] },
      ],
    }))

    await openAnthropicTab(wrapper)
    await wrapper.get('[data-testid="request-pricing-suggestions-anthropic"]').trigger('click')
    await flushPromises()

    expect(importModelMapping).toHaveBeenCalledWith({
      platform: 'anthropic',
      group_ids: [101],
      existing_mapping: {},
      mode: 'fill_missing',
    })
    expect(wrapper.get('[data-testid="pricing-suggestions-anthropic"]').text()).toBe('claude-alpha,kiro-sonnet')
  })

  it('requires a direct USD per credit price for credit billing mode', async () => {
    const wrapper = mountView(makeChannel({
      model_pricing: [
        {
          platform: 'anthropic',
          models: ['kiro-credit-model'],
          billing_mode: 'credit',
          input_price: null,
          output_price: null,
          cache_write_price: null,
          cache_read_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [{ min_tokens: 0, max_tokens: null, tier_label: '', input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: 0.2, sort_order: 0 }],
        },
      ],
    }))

    await openAnthropicTab(wrapper)
    await (wrapper.vm as unknown as { handleSubmit: () => Promise<void> }).handleSubmit()

    expect(showError).toHaveBeenCalledWith(expect.stringContaining('USD / upstream credit'))
  })

  it('requires a direct USD per credit price for account stats pricing rules', async () => {
    const wrapper = mountView(makeChannel({
      model_pricing: [],
      account_stats_pricing_rules: [
        {
          id: 1,
          name: 'rule',
          group_ids: [101],
          account_ids: [],
          pricing: [
            {
              platform: 'anthropic',
              models: ['kiro-credit-model'],
              billing_mode: 'credit',
              input_price: null,
              output_price: null,
              cache_write_price: null,
              cache_read_price: null,
              image_output_price: null,
              per_request_price: null,
              intervals: [{ min_tokens: 0, max_tokens: null, tier_label: '', input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: 0.2, sort_order: 0 }],
            },
          ],
        },
      ],
    }))

    await openAnthropicTab(wrapper)
    await (wrapper.vm as unknown as { handleSubmit: () => Promise<void> }).handleSubmit()

    expect(showError).toHaveBeenCalledWith(expect.stringContaining('USD / upstream credit'))
  })
})
