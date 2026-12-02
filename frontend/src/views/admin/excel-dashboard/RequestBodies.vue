<template>
  <section class="w-full min-w-0 max-w-full space-y-3" :aria-label="t('admin.excelDashboard.bodyLabel')">
    <div v-if="attempts.length" class="flex flex-wrap items-center gap-2">
      <label :for="attemptSelectId" class="text-sm font-medium text-gray-700 dark:text-gray-200">
        {{ t('admin.excelDashboard.attemptLabel') }}
      </label>
      <select :id="attemptSelectId" v-model.number="attemptNumber" class="input w-auto max-w-full">
        <option v-for="item in attempts" :key="item.number" :value="item.number">
          {{ formatUpstreamRequestLabel(item.number, item.kind, t) }}
        </option>
      </select>
    </div>

    <div role="group" :aria-label="t('admin.excelDashboard.bodyLabel')" class="inline-flex max-w-full flex-wrap gap-1 rounded-lg border border-gray-200 bg-white p-1 dark:border-[#2b394b] dark:bg-[#111c2a]">
      <button
        v-for="item in kinds"
        :key="item"
        type="button"
        :aria-pressed="kind === item"
        class="rounded px-3 py-2 text-sm font-medium transition-colors"
        :class="kind === item
          ? 'bg-gray-100 text-gray-900 dark:bg-[#2a4053] dark:text-[#eaf0f7]'
          : 'text-gray-600 hover:text-gray-900 dark:text-[#a2b1c5] dark:hover:text-white'"
        @click="kind = item"
      >
        {{ t(`admin.excelDashboard.bodies.${item}`) }}
      </button>
    </div>

    <div class="w-full min-w-0 max-w-full overflow-hidden rounded-xl border border-gray-200 bg-white dark:border-[#2b394b] dark:bg-[#172334]">
      <div v-if="isUpstream && attempt" class="space-y-1 border-b border-gray-200 px-4 py-3 text-sm dark:border-[#2b394b]">
        <p class="flex flex-wrap items-center gap-2 break-all font-mono text-xs text-gray-700 dark:text-[#c7d2e0]">
          <span class="rounded bg-emerald-50 px-2 py-0.5 font-semibold text-emerald-700 dark:bg-[#193a32] dark:text-[#90e0c8]">{{ attempt.method }}</span>
          <span class="min-w-0 flex-1">{{ attempt.url }}</span><span v-if="attempt.status">{{ attempt.status }}</span>
        </p>
        <p v-if="attempt.error" class="whitespace-pre-wrap break-words text-red-700 dark:text-red-300">{{ t('admin.excelDashboard.upstreamError') }} · {{ attempt.error }}</p>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-gray-200 px-4 py-3 text-sm dark:border-[#2b394b]">
        <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-gray-600 dark:text-gray-400">
          <span
            class="rounded-full px-2.5 py-1 text-xs font-semibold"
            :class="body.state === 'complete' || body.state === 'ended_after_terminal' || body.state === 'not_sent'
              ? 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-200'
              : 'bg-amber-50 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200'"
          >{{ t(`admin.excelDashboard.bodyStates.${body.state}`) }}</span>
          <span>{{ byteCount }}</span>
          <code v-if="body.content_type" class="break-all text-xs">{{ body.content_type }}</code>
          <code v-if="body.content_encoding" class="break-all text-xs">{{ body.content_encoding }}</code>
        </div>
        <div v-if="readable" class="flex flex-wrap gap-2">
          <button v-if="text !== null" type="button" class="btn btn-secondary btn-sm" @click="copyToClipboard((transformed ? preview : text) ?? '')">
            {{ t(transformed ? 'admin.excelDashboard.bodyDisplay.copy' : 'common.copy') }}
          </button>
          <button
            v-if="jsonBody"
            type="button"
            :aria-pressed="formatted"
            class="btn btn-secondary btn-sm"
            @click="formatted = !formatted"
          >{{ t(formatLabel) }}</button>
          <button type="button" class="btn btn-secondary btn-sm" :disabled="downloading || (!displayKind && loading)" @click="downloadBody">
            {{ t('admin.excelDashboard.downloadBody') }}
          </button>
        </div>
      </div>

      <p v-if="body.error" class="whitespace-pre-wrap break-words px-4 py-3 text-sm text-amber-800 dark:text-amber-200">{{ body.error }}</p>
      <p v-if="error || downloadError" role="alert" class="whitespace-pre-wrap break-words px-4 py-3 text-sm text-red-700 dark:text-red-300">{{ downloadError || error }}</p>
      <p v-if="loading" role="status" class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400">{{ t('common.loading') }}</p>
      <p v-else-if="!readable" class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.excelDashboard.noBodyBytes') }}</p>
      <p v-else-if="body.stored_size === 0" class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.excelDashboard.emptyBody') }}</p>
      <p v-else-if="binary" class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.excelDashboard.binaryBody') }}</p>
      <pre v-else-if="text !== null" tabindex="0" class="max-h-[55vh] overflow-auto whitespace-pre-wrap break-all bg-gray-50 p-4 font-mono text-xs leading-6 text-gray-900 dark:bg-[#111c2a] dark:text-[#c7d2e0]">{{ preview }}</pre>
      <template v-else>
        <p v-if="displayIssue" role="status" class="px-4 py-3 text-sm text-amber-800 dark:text-amber-200">
          {{ t(`admin.excelDashboard.bodyDisplay.${displayIssue}`) }}
        </p>
        <button v-if="!displayIssue || displayIssue === 'failed'" type="button" class="btn btn-secondary btn-sm m-4" @click="loadPreview">
          {{ t('admin.excelDashboard.openBody') }}
        </button>
      </template>

      <section v-if="active && displayKind && attachments.length" :aria-labelledby="attachmentHeadingId" class="border-t border-gray-200 dark:border-[#2b394b]">
        <h3 :id="attachmentHeadingId" class="px-4 pt-3 text-sm font-semibold text-gray-900 dark:text-[#eaf0f7]">{{ t('admin.excelDashboard.attachments.title') }}</h3>
        <ul class="divide-y divide-gray-200 dark:divide-[#2b394b]">
          <RequestBodyAttachment
            v-for="attachment in attachments"
            :key="JSON.stringify([detail.id, displayKind, bodyAttempt, attachment.id])"
            :request-id="detail.id"
            :kind="displayKind"
            :attempt="bodyAttempt"
            :attachment="attachment"
          />
        </ul>
      </section>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { saveAs } from 'file-saver'
import { useClipboard } from '@/composables/useClipboard'
import { getBody, getBodyDisplay, requestErrorMessage, type BodyFile, type BodyKind, type BodyMetadata, type RequestBodyDisplay, type RequestDetail } from './api'
import { decodeBody, formatJSONBody, hasBinaryMediaType, isJSONBody } from './bodyText'
import { formatUpstreamRequestLabel } from './messages'
import RequestBodyAttachment from './RequestBodyAttachment.vue'

const props = withDefaults(defineProps<{ detail: RequestDetail; loadBodyFile?: typeof getBody; active?: boolean }>(), { active: true })
const { locale, t } = useI18n()
const { copyToClipboard } = useClipboard()
const attemptSelectId = useId()
const attachmentHeadingId = useId()
const kinds: BodyKind[] = ['client_request', 'upstream_request', 'upstream_response', 'client_response']
const notSent: BodyMetadata = { state: 'not_sent', size: 0, stored_size: 0 }
const autoPreviewLimit = 1024 * 1024
const attempts = computed(() => props.detail.attempts ?? [])
const attemptNumber = ref(attempts.value.find((item) => item.kind === 'initial')?.number ?? attempts.value[0]?.number)
const attempt = computed(() => attempts.value.find((item) => item.number === attemptNumber.value))
const kind = defineModel<BodyKind>('kind', { default: 'client_request' })
const isUpstream = computed(() => kind.value === 'upstream_request' || kind.value === 'upstream_response')
const bodyAttempt = computed(() => isUpstream.value ? attempt.value?.number : undefined)
const body = computed(() => {
  switch (kind.value) {
    case 'upstream_request': return attempt.value?.request ?? notSent
    case 'upstream_response': return attempt.value?.response ?? notSent
    default: return props.detail[kind.value]
  }
})
const readable = computed(() => body.value.state === 'complete' || body.value.state === 'ended_after_terminal' || body.value.stored_size > 0)
const byteCount = computed(() => {
  const format = new Intl.NumberFormat(locale.value)
  const observed = format.format(body.value.size)
  const stored = format.format(body.value.stored_size)
  if (observed === stored) return t('admin.excelDashboard.bodySize', { size: observed })
  return t('admin.excelDashboard.byteCounts', { observed, stored })
})
const displayKind = computed(() => {
  const selected = kind.value
  if (selected !== 'client_request' && selected !== 'upstream_request') return undefined
  const type = body.value.content_type?.split(';', 1)[0].trim().toLowerCase()
  return !type || type === 'application/json' || type.endsWith('+json') || type === 'text/json' || type === 'application/x-json' ? selected : undefined
})
const complete = computed(() => body.value.state === 'complete' && body.value.size === body.value.stored_size)
const file = shallowRef<BodyFile>()
const rawText = ref<string | null>(null)
const display = shallowRef<RequestBodyDisplay>()
const attachments = computed(() => display.value?.attachments ?? [])
const text = computed(() => display.value?.text ?? rawText.value)
const transformed = computed(() => {
  const encoding = body.value.content_encoding?.trim().toLowerCase()
  return Boolean(display.value && (attachments.value.length || (encoding && encoding !== 'identity')))
})
const binary = computed(() => !displayKind.value && (hasBinaryMediaType(body.value) || Boolean(file.value && text.value === null)))
const formatted = ref(false)
const formatLabel = computed(() => {
  if (!formatted.value) return 'admin.excelDashboard.formattedView'
  return transformed.value ? 'admin.excelDashboard.bodyDisplay.plain' : 'admin.excelDashboard.rawView'
})
const jsonBody = computed(() => Boolean(display.value) || (text.value !== null && isJSONBody(text.value, body.value.content_type)))
const preview = computed(() => formatted.value && text.value !== null ? formatJSONBody(text.value) : text.value)
const loading = ref(false)
const downloading = ref(false)
const error = ref('')
const downloadError = ref('')
const displayFailure = ref<'unavailable' | 'tooLarge' | 'failed'>()
const displayIssue = computed(() => displayKind.value && !complete.value ? 'unavailable' : displayFailure.value)
let controller: AbortController

function readRawBody(signal: AbortSignal) {
  return (props.loadBodyFile ?? getBody)(props.detail.id, kind.value, bodyAttempt.value, signal)
}

async function loadPreview() {
  const { signal } = controller
  const requestKind = displayKind.value
  if (signal.aborted || loading.value || (requestKind && !complete.value)) return
  error.value = ''
  displayFailure.value = undefined
  loading.value = true
  try {
    if (requestKind) {
      const result = await getBodyDisplay(props.detail.id, requestKind, bodyAttempt.value, signal)
      if (!signal.aborted) display.value = result
    } else {
      const result = await readRawBody(signal)
      if (signal.aborted) return
      rawText.value = decodeBody(result.bytes, body.value.content_type)
      file.value = result
    }
  } catch (cause) {
    if (signal.aborted) return
    if (requestKind) {
      const status = typeof cause === 'object' && cause !== null && 'status' in cause ? cause.status : undefined
      displayFailure.value = status === 422 ? 'unavailable' : status === 413 ? 'tooLarge' : 'failed'
    } else {
      error.value = requestErrorMessage(cause) || t('admin.excelDashboard.bodyFailed')
    }
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

async function downloadBody() {
  const { signal } = controller
  if (signal.aborted || downloading.value) return
  downloadError.value = ''
  downloading.value = true
  try {
    const result = file.value ?? await readRawBody(signal)
    if (!signal.aborted) saveAs(new Blob([result.bytes], { type: 'application/octet-stream' }), result.filename)
  } catch (cause) {
    if (!signal.aborted) downloadError.value = requestErrorMessage(cause) || t('admin.excelDashboard.bodyFailed')
  } finally {
    if (!signal.aborted) downloading.value = false
  }
}

watch([() => props.detail.id, kind, bodyAttempt], (_selection, _previous, onCleanup) => {
  const current = new AbortController()
  controller = current
  onCleanup(() => current.abort())
  file.value = undefined
  rawText.value = null
  display.value = undefined
  error.value = ''
  downloadError.value = ''
  displayFailure.value = undefined
  loading.value = false
  downloading.value = false
  formatted.value = false
  if (readable.value && body.value.stored_size > 0 && body.value.stored_size <= autoPreviewLimit && !binary.value) {
    void loadPreview()
  }
}, { immediate: true })
</script>
