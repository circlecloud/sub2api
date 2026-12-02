import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import type {
  AntigravityAuthUrlRequest,
  AntigravityExchangeCodeRequest,
  AntigravityTokenInfo
} from '@/api/admin/antigravity'
import type { AntigravityRequestMode } from '@/types'

export function useAntigravityOAuth() {
  const appStore = useAppStore()
  const { t } = useI18n()

  const authUrl = ref('')
  const sessionId = ref('')
  const state = ref('')
  const sessionRequestMode = ref<AntigravityRequestMode>('default')
  let authRequest = 0
  const loading = ref(false)
  const error = ref('')

  const captureContext = () => {
    const request = authRequest
    return () => request === authRequest
  }

  const resetState = () => {
    authRequest += 1
    authUrl.value = ''
    sessionId.value = ''
    state.value = ''
    sessionRequestMode.value = 'default'
    loading.value = false
    error.value = ''
  }

  const generateAuthUrl = async (
    proxyId: number | null | undefined,
    requestMode: AntigravityRequestMode = 'default'
  ): Promise<boolean> => {
    const request = ++authRequest
    loading.value = true
    authUrl.value = ''
    sessionId.value = ''
    state.value = ''
    sessionRequestMode.value = requestMode
    error.value = ''

    try {
      const payload: AntigravityAuthUrlRequest = {}
      if (proxyId) payload.proxy_id = proxyId
      if (requestMode === 'ide') payload.request_mode = requestMode

      const response = await adminAPI.antigravity.generateAuthUrl(payload)
      if (request !== authRequest) return false
      authUrl.value = response.auth_url
      sessionId.value = response.session_id
      state.value = response.state
      return true
    } catch (err: any) {
      if (request !== authRequest) return false
      error.value =
        err.response?.data?.detail || t('admin.accounts.oauth.antigravity.failedToGenerateUrl')
      appStore.showError(error.value)
      return false
    } finally {
      if (request === authRequest) loading.value = false
    }
  }

  const exchangeAuthCode = async (params: {
    code: string
    sessionId: string
    state: string
    proxyId?: number | null
  }): Promise<AntigravityTokenInfo | null> => {
    const code = params.code?.trim()
    if (!code || !params.sessionId || !params.state) {
      error.value = t('admin.accounts.oauth.antigravity.missingExchangeParams')
      return null
    }

    const request = authRequest
    const requestMode = sessionRequestMode.value
    loading.value = true
    error.value = ''

    try {
      const payload: AntigravityExchangeCodeRequest = {
        session_id: params.sessionId,
        state: params.state,
        code
      }
      if (params.proxyId) payload.proxy_id = params.proxyId
      if (requestMode === 'ide') payload.request_mode = requestMode

      const tokenInfo = await adminAPI.antigravity.exchangeCode(payload)
      return request === authRequest ? tokenInfo : null
    } catch (err: any) {
      if (request !== authRequest) return null
      error.value =
        err.response?.data?.detail || t('admin.accounts.oauth.antigravity.failedToExchangeCode')
      appStore.showError(error.value)
      return null
    } finally {
      if (request === authRequest) loading.value = false
    }
  }

  const validateRefreshToken = async (
    refreshToken: string,
    proxyId?: number | null,
    requestMode: AntigravityRequestMode = 'default'
  ): Promise<AntigravityTokenInfo | null> => {
    if (!refreshToken.trim()) {
      error.value = t('admin.accounts.oauth.antigravity.pleaseEnterRefreshToken')
      return null
    }

    const request = authRequest
    loading.value = true
    error.value = ''

    try {
      const tokenInfo = await adminAPI.antigravity.refreshAntigravityToken(
        refreshToken.trim(),
        proxyId,
        requestMode
      )
      return request === authRequest ? tokenInfo : null
    } catch (err: any) {
      if (request !== authRequest) return null
      error.value =
        err.response?.data?.detail || t('admin.accounts.oauth.antigravity.failedToValidateRT')
      // Don't show global error toast for batch validation to avoid spamming
      // appStore.showError(error.value)
      return null
    } finally {
      if (request === authRequest) loading.value = false
    }
  }

  const buildCredentials = (
    tokenInfo: AntigravityTokenInfo,
    fallbackRefreshToken?: string
  ): Record<string, unknown> => {
    let expiresAt: string | undefined
    if (typeof tokenInfo.expires_at === 'number' && Number.isFinite(tokenInfo.expires_at)) {
      expiresAt = Math.floor(tokenInfo.expires_at).toString()
    } else if (typeof tokenInfo.expires_at === 'string' && tokenInfo.expires_at.trim()) {
      expiresAt = tokenInfo.expires_at.trim()
    }
    const refreshToken = tokenInfo.refresh_token?.trim()
      ? tokenInfo.refresh_token
      : fallbackRefreshToken

    return {
      access_token: tokenInfo.access_token,
      refresh_token: refreshToken,
      token_type: tokenInfo.token_type,
      expires_at: expiresAt,
      project_id: tokenInfo.project_id,
      email: tokenInfo.email,
      ...(tokenInfo.plan_type ? { plan_type: tokenInfo.plan_type } : {})
    }
  }

  return {
    authUrl,
    sessionId,
    state,
    sessionRequestMode,
    loading,
    error,
    captureContext,
    resetState,
    generateAuthUrl,
    exchangeAuthCode,
    validateRefreshToken,
    buildCredentials
  }
}
