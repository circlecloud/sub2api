<template>
  <div :class="panelClass" data-testid="kiro-token-import-panel">
    <div class="mb-3">
      <h4 class="font-semibold text-[#ffffff]">
        {{ t('admin.accounts.oauth.kiro.importTitle') }}
      </h4>
      <p class="mt-1 text-sm text-[#c1bec6]">
        {{ t('admin.accounts.oauth.kiro.importDesc') }}
      </p>
    </div>

    <div class="mb-3 grid gap-3 sm:grid-cols-2">
      <label class="block">
        <span class="input-label">{{ t('admin.accounts.oauth.kiro.importMode') }}</span>
        <select v-model="importMode" class="input w-full text-sm" data-testid="kiro-token-import-mode">
          <option value="token_json">{{ t('admin.accounts.oauth.kiro.tokenJSON') }}</option>
          <option value="refresh_token">{{ t('admin.accounts.oauth.kiro.refreshTokenCompact') }}</option>
        </select>
      </label>
      <label v-if="importMode === 'refresh_token'" class="block">
        <span class="input-label">{{ t('admin.accounts.oauth.kiro.authMethod') }}</span>
        <select v-model="authMethod" class="input w-full text-sm" data-testid="kiro-token-refresh-auth-method">
          <option value="social">{{ t('admin.accounts.oauth.kiro.social') }}</option>
          <option value="idc">{{ t('admin.accounts.oauth.kiro.idcBuilderID') }}</option>
        </select>
      </label>
    </div>

    <textarea
      v-if="importMode === 'token_json'"
      v-model="tokenJSON"
      rows="6"
      class="input w-full resize-y font-mono text-sm"
      :placeholder="t('admin.accounts.oauth.kiro.tokenJSONPlaceholder')"
      data-testid="kiro-token-json-input"
    ></textarea>

    <div v-else class="space-y-3">
      <textarea
        v-model="refreshTokenValue"
        rows="4"
        class="input w-full resize-y font-mono text-sm"
        placeholder="RefreshToken"
        data-testid="kiro-refresh-token-input"
      ></textarea>
      <div class="grid gap-3 sm:grid-cols-2">
        <label class="block">
          <span class="input-label">{{ t('admin.accounts.oauth.kiro.region') }}</span>
          <input
            v-model="region"
            type="text"
            class="input font-mono text-sm"
            :placeholder="t('admin.accounts.oauth.kiro.regionPlaceholder')"
            data-testid="kiro-refresh-region-input"
          />
          <span class="input-hint">{{ t('admin.accounts.oauth.kiro.regionHint') }}</span>
        </label>
        <label class="block">
          <span class="input-label">{{ t('admin.accounts.oauth.kiro.apiRegion') }}</span>
          <input v-model="apiRegion" type="text" class="input font-mono text-sm" placeholder="api_region" data-testid="kiro-refresh-api-region-input" />
          <span class="input-hint">{{ t('admin.accounts.oauth.kiro.apiRegionHint') }}</span>
        </label>
        <label class="block">
          <span class="input-label">{{ t('admin.accounts.oauth.kiro.authRegion') }}</span>
          <input v-model="authRegion" type="text" class="input font-mono text-sm" placeholder="auth_region" data-testid="kiro-refresh-auth-region-input" />
          <span class="input-hint">{{ t('admin.accounts.oauth.kiro.authRegionHint') }}</span>
        </label>
        <label class="block">
          <span class="input-label">{{ t('admin.accounts.kiro.profileArn') }}</span>
          <input v-model="profileArn" type="text" class="input font-mono text-sm" placeholder="profile_arn" data-testid="kiro-refresh-profile-arn-input" />
          <span class="input-hint">{{ t('admin.accounts.oauth.kiro.profileArnHint') }}</span>
        </label>
      </div>
      <div v-if="authMethod === 'idc'" class="grid gap-3 sm:grid-cols-2">
        <input v-model="clientId" type="text" class="input font-mono text-sm" placeholder="client_id" data-testid="kiro-refresh-client-id-input" />
        <input v-model="clientSecret" type="password" class="input font-mono text-sm" placeholder="client_secret" data-testid="kiro-refresh-client-secret-input" />
      </div>
    </div>

    <div
      v-if="error"
      class="mt-3 rounded-lg border border-red-200 bg-red-50 p-3 dark:border-red-700 dark:bg-red-900/30"
    >
      <p class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    </div>

    <button
      type="button"
      class="btn mt-3 w-full border-[#b07fff] bg-[#b07fff] text-white hover:bg-[#9f63ff] focus:ring-[#9f63ff]"
      :disabled="buttonDisabled"
      data-testid="kiro-token-import-submit"
      @click="handleImport"
    >
      <svg v-if="importing || loading" class="-ml-1 mr-2 h-4 w-4 animate-spin" fill="none" viewBox="0 0 24 24">
        <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
        <path
          class="opacity-75"
          fill="currentColor"
          d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
        />
      </svg>
      {{ importing || loading ? t('admin.accounts.oauth.kiro.importing') : t('admin.accounts.oauth.kiro.importButton') }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useKiroOAuth } from '@/composables/useKiroOAuth'

