import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import type {
  KiroDeviceAuthSession,
  KiroIAMSSOStartResponse,
  KiroPollDeviceAuthResponse,
  KiroTokenResponse
} from '@/api/admin/kiro'

export interface NormalizedKiroTokenResult extends KiroTokenResponse {
  credentials: Record<string, unknown>
}

const normalizeExpiresAt = (value: unknown): string | undefined => {
  if (typeof value === 'number' && Number.isFinite(value)) {
    return Math.floor(value).toString()
  }
  if (typeof value === 'string' && value.trim()) {
    return value.trim()
  }
  return undefined
}

const looksLikeJSONPayload = (payload: string): boolean => {
  const trimmed = payload.trim()
  return trimmed.startsWith('{') || trimmed.startsWith('[')
}

const looksLikeCompactSocialAccountLine = (payload: string): boolean => {
  const parts = payload.trim().split('----')
  return parts.length === 4 && parts.every(part => part.trim().length > 0)
}

const canonicalKiroAuthMethod = (value: unknown): string | undefined => {
  if (typeof value !== 'string') return undefined
  const method = value.trim()
  if (!method) return undefined
  const lower = method.toLowerCase()
  if (['builder-id', 'builder_id', 'builderid', 'builder id', 'iam', 'iam-sso', 'iam_sso', 'idc', 'enterprise'].includes(lower)) {
    return 'idc'
  }
  if (['social', 'github', 'google', 'google-oauth', 'google_oauth'].includes(lower)) {
    return 'social'
  }
  if (['api_key', 'apikey', 'api-key'].includes(lower)) {
    return 'api_key'
  }
  return method
}

const getErrorMessage = (err: unknown, fallback: string): string => {
  const anyErr = err as any
  return anyErr?.response?.data?.detail || anyErr?.message || fallback
}

export function normalizeKiroCredentials(credentials?: Record<string, unknown> | null): Record<string, unknown> {
  const source = credentials ?? {}
  const normalized: Record<string, unknown> = {}

  for (const [key, value] of Object.entries(source)) {
    if (value !== undefined && value !== null && value !== '') {
      normalized[key] = value
    }
  }

  const expiresAt = normalizeExpiresAt(source.expires_at)
  if (expiresAt) {
    normalized.expires_at = expiresAt
  }

  const authMethod = canonicalKiroAuthMethod(source.auth_method ?? source.authMethod)
  if (authMethod) {
    normalized.auth_method = authMethod
    delete normalized.authMethod
  }

  const modelMapping = source.model_mapping
  if (modelMapping && typeof modelMapping === 'object' && !Array.isArray(modelMapping)) {
    normalized.model_mapping = modelMapping as Record<string, string>
  }

  return normalized
}

export function normalizeKiroTokenResult(response: KiroTokenResponse): NormalizedKiroTokenResult {
  return {
    ...response,
    credentials: normalizeKiroCredentials(response.credentials)
  }
}

