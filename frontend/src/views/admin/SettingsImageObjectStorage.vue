<template>
      <div class="card">
        <div class="flex items-center justify-between gap-4 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
        <div>
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiChatImageObjectStorage.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiChatImageObjectStorage.description') }}
          </p>
        </div>
        <button
          type="button"
          class="btn btn-secondary btn-sm"
          :disabled="testingOpenAIChatImageObjectStorage"
          data-testid="openai-chat-image-object-storage-test-connection"
          @click="testOpenAIChatImageObjectStorageConnection"
        >
          {{
            testingOpenAIChatImageObjectStorage
              ? t('admin.settings.openaiChatImageObjectStorage.testing')
              : t('admin.settings.openaiChatImageObjectStorage.testConnection')
          }}
        </button>
      </div>
      <div class="space-y-6 p-6">
        <div class="flex items-center justify-between rounded-lg border border-gray-100 px-4 py-3 dark:border-dark-700">
          <div>
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.enabled') }}
            </label>
            <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiChatImageObjectStorage.enabledHint') }}
            </p>
          </div>
          <Toggle
            v-model="settings.enabled"
            data-testid="openai-chat-image-object-storage-enabled"
          />
        </div>

        <div
          data-testid="openai-chat-image-object-storage-main-grid"
          class="grid grid-cols-1 gap-6 md:grid-cols-2"
        >
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.endpoint') }}
            </label>
            <input
              v-model="settings.endpoint"
              data-testid="openai-chat-image-object-storage-endpoint"
              type="text"
              class="input font-mono text-sm"
              :placeholder="t('admin.settings.openaiChatImageObjectStorage.endpointPlaceholder')"
            />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiChatImageObjectStorage.endpointHint') }}
            </p>
          </div>
          <div data-testid="openai-chat-image-object-storage-public-base-url-row">
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.publicBaseUrl') }}
            </label>
            <input
              v-model="settings.public_base_url"
              data-testid="openai-chat-image-object-storage-public-base-url"
              type="url"
              class="input font-mono text-sm"
              :placeholder="t('admin.settings.openaiChatImageObjectStorage.publicBaseUrlPlaceholder')"
            />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiChatImageObjectStorage.publicBaseUrlHint') }}
            </p>
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.region') }}
            </label>
            <input
              v-model="settings.region"
              data-testid="openai-chat-image-object-storage-region"
              type="text"
              class="input font-mono text-sm"
              :placeholder="t('admin.settings.openaiChatImageObjectStorage.regionPlaceholder')"
            />
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.bucket') }}
            </label>
            <input
              v-model="settings.bucket"
              data-testid="openai-chat-image-object-storage-bucket"
              type="text"
              class="input font-mono text-sm"
              :placeholder="t('admin.settings.openaiChatImageObjectStorage.bucketPlaceholder')"
            />
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.accessKeyId') }}
            </label>
            <input
              v-model="settings.access_key_id"
              data-testid="openai-chat-image-object-storage-access-key-id"
              type="text"
              class="input font-mono text-sm"
              :placeholder="t('admin.settings.openaiChatImageObjectStorage.accessKeyIdPlaceholder')"
            />
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.secretAccessKey') }}
            </label>
            <input
              v-model="settings.secret_access_key"
              data-testid="openai-chat-image-object-storage-secret-access-key"
              type="password"
              class="input font-mono text-sm"
              :placeholder="
                settings.secret_access_key_configured
                  ? t(
                      'admin.settings.openaiChatImageObjectStorage.secretConfiguredPlaceholder',
                    )
                  : t(
                      'admin.settings.openaiChatImageObjectStorage.secretAccessKeyPlaceholder',
                    )
              "
            />
            <p
              v-if="settings.secret_access_key_configured"
              class="mt-1.5 text-xs text-gray-500 dark:text-gray-400"
            >
              {{
                t(
                  'admin.settings.openaiChatImageObjectStorage.secretConfiguredHint',
                )
              }}
            </p>
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.prefix') }}
            </label>
            <input
              v-model="settings.prefix"
              data-testid="openai-chat-image-object-storage-prefix"
              type="text"
              class="input font-mono text-sm"
              :placeholder="t('admin.settings.openaiChatImageObjectStorage.prefixPlaceholder')"
            />
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.urlStrategy') }}
            </label>
            <Select
              v-model="settings.url_strategy"
              :options="openAIChatImageObjectStorageURLStrategyOptions"
              data-testid="openai-chat-image-object-storage-url-strategy"
              class="w-full"
            />
          </div>
          <div v-if="usesPresignedURLStrategy">
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.presignTtlSeconds') }}
            </label>
            <input
              v-model.number="settings.presign_ttl_seconds"
              data-testid="openai-chat-image-object-storage-presign-ttl-seconds"
              type="number"
              min="1"
              class="input"
            />
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.uploadTimeoutSeconds') }}
            </label>
            <input
              v-model.number="settings.upload_timeout_seconds"
              data-testid="openai-chat-image-object-storage-upload-timeout-seconds"
              type="number"
              min="1"
              class="input"
            />
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.maxBytes') }}
            </label>
            <input
              v-model.number="settings.max_bytes"
              data-testid="openai-chat-image-object-storage-max-bytes"
              type="number"
              min="1"
              class="input"
            />
          </div>
          <div data-testid="openai-chat-image-object-storage-proxy-row">
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiChatImageObjectStorage.proxy') }}
            </label>
            <ProxySelector
              v-model="settings.proxy_id"
              :proxies="proxies"
              data-testid="openai-chat-image-object-storage-proxy"
            />
          </div>
        </div>

        <div class="grid grid-cols-1 gap-4 lg:grid-cols-3">
          <div class="flex items-center justify-between rounded-lg border border-gray-100 px-4 py-3 dark:border-dark-700">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiChatImageObjectStorage.forcePathStyle') }}
              </label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiChatImageObjectStorage.forcePathStyleHint') }}
              </p>
            </div>
            <Toggle
              v-model="settings.force_path_style"
              data-testid="openai-chat-image-object-storage-force-path-style"
            />
          </div>
          <div class="flex items-center justify-between rounded-lg border border-gray-100 px-4 py-3 dark:border-dark-700">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiChatImageObjectStorage.mirrorRemoteUrl') }}
              </label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiChatImageObjectStorage.mirrorRemoteUrlHint') }}
              </p>
            </div>
            <Toggle
              v-model="settings.mirror_remote_url"
              data-testid="openai-chat-image-object-storage-mirror-remote-url"
            />
          </div>
          <div class="flex items-center justify-between rounded-lg border border-gray-100 px-4 py-3 dark:border-dark-700">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiChatImageObjectStorage.fallbackToDataUrl') }}
              </label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiChatImageObjectStorage.fallbackToDataUrlHint') }}
              </p>
            </div>
            <Toggle
              v-model="settings.fallback_to_data_url"
              data-testid="openai-chat-image-object-storage-fallback-to-data-url"
            />
          </div>
        </div>
      </div>
    </div>
