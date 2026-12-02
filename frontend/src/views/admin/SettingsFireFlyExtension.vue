<template>
  <div class="space-y-6">
    <div v-if="loading" class="card flex items-center justify-center py-12">
      <div class="h-8 w-8 animate-spin rounded-full border-b-2 border-primary-600"></div>
    </div>

    <div v-else class="card">
      <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
        <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
          {{ t('admin.settings.firefly.title') }}
        </h2>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.firefly.description') }}
        </p>
      </div>

      <div class="space-y-6 p-6">
        <div class="grid gap-4 md:grid-cols-2">
          <div class="md:col-span-2">
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.baseUrl') }}
            </label>
            <input
              v-model="form.firefly_base_url"
              type="url"
              class="input font-mono text-sm"
              data-testid="firefly-base-url"
              placeholder="https://firefly-3p.ff.adobe.io"
            />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.firefly.baseUrlTip') }}
            </p>
          </div>

          <div>
            <label for="firefly-generate-path" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.generatePath') }}
            </label>
            <input
              id="firefly-generate-path"
              v-model="form.firefly_generate_path"
              type="url"
              class="input font-mono text-sm"
              data-testid="firefly-generate-path"
              aria-describedby="firefly-generate-path-tip"
              placeholder="https://firefly-3p.ff.adobe.io/v2/3p-images/generate-async"
            />
            <p id="firefly-generate-path-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.firefly.generatePathTip') }}
            </p>
          </div>

          <div>
            <label for="firefly-upload-image-path" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.uploadImagePath') }}
            </label>
            <input
              id="firefly-upload-image-path"
              v-model="form.firefly_upload_image_path"
              type="url"
              class="input font-mono text-sm"
              data-testid="firefly-upload-image-path"
              aria-describedby="firefly-upload-image-path-tip"
              placeholder="https://firefly-3p.ff.adobe.io/v2/storage/image"
            />
            <p id="firefly-upload-image-path-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.firefly.uploadImagePathTip') }}
            </p>
          </div>

          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.pollAttempts') }}
            </label>
            <input
              v-model.number="form.firefly_poll_attempts"
              type="number"
              min="1"
              max="120"
              step="1"
              class="input font-mono text-sm"
              data-testid="firefly-poll-attempts"
            />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.firefly.pollAttemptsTip') }}
            </p>
          </div>

          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.pollIntervalSeconds') }}
            </label>
            <input
              v-model.number="form.firefly_poll_interval_seconds"
              type="number"
              min="1"
              max="30"
              step="1"
              class="input font-mono text-sm"
              data-testid="firefly-poll-interval-seconds"
            />
          </div>

          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.deviceTTLSeconds') }}
            </label>
            <input
              v-model.number="form.firefly_device_ttl_seconds"
              type="number"
              min="10"
              max="300"
              step="1"
              class="input font-mono text-sm"
              data-testid="firefly-device-ttl-seconds"
            />
          </div>

          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.defaultModelId') }}
            </label>
            <input
              v-model="form.firefly_default_model_id"
              type="text"
              class="input font-mono text-sm"
              data-testid="firefly-default-model-id"
              placeholder="gpt-image-2"
            />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.firefly.defaultModelIdTip') }}
            </p>
          </div>

          <div
            class="md:col-span-2 rounded-xl border border-gray-100 bg-gray-50/70 p-4 dark:border-dark-700 dark:bg-dark-800/50"
            data-testid="firefly-request-auth-section"
          >
            <div class="mb-4">
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
                {{ t('admin.settings.firefly.requestIdentityTitle') }}
              </h3>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.firefly.requestIdentityDescription') }}
              </p>
              <p class="mt-3 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-800/60 dark:bg-amber-900/20 dark:text-amber-200">
                {{ t('admin.settings.firefly.requestIdentitySecurityTip') }}
              </p>
            </div>

            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label for="firefly-client-id" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.clientId') }}
                </label>
                <input
                  id="firefly-client-id"
                  v-model="form.firefly_client_id"
                  type="text"
                  class="input font-mono text-sm"
                  data-testid="firefly-client-id"
                  aria-describedby="firefly-client-id-tip"
                  placeholder="clio-playground-web"
                />
                <p id="firefly-client-id-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.clientIdTip') }}
                </p>
              </div>

              <div>
                <label
                  for="firefly-ims-token-url"
                  class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300"
                >
                  {{ t('admin.settings.firefly.imsTokenUrl') }}
                </label>
                <input
                  id="firefly-ims-token-url"
                  v-model="form.firefly_ims_token_url"
                  type="url"
                  class="input font-mono text-sm"
                  data-testid="firefly-ims-token-url"
                  aria-describedby="firefly-ims-token-url-tip"
                  placeholder="https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7"
                />
                <p id="firefly-ims-token-url-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.imsTokenUrlTip') }}
                </p>
              </div>

              <div>
                <label for="firefly-origin" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.origin') }}
                </label>
                <input
                  id="firefly-origin"
                  v-model="form.firefly_origin"
                  type="url"
                  class="input font-mono text-sm"
                  data-testid="firefly-origin"
                  aria-describedby="firefly-origin-tip"
                  placeholder="https://firefly.adobe.com"
                />
                <p id="firefly-origin-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.originTip') }}
                </p>
              </div>

              <div>
                <label for="firefly-referer" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.referer') }}
                </label>
                <input
                  id="firefly-referer"
                  v-model="form.firefly_referer"
                  type="url"
                  class="input font-mono text-sm"
                  data-testid="firefly-referer"
                  aria-describedby="firefly-referer-tip"
                  placeholder="https://firefly.adobe.com/"
                />
                <p id="firefly-referer-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.refererTip') }}
                </p>
              </div>

              <div>
                <label for="firefly-feature-auth-profile-url" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.featureAuthProfileUrl') }}
                </label>
                <input
                  id="firefly-feature-auth-profile-url"
                  v-model="form.firefly_feature_auth_profile_url"
                  type="url"
                  class="input font-mono text-sm"
                  data-testid="firefly-feature-auth-profile-url"
                  aria-describedby="firefly-feature-auth-profile-url-tip"
                  placeholder="https://bks.adobe.io/v1/feature-auth-profile?include-feature-cost=true&amp;include-effective-quota-balance=true"
                />
                <p id="firefly-feature-auth-profile-url-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.featureAuthProfileUrlTip') }}
                </p>
              </div>

              <div>
                <label for="firefly-ims-validate-token-url" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.imsValidateTokenUrl') }}
                </label>
                <input
                  id="firefly-ims-validate-token-url"
                  v-model="form.firefly_ims_validate_token_url"
                  type="url"
                  class="input font-mono text-sm"
                  data-testid="firefly-ims-validate-token-url"
                  aria-describedby="firefly-ims-validate-token-url-tip"
                  placeholder="https://ims-na1.adobelogin.com/ims/validate_token/v1?jslVersion=v2-v0.54.0-3-g58cfcb7"
                />
                <p id="firefly-ims-validate-token-url-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.imsValidateTokenUrlTip') }}
                </p>
              </div>

              <div class="md:col-span-2">
                <label for="firefly-user-agent" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.userAgent') }}
                </label>
                <textarea
                  id="firefly-user-agent"
                  v-model="form.firefly_user_agent"
                  rows="2"
                  class="input min-h-20 resize-y font-mono text-sm"
                  data-testid="firefly-user-agent"
                  aria-describedby="firefly-user-agent-tip"
                  placeholder="Mozilla/5.0 (...) Chrome/... Safari/537.36"
                ></textarea>
                <p id="firefly-user-agent-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.userAgentTip') }}
                </p>
              </div>

              <div class="md:col-span-2">
                <label for="firefly-token-scope" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.tokenScope') }}
                </label>
                <textarea
                  id="firefly-token-scope"
                  v-model="form.firefly_token_scope"
                  rows="3"
                  class="input min-h-24 resize-y font-mono text-sm"
                  data-testid="firefly-token-scope"
                  aria-describedby="firefly-token-scope-tip"
                  placeholder="AdobeID,firefly_api,openid,..."
                ></textarea>
                <p id="firefly-token-scope-tip" class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.tokenScopeTip') }}
                </p>
              </div>
            </div>
          </div>

          <div class="md:col-span-2 rounded-xl border border-gray-100 bg-gray-50/70 p-4 dark:border-dark-700 dark:bg-dark-800/50">
            <div class="mb-4 flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
              <div>
                <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
                  {{ t('admin.settings.firefly.sessionPoolTitle') }}
                </h3>
                <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.sessionPoolDescription') }}
                </p>
              </div>
              <label class="inline-flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
                <input
                  v-model="form.firefly_session_warm_pool_enabled"
                  type="checkbox"
                  class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
                  data-testid="firefly-session-warm-pool-enabled"
                />
                <span>{{ t('admin.settings.firefly.sessionWarmPoolEnabled') }}</span>
              </label>
            </div>

            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionPoolMode') }}
                </label>
                <select
                  v-model="form.firefly_session_pool_mode"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-pool-mode"
                >
                  <option value="account">{{ t('admin.settings.firefly.sessionPoolModeAccount') }}</option>
                  <option value="global_proxy">{{ t('admin.settings.firefly.sessionPoolModeGlobalProxy') }}</option>
                </select>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.sessionPoolModeTip') }}
                </p>
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionWarmPoolTargetReady') }}
                </label>
                <input
                  v-model.number="form.firefly_session_warm_pool_target_ready"
                  type="number"
                  min="0"
                  max="1000"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-warm-pool-target-ready"
                />
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionWarmPoolLowWatermark') }}
                </label>
                <input
                  v-model.number="form.firefly_session_warm_pool_low_watermark"
                  type="number"
                  min="0"
                  max="1000"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-warm-pool-low-watermark"
                />
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionWarmPoolPerProxyTarget') }}
                </label>
                <input
                  v-model.number="form.firefly_session_warm_pool_per_proxy_target"
                  type="number"
                  min="1"
                  max="20"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-warm-pool-per-proxy-target"
                />
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionWarmPoolRefillBatchSize') }}
                </label>
                <input
                  v-model.number="form.firefly_session_warm_pool_refill_batch_size"
                  type="number"
                  min="1"
                  max="64"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-warm-pool-refill-batch-size"
                />
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionWarmPoolRefillIntervalSeconds') }}
                </label>
                <input
                  v-model.number="form.firefly_session_warm_pool_refill_interval_seconds"
                  type="number"
                  min="1"
                  max="60"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-warm-pool-refill-interval-seconds"
                />
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.sessionWarmPoolProxyCooldownSeconds') }}
                </label>
                <input
                  v-model.number="form.firefly_session_warm_pool_proxy_cooldown_seconds"
                  type="number"
                  min="1"
                  max="600"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-session-warm-pool-proxy-cooldown-seconds"
                />
              </div>
            </div>
          </div>

          <div class="md:col-span-2 rounded-xl border border-gray-100 bg-gray-50/70 p-4 dark:border-dark-700 dark:bg-dark-800/50">
            <div class="mb-4">
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
                {{ t('admin.settings.firefly.retrySettingsTitle') }}
              </h3>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.firefly.retrySettingsDescription') }}
              </p>
            </div>

            <div class="grid gap-4 md:grid-cols-3">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.session429Switches') }}
                </label>
                <input
                  v-model.number="form.firefly_429_session_switches"
                  type="number"
                  min="0"
                  max="10"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-429-session-switches"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.session429SwitchesTip') }}
                </p>
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.referenceDownloadRetries') }}
                </label>
                <input
                  v-model.number="form.firefly_reference_download_retries"
                  type="number"
                  min="1"
                  max="10"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-reference-download-retries"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.referenceDownloadRetriesTip') }}
                </p>
              </div>

              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.firefly.resultDownloadRetries') }}
                </label>
                <input
                  v-model.number="form.firefly_result_download_retries"
                  type="number"
                  min="1"
                  max="10"
                  step="1"
                  class="input font-mono text-sm"
                  data-testid="firefly-result-download-retries"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.firefly.resultDownloadRetriesTip') }}
                </p>
              </div>
            </div>
          </div>

          <div class="md:col-span-2">
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.firefly.modelMappings') }}
            </label>
            <FireFlyModelMappingsEditor v-model="form.firefly_model_mappings" />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.firefly.modelMappingsTip') }}
            </p>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import {
  InvalidFireFlySettingsResponseError,
  normalizeFireFlySettingsResponse,
  type FireFlyModelMapping,
  type FireFlySettings,
} from '@/api/admin/settings'
import { extractApiErrorMessage } from '@/utils/apiError'
import { useAppStore } from '@/stores'
import FireFlyModelMappingsEditor from './components/FireFlyModelMappingsEditor.vue'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const saving = ref(false)
const loadFailed = ref(false)
const invalidResponse = ref(false)
const invalidFireFlySettingsResponseMessage = 'admin.settings.firefly.invalidResponse'

