<template>
  <li class="space-y-2 px-4 py-3">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="min-w-0 space-y-1">
        <p class="break-all text-sm font-medium text-gray-900 dark:text-[#eaf0f7]">{{ attachment.filename }}</p>
        <div class="flex flex-wrap gap-x-2 gap-y-1 text-xs text-gray-600 dark:text-[#a2b1c5]">
          <code class="break-all">{{ attachment.path || '/' }}</code>
          <span class="break-all">{{ attachment.media_type || t('admin.excelDashboard.attachments.unknownType') }}</span>
          <span>{{ t('admin.excelDashboard.bodySize', { size: sizeLabel }) }}</span>
        </div>
      </div>
      <div v-if="attachment.status === 'ready'" class="flex flex-wrap gap-2" :aria-busy="loading">
        <button
          v-if="canPreview"
          type="button"
          class="btn btn-secondary btn-sm"
          :disabled="loading"
          @click="togglePreview"
        >{{ t(previewUrl ? 'admin.excelDashboard.attachments.hide' : 'admin.excelDashboard.attachments.preview') }}</button>
        <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="loadAttachment('download')">
          {{ t('admin.excelDashboard.attachments.download') }}
        </button>
      </div>
      <span v-else class="text-sm text-amber-800 dark:text-amber-200">{{ t('admin.excelDashboard.attachments.invalid') }}</span>
    </div>
    <p v-if="loading" role="status" class="text-sm text-gray-600 dark:text-[#a2b1c5]">{{ t('common.loading') }}</p>
    <p v-if="error" role="alert" class="text-sm text-red-700 dark:text-red-300">{{ t(`admin.excelDashboard.attachments.${error}`) }}</p>
    <img
      v-if="previewUrl"
      :src="previewUrl"
      :alt="attachment.filename"
      decoding="async"
      class="max-h-80 max-w-full rounded border border-gray-200 object-contain dark:border-[#2b394b]"
      @error="showPreviewError"
    >
  </li>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { saveAs } from 'file-saver'
import { getBodyAttachment, type BodyAttachment, type RequestBodyKind } from './api'

const props = defineProps<{
  requestId: string
  kind: RequestBodyKind
  attempt?: number
  attachment: BodyAttachment
}>()
const { locale, t } = useI18n()
const rasterTypes = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/bmp', 'image/x-icon', 'image/vnd.microsoft.icon'])
const canPreview = computed(() => rasterTypes.has(props.attachment.media_type.toLowerCase().trim()))
const sizeLabel = computed(() => new Intl.NumberFormat(locale.value).format(props.attachment.size))
const controller = new AbortController()
const previewUrl = ref('')
const loading = ref(false)
const error = ref<'failed' | 'previewFailed'>()

function clearPreview() {
  if (!previewUrl.value) return
  URL.revokeObjectURL(previewUrl.value)
  previewUrl.value = ''
}

function showPreviewError() {
  clearPreview()
  error.value = 'previewFailed'
}

function togglePreview() {
  if (previewUrl.value) clearPreview()
  else void loadAttachment('preview')
}

async function loadAttachment(mode: 'preview' | 'download') {
  const { attachment, requestId, kind, attempt } = props
  const { signal } = controller
  if (signal.aborted || loading.value || attachment.status !== 'ready' || (mode === 'preview' && !canPreview.value)) return
  loading.value = true
  error.value = undefined
  try {
    const { bytes, mediaType } = await getBodyAttachment(requestId, kind, attempt, attachment.id, signal)
    if (signal.aborted) return
    if (mode === 'download') {
      saveAs(new Blob([bytes], { type: 'application/octet-stream' }), attachment.filename)
    } else if (rasterTypes.has(mediaType)) {
      previewUrl.value = URL.createObjectURL(new Blob([bytes], { type: mediaType }))
    } else {
      error.value = 'previewFailed'
    }
  } catch {
    if (!signal.aborted) error.value = 'failed'
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

onBeforeUnmount(() => {
  controller.abort()
  clearPreview()
})
</script>
