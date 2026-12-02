import { describe, expect, it } from 'vitest'
import type { Mailbox } from '@/api/admin/mailServices'
import { isLoginMailboxEligible, matchLoginMailbox, parseMailboxImport } from '../mailServices'

const clientId = '11111111-2222-3333-4444-555555555555'
const mailbox = (overrides: Partial<Mailbox> = {}): Mailbox => ({
  id: 1, provider_id: 1, email: 'name+tag@example.com', mailbox: 'name+tag@example.com',
  status: 'active', credentials_configured: true, created_at: '', updated_at: '', ...overrides
})

describe('mailbox import parsing', () => {
  it('keeps the Inbucket email-only import format and blank-line handling', () => {
    expect(parseMailboxImport('one@example.com\n\n two@example.com\r\n', 'inbucket')).toEqual({
      items: [{ email: 'one@example.com' }, { email: 'two@example.com' }],
      previews: [{ line: 1, email: 'one@example.com' }, { line: 3, email: 'two@example.com' }], errors: []
    })
  })

  it('preserves Inbucket single-label domains and defers address validation to the server', () => {
    expect(parseMailboxImport(' alice@inbucket\nserver-validated-address ', 'inbucket')).toEqual({
      items: [{ email: 'alice@inbucket' }, { email: 'server-validated-address' }],
      previews: [{ line: 1, email: 'alice@inbucket' }, { line: 2, email: 'server-validated-address' }],
      errors: []
    })
  })

  it.each<[string, string, string | undefined]>([
    [`first@example.com----${clientId}----refresh-token`, 'refresh-token', undefined],
    [`first@example.com----mailbox-password----${clientId}----refresh-token`, 'refresh-token', 'mailbox-password'],
    [`first@example.com----   ----${clientId}----refresh-token`, 'refresh-token', '   '],
    [`first@example.com---- \t ----${clientId}----refresh-token`, 'refresh-token', ' \t '],
    [`first@example.com----000000004C12AE6F----${clientId}----refresh-token`, 'refresh-token', '000000004C12AE6F'],
    [`first@example.com----${clientId}----${clientId}----refresh-token`, 'refresh-token', clientId],
    [`first@example.com----refresh-token----${clientId}`, 'refresh-token', undefined],
    [`first@example.com----mailbox-password----refresh-token----${clientId}`, 'refresh-token', 'mailbox-password'],
    [`first@example.com----000000004C12AE6F----refresh-token----${clientId}`, 'refresh-token', '000000004C12AE6F'],
    [`first@example.com----${clientId}----refresh----token`, 'refresh----token', undefined],
    [`first@example.com----${clientId}----refresh----with----token`, 'refresh----with----token', undefined],
    [`first@example.com----mailbox-password----${clientId}----refresh----token`, 'refresh----token', 'mailbox-password'],
    [`  first@example.com ----  mailbox-password \t ---- ${clientId} ---- refresh-token \t `, 'refresh-token', '  mailbox-password \t ']
  ])('parses supported Outlook rows with an optional saved password', (text, refreshToken, password) => {
    const parsed = parseMailboxImport(text, 'outlook')
    expect(parsed.items).toEqual([{ email: 'first@example.com', credentials: {
      client_id: clientId,
      refresh_token: refreshToken,
      ...(password !== undefined ? { password } : {})
    } }])
    expect(parsed.errors).toEqual([])
    expect(parsed.previews).toEqual([{ line: 1, email: 'first@example.com', clientId }])
    expect(JSON.stringify(parsed.previews)).not.toContain('refresh')
    expect(parsed.previews[0]).not.toHaveProperty('password')
    if (password === undefined) expect(parsed.items[0]?.credentials).not.toHaveProperty('password')
  })

  it('keeps legacy hexadecimal Client IDs separate from delimiter-bearing tokens', () => {
    expect(parseMailboxImport('first@example.com----000000004C12AE6F----refresh----token', 'outlook').items).toEqual([
      { email: 'first@example.com', credentials: { client_id: '000000004C12AE6F', refresh_token: 'refresh----token' } }
    ])
  })

  it('preserves Outlook password whitespace across CRLF rows and hides secrets from previews', () => {
    const parsed = parseMailboxImport(`\r\n first@example.com---- password-canary \t----${clientId}----refresh-canary\r\n`, 'outlook')
    expect(parsed.items).toEqual([
      { email: 'first@example.com', credentials: { client_id: clientId, refresh_token: 'refresh-canary', password: ' password-canary \t' } }
    ])
    expect(parsed.errors).toEqual([])
    expect(parsed.previews).toEqual([{ line: 2, email: 'first@example.com', clientId }])
    expect(JSON.stringify(parsed.previews)).not.toContain('canary')
  })

  it('recognizes personal Microsoft hexadecimal Client IDs', () => {
    expect(parseMailboxImport('first@example.com----000000004C12AE6F----refresh-token', 'outlook').items[0]?.credentials?.client_id).toBe('000000004C12AE6F')
  })

  it('reports line numbers and fixed reasons without source rows or secrets', () => {
    const parsed = parseMailboxImport(`\nfirst@example.com----secret-a----secret-b\nfirst@example.com----${clientId}----${clientId}\ninvalid----secret-password`, 'outlook')
    expect(parsed.errors).toEqual([
      { line: 2, reason: 'ambiguousClientId' },
      { line: 3, reason: 'ambiguousClientId' },
      { line: 4, reason: 'email' }
    ])
    expect(parsed.items).toEqual([])
    expect(parsed.previews).toEqual([])
    expect(JSON.stringify(parsed.errors)).not.toContain('secret')
    expect(JSON.stringify(parsed.errors)).not.toContain('first@example.com')
  })

  it('rejects ambiguous or incomplete four-field Outlook credentials without exposing secrets', () => {
    const parsed = parseMailboxImport([
      `first@example.com----password-canary----${clientId}----${clientId}`,
      `second@example.com----password-canary----${clientId}---- `
    ].join('\n'), 'outlook')
    expect(parsed.items).toEqual([])
    expect(parsed.previews).toEqual([])
    expect(parsed.errors).toEqual([
      { line: 1, reason: 'ambiguousClientId' },
      { line: 2, reason: 'outlookFormat' }
    ])
    expect(JSON.stringify(parsed.errors)).not.toContain('canary')
    expect(JSON.stringify(parsed.errors)).not.toContain('@example.com')
  })

  it('uses the complete IMAP password after the first delimiter and defaults username to email', () => {
    const parsed = parseMailboxImport('first@example.com---- app----password \nsecond@example.com----other-password', 'imap')
    expect(parsed.items).toEqual([
      { email: 'first@example.com', credentials: { username: 'first@example.com', password: ' app----password ' } },
      { email: 'second@example.com', credentials: { username: 'second@example.com', password: 'other-password' } }
    ])
    expect(parsed.errors).toEqual([])
    expect(parsed.previews).toEqual([
      { line: 1, email: 'first@example.com', username: 'first@example.com' },
      { line: 2, email: 'second@example.com', username: 'second@example.com' }
    ])
    expect(JSON.stringify(parsed.previews)).not.toContain('password')
  })

  it('rejects missing IMAP passwords and credential rows pasted into Inbucket', () => {
    expect(parseMailboxImport('first@example.com\nsecond@example.com----', 'imap').errors).toEqual([
      { line: 1, reason: 'imapFormat' }, { line: 2, reason: 'imapFormat' }
    ])
    const parsed = parseMailboxImport(`first@example.com----${clientId}----secret`, 'inbucket')
    expect(parsed.items).toEqual([])
    expect(parsed.previews).toEqual([])
    expect(parsed.errors).toEqual([{ line: 1, reason: 'email' }])
  })
})