</template>

<script setup lang="ts">
import { computed, ref, toRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type { OpenAIChatImageObjectStorageSettings } from '@/api/admin/settings'
import type { Proxy } from '@/types'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { useAppStore } from '@/stores'

const props = defineProps<{ settings: OpenAIChatImageObjectStorageSettings; proxies: Proxy[] }>()
const settings = toRef(props, 'settings')
const { t } = useI18n()
const appStore = useAppStore()
const testingOpenAIChatImageObjectStorage = ref(false)

const openAIChatImageObjectStorageURLStrategyOptions = computed(() => [
  {
    value: 'public_url',
    label: t('admin.settings.openaiChatImageObjectStorage.urlStrategyPublic'),
  },
  {
    value: 'presigned_url',
    label: t('admin.settings.openaiChatImageObjectStorage.urlStrategyPresigned'),
  },
])

const usesPresignedURLStrategy = computed(
  () => settings.value.url_strategy === 'presigned_url',
)

function normalizeProxyIDForPayload(proxyID: number | null | undefined): number {
  const value = Number(proxyID)
  return Number.isInteger(value) && value > 0 ? value : 0
}

function buildOpenAIChatImageObjectStorageTestPayload() {
  const config = settings.value
  return {
    ...config,
    proxy_id: normalizeProxyIDForPayload(config.proxy_id),
  }
}

async function testOpenAIChatImageObjectStorageConnection() {
  testingOpenAIChatImageObjectStorage.value = true
  try {
    const result = await adminAPI.settings.testOpenAIChatImageObjectStorage(
      buildOpenAIChatImageObjectStorageTestPayload(),
    )
    if (result.ok) {
      appStore.showSuccess(
        t('admin.settings.openaiChatImageObjectStorage.testSucceeded'),
      )
      return
    }
    appStore.showError(
      result.message || t('admin.settings.openaiChatImageObjectStorage.testFailed'),
    )
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(
        error,
        t('admin.settings.openaiChatImageObjectStorage.testFailed'),
      ),
    )
  } finally {
    testingOpenAIChatImageObjectStorage.value = false
  }
}
</script>
