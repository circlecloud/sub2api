import { ref } from 'vue'
import { apiClient } from '@/api/client'
import type { Account } from '@/types'

export type OpenAILoginMethod = 'email_otp' | 'password_totp'
export type OpenAILoginCreateMode = 'create-login' | 'create-oauth'

export interface OpenAILoginCreateSettings {
  mode: OpenAILoginCreateMode
  extra?: Record<string, unknown>
  name?: string
  mail_provider_id?: number | null
  proxy_id?: number | null
  oauth_proxy_id?: number | null
  client_id?: string
  concurrency: number
  priority: number
  group_ids: number[]
}

export interface OpenAILoginCredentials {
  email?: string
  password?: string
  totp_secret?: string
  totp_mode?: 'auto' | 'manual'
}
export type OpenAILoginCredentialRow = OpenAILoginCredentials & {
  line: number
  email: string
  password: string
  totp_secret: string
  totp_mode: 'auto'
}

export interface OpenAILoginEmailRow {
  line: number
  email: string
  mailbox_id?: number
}
export type OpenAILoginBatchRow = OpenAILoginCredentialRow | OpenAILoginEmailRow

type OpenAILoginCredentialBatchErrorReason = 'format' | 'email' | 'password' | 'totp' | 'duplicate'
type OpenAILoginCredentialLineFields = Omit<OpenAILoginCredentialRow, 'line'>
const openAILoginEmailPattern = /^[^\s@,]+@[^\s@,]+\.[^\s@,]+$/

function splitOpenAILoginCredentialLine(line: string, separator: string): OpenAILoginCredentialLineFields | null {
  if (!separator || /[\r\n]/.test(line)) return null
  const first = line.indexOf(separator)
  const last = line.lastIndexOf(separator)
  if (first < 0 || first === last) return null
  return {
    email: line.slice(0, first).trim(),
    password: line.slice(first + separator.length, last),
    totp_secret: line.slice(last + separator.length).trim(),
    totp_mode: 'auto'
  }
}

export function parseOpenAILoginCredentialLine(line: string, separators: readonly string[] = ['----']): OpenAILoginCredentials | null {
  for (const separator of separators) {
    const credentials = splitOpenAILoginCredentialLine(line, separator)
    if (credentials && openAILoginEmailPattern.test(credentials.email) && credentials.password && credentials.totp_secret) {
      return credentials
    }
  }
  return null
}

export function parseOpenAILoginCredentialBatch(text: string): {
  rows: OpenAILoginCredentialRow[]
  previews: Array<{ line: number; email: string }>
  errors: Array<{ line: number; reason: OpenAILoginCredentialBatchErrorReason }>
} {
  const rows: OpenAILoginCredentialRow[] = []
  const previews: Array<{ line: number; email: string }> = []
  const errors: Array<{ line: number; reason: OpenAILoginCredentialBatchErrorReason }> = []
  const emails = new Set<string>()

  for (const [index, value] of text.split(/\r\n|\n|\r/).entries()) {
    if (!value.trim()) continue
    const line = index + 1
    const credentials = splitOpenAILoginCredentialLine(value, '----')
    let reason: OpenAILoginCredentialBatchErrorReason | undefined
    if (!credentials) reason = 'format'
    else if (!openAILoginEmailPattern.test(credentials.email)) reason = 'email'
    else if (!credentials.password) reason = 'password'
    else if (!encodeOpenAILoginCredentials(credentials).totp_secret) reason = 'totp'
    else if (emails.has(credentials.email.toLowerCase())) reason = 'duplicate'
    if (reason || !credentials) {
      errors.push({ line, reason: reason || 'format' })
      continue
    }
    emails.add(credentials.email.toLowerCase())
    rows.push({ ...credentials, line })
    previews.push({ line, email: credentials.email })
  }
  return { rows, previews, errors }
}

export function parseOpenAILoginEmailBatch(text: string): {
  rows: OpenAILoginEmailRow[]
  previews: Array<{ line: number; email: string }>
  errors: Array<{ line: number; reason: 'email' | 'duplicate' }>
} {
  const rows: OpenAILoginEmailRow[] = []
  const errors: Array<{ line: number; reason: 'email' | 'duplicate' }> = []
  const emails = new Set<string>()
  for (const [index, value] of text.split(/\r\n|\n|\r/).entries()) {
    const email = value.trim()
    if (!email) continue
    const line = index + 1
    if (email.includes('----') || !openAILoginEmailPattern.test(email)) {
      errors.push({ line, reason: 'email' })
    } else if (emails.has(email.toLowerCase())) {
      errors.push({ line, reason: 'duplicate' })
    } else {
      emails.add(email.toLowerCase())
      rows.push({ line, email })
    }
  }
  return { rows, previews: rows.map(({ line, email }) => ({ line, email })), errors }
}