export function useKiroOAuth() {
  const appStore = useAppStore()
  const { t } = useI18n()

  const session = ref<KiroDeviceAuthSession | null>(null)
  const iamSSOSession = ref<KiroIAMSSOStartResponse | null>(null)
  const pollResult = ref<KiroPollDeviceAuthResponse | null>(null)
  const loading = ref(false)
  const polling = ref(false)
  const importing = ref(false)
  const error = ref('')

  const credentials = computed(() => normalizeKiroCredentials(pollResult.value?.credentials))

  const resetState = () => {
    session.value = null
    iamSSOSession.value = null
    pollResult.value = null
    loading.value = false
    polling.value = false
    importing.value = false
    error.value = ''
  }

  const startDeviceAuth = async (region?: string | null, proxyId?: number | null): Promise<boolean> => {
    loading.value = true
    error.value = ''
    session.value = null
    pollResult.value = null

    try {
      const payload: { region?: string; proxy_id?: number } = {}
      const trimmedRegion = region?.trim()
      if (trimmedRegion) payload.region = trimmedRegion
      if (proxyId && proxyId > 0) payload.proxy_id = proxyId
      session.value = await adminAPI.kiro.startDeviceAuth(payload)
      return true
    } catch (err) {
      error.value = getErrorMessage(err, t('admin.accounts.oauth.kiro.failedToStartDeviceAuth'))
      appStore.showError(error.value)
      return false
    } finally {
      loading.value = false
    }
  }

  const pollDeviceAuth = async (sessionId?: string): Promise<KiroPollDeviceAuthResponse | null> => {
    const resolvedSessionId = sessionId || session.value?.session_id
    if (!resolvedSessionId) {
      error.value = t('admin.accounts.oauth.kiro.missingSession')
      return null
    }

    polling.value = true
    error.value = ''

    try {
      const result = await adminAPI.kiro.pollDeviceAuth({ session_id: resolvedSessionId })
      if (result.credentials) {
        result.credentials = normalizeKiroCredentials(result.credentials)
      }
      pollResult.value = result
      return result
    } catch (err) {
      error.value = getErrorMessage(err, t('admin.accounts.oauth.kiro.failedToPollDeviceAuth'))
      appStore.showError(error.value)
      return null
    } finally {
      polling.value = false
    }
  }

  const startIAMSSOLogin = async (input: {
    region?: string
    start_url?: string
    redirect_uri?: string
    proxy_id?: number | null
  } = {}): Promise<KiroIAMSSOStartResponse | null> => {
    loading.value = true
    error.value = ''
    iamSSOSession.value = null

    try {
      const response = await adminAPI.kiro.startIAMSSOLogin(input)
      iamSSOSession.value = response
      return response
    } catch (err) {
      error.value = getErrorMessage(err, t('admin.accounts.oauth.kiro.failedToStartIAMSSO'))
      appStore.showError(error.value)
      return null
    } finally {
      loading.value = false
    }
  }

  const completeIAMSSOLogin = async (input: {
    session_id: string
    callback_url: string
  }): Promise<NormalizedKiroTokenResult | null> => {
    loading.value = true
    error.value = ''

    try {
      const response = await adminAPI.kiro.completeIAMSSOLogin(input)
      return normalizeKiroTokenResult(response)
    } catch (err) {
      error.value = getErrorMessage(err, t('admin.accounts.oauth.kiro.failedToCompleteIAMSSO'))
      appStore.showError(error.value)
      return null
    } finally {
      loading.value = false
    }
  }

  const refreshToken = async (input: {
    credentials?: Record<string, unknown>
    refresh_token?: string
    client_id?: string
    client_secret?: string
    region?: string
    auth_region?: string
    api_region?: string
    auth_method?: string
    profile_arn?: string
    machine_id?: string
    proxy_id?: number | null
  }): Promise<NormalizedKiroTokenResult | null> => {
    loading.value = true
    error.value = ''

    try {
      const response = await adminAPI.kiro.refreshToken(input)
      return normalizeKiroTokenResult(response)
    } catch (err) {
      error.value = getErrorMessage(err, t('admin.accounts.oauth.kiro.failedToRefreshToken'))
      appStore.showError(error.value)
      return null
    } finally {
      loading.value = false
    }
  }

  const importTokenJSON = async (tokenJSON: string): Promise<NormalizedKiroTokenResult | null> => {
    const trimmed = tokenJSON.trim()
    if (!trimmed) {
      error.value = t('admin.accounts.oauth.kiro.pleaseEnterTokenJSON')
      return null
    }

    if (looksLikeJSONPayload(trimmed)) {
      try {
        JSON.parse(trimmed)
      } catch {
        error.value = t('admin.accounts.oauth.kiro.invalidTokenJSON')
        return null
      }
    } else if (!looksLikeCompactSocialAccountLine(trimmed)) {
      error.value = t('admin.accounts.oauth.kiro.invalidTokenJSON')
      return null
    }

    importing.value = true
    error.value = ''

    try {
      const response = await adminAPI.kiro.importToken({ token_json: trimmed })
      return normalizeKiroTokenResult(response)
    } catch (err) {
      error.value = getErrorMessage(err, t('admin.accounts.oauth.kiro.failedToImportToken'))
      appStore.showError(error.value)
      return null
    } finally {
      importing.value = false
    }
  }

  const buildCredentials = (tokenInfoOrResponse: KiroTokenResponse | Record<string, unknown>): Record<string, unknown> => {
    if ('credentials' in tokenInfoOrResponse && typeof tokenInfoOrResponse.credentials === 'object') {
      return normalizeKiroCredentials(tokenInfoOrResponse.credentials as Record<string, unknown>)
    }
    return normalizeKiroCredentials(tokenInfoOrResponse as Record<string, unknown>)
  }

  return {
    session,
    iamSSOSession,
    pollResult,
    credentials,
    loading,
    polling,
    importing,
    error,
    resetState,
    startDeviceAuth,
    pollDeviceAuth,
    startIAMSSOLogin,
    completeIAMSSOLogin,
    refreshToken,
    importTokenJSON,
    buildCredentials
  }
}
