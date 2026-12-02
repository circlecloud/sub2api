import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import BulkEditGroupModal from '../BulkEditGroupModal.vue'
import { adminAPI } from '@/api/admin'

const { showError, showSuccess } = vi.hoisted(() => ({
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showSuccess })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      bulkUpdate: vi.fn(),
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

const selectedGroups = [
  {
    id: 1,
    name: 'g1',
    platform: 'anthropic',
    subscription_type: 'standard',
    status: 'active',
  },
  {
    id: 2,
    name: 'g2',
    platform: 'anthropic',
    subscription_type: 'standard',
    status: 'active',
  },
]

function expectTextOrder(text: string, keys: string[]) {
  let previousIndex = -1
  for (const key of keys) {
    const index = text.indexOf(key)
    expect(index, `${key} should be present`).toBeGreaterThanOrEqual(0)
    expect(index, `${key} should appear after previous item`).toBeGreaterThan(previousIndex)
    previousIndex = index
  }
}

function mountModal(extraProps: Record<string, unknown> = {}) {
  return mount(BulkEditGroupModal, {
    props: {
      show: true,
      groupIds: [1, 2],
      selectedGroups,
      allGroups: selectedGroups,
      ...extraProps,
    } as any,
    global: {
      plugins: [createPinia()],
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `
            <select
              v-bind="$attrs"
              :value="modelValue"
              @change="$emit('update:modelValue', $event.target.value)"
            >
              <option v-for="option in options" :key="option.value" :value="option.value">
                {{ option.label }}
              </option>
            </select>
          `
        },
        Icon: true,
      }
    }
  })
}

