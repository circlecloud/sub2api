import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, put } = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: { get, put },
}))

import {
  getFireFlySettings,
  InvalidFireFlySettingsResponseError,
  updateFireFlySettings,
  type FireFlySettings,
} from '@/api/admin/settings'

const settings = {
  firefly_base_url: 'https://firefly.example.com',
  firefly_ims_token_url: 'https://ims.example.com/token',
  firefly_generate_path: 'https://generate.example.com/v2/generate',
  firefly_upload_image_path: 'https://upload.example.com/v2/upload',
  firefly_client_id: 'firefly-client',
  firefly_origin: 'https://firefly.example.com',
  firefly_referer: 'https://firefly.example.com/',
  firefly_user_agent: 'Mozilla/5.0 FireFly Test',
  firefly_token_scope: 'AdobeID,firefly_api,openid',
  firefly_feature_auth_profile_url: 'https://quota.example.com/v1/feature-auth-profile',
  firefly_ims_validate_token_url: 'https://ims.example.com/ims/validate_token/v1',
  firefly_poll_attempts: 30,
  firefly_poll_interval_seconds: 4,
  firefly_device_ttl_seconds: 45,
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
  ],
} satisfies FireFlySettings

describe('admin FireFly settings API', () => {
  beforeEach(() => {
    get.mockReset()
    put.mockReset()
  })

  it('wraps GET /admin/settings/firefly and validates the complete response contract', async () => {
    get.mockResolvedValue({ data: settings })

    await expect(getFireFlySettings()).resolves.toEqual(settings)
    expect(get).toHaveBeenCalledWith('/admin/settings/firefly')
  })

  it('wraps PUT /admin/settings/firefly with the provided settings payload', async () => {
    const payload = {
      ...settings,
      firefly_poll_attempts: 48,
      firefly_429_session_switches: 3,
      firefly_reference_download_retries: 4,
      firefly_result_download_retries: 8,
    }
    put.mockResolvedValue({ data: payload })

    await expect(updateFireFlySettings(payload)).resolves.toEqual(payload)
    expect(put).toHaveBeenCalledWith('/admin/settings/firefly', payload)
  })

  it.each([
    'firefly_generate_path',
    'firefly_429_session_switches',
    'firefly_reference_download_retries',
    'firefly_result_download_retries',
  ] as const)('rejects an incomplete FireFly settings response missing %s', async (field) => {
    const partial: Partial<FireFlySettings> = { ...settings }
    delete partial[field]
    get.mockResolvedValue({ data: partial })

    await expect(getFireFlySettings()).rejects.toBeInstanceOf(
      InvalidFireFlySettingsResponseError,
    )
  })
})