const props = withDefaults(defineProps<{
  credentials: Record<string, unknown>
  proxyId?: number | null
  embedded?: boolean
}>(), {
  embedded: false
})

const emit = defineEmits<{
  'update:credentials': [value: Record<string, unknown>]
  imported: [value: Record<string, unknown>]
}>()

const { t } = useI18n()
const { importing, loading, error, importTokenJSON, refreshToken } = useKiroOAuth()
const panelClass = computed(() => props.embedded
  ? 'space-y-3'
  : 'rounded-lg border border-[#b07fff] bg-[#211d25] p-4 text-[#ffffff] shadow-[0_0_0_1px_rgba(176,127,255,0.15)]'
)
const tokenJSON = ref('')
const importMode = ref<'token_json' | 'refresh_token'>('token_json')
const authMethod = ref('social')
const refreshTokenValue = ref('')
const region = ref(typeof props.credentials.region === 'string' ? props.credentials.region : 'us-east-1')
const authRegion = ref(typeof props.credentials.auth_region === 'string' ? props.credentials.auth_region : '')
const apiRegion = ref(typeof props.credentials.api_region === 'string' ? props.credentials.api_region : '')
const profileArn = ref(typeof props.credentials.profile_arn === 'string' ? props.credentials.profile_arn : '')
const clientId = ref(typeof props.credentials.client_id === 'string' ? props.credentials.client_id : '')
const clientSecret = ref(typeof props.credentials.client_secret === 'string' ? props.credentials.client_secret : '')

watch([tokenJSON, refreshTokenValue, importMode, authMethod], () => {
  if (error.value) error.value = ''
})

const buttonDisabled = computed(() => {
  if (importing.value || loading.value) return true
  if (importMode.value === 'token_json') return !tokenJSON.value.trim()
  if (!refreshTokenValue.value.trim()) return true
  if (authMethod.value === 'idc') return !clientId.value.trim() || !clientSecret.value.trim()
  return false
})

const looksLikeJSONPayload = (value: string): boolean => {
  const trimmed = value.trim()
  return trimmed.startsWith('{') || trimmed.startsWith('[')
}

const looksLikeCompactSocialAccountLine = (value: string): boolean => {
  const parts = value.trim().split('----')
  return parts.length === 4 && parts.every(part => part.trim().length > 0)
}

const mergeAndEmit = (nextCredentials: Record<string, unknown>) => {
  const credentials = { ...props.credentials, ...nextCredentials }
  emit('update:credentials', credentials)
  emit('imported', credentials)
}

const appendRefreshMetadata = (target: Record<string, unknown>) => {
  if (region.value.trim()) target.region = region.value.trim()
  if (authRegion.value.trim()) target.auth_region = authRegion.value.trim()
  if (apiRegion.value.trim()) target.api_region = apiRegion.value.trim()
  if (profileArn.value.trim()) target.profile_arn = profileArn.value.trim()
}

const importSocialCredentials = async (rawValue: string) => {
  const trimmed = rawValue.trim()
  if (looksLikeJSONPayload(trimmed) || looksLikeCompactSocialAccountLine(trimmed)) {
    const result = await importTokenJSON(trimmed)
    if (!result) return
    mergeAndEmit(result.credentials)
    return
  }

  const payload: Record<string, unknown> = {
    auth_method: 'social',
    refresh_token: trimmed
  }
  appendRefreshMetadata(payload)
  if (props.proxyId && props.proxyId > 0) payload.proxy_id = props.proxyId

  const result = await refreshToken(payload)
  if (!result) return
  mergeAndEmit(result.credentials)
}

const handleImport = async () => {
  if (importMode.value === 'token_json') {
    const result = await importTokenJSON(tokenJSON.value)
    if (!result) return
    mergeAndEmit(result.credentials)
    return
  }

  const trimmedRefreshToken = refreshTokenValue.value.trim()
  if (authMethod.value === 'social') {
    await importSocialCredentials(trimmedRefreshToken)
    return
  }

  const payload: Record<string, unknown> = {
    credentials: props.credentials,
    auth_method: authMethod.value,
    refresh_token: trimmedRefreshToken
  }
  appendRefreshMetadata(payload)
  if (props.proxyId && props.proxyId > 0) payload.proxy_id = props.proxyId
  payload.client_id = clientId.value.trim()
  payload.client_secret = clientSecret.value.trim()

  const result = await refreshToken(payload)
  if (!result) return
  mergeAndEmit(result.credentials)
}
</script>