export interface OpenAILoginChallenge {
  session_id: string
  challenge_id?: string
  verification_type?: 'email_otp' | 'totp'
  expires_at?: string
  required_fields?: Array<'email' | 'password' | 'totp_secret'>
  credentials_status?: Record<string, boolean>
}

export interface OpenAILoginCredentialRequest {
  login_method?: OpenAILoginMethod
  password?: { password: string }
  totp_secret?: string
  totp_mode?: 'auto' | 'manual'
}

export function encodeOpenAILoginCredentials(credentials: OpenAILoginCredentials): OpenAILoginCredentialRequest & { email?: string } {
  return {
    login_method: 'password_totp',
    ...(credentials.email?.trim() ? { email: credentials.email.trim() } : {}),
    ...(credentials.password ? { password: { password: credentials.password } } : {}),
    ...(credentials.totp_secret?.trim() ? { totp_secret: credentials.totp_secret.replace(/\s/g, '').toUpperCase() } : {}),
    totp_mode: credentials.totp_mode || 'auto'
  }
}

export interface OpenAILoginStartRequest extends OpenAILoginCredentialRequest {
  client_id?: string
  email: string
  mail_provider_id?: number | null
  mailbox_id?: number | null
  proxy_id?: number | null
}

export interface OpenAILoginCreateRequest extends OpenAILoginCredentialRequest {
  oauth_flow?: 'siwc'
  account_id?: number
  email: string
  extra?: Record<string, unknown>
  mail_provider_id?: number | null
  mailbox_id?: number | null
  proxy_id?: number | null
  oauth_proxy_id?: number | null
  client_id?: string
  name: string
  concurrency: number
  priority: number
  group_ids: number[]
}

export function buildOpenAILoginCreatePayload(
  settings: OpenAILoginCreateSettings,
  credentials: OpenAILoginCredentials,
  options: { loginMethod?: OpenAILoginMethod; mailboxId?: number | null } = {}
): OpenAILoginCreateRequest {
  const email = credentials.email?.trim() || ''
  return {
    ...((options.loginMethod || 'password_totp') === 'password_totp' ? encodeOpenAILoginCredentials(credentials) : {}),
    email,
    ...(settings.mail_provider_id ? { mail_provider_id: settings.mail_provider_id } : {}),
    ...(options.mailboxId ? { mailbox_id: options.mailboxId } : {}),
    proxy_id: settings.proxy_id ?? undefined,
    ...(settings.oauth_proxy_id ? { oauth_proxy_id: settings.oauth_proxy_id } : {}),
    ...(settings.mode === 'create-login' ? { client_id: settings.client_id } : {}),
    name: settings.name?.trim() || email,
    ...(settings.extra ? { extra: JSON.parse(JSON.stringify(settings.extra)) as Record<string, unknown> } : {}),
    concurrency: settings.concurrency,
    priority: settings.priority,
    group_ids: [...settings.group_ids]
  }
}

export interface OpenAILoginStartResponse {
  login_session_id: string
  email: string
  mail_provider_id: number
  mailbox_id: number
  expires_at: string
  status: string
}

export interface OpenAILoginCompleteRequest {
  login_session_id: string
  extra?: Record<string, unknown>
  name: string
  proxy_id?: number | null
  client_id?: string
  concurrency: number
  priority: number
  group_ids: number[]
}

export interface OpenAILoginRefreshRequest {
  mail_provider_id?: number | null
  mailbox_id?: number | null
  proxy_id?: number | null
}

export interface OpenAILoginReauthorizeRequest extends OpenAILoginCredentialRequest {
  oauth_flow?: 'siwc'
  account_id?: number
  email?: string
  mail_provider_id?: number | null
  mailbox_id?: number | null
  proxy_id?: number | null
  oauth_proxy_id?: number | null
  client_id?: string
}

export interface OpenAILoginConvertToOAuthRequest {
  proxy_id?: number | null
  client_id?: string
}