const defaultFireFlyModelMappings: FireFlyModelMapping[] = [
  { model_id: 'gpt-image-2', upstream_model_id: 'gpt-image', upstream_model_version: '2' },
  { model_id: 'gpt-image-1.5', upstream_model_id: 'gpt-image', upstream_model_version: '1.5' },
  { model_id: 'gpt-image-1', upstream_model_id: 'gpt-image', upstream_model_version: '1' },
  { model_id: 'imagen-4', upstream_model_id: 'imagen', upstream_model_version: '4.0-generate-preview' },
  { model_id: 'imagen-3', upstream_model_id: 'imagen', upstream_model_version: '3.0-generate-002' },
  { model_id: 'gemini-flash-3', upstream_model_id: 'gemini-flash', upstream_model_version: 'nano-banana-3' },
  { model_id: 'gemini-flash-1', upstream_model_id: 'gemini-flash', upstream_model_version: 'nano-banana' },
  { model_id: 'flux-pro', upstream_model_id: 'fluxPro', upstream_model_version: '1.1' },
  { model_id: 'flux-ultra', upstream_model_id: 'fluxUltra', upstream_model_version: '1.1' },
  { model_id: 'flux-pro-2', upstream_model_id: 'flux', upstream_model_version: 'fluxPro-2' },
  { model_id: 'flux-kontext-pro', upstream_model_id: 'flux', upstream_model_version: 'fluxKontextPro' },
  { model_id: 'flux-kontext-max', upstream_model_id: 'flux', upstream_model_version: 'fluxKontextMax' },
  { model_id: 'runway', upstream_model_id: 'runway-gen4-image', upstream_model_version: '' },
]

