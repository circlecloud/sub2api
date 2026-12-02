import type { Mailbox, MailProviderType, UpsertMailboxRequest } from '@/api/admin/mailServices'

export const requiresMailboxCredentials = (type?: MailProviderType): boolean => type === 'outlook' || type === 'imap'

export function isLoginMailboxEligible(mailbox: Mailbox, type?: MailProviderType, accountId?: number | null): boolean {
  return (!mailbox.status || mailbox.status === 'active') &&
    (!mailbox.bound_account_id || mailbox.bound_account_id === accountId) &&
    (!requiresMailboxCredentials(type) || mailbox.credentials_configured === true)
}

export function matchLoginMailbox(mailboxes: Mailbox[], email: string): Mailbox | undefined {
  const normalized = email.trim().toLowerCase()
  return mailboxes.find(mailbox => mailbox.email.trim().toLowerCase() === normalized)
}

export type MailboxImportErrorReason = 'email' | 'outlookFormat' | 'ambiguousClientId' | 'imapFormat'
export interface MailboxImportError {
  line: number
  reason: MailboxImportErrorReason
}
export interface MailboxImportPreview {
  line: number
  email: string
  clientId?: string
  username?: string
}

const clientIdPattern = /^(?:[a-f\d]{8}-[a-f\d]{4}-[a-f\d]{4}-[a-f\d]{4}-[a-f\d]{12}|[a-f\d]{16})$/i
const emailPattern = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

/** Returns only line numbers and fixed reasons on errors; previews contain public fields only. */
export function parseMailboxImport(text: string, type: MailProviderType): {
  items: UpsertMailboxRequest[]
  previews: MailboxImportPreview[]
  errors: MailboxImportError[]
} {
  const items: UpsertMailboxRequest[] = []
  const previews: MailboxImportPreview[] = []
  const errors: MailboxImportError[] = []
  text.split(/\r?\n/).forEach((rawLine, index) => {
    const line = rawLine.trim()
    if (!line) return
    const lineNumber = index + 1
    if (!requiresMailboxCredentials(type)) {
      if (line.includes('----')) {
        errors.push({ line: lineNumber, reason: 'email' })
        return
      }
      items.push({ email: line })
      previews.push({ line: lineNumber, email: line })
      return
    }
    const separator = line.indexOf('----')
    const email = (separator < 0 ? line : line.slice(0, separator)).trim()
    if (!emailPattern.test(email)) {
      errors.push({ line: lineNumber, reason: 'email' })
      return
    }
    if (type === 'imap') {
      const password = separator < 0 ? '' : rawLine.slice(rawLine.indexOf('----') + 4)
      if (!password) {
        errors.push({ line: lineNumber, reason: 'imapFormat' })
        return
      }
      items.push({ email, credentials: { username: email, password } })
      previews.push({ line: lineNumber, email, username: email })
      return
    }
    const fields = line.split('----')
    if (fields.length < 3) {
      errors.push({ line: lineNumber, reason: 'outlookFormat' })
      return
    }
    // A four-column reference row has an optional password, which can itself look like a Client ID.
    const credentialStart = fields.length === 3 ? 1 : 2
    let clientPositions = fields.slice(credentialStart).flatMap((field, fieldIndex) =>
      clientIdPattern.test(field.trim()) ? [fieldIndex + credentialStart] : []
    )
    if (fields.length >= 4 && clientPositions.length === 0 && clientIdPattern.test(fields[1]!.trim())) clientPositions = [1]
    if (clientPositions.length !== 1) {
      errors.push({ line: lineNumber, reason: 'ambiguousClientId' })
      return
    }
    const clientPosition = clientPositions[0]!
    let refreshToken = ''
    if (clientPosition === 1 || (clientPosition === 2 && fields.length >= 4)) {
      // Retain the complete token even if it contains the delimiter.
      refreshToken = fields.slice(clientPosition + 1).join('----').trim()
    } else if ((fields.length === 3 || fields.length === 4) && clientPosition === fields.length - 1) {
      refreshToken = fields[clientPosition - 1]!.trim()
    }
    if (!refreshToken) {
      errors.push({ line: lineNumber, reason: 'outlookFormat' })
      return
    }
    const clientId = fields[clientPosition]!.trim()
    // Client ID in the second column identifies a legacy row, even when its token contains delimiters.
    const password = fields.length >= 4 && clientPosition !== 1 ? fields[1]! : undefined
    items.push({ email, credentials: {
      client_id: clientId,
      refresh_token: refreshToken,
      ...(password !== undefined ? { password } : {})
    } })
    previews.push({ line: lineNumber, email, clientId })
  })
  return { items, previews, errors }
}
