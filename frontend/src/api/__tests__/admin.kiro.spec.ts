import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn()
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get,
    post
  }
}))

import { adminAPI, kiroAPI } from '@/api/admin'
import { getKiroDefaultModelMapping } from '@/api/admin/accounts'

describe('admin kiro api', () => {
  beforeEach(() => {
    get.mockReset()
    post.mockReset()
  })

  it('wraps Kiro OAuth device flow endpoints', async () => {
    post
      .mockResolvedValueOnce({ data: { session_id: 'session-1', user_code: 'ABCD-EFGH' } })
      .mockResolvedValueOnce({ data: { status: 'pending', interval: 5 } })

    await expect(kiroAPI.startDeviceAuth({ region: 'us-east-1' })).resolves.toEqual({
      session_id: 'session-1',
      user_code: 'ABCD-EFGH'
    })
    expect(post).toHaveBeenNthCalledWith(1, '/admin/kiro/oauth/device/start', { region: 'us-east-1' })

    await expect(adminAPI.kiro.pollDeviceAuth({ session_id: 'session-1' })).resolves.toEqual({
      status: 'pending',
      interval: 5
    })
    expect(post).toHaveBeenNthCalledWith(2, '/admin/kiro/oauth/device/poll', { session_id: 'session-1' })
  })

  it('wraps Kiro refresh and token import endpoints', async () => {
    const tokenResponse = {
      credentials: {
        access_token: 'at',
        refresh_token: 'rt',
        expires_at: '1700000000'
      },
      token_info: {
        token_type: 'Bearer',
        has_refresh_token: true
      }
    }
    post.mockResolvedValue({ data: tokenResponse })

    await expect(kiroAPI.refreshToken({ refresh_token: 'rt', client_id: 'cid', client_secret: 'secret' })).resolves.toBe(tokenResponse)
    expect(post).toHaveBeenNthCalledWith(1, '/admin/kiro/oauth/refresh-token', {
      refresh_token: 'rt',
      client_id: 'cid',
      client_secret: 'secret'
    })

    await expect(kiroAPI.importToken({ token_json: '{"access_token":"at"}' })).resolves.toBe(tokenResponse)
    expect(post).toHaveBeenNthCalledWith(2, '/admin/kiro/oauth/import-token', {
      token_json: '{"access_token":"at"}'
    })
  })

  it('loads Kiro default model mapping from accounts API', async () => {
    const mapping = { 'claude-sonnet-4.6': 'claude-sonnet-4.6' }
    get.mockResolvedValue({ data: mapping })

    await expect(getKiroDefaultModelMapping()).resolves.toBe(mapping)
    expect(get).toHaveBeenCalledWith('/admin/accounts/kiro/default-model-mapping')
  })
})