const form = reactive<FireFlySettings>({
  firefly_base_url: '',
  firefly_ims_token_url: '',
  firefly_generate_path: '',
  firefly_upload_image_path: '',
  firefly_client_id: '',
  firefly_origin: '',
  firefly_referer: '',
  firefly_user_agent: '',
  firefly_token_scope: '',
  firefly_feature_auth_profile_url: '',
  firefly_ims_validate_token_url: '',
  firefly_poll_attempts: 0,
  firefly_poll_interval_seconds: 0,
  firefly_device_ttl_seconds: 0,
  firefly_default_model_id: '',
  firefly_session_pool_mode: '',
  firefly_session_warm_pool_enabled: false,
  firefly_session_warm_pool_target_ready: 0,
  firefly_session_warm_pool_low_watermark: 0,
  firefly_session_warm_pool_per_proxy_target: 0,
  firefly_session_warm_pool_refill_batch_size: 0,
  firefly_session_warm_pool_refill_interval_seconds: 0,
  firefly_session_warm_pool_proxy_cooldown_seconds: 0,
  firefly_429_session_switches: 0,
  firefly_reference_download_retries: 5,
  firefly_result_download_retries: 5,
  firefly_model_mappings: defaultFireFlyModelMappings.map((mapping) => ({ ...mapping })),
})