describe('BulkEditGroupModal', () => {
  beforeEach(() => {
    showError.mockReset()
    showSuccess.mockReset()
    vi.mocked(adminAPI.groups.bulkUpdate).mockReset()
    vi.mocked(adminAPI.groups.bulkUpdate).mockResolvedValue({
      success: 2,
      failed: 0,
      results: [],
    } as any)
  })

  it('只提交已勾选字段到 field_mask 和 patch', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-group-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-rate-multiplier').setValue('1.5')
    await wrapper.get('#bulk-edit-group-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-status').setValue('inactive')

    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith([1, 2], ['rate_multiplier', 'status'], {
      rate_multiplier: 1.5,
      status: 'inactive',
    })
  })

  it('勾选清空降级分组时，应把 null 写入 patch', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-group-fallback-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith([1, 2], ['fallback_group_id'], {
      fallback_group_id: null,
    })
  })

  it('勾选从分组复制账号时提交源分组 ID', async () => {
    const wrapper = mountModal({
      allGroups: [
        ...selectedGroups,
        {
          id: 10,
          name: 'source',
          platform: 'anthropic',
          subscription_type: 'standard',
          status: 'active',
          account_count: 3,
        },
      ],
    })

    await wrapper.get('#bulk-edit-group-copy-accounts-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-copy-accounts-select').setValue('10')
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith([1, 2], ['copy_accounts_from_group_ids'], {
      copy_accounts_from_group_ids: [10],
    })
  })

  it('勾选图片定价时提交图片生成配置字段', async () => {
    const openaiGroups = selectedGroups.map((group) => ({ ...group, platform: 'openai' }))
    const wrapper = mountModal({
      selectedGroups: openaiGroups,
      allGroups: openaiGroups,
    })

    await wrapper.get('#bulk-edit-group-image-pricing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-allow-image-generation').setValue(true)
    await wrapper.get('#bulk-edit-group-image-rate-independent').setValue(true)
    await wrapper.get('#bulk-edit-group-image-rate-multiplier').setValue('0.75')
    await wrapper.get('#bulk-edit-group-image-price-1k').setValue('0.134')
    await wrapper.get('#bulk-edit-group-image-price-2k').setValue('0.201')
    await wrapper.get('#bulk-edit-group-image-price-4k').setValue('0.268')

    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith(
      [1, 2],
      [
        'allow_image_generation',
        'image_rate_independent',
        'image_rate_multiplier',
        'image_price_1k',
        'image_price_2k',
        'image_price_4k',
      ],
      {
        allow_image_generation: true,
        image_rate_independent: true,
        image_rate_multiplier: 0.75,
        image_price_1k: 0.134,
        image_price_2k: 0.201,
        image_price_4k: 0.268,
      }
    )
  })

  it('批量通用和 Anthropic 配置展示与编辑弹窗一致的说明和状态文案', () => {
    const wrapper = mountModal()

    expect(wrapper.text()).toContain('admin.groups.rateMultiplierHint')
    expect(wrapper.text()).toContain('admin.groups.form.rpmLimitHint')
    expect(wrapper.text()).toContain('admin.groups.public')
    expect(wrapper.text()).toContain('admin.groups.claudeCode.tooltip')
    expect(wrapper.text()).toContain('admin.groups.claudeCode.disabled')
    expect(wrapper.text()).toContain('admin.groups.claudeCode.fallbackHint')
    expect(wrapper.text()).toContain('admin.groups.invalidRequestFallback.hint')
  })

  it('批量图片定价展示与编辑弹窗一致的标题、说明和价格预览', () => {
    const openaiGroups = selectedGroups.map((group) => ({ ...group, platform: 'openai' }))
    const wrapper = mountModal({
      selectedGroups: openaiGroups,
      allGroups: openaiGroups,
    })

    expect(wrapper.text()).toContain('admin.groups.imagePricing.title')
    expect(wrapper.text()).toContain('admin.groups.imagePricing.description')
    expect(wrapper.text()).toContain('admin.groups.imagePricing.modeHint')
    expect(wrapper.text()).toContain('admin.groups.imagePricing.finalPricePreview')
  })

  it('批量 OpenAI 配置区顺序与编辑弹窗一致', () => {
    const openaiGroups = selectedGroups.map((group) => ({ ...group, platform: 'openai' }))
    const wrapper = mountModal({
      selectedGroups: openaiGroups,
      allGroups: openaiGroups,
    })

    expectTextOrder(wrapper.text(), [
      'admin.groups.form.rateMultiplier',
      'admin.groups.form.rpmLimit',
      'admin.groups.form.exclusive',
      'admin.groups.form.status',
      'admin.groups.imagePricing.title',
      'admin.groups.openaiMessages.title',
      'admin.groups.bulkEdit.accountFilters',
    ])
  })

  it('批量 OpenAI Messages 映射详情仅在勾选更新并开启调度后展示', async () => {
    const openaiGroups = selectedGroups.map((group) => ({ ...group, platform: 'openai' }))
    const wrapper = mountModal({
      selectedGroups: openaiGroups,
      allGroups: openaiGroups,
    })

    expect(wrapper.text()).toContain('admin.groups.openaiMessages.title')
    expect(wrapper.text()).not.toContain('admin.groups.openaiMessages.familyMappingTitle')
    expect(wrapper.text()).not.toContain('admin.groups.openaiMessages.exactMappingHint')

    await wrapper.get('#bulk-edit-group-openai-enabled').setValue(true)
    expect(wrapper.text()).toContain('admin.groups.openaiMessages.allowDispatchHint')
    expect(wrapper.text()).not.toContain('admin.groups.openaiMessages.familyMappingTitle')

    await wrapper.get('#bulk-edit-group-openai-allow-dispatch').trigger('click')
    expect(wrapper.text()).toContain('admin.groups.openaiMessages.familyMappingTitle')
    expect(wrapper.text()).toContain('admin.groups.openaiMessages.familyMappingHint')
    expect(wrapper.text()).toContain('admin.groups.openaiMessages.exactMappingHint')
    expect(wrapper.text()).toContain('admin.groups.openaiMessages.noExactMappings')
    expect(wrapper.text()).toContain('admin.groups.openaiMessages.addExactMapping')
  })

  it('批量 Antigravity 配置区顺序与编辑弹窗一致', () => {
    const antigravityGroups = selectedGroups.map((group) => ({ ...group, platform: 'antigravity' }))
    const wrapper = mountModal({
      selectedGroups: antigravityGroups,
      allGroups: antigravityGroups,
    })

    expectTextOrder(wrapper.text(), [
      'admin.groups.imagePricing.title',
      'admin.groups.supportedScopes.title',
      'admin.groups.mcpXml.title',
      'admin.groups.bulkEdit.accountFilters',
      'admin.groups.invalidRequestFallback.title',
    ])
  })

  it('批量 Kiro 分组支持账号过滤配置', () => {
    const kiroGroups = selectedGroups.map((group) => ({ ...group, platform: 'kiro' }))
    const wrapper = mountModal({
      selectedGroups: kiroGroups,
      allGroups: kiroGroups,
    })

    expect(wrapper.text()).toContain('admin.groups.bulkEdit.accountFilters')
  })

  it('批量 Antigravity 配置展示与编辑弹窗一致的提示和状态文案', () => {
    const antigravityGroups = selectedGroups.map((group) => ({ ...group, platform: 'antigravity' }))
    const wrapper = mountModal({
      selectedGroups: antigravityGroups,
      allGroups: antigravityGroups,
    })

    expect(wrapper.text()).toContain('admin.groups.mcpXml.tooltip')
    expect(wrapper.text()).toContain('admin.groups.mcpXml.enabled')
    expect(wrapper.text()).toContain('admin.groups.supportedScopes.title')
    expect(wrapper.text()).toContain('admin.groups.supportedScopes.tooltip')
    expect(wrapper.text()).toContain('admin.groups.supportedScopes.hint')
  })

  it('批量编辑 OpenAI Messages 时提交精确模型映射', async () => {
    const openaiGroups = selectedGroups.map((group) => ({ ...group, platform: 'openai' }))
    const wrapper = mountModal({
      selectedGroups: openaiGroups,
      allGroups: openaiGroups,
    })

    await wrapper.get('#bulk-edit-group-openai-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-openai-allow-dispatch').trigger('click')
    await wrapper.get('#bulk-edit-group-openai-opus-model').setValue('gpt-5.4-high')
    await wrapper.get('#bulk-edit-group-openai-sonnet-model').setValue('gpt-5.3-codex')
    await wrapper.get('#bulk-edit-group-openai-haiku-model').setValue('gpt-5.4-mini')
    await wrapper.get('[data-test="bulk-edit-openai-add-exact-mapping"]').trigger('click')
    await wrapper.get('[data-test="bulk-edit-openai-claude-model-0"]').setValue('claude-sonnet-4-5-20250929')
    await wrapper.get('[data-test="bulk-edit-openai-target-model-0"]').setValue('gpt-5.4-mini-high')

    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith(
      [1, 2],
      ['allow_messages_dispatch', 'messages_dispatch_model_config'],
      {
        allow_messages_dispatch: true,
        messages_dispatch_model_config: {
          opus_mapped_model: 'gpt-5.4-high',
          sonnet_mapped_model: 'gpt-5.3-codex',
          haiku_mapped_model: 'gpt-5.4-mini',
          exact_model_mappings: {
            'claude-sonnet-4-5-20250929': 'gpt-5.4-mini-high',
          },
        },
      }
    )
  })

  it('批量编辑 OpenAI Messages 只勾选提交时保留已有精确模型映射', async () => {
    const openaiGroups = [
      {
        id: 1,
        name: 'openai-g1',
        platform: 'openai',
        subscription_type: 'standard',
        status: 'active',
        allow_messages_dispatch: true,
        messages_dispatch_model_config: {
          opus_mapped_model: 'gpt-5.4',
          sonnet_mapped_model: 'gpt-5.3-codex',
          haiku_mapped_model: 'gpt-5.4-mini',
          exact_model_mappings: {
            'claude-sonnet-4-5-20250929': 'gpt-5.4-mini-high',
          },
        },
      },
    ]
    const wrapper = mountModal({
      groupIds: [1],
      selectedGroups: openaiGroups,
      allGroups: openaiGroups,
    })

    await wrapper.get('#bulk-edit-group-openai-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith(
      [1],
      ['allow_messages_dispatch', 'messages_dispatch_model_config'],
      {
        allow_messages_dispatch: true,
        messages_dispatch_model_config: {
          opus_mapped_model: 'gpt-5.4',
          sonnet_mapped_model: 'gpt-5.3-codex',
          haiku_mapped_model: 'gpt-5.4-mini',
          exact_model_mappings: {
            'claude-sonnet-4-5-20250929': 'gpt-5.4-mini-high',
          },
        },
      }
    )
  })

  it('订阅范围默认不修改，启用后可整体替换或显式清空', async () => {
    const sources = selectedGroups.map(group => ({ ...group, subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: [
      ...sources,
      { ...selectedGroups[0], id: 10, name: 'Target A' },
      { ...selectedGroups[0], id: 11, name: 'Target B' },
    ] })
    expect(wrapper.text()).toContain('admin.groups.usableGroups.unchanged')
    await wrapper.get('#bulk-edit-group-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['status'], { status: 'active' })

    await wrapper.get('#bulk-edit-group-status-enabled').setValue(false)
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="10"]').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="11"]').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['usable_group_ids'], { usable_group_ids: [10, 11] })
    await wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="10"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="11"]').setValue(false)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['usable_group_ids'], { usable_group_ids: [] })
    wrapper.unmount()
  })

  it.each([
    { platforms: ['composite', 'composite'], expected: [10, 11, 12] },
    { platforms: ['composite', 'openai'], expected: [10] },
    { platforms: ['openai', 'anthropic'], expected: [] },
  ])('按原组平台交集展示候选 $platforms 并允许统一清空', async ({ platforms, expected }) => {
    const sources = selectedGroups.map((group, index) => ({ ...group, platform: platforms[index], subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: [
      ...sources,
      { ...selectedGroups[0], id: 10, platform: 'openai' },
      { ...selectedGroups[0], id: 11, platform: 'anthropic' },
      { ...selectedGroups[0], id: 12, platform: 'composite' },
      { ...selectedGroups[0], id: 13, platform: 'openai', status: 'inactive' },
      { ...selectedGroups[0], id: 14, platform: 'openai', subscription_type: 'subscription' },
    ] })
    const scope = wrapper.get('[data-testid="bulk-edit-usable-groups"]')
    expect(scope.findAll('input[type="checkbox"][value]').map(input => Number(input.attributes('value')))).toEqual(expected)
    if (expected.length === 0) expect(scope.text()).toContain('admin.groups.usableGroups.noCommonPlatform')
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    expect(wrapper.get('button[form="bulk-edit-group-form"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['usable_group_ids'], { usable_group_ids: [] })
    wrapper.unmount()
  })

  it('Composite 与 OpenAI 订阅原组混选时可统一替换为 OpenAI 目标', async () => {
    const sources = selectedGroups.map((group, index) => ({ ...group, platform: index === 0 ? 'composite' : 'openai', subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: [
      ...sources, { ...selectedGroups[0], id: 10, platform: 'openai' },
    ] })
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="10"]').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['usable_group_ids'], { usable_group_ids: [10] })
    vi.mocked(adminAPI.groups.bulkUpdate).mockClear()
    await wrapper.get('#bulk-edit-group-status-enabled').setValue(true)
    expect(wrapper.get('button[form="bulk-edit-group-form"]').attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    expect(adminAPI.groups.bulkUpdate).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('范围批量更新部分成功时仍通知列表刷新', async () => {
    vi.mocked(adminAPI.groups.bulkUpdate).mockResolvedValueOnce({
      success: 1, failed: 1,
      results: [{ group_id: 1, success: true }, { group_id: 2, success: false, error: 'invalid target' }],
    })
    const sources = selectedGroups.map(group => ({ ...group, subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: sources })
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['usable_group_ids'], { usable_group_ids: [] })
    expect(wrapper.emitted('updated')).toHaveLength(1)
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it.each([
    { includeSelf: false, targets: [] },
    { includeSelf: false, targets: [10] },
    { includeSelf: true, targets: [] },
    { includeSelf: true, targets: [10] },
  ])('保存自身 $includeSelf 与共同目标 $targets 的独立范围', async ({ includeSelf, targets }) => {
    vi.mocked(adminAPI.groups.bulkUpdate).mockResolvedValue({ success: 1, failed: 0, results: [] })
    const sources = selectedGroups.map(group => ({ ...group, subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: [
      ...sources, { ...selectedGroups[0], id: 10 },
      { ...selectedGroups[0], id: 11, subscription_type: 'subscription' },
    ] })
    const self = wrapper.get('#bulk-edit-group-include-self')
    expect((self.element as HTMLInputElement).checked).toBe(false)
    expect(self.element.closest('fieldset')?.disabled).toBe(true)
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await self.setValue(includeSelf)
    for (const id of targets) await wrapper.get(`[data-testid="bulk-edit-usable-groups"] input[value="${id}"]`).setValue(true)
    expect(wrapper.find('[data-testid="bulk-edit-usable-groups"] input[value="11"]').exists()).toBe(false)
    await wrapper.get('#bulk-edit-group-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    if (includeSelf) {
      expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(2)
      for (const id of [1, 2]) expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith(
        [id], ['status', 'usable_group_ids'], { status: 'active', usable_group_ids: [id, ...targets] }
      )
    } else {
      expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith(
        [1, 2], ['status', 'usable_group_ids'], { status: 'active', usable_group_ids: targets }
      )
    }
    expect(wrapper.emitted('updated')).toHaveLength(1)
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('跨平台没有共同目标时可分别显式包含各组自身', async () => {
    const sources = selectedGroups.map((group, index) => ({ ...group, platform: index ? 'openai' : 'anthropic', subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: sources })
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-include-self').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(2)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith([1], ['usable_group_ids'], { usable_group_ids: [1] })
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith([2], ['usable_group_ids'], { usable_group_ids: [2] })
    wrapper.unmount()
  })

  it.each(['network', 'business'])('逐组保存发生 %s 部分失败时汇总通知并刷新成功结果', async failure => {
    vi.mocked(adminAPI.groups.bulkUpdate).mockResolvedValueOnce({ success: 1, failed: 0, results: [] })
    if (failure === 'network') vi.mocked(adminAPI.groups.bulkUpdate).mockRejectedValueOnce(new Error('offline'))
    else vi.mocked(adminAPI.groups.bulkUpdate).mockResolvedValueOnce({ success: 0, failed: 1, results: [] })
    const sources = selectedGroups.map(group => ({ ...group, subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: sources })
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-include-self').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(2)
    expect(showError).toHaveBeenCalledWith('admin.groups.bulkEdit.partialSuccess:{"success":1,"failed":1}')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.emitted('updated')).toHaveLength(1)
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('逐组保存全部网络失败时保留弹窗和输入', async () => {
    vi.mocked(adminAPI.groups.bulkUpdate).mockRejectedValue(new Error('offline'))
    const sources = selectedGroups.map(group => ({ ...group, subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: sources })
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-include-self').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('admin.groups.bulkEdit.failed')
    expect(wrapper.emitted('updated')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
    expect((wrapper.get('#bulk-edit-group-include-self').element as HTMLInputElement).checked).toBe(true)
    wrapper.unmount()
  })

  it('关闭范围更新后省略自身选择，重新打开重置自身和共同目标', async () => {
    const sources = selectedGroups.map(group => ({ ...group, subscription_type: 'subscription' }))
    const wrapper = mountModal({ selectedGroups: sources, allGroups: [...sources, { ...selectedGroups[0], id: 10 }] })
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-include-self').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="10"]').setValue(true)
    await wrapper.get('#bulk-edit-group-usable-groups-enabled').setValue(false)
    await wrapper.get('#bulk-edit-group-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.groups.bulkUpdate).toHaveBeenCalledWith([1, 2], ['status'], { status: 'active' })
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect((wrapper.get('#bulk-edit-group-usable-groups-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('#bulk-edit-group-include-self').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-edit-usable-groups"] input[value="10"]').element as HTMLInputElement).checked).toBe(false)
    wrapper.unmount()
  })

  it('混合订阅和标准分组时隐藏可用分组并省略范围字段', async () => {
    const wrapper = mountModal({ selectedGroups: [
      { ...selectedGroups[0], subscription_type: 'subscription' }, selectedGroups[1],
    ] })
    expect(wrapper.find('[data-testid="bulk-edit-usable-groups"]').exists()).toBe(false)
    await wrapper.get('#bulk-edit-group-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.groups.bulkUpdate).toHaveBeenLastCalledWith([1, 2], ['status'], { status: 'active' })
    wrapper.unmount()
  })

  it('混合平台分组不允许提交', async () => {
    const wrapper = mountModal({
      selectedGroups: [
        selectedGroups[0],
        { ...selectedGroups[1], platform: 'openai' },
      ],
    })

    await wrapper.get('#bulk-edit-group-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.groups.bulkUpdate).not.toHaveBeenCalled()
  })
})
