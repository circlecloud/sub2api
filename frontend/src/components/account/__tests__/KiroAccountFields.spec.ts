import { describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { mount } from '@vue/test-utils'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

import KiroAccountFields from '../KiroAccountFields.vue'

const childStubs = {
  KiroOAuthPanel: defineComponent({
    name: 'KiroOAuthPanel',
    props: { credentials: { type: Object, default: () => ({}) } },
    emits: ['update:credentials'],
    template: '<div data-testid="kiro-oauth-panel" />'
  }),
  KiroTokenImportPanel: defineComponent({
    name: 'KiroTokenImportPanel',
    props: { credentials: { type: Object, default: () => ({}) } },
    emits: ['update:credentials'],
    template: '<div data-testid="kiro-token-import-panel" />'
  }),
  KiroModelMappingPanel: defineComponent({
    name: 'KiroModelMappingPanel',
    props: { mappings: { type: Array, default: () => [] } },
    emits: ['update:mappings'],
    template: `
      <div data-testid="kiro-model-mapping-panel">
        <span data-testid="kiro-mapping-value">{{ JSON.stringify(mappings) }}</span>
        <button
          type="button"
          data-testid="kiro-mapping-edit"
          @click="$emit('update:mappings', [{ from: 'claude-opus-4-6', to: 'claude-opus-4.6' }])"
        >edit</button>
        <button
          type="button"
          data-testid="kiro-mapping-clear"
          @click="$emit('update:mappings', [])"
        >clear</button>
      </div>
    `
  }),
  ModelWhitelistSelector: defineComponent({
    name: 'ModelWhitelistSelector',
    props: {
      modelValue: { type: Array, default: () => [] },
      showUpstreamModelsButton: { type: Boolean, default: false },
      upstreamModelsLoading: { type: Boolean, default: false }
    },
    emits: ['update:modelValue', 'fetch-upstream-models'],
    template: `
      <div data-testid="kiro-whitelist-selector">
        <span data-testid="kiro-whitelist-value">{{ modelValue.join(',') }}</span>
        <span data-testid="kiro-show-upstream-button">{{ String(showUpstreamModelsButton) }}</span>
        <span data-testid="kiro-upstream-loading">{{ String(upstreamModelsLoading) }}</span>
        <button
          v-if="showUpstreamModelsButton"
          type="button"
          data-testid="kiro-fetch-upstream-models"
          @click="$emit('fetch-upstream-models')"
        >fetch upstream</button>
        <button
          type="button"
          data-testid="kiro-whitelist-update"
          @click="$emit('update:modelValue', ['claude-sonnet-4.6'])"
        >limit</button>
        <button
          type="button"
          data-testid="kiro-whitelist-clear"
          @click="$emit('update:modelValue', [])"
        >clear</button>
      </div>
    `
  })
}

function mountFields(
  credentials: Record<string, unknown> = {},
  accountType: 'oauth' | 'apikey' = 'oauth',
  extra: Record<string, unknown> = {}
) {
  return mount(KiroAccountFields, {
    props: {
      credentials,
      extra,
      accountType
    },
    global: {
      stubs: childStubs
    }
  })
}

describe('KiroAccountFields', () => {
  it('OAuth 模式标题说明这里是基础配置而不是 OAuth 授权凭据', () => {
    const wrapper = mountFields({}, 'oauth')

    expect(wrapper.text()).toContain('admin.accounts.kiro.baseCredentialsTitle')
    expect(wrapper.text()).not.toContain('admin.accounts.kiro.credentialsTitle')
  })

  it('OAuth 模式只显示基础凭据字段，不内嵌授权和 Token 导入面板', () => {
    const wrapper = mountFields({}, 'oauth')

    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-token-import-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-api-key"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-access-token"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-refresh-token"]').exists()).toBe(false)
  })

  it('Kiro 等值模型映射以白名单模式展示，并可切换到模型映射模式', async () => {
    const wrapper = mountFields({
      model_mapping: {
        'claude-sonnet-4.6': 'claude-sonnet-4.6'
      }
    }, 'oauth')

    expect(wrapper.get('[data-testid="kiro-whitelist-selector"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe('claude-sonnet-4.6')
    expect(wrapper.find('[data-testid="kiro-model-mapping-panel"]').exists()).toBe(false)

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')

    expect(wrapper.get('[data-testid="kiro-model-mapping-panel"]').exists()).toBe(true)
  })

  it('Kiro 拉取上游模型列表后并入白名单已选模型', async () => {
    const wrapper = mount(KiroAccountFields, {
      props: {
        credentials: {},
        extra: {},
        accountType: 'oauth'
      },
      global: {
        stubs: childStubs
      }
    })

    await wrapper.setProps({ availableModels: ['claude-sonnet-4.6'] })

    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe('claude-sonnet-4.6')
    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      model_mapping: {
        'claude-sonnet-4.6': 'claude-sonnet-4.6'
      }
    })
  })

  it('Kiro 已有白名单时上游模型列表变化不覆盖已选项', async () => {
    const wrapper = mount(KiroAccountFields, {
      props: {
        credentials: { model_mapping: { 'claude-haiku-4.5': 'claude-haiku-4.5' } },
        extra: {},
        accountType: 'oauth',
        availableModels: ['claude-sonnet-4.6']
      },
      global: {
        stubs: childStubs
      }
    })

    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe('claude-haiku-4.5')
    expect(wrapper.emitted('update:credentials')).toBeUndefined()

    await wrapper.setProps({ availableModels: ['claude-sonnet-4.6', 'claude-opus-4.6'] })

    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text().split(',')).toEqual([
      'claude-haiku-4.5',
      'claude-sonnet-4.6',
      'claude-opus-4.6'
    ])
    const emitted = wrapper.emitted('update:credentials')?.at(-1)?.[0] as Record<string, unknown>
    expect(emitted.model_mapping).toEqual({
      'claude-haiku-4.5': 'claude-haiku-4.5',
      'claude-sonnet-4.6': 'claude-sonnet-4.6',
      'claude-opus-4.6': 'claude-opus-4.6'
    })
  })

  it('Kiro 白名单模式透传拉取上游模型列表按钮和事件', async () => {
    const wrapper = mount(KiroAccountFields, {
      props: {
        credentials: {},
        extra: {},
        accountType: 'oauth',
        showUpstreamModelsButton: true,
        upstreamModelsLoading: true
      },
      global: {
        stubs: childStubs
      }
    })

    expect(wrapper.get('[data-testid="kiro-show-upstream-button"]').text()).toBe('true')
    expect(wrapper.get('[data-testid="kiro-upstream-loading"]').text()).toBe('true')

    await wrapper.get('[data-testid="kiro-fetch-upstream-models"]').trigger('click')

    expect(wrapper.emitted('fetch-upstream-models')).toHaveLength(1)
  })

  it('Kiro 白名单模式更新时写入等值 model_mapping', async () => {
    const wrapper = mountFields({}, 'oauth')

    await wrapper.get('[data-testid="kiro-whitelist-update"]').trigger('click')

    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      model_mapping: {
        'claude-sonnet-4.6': 'claude-sonnet-4.6'
      }
    })
  })

  it('Kiro 非等值模型映射以模型映射模式展示', () => {
    const wrapper = mountFields({
      model_mapping: {
        'claude-sonnet-4-6': 'claude-sonnet-4.6'
      }
    }, 'oauth')

    expect(wrapper.get('[data-testid="kiro-model-mapping-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-whitelist-selector"]').exists()).toBe(false)
  })

  it('API Key 模式把模型限制放在凭据字段下面', () => {
    const wrapper = mountFields({}, 'apikey')

    expect(wrapper.get('[data-testid="kiro-credentials-section"]').classes()).toContain('order-1')
    expect(wrapper.get('[data-testid="kiro-model-restriction-section"]').classes()).toContain('order-2')
  })

  it('API Key 模式显示 API Key 输入，隐藏 OAuth 面板并清理 OAuth token 字段', async () => {
    const wrapper = mountFields({
      access_token: 'old-access-token',
      refresh_token: 'old-refresh-token',
      expires_at: 1700000000,
      client_id: 'old-client-id',
      client_secret: 'old-client-secret',
      token_type: 'Bearer',
      scope: 'kiro:read kiro:write',
      expires_in: 3600,
      base_url: 'https://example.invalid',
      region: 'us-east-1',
      profile_arn: 'arn:aws:codewhisperer:us-east-1:123456789012:profile/test',
      model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
    }, 'apikey')

    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-token-import-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-access-token"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-refresh-token"]').exists()).toBe(false)

    await wrapper.get('[data-testid="kiro-api-key"]').setValue('kiro-api-key')

    const emitted = wrapper.emitted('update:credentials')?.at(-1)?.[0] as Record<string, unknown>
    expect(emitted).toMatchObject({
      api_key: 'kiro-api-key',
      region: 'us-east-1',
      profile_arn: 'arn:aws:codewhisperer:us-east-1:123456789012:profile/test',
      model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
    })
    expect(emitted).not.toHaveProperty('access_token')
    expect(emitted).not.toHaveProperty('refresh_token')
    expect(emitted).not.toHaveProperty('expires_at')
    expect(emitted).not.toHaveProperty('client_id')
    expect(emitted).not.toHaveProperty('client_secret')
    expect(emitted).not.toHaveProperty('token_type')
    expect(emitted).not.toHaveProperty('scope')
    expect(emitted).not.toHaveProperty('expires_in')
    expect(emitted).not.toHaveProperty('base_url')
  })

  it('不在基础字段中渲染 access_token / refresh_token，但允许显式编辑 machine_id', async () => {
    const wrapper = mountFields({
      access_token: 'kiro-access-secret',
      refresh_token: 'kiro-refresh-secret',
      machine_id: 'kiro-machine-secret',
      region: 'us-east-1'
    })

    expect(wrapper.text()).not.toContain('kiro-access-secret')
    expect(wrapper.text()).not.toContain('kiro-refresh-secret')
    expect(wrapper.get('[data-testid="kiro-machine-id"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="kiro-machine-id"]').element as HTMLInputElement).value).toBe('kiro-machine-secret')
    expect(wrapper.find('[data-testid="kiro-access-token"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-refresh-token"]').exists()).toBe(false)

    await wrapper.get('[data-testid="kiro-machine-id"]').setValue('kiro-machine-updated')

    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      access_token: 'kiro-access-secret',
      refresh_token: 'kiro-refresh-secret',
      machine_id: 'kiro-machine-updated',
      region: 'us-east-1'
    })
  })

  it('更新非敏感字段时 emit 的 credentials 仍保留真实 token', async () => {
    const wrapper = mountFields({
      access_token: 'kiro-access-secret',
      refresh_token: 'kiro-refresh-secret',
      region: 'us-east-1'
    })

    await wrapper.get('[data-testid="kiro-region"]').setValue('us-west-2')

    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      access_token: 'kiro-access-secret',
      refresh_token: 'kiro-refresh-secret',
      region: 'us-west-2'
    })
  })

  it('不渲染 Kiro extra 额外配置编辑框，避免人为编辑系统维护数据', () => {
    const wrapper = mountFields({}, 'oauth', {
      kiro_credit_remaining: 10,
      kiro_subscription_title: 'KIRO PRO'
    })

    expect(wrapper.text()).not.toContain('admin.accounts.kiro.extraTitle')
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.emitted('update:extra')).toBeUndefined()
  })

  it('父组件提交时保留未显示的真实 token', async () => {
    const Harness = defineComponent({
      components: { KiroAccountFields },
      setup() {
        const credentials = ref<Record<string, unknown>>({
          access_token: 'kiro-access-secret',
          refresh_token: 'kiro-refresh-secret',
          region: 'us-east-1'
        })
        const submitted = ref<Record<string, unknown> | null>(null)
        const submit = () => {
          submitted.value = { ...credentials.value }
        }
        return { credentials, submitted, submit }
      },
      template: `
        <form @submit.prevent="submit">
          <KiroAccountFields v-model:credentials="credentials" :extra="{}" />
          <button type="submit" data-testid="submit">submit</button>
        </form>
      `
    })
    const wrapper = mount(Harness, {
      global: {
        stubs: childStubs
      }
    })

    await wrapper.get('form').trigger('submit.prevent')

    expect((wrapper.vm as any).submitted).toMatchObject({
      access_token: 'kiro-access-secret',
      refresh_token: 'kiro-refresh-secret',
      region: 'us-east-1'
    })
  })
})