function normalizeModelMappings(values: FireFlyModelMapping[]): FireFlyModelMapping[] {
  const seen = new Set<string>()
  const result: FireFlyModelMapping[] = []
  for (const value of values) {
    const modelID = value.model_id.trim()
    const upstreamModelID = value.upstream_model_id.trim()
    if (!modelID || !upstreamModelID || seen.has(modelID)) {
      continue
    }
    seen.add(modelID)
    result.push({
      model_id: modelID,
      upstream_model_id: upstreamModelID,
      upstream_model_version: value.upstream_model_version.trim(),
    })
  }
  return result
}

function ensureEditableModelMappings(values: FireFlyModelMapping[]): FireFlyModelMapping[] {
  const normalized = normalizeModelMappings(values)
  return normalized.length > 0 ? normalized : [{ model_id: '', upstream_model_id: '', upstream_model_version: '' }]
}

async function loadFireFlySettings() {
  loading.value = true
  loadFailed.value = false
  invalidResponse.value = false
  try {
    const settings = normalizeFireFlySettingsResponse(
      await adminAPI.settings.getFireFlySettings(),
    )
    Object.assign(form, {
      ...settings,
      firefly_model_mappings: ensureEditableModelMappings(settings.firefly_model_mappings),
    })
  } catch (error: unknown) {
    if (error instanceof InvalidFireFlySettingsResponseError) {
      invalidResponse.value = true
      appStore.showError(t(invalidFireFlySettingsResponseMessage))
    } else {
      loadFailed.value = true
      appStore.showError(
        extractApiErrorMessage(error, t('admin.settings.firefly.loadFailed')),
      )
    }
  } finally {
    loading.value = false
  }
}

