<template>
  <div class="card">
    <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
      <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.imageUpscale.title') }}</h2>
      <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.settings.imageUpscale.rules') }}</p>
    </div>
    <div v-if="loading" class="p-6" role="status">{{ t('common.loading') }}</div>
    <div v-else-if="loadFailed" class="space-y-3 p-6" role="alert">
      <p>{{ t('admin.settings.imageUpscale.loadFailed') }}</p>
      <button type="button" class="btn btn-secondary" @click="loadSettings">{{ t('admin.settings.imageUpscale.retry') }}</button>
    </div>
    <fieldset v-else class="space-y-6 p-6" :disabled="saving">
      <div>
        <label for="image-upscale-url" class="input-label">{{ t('admin.settings.imageUpscale.serviceUrl') }}</label>
        <input id="image-upscale-url" v-model="form.service_url" type="url" class="input font-mono" placeholder="http://192.168.1.21:8091" data-testid="image-upscale-url" />
        <p class="mt-1 text-xs text-gray-500">{{ t('admin.settings.imageUpscale.serviceUrlHint') }}</p>
      </div>
      <div>
        <label for="image-upscale-key" class="input-label">{{ t('admin.settings.imageUpscale.apiKey') }}</label>
        <input id="image-upscale-key" v-model="form.api_key" type="password" autocomplete="new-password" class="input" data-testid="image-upscale-key" :placeholder="t(configured ? 'admin.settings.imageUpscale.keyConfigured' : 'admin.settings.imageUpscale.keyPlaceholder')" />
        <p data-testid="image-upscale-key-status" class="mt-1 text-xs text-gray-500">{{ t(configured ? 'admin.settings.imageUpscale.keyConfigured' : 'admin.settings.imageUpscale.keyNotConfigured') }}</p>
        <p class="mt-1 text-xs text-gray-500">{{ t('admin.settings.imageUpscale.keyVerificationHint') }}</p>
        <p v-if="saving" role="status" data-testid="image-upscale-saving" class="mt-1 text-sm">{{ t('admin.settings.imageUpscale.saving') }}</p>
      </div>
      <div>
        <GroupSelector v-model="form.enabled_group_ids" :groups="groups" :label="t('admin.settings.imageUpscale.groups')" />
        <p class="mt-1 text-xs text-gray-500">{{ t('admin.settings.imageUpscale.groupsHint') }}</p>
      </div>
      <div>
        <label for="image-upscale-timeout" class="input-label">{{ t('admin.settings.imageUpscale.timeout') }}</label>
        <input id="image-upscale-timeout" v-model.number="form.timeout_seconds" type="number" min="10" max="1200" step="1" class="input" data-testid="image-upscale-timeout" />
      </div>
      <div class="space-y-3">
        <p class="text-sm text-gray-500">{{ t('admin.settings.imageUpscale.healthHint') }}</p>
        <div class="flex flex-wrap gap-3">
          <button v-for="check in healthChecks" :key="check" type="button" class="btn btn-secondary" :data-testid="`image-upscale-${check}`" :disabled="checking !== null" @click="checkHealth(check)">{{ t(`admin.settings.imageUpscale.${check}`) }}</button>
        </div>
        <p v-if="checking" role="status">{{ t('common.loading') }}</p>
        <p v-if="healthError" role="alert" class="text-sm text-red-600">{{ healthError }}</p>
        <p v-if="healthResult" role="status" data-testid="image-upscale-health-result" class="text-sm" :class="healthResult.ok ? 'text-green-600' : 'text-red-600'">
          {{ t(`admin.settings.imageUpscale.${healthResult.check}`) }}:
          {{ t(healthResult.ok ? 'admin.settings.imageUpscale.healthy' : 'admin.settings.imageUpscale.unhealthy') }}
          (HTTP {{ healthResult.status_code }})
        </p>
      </div>
    </fieldset>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type { ImageUpscaleHealthCheck, ImageUpscaleHealthResult, ImageUpscaleSettings, UpdateImageUpscaleSettingsRequest } from '@/api/admin/settings'
import type { AdminGroup } from '@/types'
import GroupSelector from '@/components/common/GroupSelector.vue'
import { useAppStore } from '@/stores'
import { extractApiErrorMessage } from '@/utils/apiError'

defineProps<{ groups: AdminGroup[] }>()
const { t } = useI18n()
const appStore = useAppStore()
const form = reactive<UpdateImageUpscaleSettingsRequest>({ service_url: '', api_key: '', enabled_group_ids: [], timeout_seconds: 390 })
const configured = ref(false)
const loading = ref(true)
const loadFailed = ref(false)
const saving = ref(false)
const checking = ref<ImageUpscaleHealthCheck | null>(null)
const healthChecks: ImageUpscaleHealthCheck[] = ['healthz', 'readyz']
const healthResult = ref<ImageUpscaleHealthResult | null>(null)
const healthError = ref('')

function applySettings(settings: ImageUpscaleSettings) {
  form.service_url = settings.service_url
  form.enabled_group_ids = [...settings.enabled_group_ids]
  form.timeout_seconds = settings.timeout_seconds
  form.api_key = ''
  configured.value = settings.api_key_configured
}

async function loadSettings() {
  loading.value = true
  loadFailed.value = false
  try {
    applySettings(await adminAPI.settings.getImageUpscaleSettings())
  } catch (error) {
    loadFailed.value = true
    appStore.showError(extractApiErrorMessage(error, t('admin.settings.imageUpscale.loadFailed')))
  } finally {
    loading.value = false
  }
}

async function saveSettings() {
  if (loading.value || loadFailed.value || saving.value) return
  const url = form.service_url.trim()
  if (url) {
    try {
      const parsed = new URL(url)
      if (!['http:', 'https:'].includes(parsed.protocol) || !parsed.hostname || parsed.username || parsed.password || parsed.search || parsed.hash) throw new Error()
    } catch {
      appStore.showError(t('admin.settings.imageUpscale.invalidUrl'))
      return
    }
  }
  if (!Number.isInteger(form.timeout_seconds) || form.timeout_seconds < 10 || form.timeout_seconds > 1200) {
    appStore.showError(t('admin.settings.imageUpscale.invalidTimeout'))
    return
  }
  saving.value = true
  try {
    applySettings(await adminAPI.settings.updateImageUpscaleSettings({ ...form, service_url: url, enabled_group_ids: [...form.enabled_group_ids] }))
    healthResult.value = null
    healthError.value = ''
    appStore.showSuccess(t('admin.settings.settingsSaved'))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.settings.imageUpscale.saveFailed')))
  } finally {
    saving.value = false
  }
}

async function checkHealth(check: ImageUpscaleHealthCheck) {
  if (checking.value) return
  checking.value = check
  healthResult.value = null
  healthError.value = ''
  try {
    healthResult.value = await adminAPI.settings.checkImageUpscaleHealth(check)
  } catch (error) {
    healthError.value = extractApiErrorMessage(error, t('admin.settings.imageUpscale.healthFailed'))
  } finally {
    checking.value = null
  }
}

onMounted(loadSettings)
defineExpose({ saveSettings })
</script>