describe('login mailbox eligibility', () => {
  it.each(['outlook', 'imap'])('requires complete credentials and eligible binding for %s', type => {
    expect(isLoginMailboxEligible(mailbox(), type)).toBe(true)
    expect(isLoginMailboxEligible(mailbox({ credentials_configured: false }), type)).toBe(false)
    expect(isLoginMailboxEligible(mailbox({ status: 'disabled' }), type)).toBe(false)
    expect(isLoginMailboxEligible(mailbox({ bound_account_id: 42 }), type)).toBe(false)
    expect(isLoginMailboxEligible(mailbox({ bound_account_id: 42 }), type, 42)).toBe(true)
    expect(isLoginMailboxEligible(mailbox({ bound_account_id: 99 }), type, 42)).toBe(false)
  })

  it('keeps Inbucket available without mailbox credentials', () => {
    expect(isLoginMailboxEligible(mailbox({ credentials_configured: false }), 'inbucket')).toBe(true)
  })

  it('matches only complete email addresses, preserving domains and plus tags', () => {
    const rows = [mailbox(), mailbox({ id: 2, email: 'name+tag@other.com' })]
    expect(matchLoginMailbox(rows, ' NAME+TAG@EXAMPLE.COM ')?.id).toBe(1)
    expect(matchLoginMailbox(rows, 'name+tag@other.com')?.id).toBe(2)
    expect(matchLoginMailbox(rows, 'name')).toBeUndefined()
    expect(matchLoginMailbox(rows, 'name@example.com')).toBeUndefined()
    expect(matchLoginMailbox(rows, 'Display <name+tag@example.com>')).toBeUndefined()
    expect(matchLoginMailbox(rows, 'unknown@example.com')).toBeUndefined()
  })
})