async function saveFireFlySettings() {
  if (loading.value) {
    appStore.showError(t('admin.settings.firefly.loadingSaveBlocked'))
    return
  }
  if (invalidResponse.value) {
    appStore.showError(t(invalidFireFlySettingsResponseMessage))
    return
  }
  if (loadFailed.value) {
    appStore.showError(t('admin.settings.firefly.loadFailed'))
    return
  }
  saving.value = true
  try {
    const updated = await adminAPI.settings.updateFireFlySettings({
      firefly_base_url: form.firefly_base_url,
      firefly_ims_token_url: form.firefly_ims_token_url,
      firefly_generate_path: form.firefly_generate_path,
      firefly_upload_image_path: form.firefly_upload_image_path,
      firefly_client_id: form.firefly_client_id,
      firefly_origin: form.firefly_origin,
      firefly_referer: form.firefly_referer,
      firefly_user_agent: form.firefly_user_agent,
      firefly_token_scope: form.firefly_token_scope,
      firefly_feature_auth_profile_url: form.firefly_feature_auth_profile_url,
      firefly_ims_validate_token_url: form.firefly_ims_validate_token_url,
      firefly_poll_attempts: form.firefly_poll_attempts,
      firefly_poll_interval_seconds: form.firefly_poll_interval_seconds,
      firefly_device_ttl_seconds: form.firefly_device_ttl_seconds,
      firefly_default_model_id: form.firefly_default_model_id,
      firefly_session_pool_mode: form.firefly_session_pool_mode,
      firefly_session_warm_pool_enabled: form.firefly_session_warm_pool_enabled,
      firefly_session_warm_pool_target_ready: form.firefly_session_warm_pool_target_ready,
      firefly_session_warm_pool_low_watermark: form.firefly_session_warm_pool_low_watermark,
      firefly_session_warm_pool_per_proxy_target: form.firefly_session_warm_pool_per_proxy_target,
      firefly_session_warm_pool_refill_batch_size: form.firefly_session_warm_pool_refill_batch_size,
      firefly_session_warm_pool_refill_interval_seconds: form.firefly_session_warm_pool_refill_interval_seconds,
      firefly_session_warm_pool_proxy_cooldown_seconds: form.firefly_session_warm_pool_proxy_cooldown_seconds,
      firefly_429_session_switches: form.firefly_429_session_switches,
      firefly_reference_download_retries: form.firefly_reference_download_retries,
      firefly_result_download_retries: form.firefly_result_download_retries,
      firefly_model_mappings: normalizeModelMappings(form.firefly_model_mappings),
    })
    Object.assign(form, {
      ...updated,
      firefly_model_mappings: ensureEditableModelMappings(updated.firefly_model_mappings || []),
    })
    appStore.showSuccess(t('admin.settings.firefly.saved'))
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.firefly.saveFailed')),
    )
  } finally {
    saving.value = false
  }
}

defineExpose({
  saveFireFlySettings,
})

onMounted(() => {
  loadFireFlySettings()
})
</script>
