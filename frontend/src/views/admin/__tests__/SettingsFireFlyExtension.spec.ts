import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { adminAPI } from '@/api'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import SettingsFireFlyExtension from '../SettingsFireFlyExtension.vue'

const {
  getFireFlySettings,
  updateFireFlySettings,
  showSuccess,
  showError,
} = vi.hoisted(() => ({
  getFireFlySettings: vi.fn(),
  updateFireFlySettings: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

const sampleSettings = {
  firefly_base_url: 'https://firefly.example.com',
  firefly_ims_token_url: 'https://ims.example.com/token',
  firefly_generate_path: 'https://generate.example.com/v2/generate?source=admin',
  firefly_upload_image_path: 'https://upload.example.com/v2/upload',
  firefly_client_id: 'firefly-admin-client',
  firefly_origin: 'https://firefly.example.com',
  firefly_referer: 'https://firefly.example.com/editor/',
  firefly_user_agent: 'Mozilla/5.0 FireFly Admin Test',
  firefly_token_scope: 'AdobeID,firefly_api,openid',
  firefly_feature_auth_profile_url: 'https://quota.example.com/v1/feature-auth-profile?include=true',
  firefly_ims_validate_token_url: 'https://ims.example.com/ims/validate_token/v1?jslVersion=test',
  firefly_poll_attempts: 12,
  firefly_poll_interval_seconds: 5,
  firefly_device_ttl_seconds: 60,
  firefly_default_model_id: 'gpt-image-2',
  firefly_session_pool_mode: 'account',
  firefly_session_warm_pool_enabled: false,
  firefly_session_warm_pool_target_ready: 0,
  firefly_session_warm_pool_low_watermark: 0,
  firefly_session_warm_pool_per_proxy_target: 1,
  firefly_session_warm_pool_refill_batch_size: 1,
  firefly_session_warm_pool_refill_interval_seconds: 30,
  firefly_session_warm_pool_proxy_cooldown_seconds: 60,
  firefly_429_session_switches: 0,
  firefly_reference_download_retries: 5,
  firefly_result_download_retries: 5,
  firefly_model_mappings: [
    {
      model_id: 'gpt-image-2',
      upstream_model_id: 'gpt-image',
      upstream_model_version: '2',
    },
    {
      model_id: 'gpt-image-1.5',
      upstream_model_id: 'gpt-image',
      upstream_model_version: '1.5',
    },
    {
      model_id: 'imagen-4',
      upstream_model_id: 'imagen',
      upstream_model_version: '4',
    },
  ],
}

vi.mock('@/api', () => ({
  adminAPI: {
    settings: {
      getFireFlySettings,
      updateFireFlySettings,
    },
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({ showSuccess, showError }),
}))

vi.mock('@/utils/apiError', () => ({
  extractApiErrorMessage: () => 'api error',
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

describe('SettingsFireFlyExtension', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(adminAPI.settings.getFireFlySettings).mockResolvedValue({ ...sampleSettings })
    vi.mocked(adminAPI.settings.updateFireFlySettings).mockImplementation(async (payload) => payload as typeof sampleSettings)
  })

  it('blocks PUT while the FireFly settings GET is still pending', async () => {
    let resolveSettings: ((settings: typeof sampleSettings) => void) | undefined
    vi.mocked(adminAPI.settings.getFireFlySettings).mockImplementationOnce(
      () => new Promise<typeof sampleSettings>((resolve) => {
        resolveSettings = resolve
      }),
    )

    const wrapper = mount(SettingsFireFlyExtension)
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()

    expect(adminAPI.settings.updateFireFlySettings).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.settings.firefly.loadingSaveBlocked')

    resolveSettings?.(sampleSettings)
    await flushPromises()
  })

  it('loads and saves FireFly settings', async () => {
    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    expect(adminAPI.settings.getFireFlySettings).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).not.toContain('admin.settings.firefly.nativeNotice')

    const editedRequestSettings = {
      firefly_base_url: 'https://firefly.local',
      firefly_ims_token_url: 'https://ims.local/token?jslVersion=custom',
      firefly_generate_path: 'https://generate.local/v2/generate',
      firefly_upload_image_path: 'https://upload.local/v2/upload',
      firefly_client_id: 'custom-firefly-client',
      firefly_origin: 'https://origin.local',
      firefly_referer: 'https://origin.local/firefly/',
      firefly_user_agent: 'Mozilla/5.0 Custom FireFly Browser',
      firefly_token_scope: 'AdobeID,firefly_api,custom.scope',
      firefly_feature_auth_profile_url: 'https://quota.local/v1/feature-auth-profile',
      firefly_ims_validate_token_url: 'https://ims.local/ims/validate_token/v1',
    }

    for (const [testID, value] of [
      ['firefly-base-url', editedRequestSettings.firefly_base_url],
      ['firefly-ims-token-url', editedRequestSettings.firefly_ims_token_url],
      ['firefly-generate-path', editedRequestSettings.firefly_generate_path],
      ['firefly-upload-image-path', editedRequestSettings.firefly_upload_image_path],
      ['firefly-client-id', editedRequestSettings.firefly_client_id],
      ['firefly-origin', editedRequestSettings.firefly_origin],
      ['firefly-referer', editedRequestSettings.firefly_referer],
      ['firefly-user-agent', editedRequestSettings.firefly_user_agent],
      ['firefly-token-scope', editedRequestSettings.firefly_token_scope],
      ['firefly-feature-auth-profile-url', editedRequestSettings.firefly_feature_auth_profile_url],
      ['firefly-ims-validate-token-url', editedRequestSettings.firefly_ims_validate_token_url],
    ] as const) {
      await wrapper.get(`[data-testid="${testID}"]`).setValue(value)
    }

    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-0"]').setValue(' new-image-2 ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-id-0"]').setValue(' gpt-image ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-0"]').setValue(' 2 ')
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    const payload = vi.mocked(adminAPI.settings.updateFireFlySettings).mock.calls[0][0]
    expect(payload).toEqual({
      ...sampleSettings,
      ...editedRequestSettings,
      firefly_model_mappings: [
        {
          model_id: 'new-image-2',
          upstream_model_id: 'gpt-image',
          upstream_model_version: '2',
        },
        sampleSettings.firefly_model_mappings[1],
        sampleSettings.firefly_model_mappings[2],
      ],
    })
    expect(payload).not.toHaveProperty('firefly_model_ids')
    expect(payload).not.toHaveProperty('firefly_default_model_version')
    expect(showSuccess).toHaveBeenCalledWith('admin.settings.firefly.saved')
  })

  it('renders complete endpoint URLs and request identity settings from GET', async () => {
    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    for (const [testID, value] of [
      ['firefly-base-url', sampleSettings.firefly_base_url],
      ['firefly-ims-token-url', sampleSettings.firefly_ims_token_url],
      ['firefly-generate-path', sampleSettings.firefly_generate_path],
      ['firefly-upload-image-path', sampleSettings.firefly_upload_image_path],
      ['firefly-client-id', sampleSettings.firefly_client_id],
      ['firefly-origin', sampleSettings.firefly_origin],
      ['firefly-referer', sampleSettings.firefly_referer],
      ['firefly-user-agent', sampleSettings.firefly_user_agent],
      ['firefly-token-scope', sampleSettings.firefly_token_scope],
      ['firefly-feature-auth-profile-url', sampleSettings.firefly_feature_auth_profile_url],
      ['firefly-ims-validate-token-url', sampleSettings.firefly_ims_validate_token_url],
    ] as const) {
      expect(
        wrapper.get<HTMLInputElement | HTMLTextAreaElement>(`[data-testid="${testID}"]`).element.value,
      ).toBe(value)
    }

    const baseURL = wrapper.get<HTMLInputElement>('[data-testid="firefly-base-url"]')
    const imsTokenURL = wrapper.get<HTMLInputElement>('[data-testid="firefly-ims-token-url"]')
    const generateURL = wrapper.get<HTMLInputElement>('[data-testid="firefly-generate-path"]')
    const uploadURL = wrapper.get<HTMLInputElement>('[data-testid="firefly-upload-image-path"]')

    expect(baseURL.attributes('type')).toBe('url')
    expect(imsTokenURL.attributes('type')).toBe('url')
    expect(imsTokenURL.attributes('placeholder')).toBe(
      'https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7',
    )
    expect(generateURL.attributes('type')).toBe('url')
    expect(generateURL.attributes('placeholder')).toBe(
      'https://firefly-3p.ff.adobe.io/v2/3p-images/generate-async',
    )
    expect(uploadURL.attributes('type')).toBe('url')
    expect(uploadURL.attributes('placeholder')).toBe(
      'https://firefly-3p.ff.adobe.io/v2/storage/image',
    )

    expect(wrapper.get('[data-testid="firefly-request-auth-section"]').text()).toContain(
      'admin.settings.firefly.requestIdentityTitle',
    )
    expect(wrapper.get('[data-testid="firefly-client-id"]').attributes('type')).toBe('text')
    for (const testID of [
      'firefly-origin',
      'firefly-referer',
      'firefly-feature-auth-profile-url',
      'firefly-ims-validate-token-url',
    ]) {
      expect(wrapper.get(`[data-testid="${testID}"]`).attributes('type')).toBe('url')
    }

    for (const testID of ['firefly-user-agent', 'firefly-token-scope']) {
      const field = wrapper.get(`[data-testid="${testID}"]`)
      expect(field.element.tagName).toBe('TEXTAREA')
      expect(field.element.parentElement?.classList.contains('md:col-span-2')).toBe(true)
    }

    for (const fieldID of [
      'firefly-ims-token-url',
      'firefly-generate-path',
      'firefly-upload-image-path',
      'firefly-client-id',
      'firefly-origin',
      'firefly-referer',
      'firefly-user-agent',
      'firefly-token-scope',
      'firefly-feature-auth-profile-url',
      'firefly-ims-validate-token-url',
    ]) {
      const field = wrapper.get(`#${fieldID}`)
      const descriptionID = `${fieldID}-tip`
      expect(wrapper.get(`label[for="${fieldID}"]`).exists()).toBe(true)
      expect(field.attributes('aria-describedby')).toBe(descriptionID)
      expect(wrapper.get(`#${descriptionID}`).exists()).toBe(true)
    }
  })

  it('keeps FireFly request identity locale labels and safety tips in sync', () => {
    expect(zh.admin.settings.firefly).toMatchObject({
      generatePath: '生成接口地址',
      uploadImagePath: '上传图片地址',
      requestIdentityTitle: '请求身份与认证',
      clientId: 'Client ID',
      origin: 'Origin',
      referer: 'Referer',
      userAgent: 'User-Agent',
      tokenScope: 'Token Scope',
      featureAuthProfileUrl: 'Feature Auth Profile 接口地址',
      imsValidateTokenUrl: 'IMS Token 校验接口地址',
      retrySettingsTitle: '重试预算',
      session429Switches: '提交 429 会话切换次数',
      referenceDownloadRetries: '参考图下载轮数',
      resultDownloadRetries: '结果图下载轮数',
      loadingSaveBlocked: 'FireFly 设置仍在加载中，请等待加载完成后再保存。',
      invalidResponse: 'FireFly 设置响应不完整或格式无效，请刷新页面后再保存。',
    })
    expect(en.admin.settings.firefly).toMatchObject({
      generatePath: 'Generate Endpoint URL',
      uploadImagePath: 'Upload Image URL',
      requestIdentityTitle: 'Request Identity & Authentication',
      clientId: 'Client ID',
      origin: 'Origin',
      referer: 'Referer',
      userAgent: 'User-Agent',
      tokenScope: 'Token Scope',
      featureAuthProfileUrl: 'Feature Auth Profile URL',
      imsValidateTokenUrl: 'IMS Token Validation URL',
      retrySettingsTitle: 'Retry Budgets',
      session429Switches: 'Submit 429 session switches',
      referenceDownloadRetries: 'Reference download rounds',
      resultDownloadRetries: 'Result download rounds',
      loadingSaveBlocked: 'FireFly settings are still loading. Wait for loading to finish before saving.',
      invalidResponse: 'The FireFly settings response is incomplete or invalid. Refresh the page before saving.',
    })

    for (const locale of [zh, en]) {
      const firefly = locale.admin.settings.firefly
      for (const key of [
        'generatePathTip',
        'uploadImagePathTip',
        'requestIdentityDescription',
        'requestIdentitySecurityTip',
        'clientIdTip',
        'originTip',
        'refererTip',
        'userAgentTip',
        'tokenScopeTip',
        'featureAuthProfileUrlTip',
        'imsValidateTokenUrlTip',
        'retrySettingsDescription',
        'session429SwitchesTip',
        'referenceDownloadRetriesTip',
        'resultDownloadRetriesTip',
      ] as const) {
        expect(firefly[key]).toEqual(expect.any(String))
        expect(firefly[key].trim()).not.toBe('')
      }
    }
  })

  it('uses pill actions for FireFly model mapping buttons', async () => {
    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    const removeButton = wrapper.get('[data-testid="firefly-remove-model-mapping-0"]')
    const addButton = wrapper.get('[data-testid="firefly-add-model-mapping"]')

    expect(removeButton.classes()).toEqual(expect.arrayContaining(['inline-flex', 'rounded-full']))
    expect(addButton.classes()).toEqual(expect.arrayContaining(['inline-flex', 'rounded-full']))
  })

  it('renders and saves FireFly global session pool settings', async () => {
    vi.mocked(adminAPI.settings.getFireFlySettings).mockResolvedValueOnce({
      ...sampleSettings,
      firefly_session_pool_mode: 'global_proxy',
      firefly_session_warm_pool_enabled: true,
      firefly_session_warm_pool_target_ready: 18,
      firefly_session_warm_pool_low_watermark: 6,
      firefly_session_warm_pool_per_proxy_target: 3,
      firefly_session_warm_pool_refill_batch_size: 4,
      firefly_session_warm_pool_refill_interval_seconds: 12,
      firefly_session_warm_pool_proxy_cooldown_seconds: 90,
    })

    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    expect(wrapper.get<HTMLSelectElement>('[data-testid="firefly-session-pool-mode"]').element.value).toBe('global_proxy')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-enabled"]').element.checked).toBe(true)

    await wrapper.get<HTMLSelectElement>('[data-testid="firefly-session-pool-mode"]').setValue('account')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-enabled"]').setValue(false)
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-target-ready"]').setValue(10)
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-low-watermark"]').setValue(5)
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-per-proxy-target"]').setValue(2)
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-refill-batch-size"]').setValue(3)
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-refill-interval-seconds"]').setValue(15)
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-session-warm-pool-proxy-cooldown-seconds"]').setValue(120)
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    const payload = vi.mocked(adminAPI.settings.updateFireFlySettings).mock.calls[0][0]
    expect(payload).toMatchObject({
      firefly_session_pool_mode: 'account',
      firefly_session_warm_pool_enabled: false,
      firefly_session_warm_pool_target_ready: 10,
      firefly_session_warm_pool_low_watermark: 5,
      firefly_session_warm_pool_per_proxy_target: 2,
      firefly_session_warm_pool_refill_batch_size: 3,
      firefly_session_warm_pool_refill_interval_seconds: 15,
      firefly_session_warm_pool_proxy_cooldown_seconds: 120,
    })
  })

  it('renders and saves independent FireFly retry budgets', async () => {
    vi.mocked(adminAPI.settings.getFireFlySettings).mockResolvedValueOnce({
      ...sampleSettings,
      firefly_429_session_switches: 2,
      firefly_reference_download_retries: 3,
      firefly_result_download_retries: 7,
    })

    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    const sessionSwitches = wrapper.get<HTMLInputElement>('[data-testid="firefly-429-session-switches"]')
    const referenceRetries = wrapper.get<HTMLInputElement>('[data-testid="firefly-reference-download-retries"]')
    const resultRetries = wrapper.get<HTMLInputElement>('[data-testid="firefly-result-download-retries"]')
    expect(sessionSwitches.element.value).toBe('2')
    expect(referenceRetries.element.value).toBe('3')
    expect(resultRetries.element.value).toBe('7')
    expect(sessionSwitches.attributes()).toMatchObject({ min: '0', max: '10', step: '1' })
    expect(referenceRetries.attributes()).toMatchObject({ min: '1', max: '10', step: '1' })
    expect(resultRetries.attributes()).toMatchObject({ min: '1', max: '10', step: '1' })

    await sessionSwitches.setValue(4)
    await referenceRetries.setValue(6)
    await resultRetries.setValue(9)
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    expect(adminAPI.settings.updateFireFlySettings).toHaveBeenCalledWith(expect.objectContaining({
      firefly_429_session_switches: 4,
      firefly_reference_download_retries: 6,
      firefly_result_download_retries: 9,
    }))
  })

  it('filters model mappings missing required model IDs before saving', async () => {
    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-0"]').setValue(' gpt-image-2 ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-id-0"]').setValue(' gpt-image ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-0"]').setValue(' 2 ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-1"]').setValue(' ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-id-1"]').setValue('orphan-upstream')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-1"]').setValue('x')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-2"]').setValue('orphan-downstream')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-id-2"]').setValue(' ')
    await wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-2"]').setValue('x')
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    const payload = vi.mocked(adminAPI.settings.updateFireFlySettings).mock.calls[0][0]
    expect(payload.firefly_model_mappings).toEqual([
      {
        model_id: 'gpt-image-2',
        upstream_model_id: 'gpt-image',
        upstream_model_version: '2',
      },
    ])
  })

  it('shows the existing API error when saving fails', async () => {
    vi.mocked(adminAPI.settings.updateFireFlySettings).mockRejectedValueOnce(new Error('save failed'))

    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    expect(adminAPI.settings.updateFireFlySettings).toHaveBeenCalledTimes(1)
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('api error')
  })

  it.each([
    'firefly_base_url',
    'firefly_ims_token_url',
    'firefly_generate_path',
    'firefly_upload_image_path',
    'firefly_client_id',
    'firefly_origin',
    'firefly_referer',
    'firefly_user_agent',
    'firefly_token_scope',
    'firefly_feature_auth_profile_url',
    'firefly_ims_validate_token_url',
    'firefly_429_session_switches',
    'firefly_reference_download_retries',
    'firefly_result_download_retries',
  ] as const)('rejects a partial GET response missing %s and blocks saving', async (field) => {
    const partial: Partial<typeof sampleSettings> = { ...sampleSettings }
    delete partial[field]
    vi.mocked(adminAPI.settings.getFireFlySettings).mockResolvedValueOnce(
      partial as typeof sampleSettings,
    )

    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.settings.firefly.invalidResponse')
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    expect(adminAPI.settings.updateFireFlySettings).not.toHaveBeenCalled()
    expect(showError).toHaveBeenLastCalledWith('admin.settings.firefly.invalidResponse')
  })

  it('blocks saving local defaults when loading settings fails', async () => {
    vi.mocked(adminAPI.settings.getFireFlySettings).mockRejectedValueOnce(new Error('boom'))

    const wrapper = mount(SettingsFireFlyExtension)
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('api error')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-0"]').element.value).toBe('gpt-image-2')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-0"]').element.value).toBe('2')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-1"]').element.value).toBe('gpt-image-1.5')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-1"]').element.value).toBe('1.5')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-model-id-2"]').element.value).toBe('gpt-image-1')
    expect(wrapper.get<HTMLInputElement>('[data-testid="firefly-model-mapping-upstream-model-version-2"]').element.value).toBe('1')
    await (wrapper.vm as unknown as { saveFireFlySettings: () => Promise<void> }).saveFireFlySettings()
    await flushPromises()

    expect(adminAPI.settings.updateFireFlySettings).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.settings.firefly.loadFailed')
  })
})
