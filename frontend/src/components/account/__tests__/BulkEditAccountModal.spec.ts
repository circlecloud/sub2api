import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import BulkEditAccountModal from '../BulkEditAccountModal.vue'
import ModelWhitelistSelector from '../ModelWhitelistSelector.vue'
import { adminAPI } from '@/api/admin'

const { showError, showSuccess, translate } = vi.hoisted(() => ({
  showError: vi.fn(),
  showSuccess: vi.fn(),
  translate: vi.fn((key: string) => key)
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
    showInfo: vi.fn()
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    settings: { getOpenAISettings: vi.fn().mockResolvedValue({ openai_free_model_ids: [], openai_paid_model_ids: [] }) },
    accounts: {
      bulkUpdate: vi.fn(),
      getBatchAvailableModels: vi.fn().mockResolvedValue({ models: [{ id: 'replacement' }] }),
      resolveBulkUpdateTargets: vi.fn().mockResolvedValue({ items: [{ id: 7 }, { id: 8 }], total: 2 }),
      checkMixedChannelRisk: vi.fn()
    }
  }
}))

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn(),
  getKiroDefaultModelMapping: vi.fn()
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: translate
    })
  }
})

function mountModal(extraProps: Record<string, unknown> = {}) {
  return mount(BulkEditAccountModal, {
    props: {
      show: true,
      accountIds: [1, 2],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey', credentials: {}, extra: {} })),
      selectedPlatforms: ['antigravity'],
      selectedTypes: ['apikey'],
      proxies: [],
      groups: [],
      ...extraProps
    } as any,
    global: {
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ConfirmDialog: true,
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
        ProxySelector: {
          props: ['modelValue', 'proxies'],
          emits: ['update:modelValue'],
          template: `
            <select
              data-testid="bulk-proxy-selector"
              :value="modelValue ?? ''"
              @change="$emit('update:modelValue', $event.target.value ? Number($event.target.value) : null)"
            >
              <option value="">none</option>
              <option v-for="proxy in proxies" :key="proxy.id" :value="proxy.id">{{ proxy.name }}</option>
            </select>
          `
        },
        GroupSelector: true,
        Icon: true
      }
    }
  })
}

function getLastBulkUpdatePayload() {
  const calls = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls
  const call = calls[calls.length - 1]
  expect(call).toBeTruthy()
  return call[1] as Record<string, any>
}

function expectElementsInDomOrder(wrapper: ReturnType<typeof mountModal>, selectors: string[]) {
  const elements = selectors.map((selector) => {
    const element = wrapper.get(selector).element
    expect(element, `${selector} should exist`).toBeTruthy()
    return { selector, element }
  })

  for (let index = 0; index < elements.length - 1; index += 1) {
    const current = elements[index]
    const next = elements[index + 1]
    const relation = current.element.compareDocumentPosition(next.element)
    expect(
      Boolean(relation & Node.DOCUMENT_POSITION_FOLLOWING),
      `${current.selector} should appear before ${next.selector}`
    ).toBe(true)
  }
}