export function useOpenAILogin() {
  const loading = ref(false)
  const error = ref('')
  const loginSession = ref<OpenAILoginStartResponse | null>(null)

  const startLogin = async (payload: OpenAILoginStartRequest): Promise<OpenAILoginStartResponse> => {
    loading.value = true
    error.value = ''
    try {
      const { data } = await apiClient.post<OpenAILoginStartResponse>('/admin/openai/login/start', payload, {
        timeout: 120_000
      })
      loginSession.value = data
      return data
    } catch (err: any) {
      error.value = err?.response?.data?.error?.message || err?.response?.data?.message || err?.response?.data?.detail || err?.message || 'Failed to start login'
      throw err
    } finally {
      loading.value = false
    }
  }

  const completeLogin = async (payload: OpenAILoginCompleteRequest): Promise<Account> => {
    loading.value = true
    error.value = ''
    try {
      const { data } = await apiClient.post<Account>('/admin/openai/login/complete', payload, {
        timeout: 120_000
      })
      return data
    } catch (err: any) {
      error.value = err?.response?.data?.error?.message || err?.response?.data?.message || err?.response?.data?.detail || err?.message || 'Failed to complete login'
      throw err
    } finally {
      loading.value = false
    }
  }

  const createLogin = async (payload: OpenAILoginCreateRequest): Promise<Account> => {
    loading.value = true
    error.value = ''
    try {
      const { data } = await apiClient.post<Account>('/admin/openai/login/create', payload, {
        timeout: 180_000
      })
      return data
    } catch (err: any) {
      error.value = err?.response?.data?.error?.message || err?.response?.data?.message || err?.response?.data?.detail || err?.message || 'Failed to create login'
      throw err
    } finally {
      loading.value = false
    }
  }

  const refreshLogin = async (accountId: number, payload: OpenAILoginRefreshRequest = {}): Promise<Account> => {
    loading.value = true
    error.value = ''
    try {
      const { data } = await apiClient.post<Account>(`/admin/openai/login/accounts/${accountId}/refresh`, payload, {
        timeout: 120_000
      })
      return data
    } catch (err: any) {
      error.value = err?.response?.data?.error?.message || err?.response?.data?.message || err?.response?.data?.detail || err?.message || 'Failed to refresh login'
      throw err
    } finally {
      loading.value = false
    }
  }

  const reauthorizeLogin = async (accountId: number, payload: OpenAILoginReauthorizeRequest = {}): Promise<Account> => {
    loading.value = true
    error.value = ''
    try {
      const { data } = await apiClient.post<Account>(`/admin/openai/login/accounts/${accountId}/reauthorize`, payload, {
        timeout: 180_000
      })
      return data
    } catch (err: any) {
      error.value = err?.response?.data?.error?.message || err?.response?.data?.message || err?.response?.data?.detail || err?.message || 'Failed to reauthorize login'
      throw err
    } finally {
      loading.value = false
    }
  }

  const convertToOAuth = async (accountId: number, payload: OpenAILoginConvertToOAuthRequest = {}): Promise<Account> => {
    loading.value = true
    error.value = ''
    try {
      const { data } = await apiClient.post<Account>(`/admin/openai/login/accounts/${accountId}/convert-to-oauth`, payload, {
        timeout: 180_000
      })
      return data
    } catch (err: any) {
      error.value = err?.response?.data?.error?.message || err?.response?.data?.message || err?.response?.data?.detail || err?.message || 'Failed to convert login to OAuth'
      throw err
    } finally {
      loading.value = false
    }
  }

  const submitOTP = async (sessionId: string, code: string, challenge?: OpenAILoginChallenge, signal?: AbortSignal): Promise<void> => {
    await apiClient.post(`/admin/openai/login/sessions/${sessionId}/submit-otp`, {
      code,
      ...(challenge?.challenge_id ? { challenge_id: challenge.challenge_id, verification_type: challenge.verification_type } : {})
    }, { signal })
  }

  const submitCredentials = async (challenge: OpenAILoginChallenge, credentials: OpenAILoginCredentials, signal?: AbortSignal): Promise<void> => {
    const { login_method: _method, ...input } = encodeOpenAILoginCredentials(credentials)
    await apiClient.post(`/admin/openai/login/sessions/${challenge.session_id}/submit-credentials`, {
      ...input, challenge_id: challenge.challenge_id
    }, { signal })
  }

  const cancelSession = async (sessionId: string): Promise<void> => {
    await apiClient.post(`/admin/openai/login/sessions/${sessionId}/cancel`, {})
  }

  const reset = () => {
    loading.value = false
    error.value = ''
    loginSession.value = null
  }

  return {
    loading,
    error,
    loginSession,
    startLogin,
    completeLogin,
    createLogin,
    refreshLogin,
    reauthorizeLogin,
    convertToOAuth,
    submitOTP,
    submitCredentials,
    cancelSession,
    reset
  }
}