const mountHarness = (initialCredentials: Record<string, unknown>) => {
  const Harness = defineComponent({
    components: { KiroAccountFields },
    setup() {
      const credentials = ref<Record<string, unknown>>(initialCredentials)
      return { credentials }
    },
    template: '<KiroAccountFields v-model:credentials="credentials" :extra="{}" />'
  })
  const wrapper = mount(Harness, { global: { stubs: childStubs } })
  const credentials = () => (wrapper.vm as any).credentials as Record<string, unknown>
  return { wrapper, credentials }
}

describe('KiroAccountFields 白名单与模型映射合并保存', () => {
  const mixed = {
    'claude-sonnet-4.6': 'claude-sonnet-4.6',
    'claude-haiku-4.5': 'claude-haiku-4.5',
    'claude-sonnet-4-6': 'claude-sonnet-4.6'
  }
  const mixedMappingRows = [{ from: 'claude-sonnet-4-6', to: 'claude-sonnet-4.6' }]

  it('只有映射时默认显示映射面板', () => {
    const wrapper = mountFields({ model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' } })

    expect(wrapper.get('[data-testid="kiro-model-mapping-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-whitelist-selector"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="kiro-mapping-value"]').text()).toBe(
      JSON.stringify([{ from: 'claude-sonnet-4-6', to: 'claude-sonnet-4.6' }])
    )
  })

  it('混合 map 加载后白名单面板只显示等值条目，映射面板只显示非等值条目', async () => {
    const { wrapper } = mountHarness({ model_mapping: { ...mixed } })

    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe('claude-sonnet-4.6,claude-haiku-4.5')

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')

    expect(wrapper.get('[data-testid="kiro-mapping-value"]').text()).toBe(JSON.stringify(mixedMappingRows))
  })

  it('只改白名单时映射条目保留', async () => {
    const { wrapper, credentials } = mountHarness({ model_mapping: { ...mixed } })

    await wrapper.get('[data-testid="kiro-whitelist-update"]').trigger('click')

    expect(credentials().model_mapping).toEqual({
      'claude-sonnet-4.6': 'claude-sonnet-4.6',
      'claude-sonnet-4-6': 'claude-sonnet-4.6'
    })
  })

  it('只改映射时白名单条目保留', async () => {
    const { wrapper, credentials } = mountHarness({ model_mapping: { ...mixed } })

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="kiro-mapping-edit"]').trigger('click')

    expect(credentials().model_mapping).toEqual({
      'claude-sonnet-4.6': 'claude-sonnet-4.6',
      'claude-haiku-4.5': 'claude-haiku-4.5',
      'claude-opus-4-6': 'claude-opus-4.6'
    })
    expect(wrapper.get('[data-testid="kiro-mapping-value"]').text()).toBe(
      JSON.stringify([{ from: 'claude-opus-4-6', to: 'claude-opus-4.6' }])
    )
  })

  it('切换模式按钮不 emit credentials', async () => {
    const wrapper = mountFields({ model_mapping: { ...mixed } })

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="kiro-model-mode-whitelist"]').trigger('click')
    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')

    expect(wrapper.emitted('update:credentials')).toBeUndefined()
  })

  it('来回切换后再保存，model_mapping 等于原混合 map', async () => {
    const Harness = defineComponent({
      components: { KiroAccountFields },
      setup() {
        const credentials = ref<Record<string, unknown>>({ model_mapping: { ...mixed } })
        const submitted = ref<Record<string, unknown> | null>(null)
        const submit = () => {
          submitted.value = { ...credentials.value }
        }
        return { credentials, submitted, submit }
      },
      template: `
        <form @submit.prevent="submit">
          <KiroAccountFields v-model:credentials="credentials" :extra="{}" />
        </form>
      `
    })
    const wrapper = mount(Harness, { global: { stubs: childStubs } })

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="kiro-model-mode-whitelist"]').trigger('click')
    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    await wrapper.get('form').trigger('submit.prevent')

    expect((wrapper.vm as any).submitted.model_mapping).toEqual(mixed)
  })

  it('拉取上游模型时并入白名单且映射保留', async () => {
    const wrapper = mount(KiroAccountFields, {
      props: { credentials: { model_mapping: { ...mixed } }, extra: {}, accountType: 'oauth' },
      global: { stubs: childStubs }
    })

    await wrapper.setProps({ availableModels: ['claude-opus-4.6', 'claude-haiku-4.5'] })

    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe(
      'claude-sonnet-4.6,claude-haiku-4.5,claude-opus-4.6'
    )
    const emitted = wrapper.emitted('update:credentials')?.at(-1)?.[0] as Record<string, unknown>
    expect(emitted.model_mapping).toEqual({
      ...mixed,
      'claude-opus-4.6': 'claude-opus-4.6'
    })
  })

  it('白名单和映射都清空后删除 model_mapping', async () => {
    const { wrapper, credentials } = mountHarness({ region: 'us-east-1', model_mapping: { ...mixed } })

    await wrapper.get('[data-testid="kiro-whitelist-clear"]').trigger('click')
    expect(credentials().model_mapping).toEqual({ 'claude-sonnet-4-6': 'claude-sonnet-4.6' })

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="kiro-mapping-clear"]').trigger('click')

    expect(credentials()).not.toHaveProperty('model_mapping')
    expect(credentials()).toMatchObject({ region: 'us-east-1' })
  })
})

