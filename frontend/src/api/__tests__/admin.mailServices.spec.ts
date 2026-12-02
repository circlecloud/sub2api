import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post, put } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, post, put } }))

import { createProvider, importMailboxes, listMailboxes, testMailbox, testProvider, updateMailbox } from '@/api/admin/mailServices'

describe('mail services API', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    post.mockResolvedValue({ data: { success: true } })
    put.mockResolvedValue({ data: { id: 10, credentials_configured: true } })
  })

  it.each(['inbucket', 'outlook', 'imap'])('sends provider type and public configuration for %s', async type => {
    const config = type === 'imap' ? { host: 'imap.example.com', port: 993 }
      : type === 'inbucket' ? { base_url: 'https://mail.example.com' } : { timeout_seconds: 30 }
    await createProvider({ name: type, type, config })
    expect(post).toHaveBeenCalledWith('/admin/mail-services/providers', { name: type, type, config })
  })

  it('returns mailbox public credential status and public identifiers', async () => {
    const rows = [{ id: 10, credentials_configured: true, oauth_client_id: 'public-client', imap_username: 'public-user' }]
    get.mockResolvedValue({ data: rows })
    await expect(listMailboxes(1)).resolves.toBe(rows)
    expect(get).toHaveBeenCalledWith('/admin/mail-services/providers/1/mailboxes')
  })

  it('submits structured per-mailbox credentials and skips legacy text fields', async () => {
    const items = [{ email: 'one@example.com', credentials: { username: 'one@example.com', password: 'fake-password' } }]
    await importMailboxes(1, { items })
    expect(post).toHaveBeenCalledWith('/admin/mail-services/providers/1/mailboxes/import', { items })
    expect(post.mock.calls[0]?.[1]).not.toHaveProperty('text')
    expect(post.mock.calls[0]?.[1]).not.toHaveProperty('emails')
    await updateMailbox(1, 10, { credentials: { client_id: 'public-client' } })
    expect(put).toHaveBeenCalledWith('/admin/mail-services/providers/1/mailboxes/10', { credentials: { client_id: 'public-client' } })
  })

  it('keeps public provider tests and mailbox receiving tests on separate endpoints', async () => {
    await expect(testProvider(1)).resolves.toEqual({ success: true })
    await expect(testMailbox(1, 10)).resolves.toEqual({ success: true })
    expect(post).toHaveBeenNthCalledWith(1, '/admin/mail-services/providers/1/test')
    expect(post).toHaveBeenNthCalledWith(2, '/admin/mail-services/providers/1/mailboxes/10/test')
  })
})