describe('BulkEditAccountModal', () => {
  beforeEach(() => {
    vi.mocked(adminAPI.settings.getOpenAISettings).mockReset().mockResolvedValue({ openai_free_model_ids: [], openai_paid_model_ids: [] } as any)
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockReset().mockResolvedValue({ models: [{ id: 'replacement' }] } as any)
    vi.mocked(adminAPI.accounts.bulkUpdate).mockReset()
    vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    translate.mockClear()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValue({
      success: 2,
      failed: 0,
      results: []
    } as any)
    vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockResolvedValue({
      has_risk: false
    } as any)
  })

  it('批量选择代理池时提交每 IP 并发配置', async () => {
    const wrapper = mountModal({
      proxies: [{ id: 9, name: 'pool', protocol: 'pool' }]
    })

    await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
    await nextTick()
    await wrapper.get('[data-testid="bulk-edit-proxy-pool-count"]').setValue(3)
    await wrapper.get('[data-testid="bulk-edit-proxy-pool-concurrency"]').setValue(0)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      proxy_id: 9,
      proxy_pool_config: { count: 3, concurrency: 0 }
    })
  })

  it('批量切换到非代理池时显式清理代理池配置', async () => {
    const wrapper = mountModal({
      proxies: [
        { id: 9, name: 'pool', protocol: 'pool' },
        { id: 10, name: 'http', protocol: 'http' }
      ]
    })

    await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
    await nextTick()
    await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('10')
    await nextTick()
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      proxy_id: 10,
      proxy_pool_config: { count: 0, concurrency: 0 }
    })
  })

  it('批量修改倍率时提示自动同步账号需要先关闭同步', async () => {
    const wrapper = mountModal()

    expect(wrapper.find('[data-testid="bulk-rate-sync-warning"]').exists()).toBe(false)
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)

    expect(wrapper.get('[data-testid="bulk-rate-sync-warning"]').text()).toContain(
      'admin.accounts.bulkEdit.rateSyncWarning'
    )
  })

  it('后端拒绝修改同步账号倍率时展示专用错误', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({
      status: 409,
      reason: 'UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT',
      metadata: { count: '2' },
      message: 'conflict'
    })
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.rateSyncConflict')
  })

  it.each(['oauth', 'web', 'setup-token'])('OpenAI %s 批量候选使用实际账号目录并保留手动选择', async (type) => {
    let resolveCatalog!: (value: any) => void
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockImplementationOnce(() => new Promise(resolve => { resolveCatalog = resolve }))
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: [type],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type, credentials: {}, extra: {} }))
    })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    expect(selector.props('availableModels')).toEqual([])
    selector.vm.$emit('update:modelValue', ['manual-model'])
    await nextTick()
    resolveCatalog({ models: [{ id: ' image-alias ' }, { id: 'gpt-image-2' }, { id: 'image-alias' }] })
    await flushPromises()
    expect(adminAPI.settings.getOpenAISettings).not.toHaveBeenCalled()
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1, 2])
    expect(selector.props('availableModels')).toEqual(['image-alias', 'gpt-image-2'])
    expect(selector.props('modelValue')).toEqual(['manual-model'])
    wrapper.unmount()
  })

  it.each(['setup-token', 'web'])('OpenAI %s 实际目录失败时保留空候选和已有值', async (type) => {
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: [type] })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['saved-model'])
    await flushPromises()
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual(['saved-model'])
    expect(adminAPI.settings.getOpenAISettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('筛选模式先解析实际账号再加载账号目录', async () => {
    const filters = { platform: 'openai', type: 'web' }
    const wrapper = mountModal({ accountIds: [], target: {
      mode: 'filtered', filters, selectedPlatforms: ['openai'], selectedTypes: ['web'],
      capabilities: getAccountEditCapabilities([{ id: 7, platform: 'openai', type: 'web', credentials: {}, extra: {} }])
    } })
    await flushPromises()
    expect(adminAPI.accounts.resolveBulkUpdateTargets).toHaveBeenCalledWith(filters)
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([7, 8])
    expect(wrapper.getComponent(ModelWhitelistSelector).props('availableModels')).toEqual(['replacement'])
    wrapper.unmount()
  })

  it('混合 Web/OAuth 目标仅使用批量 API 的共同目录生成预设', async () => {
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockResolvedValue({ models: [{ id: 'common-image-alias' }] } as any)
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['oauth', 'web'],
      selectedAccounts: [{ id: 1, platform: 'openai', type: 'oauth' }, { id: 2, platform: 'openai', type: 'web' }]
    })
    await flushPromises()
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    expect(selector.props('accountType')).toBeNull()
    expect(selector.props('availableModels')).toEqual(['common-image-alias'])
    expect(adminAPI.settings.getOpenAISettings).not.toHaveBeenCalled()
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1, 2])
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    expect(wrapper.findAll('button').some(button => button.text().includes('GPT-5'))).toBe(false)
    await wrapper.findAll('button').find(button => button.text() === '+ common-image-alias')!.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().credentials.model_mapping).toEqual({ 'common-image-alias': 'common-image-alias' })
    wrapper.unmount()
  })

  it.each(['empty', 'failure'])('批量目录 %s 时保持空候选和已有选择', async (result) => {
    if (result === 'failure') vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockRejectedValueOnce(new Error('unavailable'))
    else vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockResolvedValueOnce({ models: [] } as any)
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['manual-model'])
    await flushPromises()
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual(['manual-model'])
    wrapper.unmount()
  })

  it('批量关闭后忽略晚到的目录响应', async () => {
    let resolveCatalog!: (value: any) => void
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockImplementationOnce(() => new Promise(resolve => { resolveCatalog = resolve }))
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['web'] })
    await wrapper.setProps({ show: false })
    resolveCatalog({ models: [{ id: 'stale' }] })
    await flushPromises()
    expect(wrapper.getComponent(ModelWhitelistSelector).props('availableModels')).toEqual([])
    wrapper.unmount()
  })

  it('OpenAI OAuth 批量编辑关键选项顺序应跟最终模板一致', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expectElementsInDomOrder(wrapper, [
      '#bulk-edit-openai-passthrough-enabled',
      '#bulk-edit-openai-flatten-namespaces-enabled',
      '#bulk-edit-openai-ws-mode-enabled',
      '#bulk-edit-openai-images-backend-enabled',
      '#bulk-edit-openai-codex-cli-only-enabled',
      '#bulk-edit-openai-compact-mode-enabled'
    ])
  })

  it('OpenAI API Key 批量编辑关键选项顺序应跟最终模板一致', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expectElementsInDomOrder(wrapper, [
      '#bulk-edit-base-url-enabled',
      '#bulk-edit-openai-passthrough-enabled',
      '#bulk-edit-openai-apikey-ws-mode-enabled',
      '#bulk-edit-upstream-billing-auto-probe-enabled',
      '#bulk-edit-openai-compact-mode-enabled'
    ])
  })

  it('antigravity 白名单包含 Gemini 图片模型且过滤掉普通 GPT 模型', async () => {
    const wrapper = mountModal()
    const selector = wrapper.findComponent(ModelWhitelistSelector)
    expect(selector.exists()).toBe(true)

    await selector.find('div.cursor-pointer').trigger('click')

    expect(wrapper.text()).toContain('gemini-3.1-flash-image')
    expect(wrapper.text()).toContain('gemini-2.5-flash-image')
    expect(wrapper.text()).not.toContain('gpt-5.3-codex')
  })

  it('antigravity 映射预设包含图片映射并过滤 OpenAI 预设', async () => {
    const wrapper = mountModal()

    const mappingTab = wrapper.findAll('button').find((btn) => btn.text().includes('admin.accounts.modelMapping'))
    expect(mappingTab).toBeTruthy()
    await mappingTab!.trigger('click')

    expect(wrapper.text()).toContain('3.1-Flash-Image透传')
    expect(wrapper.text()).toContain('3-Pro-Image→3.1')
    expect(wrapper.text()).not.toContain('GPT-5.3 Codex Spark')
  })

  it('仅勾选模型限制且白名单留空时，应提交空 model_mapping 以支持所有模型', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        model_mapping: {}
      }
    })
  })

  it('全部目标为 Grok OAuth 时，官方主机 base_url 作为手动端点切换正常提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-base-url-enabled').setValue(true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://api.x.ai/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://api.x.ai/v1'
      }
    })
  })

  it('所选全为 grok 时展示快捷端点，点击后填入并自动勾选 base_url', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    const presets = wrapper.findAll('[data-testid="grok-base-url-preset"]')
    expect(presets.length).toBe(5)

    // 第三个预设为区域 API (us-east-1.api.x.ai/v1)
    await presets[2].trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://us-east-1.api.x.ai/v1'
      }
    })
  })

  it('所选含非 grok 平台时不展示快捷端点', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok', 'anthropic'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.findAll('[data-testid="grok-base-url-preset"]').length).toBe(0)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'])('全部目标为 %s API Key 时展示请求头覆写', (platform) => {
    const wrapper = mountModal({
      selectedPlatforms: [platform],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(true)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'])('目标为 %s OAuth 时不展示请求头覆写', (platform) => {
    const wrapper = mountModal({
      selectedPlatforms: [platform],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(false)
  })

  it('全部目标为 Grok OAuth 时，第三方 base_url 正常提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-base-url-enabled').setValue(true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://relay.example.com/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://relay.example.com/v1'
      }
    })
  })

  it('混合类型选择（含 apikey）时官方主机 base_url 不拦截', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['apikey', 'oauth']
    })

    await wrapper.get('#bulk-edit-base-url-enabled').setValue(true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://api.x.ai/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://api.x.ai/v1'
      }
    })
  })

  it.each(['oauth', 'apikey'])('OpenAI %s 仅开启自动透传时保留原有模型筛选设置', async (type) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: [type]
    })

    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑可开启 namespace 摊平兼容开关', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-flatten-namespaces-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-flatten-namespaces-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_responses_flatten_namespaces: true
      }
    })
  })

  it('namespace 摊平开关不对 setup-token 等非严格 OAuth 选择展示', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'setup-token']
    })

    expect(wrapper.find('#bulk-edit-openai-flatten-namespaces-enabled').exists()).toBe(false)
  })

  it('OpenAI OAuth 批量编辑应显示 ctx_pool 选项并提交 OAuth 专属 WS mode 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-ws-mode-enabled').setValue(true)
    const wsModeSelect = wrapper.get('[data-testid="bulk-edit-openai-ws-mode-select"]')
    expect(wsModeSelect.html()).toContain('value="ctx_pool"')
    await wsModeSelect.setValue('ctx_pool')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_responses_websockets_v2_mode: 'ctx_pool',
        openai_oauth_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑应提交 OAuth 专属 WS mode 字段（含 http_bridge）', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-ws-mode-enabled').setValue(true)
    const wsModeSelect = wrapper.get('[data-testid="bulk-edit-openai-ws-mode-select"]')
    expect(wsModeSelect.html()).toContain('value="http_bridge"')
    await wsModeSelect.setValue('http_bridge')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_responses_websockets_v2_mode: 'http_bridge',
        openai_oauth_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑可开启 Web Backend 调度', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(true)
    await wrapper.get('#bulk-edit-openai-images-backend-enabled').setValue(true)
    await wrapper.get('[aria-label="admin.accounts.openai.imagesBackend"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_web_backend_enabled: true
      }
    })
    expect(adminAPI.accounts.bulkUpdate.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })

  it('OpenAI OAuth 批量编辑可显式关闭 Web Backend 调度', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-images-backend-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_web_backend_enabled: false
      }
    })
    expect(adminAPI.accounts.bulkUpdate.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })

  it('OpenAI API Key 批量编辑仅显示 API Key WS 与上游探测，不显示 OAuth Web/Codex 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-codex-cli-only-enabled').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.imagesBackend')
  })

  it('OpenAI Setup Token 复用 OAuth WS，但不显示仅 OAuth 可用的 Web Backend/Codex 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['setup-token']
    })

    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-codex-cli-only-enabled').exists()).toBe(false)
  })

  it('OpenAI FireFly 批量编辑可提交匿名凭证数量', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    expect(wrapper.text()).toContain('admin.accounts.firefly.anonymousCredentialCount')
    await wrapper.get('#bulk-edit-firefly-anonymous-credential-count-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-firefly-anonymous-credential-count"]').setValue(24)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        anonymous_credential_count: 24
      }
    })
  })

  it('OpenAI FireFly 批量编辑拒绝非法匿名凭证数量', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    await wrapper.get('#bulk-edit-firefly-anonymous-credential-count-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-firefly-anonymous-credential-count"]').setValue(129)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('OpenAI FireFly 批量目标仅显示匿名凭证数量，不显示 OAuth/API Key/Web/Compact 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    expect(wrapper.find('#bulk-edit-firefly-anonymous-credential-count-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-codex-cli-only-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
  })

  it('OpenAI OAuth 批量编辑应提交 codex_cli_only 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-cli-only-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true
      }
    })
  })

  it('OpenAI OAuth 批量关闭指纹时应显式提交 off 覆盖旧配置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-codex-fingerprint-mode-select"]').setValue('session')
    await wrapper.get('[data-testid="bulk-codex-fingerprint-mode-select"]').setValue('off')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'off'
      }
    })
  })

  it('OpenAI OAuth 批量编辑应提交 codex_cli_only_allow_app_server 字段（需同时开启父开关）', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 子开关从属于 codex_cli_only：必须同时批量开启父开关才写入
    await wrapper.get('#bulk-edit-openai-codex-cli-only-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-openai-codex-app-server-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-app-server-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true,
        codex_cli_only_allow_app_server: true
      }
    })
  })

  it('未同时开启父开关时不应写入 codex_cli_only_allow_app_server', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 仅开启子开关、不批量设置父开关 codex_cli_only：不应写入孤立字段，也不应调用接口
    await wrapper.get('#bulk-edit-openai-codex-app-server-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-app-server-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('OpenAI API Key 批量编辑应提交 API Key 专属 WS mode 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-apikey-ws-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-apikey-ws-mode-select"]').setValue('ctx_pool')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_apikey_responses_websockets_v2_mode: 'ctx_pool',
        openai_apikey_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI 支持类型展示长上下文设置，混合平台隐藏全部新增设置', () => {
    for (const selectedTypes of [['oauth'], ['setup-token'], ['apikey'], ['oauth', 'setup-token', 'apikey']]) {
      const wrapper = mountModal({
        selectedPlatforms: ['openai'],
        selectedTypes
      })
      expect(wrapper.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(true)
      wrapper.unmount()
    }

    const mixed = mountModal({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['apikey']
    })
    expect(mixed.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(false)
    expect(mixed.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(false)
    expect(mixed.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(false)
  })

  it('端点能力与 Responses 路由仅对全部 OpenAI API Key 目标展示', () => {
    const apiKey = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    expect(apiKey.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(true)
    expect(apiKey.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(true)
    apiKey.unmount()

    const oauth = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    expect(oauth.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(false)
    expect(oauth.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(false)
  })

  it.each(['on', 'off'])('文本转图片批量开关：%s 显式提交布尔值', async (value) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const apply = wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(apply.attributes('role')).toBe('switch')
    expect(toggle.attributes('role')).toBe('switch')
    expect(toggle.element.parentElement?.lastElementChild).toBe(toggle.element)
    expect(apply.attributes('aria-checked')).toBe('false')
    expect(toggle.attributes('disabled')).toBeDefined()
    await apply.trigger('click')
    if (value === 'on') await toggle.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_images_edits_text_as_image: value === 'on' }
    })
  })

  it.each([
    { caps: ['images_edits'], mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: ['chat_completions'], mode: 'auto', supported: undefined, eligible: true },
    { caps: ['chat_completions', 'images_edits'], mode: 'auto', supported: false, eligible: true },
    { caps: ['embeddings'], mode: 'auto', supported: true, eligible: false },
    { caps: ['chat_completions'], mode: 'auto', supported: false, eligible: false },
    { caps: ['chat_completions'], mode: 'force_responses', supported: false, eligible: true },
    { caps: ['chat_completions'], mode: 'force_chat_completions', supported: true, eligible: false },
    { caps: null, mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: { images_edits: false }, mode: 'auto', supported: true, eligible: false },
  ])('批量 keep 能力使用已选账号实际配置：%j', async ({ caps, mode, supported, eligible }) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey',
        credentials: { openai_capabilities: caps },
        extra: { openai_responses_mode: mode, openai_responses_supported: supported } }))
    })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    expect(wrapper.find('[data-testid="text-as-image-unavailable"]').exists()).toBe(!eligible)
    await toggle.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { openai_images_edits_text_as_image: eligible } })
    wrapper.unmount()
  })

  it('所有已选目标都必须支持最终转换配置，资格变化保留开关值', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [
        { id: 1, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['chat_completions', 'images_edits'] }, extra: {} },
        { id: 2, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['chat_completions'] }, extra: { openai_responses_supported: false } },
      ]
    })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('disabled')).toBeUndefined()
    await toggle.trigger('click')
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_chat_completions')
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: {
      openai_responses_mode: 'force_responses', openai_images_edits_text_as_image: true
    } })
  })

  it.each([false, true])('本次能力替换优先于现有 Edits，文本开关应用=%s', async (apply) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey',
        credentials: { openai_capabilities: ['images_edits'] }, extra: { openai_images_edits_text_as_image: true } }))
    })
    if (apply) {
      await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
      await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    }
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({
      credentials: { openai_capabilities: ['embeddings'] },
      extra: { openai_responses_mode: null }
    })
  })

  it('恢复默认能力的最终 patch 可以为原本不适用的目标开启转换', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey',
        credentials: { openai_capabilities: ['embeddings'] }, extra: { openai_responses_supported: false } }))
    })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ credentials: { openai_capabilities: ['chat_completions', 'embeddings', 'images_generations', 'images_edits'] }, extra: { openai_images_edits_text_as_image: true } })
  })

  it('取消应用保留 keep，不把开关值写入其他修改', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const apply = wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]')
    await apply.trigger('click')
    await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    await apply.trigger('click')
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it('已选目标配置不完整时仅允许能保证资格的能力修改开启转换', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'], selectedAccounts: [] })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    expect(toggle.attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').setValue(false)
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('disabled')).toBeUndefined()
  })

  it('筛选目标未知时显示服务端校验提示并拒绝已知不适用的最终能力', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      target: { mode: 'filtered', filters: { platform: 'openai', type: 'apikey' }, previewCount: 10 } })
    expect(wrapper.text()).toContain('admin.accounts.openai.textAsImageServerValidation')
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('aria-checked')).toBe('true')
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('disabled')).toBeDefined()
  })

  it('文本转图片保持不变与重开默认不触发保存', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const selector = '[data-testid="bulk-edit-text-as-image"]'
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').attributes('aria-checked')).toBe('false')
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('false')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it.each([
    { selectedPlatforms: ['openai'], selectedTypes: ['oauth'] },
    { selectedPlatforms: ['openai'], selectedTypes: ['apikey', 'oauth'] },
    { selectedPlatforms: ['openai', 'anthropic'], selectedTypes: ['apikey'] },
  ])('切换不适用目标后隐藏文本转图片且不提交残留设置：%j', async (targets) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const selector = '[data-testid="bulk-edit-text-as-image"]'
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps(targets)
    expect(wrapper.find(selector).exists()).toBe(false)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()

    // Other edits may still be saved, but must not carry the hidden opt-in.
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls[0]?.[1]
    expect(payload?.extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it('长上下文设置独立启用并提交布尔值', async () => {
    const enabledWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await enabledWrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await enabledWrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await enabledWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_long_context_billing_enabled: true }
    })
    enabledWrapper.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const disabledWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['setup-token']
    })
    await disabledWrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await disabledWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_long_context_billing_enabled: false }
    })
  })

  it('生图尺寸档位独立启用，全选时提交空列表表示不限', async () => {
    const restricted = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'apikey']
    })
    await restricted.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
    await restricted.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]').setValue(false)
    await restricted.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_image_size_tiers: ['1K', '2K'] }
    })
    restricted.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const unrestricted = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await unrestricted.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
    await unrestricted.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_image_size_tiers: [] }
    })
    unrestricted.unmount()

    const mixed = mountModal({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['apikey']
    })
    expect(mixed.find('#bulk-edit-openai-image-size-tiers-enabled').exists()).toBe(false)
  })

  it('应用端点能力时明确提交四项默认端点', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['chat_completions', 'embeddings', 'images_generations', 'images_edits'] }
    })
  })

  it('Responses 路由独立启用，auto 提交 null，强制模式提交明确值', async () => {
    const autoWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await autoWrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await autoWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_responses_mode: null }
    })
    autoWrapper.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const forcedWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await forcedWrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await forcedWrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    await forcedWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_responses_mode: 'force_responses' }
    })
  })

  it('仅启用 Embeddings 时恢复 Responses 自动模式并精确提交联动字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_chat_completions')
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)

    expect((wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').element as HTMLSelectElement).value)
      .toBe('auto')
    expect(wrapper.find('[data-testid="bulk-edit-openai-responses-mode-not-applicable"]').exists()).toBe(true)

    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['embeddings'] },
      extra: { openai_responses_mode: null }
    })
  })

  it('persists Seedance in a two-capability bulk update', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-seedance"]').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['chat_completions', 'seedance'] }
    })
  })

  it('关闭端点能力修改后 Responses 路由恢复独立可编辑', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(false)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)

    const select = wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]')
    expect(select.attributes('disabled')).toBeUndefined()
    await select.setValue('force_responses')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_responses_mode: 'force_responses' }
    })
  })

  it('目标变化后不提交已经隐藏的 OpenAI 设置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.setProps({ selectedPlatforms: ['anthropic'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      status: 'active'
    })
  })

  it('至少保留一个端点能力', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').setValue(false)

    expect((wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').element as HTMLInputElement).checked)
      .toBe(true)
  })

  it('关闭弹窗后重置新增设置的启用状态和值', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)

    await wrapper.setProps({ show: false })
    await nextTick()

    expect((wrapper.get('#bulk-edit-openai-long-context-billing-enabled').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').attributes('aria-checked')).toBe('false')
    expect((wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').element as HTMLSelectElement).value).toBe('auto')
  })

  it('筛选全量模式固定展示影子继承说明并按 filters 提交', async () => {
    const wrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'oauth', status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    expect(wrapper.get('[data-testid="bulk-edit-openai-long-context-shadow-hint"]').text())
      .toContain('admin.accounts.bulkEdit.longContextShadowHint')
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'oauth', status: 'active' },
      extra: { openai_long_context_billing_enabled: true }
    })
  })

  it('成功响应包含影子继承数量时展示专用提示', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({
      success: 2,
      failed: 0,
      long_context_inherited_count: 1,
      results: []
    } as any)
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited', {
      count: 2,
      inherited: 1
    })
  })

  it('部分成功且包含影子继承数量时展示组合提示', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({
      success: 1,
      failed: 1,
      long_context_inherited_count: 1,
      results: []
    } as any)
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.partialSuccessWithInherited')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.partialSuccessWithInherited', {
      success: 1,
      failed: 1,
      inherited: 1
    })
  })

  it('全影子长上下文错误使用专用提示并保持弹窗打开', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({
      status: 400,
      reason: 'OPENAI_LONG_CONTEXT_PARENT_REQUIRED',
      message: 'select parent'
    })
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.longContextParentRequired')
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('OpenAI API Key 批量编辑可统一开启上游倍率自动探测', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: true
    })
  })

  it('非 OpenAI 平台的 API Key 批量编辑同样可开启上游倍率自动探测', async () => {
    // 探测已放宽到全部 API-key 平台，混合平台选择只要求类型全为 apikey。
    const wrapper = mountModal({
      selectedPlatforms: ['grok', 'anthropic'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: true
    })
  })

  it('OpenAI API Key 批量编辑可统一关闭上游倍率自动探测', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-upstream-billing-auto-probe-select"]').setValue('disabled')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: false
    })
  })

  it('非 OpenAI API Key 目标不显示上游倍率自动探测批量开关', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
  })

  it('筛选结果批量编辑可统一开启上游倍率自动探测', async () => {
    const wrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'apikey', status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai'],
        selectedTypes: ['apikey']
      }
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'apikey', status: 'active' },
      upstream_billing_probe_enabled: true
    })
  })

  it('OpenAI FireFly 批量编辑应拒绝低于下限的匿名凭证数量', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    await wrapper.get('#bulk-edit-firefly-anonymous-credential-count-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-firefly-anonymous-credential-count"]').setValue(0)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('筛选 OpenAI OAuth 账号时排除继承配置与凭证并保留分组更新', async () => {
    const wrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'oauth' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue('force_on')
    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-model-mapping-add"]').trigger('click')
    const inputs = wrapper.findAll('[data-testid="bulk-edit-openai-compact-model-mapping-input"]')
    await inputs[0].setValue('gpt-5.4')
    await inputs[1].setValue('gpt-5.4-openai-compact')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai' },
      extra: {
        openai_compact_mode: 'force_on'
      },
      credentials: {
        compact_model_mapping: {
          'gpt-5.4': 'gpt-5.4-openai-compact'
        }
      }
    })
  })

  it.each(['oauth', 'apikey'])('OpenAI %s 仅关闭自动透传时保留原有模型筛选设置', async (type) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: [type]
    })

    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: false,
        openai_oauth_passthrough: false
      }
    })
  })

  it('明确关闭模型筛选并开启 OpenAI 自动透传时不再同时提交模型限制', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: true,
        openai_passthrough_model_filter: false
      }
    })
    expect(wrapper.text()).toContain('admin.accounts.openai.modelRestrictionDisabledByPassthrough')
  })

  it('can bulk-enable passthrough model filtering and submit an explicit whitelist', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    wrapper.findComponent({ name: 'ModelWhitelistSelector' }).vm.$emit('update:modelValue', ['qwen3.8-max'])
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_passthrough: true, openai_passthrough_model_filter: true },
      credentials: { model_mapping: { 'qwen3.8-max': 'qwen3.8-max' } }
    })
  })

  it.each([
    ['oauth', true],
    ['oauth', false],
    ['apikey', true],
    ['apikey', false]
  ])('can set model filtering to %s/%s without changing passthrough', async (type, enabled) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: [type] })
    const filter = wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]')
    expect(filter.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await filter.setValue(enabled)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_passthrough_model_filter: enabled }
    })
  })

  it('can update a whitelist while preserving existing passthrough model filtering', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    wrapper.findComponent(ModelWhitelistSelector).vm.$emit('update:modelValue', ['qwen3.8-max'])
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_passthrough: true },
      credentials: { model_mapping: { 'qwen3.8-max': 'qwen3.8-max' } }
    })
    expect(wrapper.text()).not.toContain('admin.accounts.openai.modelRestrictionDisabledByPassthrough')
  })

  it('can independently disable model filtering for filtered results', async () => {
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', status: 'active' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth', 'apikey']
      }
    })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', status: 'active' },
      extra: { openai_passthrough_model_filter: false }
    })
  })

  it('omits model filtering after its modification checkbox is cleared', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { status: 'active' })
  })

  it('resets model filtering and its modification checkbox when reopened', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect((wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').element as HTMLInputElement).checked).toBe(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { status: 'active' })
  })

  it('omits model filtering when the target changes to mixed platforms', async () => {
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['apikey']
      }
    })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.setProps({
      target: {
        mode: 'filtered',
        filters: { status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai', 'anthropic'],
        selectedTypes: ['apikey']
      }
    })
    expect(wrapper.find('#bulk-edit-openai-passthrough-model-filter-enabled').exists()).toBe(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { status: 'active' },
      status: 'active'
    })
  })

  it('OpenAI-only 批量目标应显示 Compact 配置区', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(true)
    expect(wrapper.text()).toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).toContain('admin.accounts.openai.compactModelMapping')
  })

  it('未勾选 Compact 字段时提交 payload 不包含 Compact 配置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload.extra ?? {}).not.toHaveProperty('openai_compact_mode')
    expect(payload.credentials ?? {}).not.toHaveProperty('compact_model_mapping')
  })

  it('勾选 Compact mode 选择 force_on 后提交 openai_compact_mode', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue('force_on')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      extra: {
        openai_compact_mode: 'force_on'
      }
    })
  })

  it.each(['auto', 'force_off'] as const)(
    '勾选 Compact mode 选择 %s 后提交 openai_compact_mode',
    async (compactMode) => {
      const wrapper = mountModal({
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      })

      await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue(compactMode)
      await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(getLastBulkUpdatePayload()).toEqual({
        extra: {
          openai_compact_mode: compactMode
        }
      })
    }
  )

  it('关闭再重开时重置 Compact 配置且不提交旧 Compact 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue('force_off')
    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-model-mapping-add"]').trigger('click')
    const inputs = wrapper.findAll('[data-testid="bulk-edit-openai-compact-model-mapping-input"]')
    await inputs[0].setValue('gpt-5')
    await inputs[1].setValue('gpt-5-mini')

    await wrapper.setProps({ show: false })
    await flushPromises()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect((wrapper.get('#bulk-edit-openai-compact-mode-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').element as HTMLSelectElement).value).toBe('auto')
    expect((wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.find('[data-testid="bulk-edit-openai-compact-model-mapping-input"]').exists()).toBe(false)

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload).toEqual({ status: 'active' })
    expect(payload.extra ?? {}).not.toHaveProperty('openai_compact_mode')
    expect(payload.credentials ?? {}).not.toHaveProperty('compact_model_mapping')
  })

  it('勾选 Compact mapping 添加映射后提交 compact_model_mapping', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-model-mapping-add"]').trigger('click')
    const inputs = wrapper.findAll('[data-testid="bulk-edit-openai-compact-model-mapping-input"]')
    await inputs[0].setValue('gpt-5')
    await inputs[1].setValue('gpt-5-mini')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      credentials: {
        compact_model_mapping: {
          'gpt-5': 'gpt-5-mini'
        }
      }
    })
  })

  it('勾选 Compact mapping 但无有效行时提交空 mapping 用于覆盖旧配置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      credentials: {
        compact_model_mapping: {}
      }
    })
  })

  it('混合平台批量目标不显示 Compact 配置区', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['oauth', 'apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactModelMapping')
  })

  it('混合 OpenAI OAuth/API Key 批量目标不显示 OpenAI 专属透传、WS 与 Compact 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
  })

  it('filtered-results 混合 OpenAI OAuth/API Key 目标使用同一套能力判断', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth'],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth', 'apikey']
      }
    })

    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
  })

  it('勾选更新到期时间并输入日期时间后提交 expires_at 秒级时间戳', async () => {
    const wrapper = mountModal()
    const value = '2030-01-02T03:04'
    const expectedExpiresAt = Math.floor(new Date(value).getTime() / 1000)

    await wrapper.get('#bulk-edit-expires-at-enabled').setValue(true)
    await wrapper.get('#bulk-edit-expires-at').setValue(value)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      expires_at: expectedExpiresAt
    })
  })

  it('勾选清除到期时间后提交 expires_at: null', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-expires-at-enabled').setValue(true)
    await wrapper.get('#bulk-edit-clear-expires-at').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      expires_at: null
    })
  })

  it.each([true, false])('勾选更新自动暂停到期账号为 %s 后提交对应 boolean', async (enabled) => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-auto-pause-on-expired-enabled').setValue(true)
    if (enabled) {
      await wrapper.get('#bulk-edit-auto-pause-on-expired-toggle').trigger('click')
    }
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      auto_pause_on_expired: enabled
    })
  })

  it('未勾选到期时间与自动暂停字段时不提交 expires_at 或 auto_pause_on_expired', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload).toEqual({ status: 'active' })
    expect(payload).not.toHaveProperty('expires_at')
    expect(payload).not.toHaveProperty('auto_pause_on_expired')
  })

  it('关闭再重开时重置到期时间与自动暂停字段且不提交旧值', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-expires-at-enabled').setValue(true)
    await wrapper.get('#bulk-edit-expires-at').setValue('2030-01-02T03:04')
    await wrapper.get('#bulk-edit-clear-expires-at').setValue(true)
    await wrapper.get('#bulk-edit-auto-pause-on-expired-enabled').setValue(true)
    await wrapper.get('#bulk-edit-auto-pause-on-expired-toggle').trigger('click')

    await wrapper.setProps({ show: false })
    await flushPromises()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect((wrapper.get('#bulk-edit-expires-at-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('#bulk-edit-expires-at').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('#bulk-edit-clear-expires-at').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('#bulk-edit-auto-pause-on-expired-enabled').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.get('#bulk-edit-auto-pause-on-expired-toggle').classes()).toContain('bg-gray-200')

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload).toEqual({ status: 'active' })
    expect(payload).not.toHaveProperty('expires_at')
    expect(payload).not.toHaveProperty('auto_pause_on_expired')
  })

  it('filtered-results 模式下应提交 filters 而不是 account_ids', async () => {
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: {
          platform: 'openai',
          type: 'oauth',
          status: 'active',
          group: '12',
          search: 'bulk-target',
          privacy_mode: 'training_set_cf_blocked'
        },
        previewCount: 5,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: {
        platform: 'openai',
        type: 'oauth',
        status: 'active',
        group: '12',
        search: 'bulk-target',
        privacy_mode: 'training_set_cf_blocked'
      },
      status: 'active'
    })
  })
  // issue #6327：批量编辑无法把 Codex 指纹收敛关掉。
  //
  // 批量更新走 JSONB 顶层合并（extra = COALESCE(extra,'{}') || payload），删掉 payload
  // 里的键只表示「本次不更新该键」，清不掉账号已有的 device/session/full；而且只删不写会让
  // payload 退化成 {extra:{}}，被后端 len(req.Extra) > 0 判为空更新直接 400
  // "No updates provided"。Create/Edit 那两个表单能删键，是因为它们提交完整 extra 对象、
  // 后端整体 SetExtra 覆盖——两种持久化语义不能共用同一套写法。
  it('OpenAI OAuth 批量编辑选择「关闭」时应显式提交 codex_fingerprint_mode=off（issue #6327）', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 下拉框默认就是 off，用户只勾选「编辑该项」即提交——正是 issue 描述的操作路径。
    await wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'off'
      }
    })

    // 缺陷时期的形状：extra 为空对象，后端必然回 400。显式钉死不得回退。
    const payload = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls[0][1] as {
      extra: Record<string, unknown>
    }
    expect(Object.keys(payload.extra).length).toBeGreaterThan(0)
  })

  // 与兄弟字段 codex_cli_only 的写法对齐：关闭态同样落显式值，不靠省略表达。
  it('OpenAI OAuth 批量编辑显式 opt-in 模式仍原样提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled').setValue(true)
    await wrapper
      .get('[data-testid="bulk-codex-fingerprint-mode-select"]')
      .setValue('session')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'session'
      }
    })
  })

  // 未勾选「编辑该项」时不得写入该键，否则批量编辑别的字段会顺手清掉账号的收敛设置。
  it('未勾选编辑该项时不写入 codex_fingerprint_mode', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-cli-only-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true
      }
    })
  })
})