describe('KiroAccountFields 模型限制模式切换', () => {
  it('映射→白名单→映射往返后 model_mapping 不变', async () => {
    const mapping = { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
    const { wrapper, credentials } = mountHarness({ model_mapping: { ...mapping } })

    await wrapper.get('[data-testid="kiro-model-mode-whitelist"]').trigger('click')
    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')

    expect(credentials().model_mapping).toEqual(mapping)
    expect(wrapper.get('[data-testid="kiro-mapping-value"]').text()).toBe(
      JSON.stringify([{ from: 'claude-sonnet-4-6', to: 'claude-sonnet-4.6' }])
    )
  })

  it('仅从映射切到白名单（未选择白名单）不删除原映射', async () => {
    const mapping = { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
    const { wrapper, credentials } = mountHarness({ model_mapping: { ...mapping } })

    await wrapper.get('[data-testid="kiro-model-mode-whitelist"]').trigger('click')

    expect(wrapper.get('[data-testid="kiro-whitelist-selector"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe('')
    expect(credentials().model_mapping).toEqual(mapping)
  })

  it('映射模式下编辑的行与白名单合并保存，往返切换后两者都保留', async () => {
    const { wrapper, credentials } = mountHarness({
      model_mapping: { 'claude-sonnet-4.6': 'claude-sonnet-4.6' }
    })

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="kiro-mapping-edit"]').trigger('click')
    const combined = {
      'claude-sonnet-4.6': 'claude-sonnet-4.6',
      'claude-opus-4-6': 'claude-opus-4.6'
    }
    expect(credentials().model_mapping).toEqual(combined)

    await wrapper.get('[data-testid="kiro-model-mode-whitelist"]').trigger('click')
    expect(wrapper.get('[data-testid="kiro-whitelist-value"]').text()).toBe('claude-sonnet-4.6')
    expect(credentials().model_mapping).toEqual(combined)

    await wrapper.get('[data-testid="kiro-model-mode-mapping"]').trigger('click')
    expect(credentials().model_mapping).toEqual(combined)
    expect(wrapper.get('[data-testid="kiro-mapping-value"]').text()).toBe(
      JSON.stringify([{ from: 'claude-opus-4-6', to: 'claude-opus-4.6' }])
    )
  })
})
