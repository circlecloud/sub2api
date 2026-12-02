<template>
  <section class="min-w-0 space-y-3" :aria-busy="preview.kind === 'loading'">
    <div v-if="notice || partial" class="response-card space-y-3 px-4 py-3.5 sm:px-5">
      <p v-if="partial" class="text-sm text-amber-800 dark:text-amber-200">
        {{ t('admin.excelDashboard.finalResponse.partial') }}
      </p>
      <p v-if="notice" role="status" class="text-sm text-gray-600 dark:text-gray-300">{{ notice }}</p>
      <div v-if="preview.kind !== 'loading'" class="flex flex-wrap gap-2">
        <button v-if="preview.kind === 'large'" type="button" class="btn btn-secondary btn-sm" @click="loadLargeBody">
          {{ t('admin.excelDashboard.openBody') }}
        </button>
        <button type="button" class="btn btn-secondary btn-sm" @click="emit('raw')">
          {{ t('admin.excelDashboard.finalResponse.raw') }}
        </button>
      </div>
    </div>

    <p v-if="preview.kind === 'loading'" role="status" class="text-sm text-gray-500 dark:text-gray-400">
      {{ t('common.loading') }}
    </p>

    <template v-for="(item, index) in items" :key="index">
      <details v-if="item.kind === 'reasoning'" open class="response-card">
        <summary class="card-heading">
          <span aria-hidden="true" class="card-icon bg-violet-100 text-violet-700 dark:bg-violet-400/15 dark:text-violet-200">∿</span>
          <span>{{ t('admin.excelDashboard.finalResponse.reasoning') }}</span>
          <Icon name="chevronDown" size="xs" class="disclosure-icon" aria-hidden="true" />
        </summary>
        <p class="-mt-2 whitespace-pre-wrap pb-3.5 pl-[3.125rem] pr-4 text-sm leading-6 text-gray-700 [overflow-wrap:anywhere] dark:text-slate-300 sm:pl-[3.375rem] sm:pr-5">{{ item.text }}</p>
      </details>

      <article v-else-if="item.kind === 'text'" class="response-card px-4 py-4 sm:px-5">
        <header class="flex items-center gap-2.5">
          <span aria-hidden="true" class="card-icon bg-blue-100 text-blue-700 dark:bg-blue-300/15 dark:text-blue-200">T</span>
          <h2 :id="`${headingId}-${index}`" class="font-semibold">{{ t('admin.excelDashboard.finalResponse.text') }}</h2>
        </header>
        <div
          v-if="item.html !== null"
          :aria-labelledby="`${headingId}-${index}`"
          class="reply-content mt-3.5 overflow-x-auto [overflow-wrap:anywhere]"
          role="region"
          tabindex="0"
          v-html="item.html"
        ></div>
        <p v-else class="mt-3.5 whitespace-pre-wrap [overflow-wrap:anywhere]">{{ item.text }}</p>
      </article>

      <details v-else-if="item.kind === 'tool'" open class="response-card">
        <summary class="card-heading">
          <span aria-hidden="true" class="card-icon bg-teal-100 text-teal-700 dark:bg-teal-400/15 dark:text-teal-200">ƒ</span>
          <span class="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2.5 gap-y-1">
            <span>{{ t('admin.excelDashboard.finalResponse.tool') }}</span>
            <code v-if="item.name" class="text-sm font-medium text-teal-700 [overflow-wrap:anywhere] dark:text-teal-200">{{ item.name }}</code>
            <code v-if="item.callId" class="basis-full text-xs font-normal text-gray-600 [overflow-wrap:anywhere] dark:text-slate-400 sm:ml-auto sm:basis-auto">
              <span class="sr-only">{{ `${t('admin.excelDashboard.fields.call_id')} ` }}</span>{{ item.callId }}
            </code>
          </span>
          <Icon name="chevronDown" size="xs" class="disclosure-icon" aria-hidden="true" />
        </summary>
        <pre
          v-if="item.arguments"
          class="response-code -mt-1 mx-4 mb-3.5 max-h-64 overflow-auto sm:mx-5"
          tabindex="0"
        >{{ item.arguments }}</pre>
        <div v-if="responseJSON" class="mx-4 mb-3.5 sm:mx-5">
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :aria-expanded="jsonSelection?.index === index"
            :aria-controls="jsonSelection?.index === index ? jsonViewerId : undefined"
            @click="openJSON(index, $event)"
          >{{ t('admin.excelDashboard.finalResponse.viewJson') }}</button>
        </div>
      </details>

      <article v-else class="response-card px-4 py-4 sm:px-5">
        <header class="flex items-center gap-2.5">
          <span aria-hidden="true" class="card-icon bg-red-100 text-red-700 dark:bg-red-400/15 dark:text-red-200">!</span>
          <h2 class="font-semibold">{{ t('admin.excelDashboard.finalResponse.error') }}</h2>
        </header>
        <p class="mt-3 whitespace-pre-wrap text-sm leading-6 text-red-700 [overflow-wrap:anywhere] dark:text-red-200">{{ item.text }}</p>
      </article>

      <section
        v-if="jsonSelection?.index === index && activeJSON"
        :id="jsonViewerId"
        :aria-labelledby="`${jsonViewerId}-title`"
        class="response-card space-y-3 px-4 py-3.5 sm:px-5"
      >
        <header class="flex flex-wrap items-center justify-between gap-2">
          <h2 :id="`${jsonViewerId}-title`" ref="jsonHeading" class="font-semibold [overflow-wrap:anywhere]" tabindex="-1">
            {{ t(`admin.excelDashboard.finalResponse.${activeJSON.kind}`) }}
            <code v-if="item.kind === 'tool' && item.name" class="ml-1 text-sm font-medium text-teal-700 dark:text-teal-200">{{ item.name }}</code>
          </h2>
          <button type="button" class="btn btn-secondary btn-sm" @click="closeJSON">
            {{ t('admin.excelDashboard.finalResponse.backToTool') }}
          </button>
        </header>
        <div class="flex flex-wrap gap-2">
          <button
            v-for="option in jsonOptions"
            :key="option.kind"
            type="button"
            class="btn btn-sm"
            :class="option === activeJSON ? 'btn-primary' : 'btn-secondary'"
            :aria-pressed="option === activeJSON"
            @click="selectJSON(option)"
          >{{ t(`admin.excelDashboard.finalResponse.${option.kind}`) }}</button>
          <button type="button" class="btn btn-secondary btn-sm sm:ml-auto" @click="copyToClipboard(rawJSON)">
            {{ t(`admin.excelDashboard.finalResponse.${activeJSON.kind === 'rawStream' ? 'copyRaw' : 'copyJson'}`) }}
          </button>
        </div>
        <p v-if="activeJSON.kind === 'toolEventsJson' || activeJSON.kind === 'eventsJson'" class="text-sm text-gray-600 dark:text-gray-300">
          {{ t(`admin.excelDashboard.finalResponse.${activeJSON.kind === 'toolEventsJson' ? 'toolEventsNotice' : 'eventsNotice'}`) }}
        </p>
        <pre class="response-code max-h-[min(28rem,55vh)] overflow-auto" tabindex="0">{{ formattedJSON }}</pre>
      </section>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, shallowRef, useId, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import DOMPurify from 'dompurify'
import { Marked } from 'marked'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { getBody, type BodyMetadata, type RequestDetail } from './api'
import { decodeBody, formatJSONBody, hasBinaryMediaType, isJSONBody } from './bodyText'
import { parseFinalResponse, type FinalResponseJSON } from './finalResponse'

type ParsedResponse = ReturnType<typeof parseFinalResponse>
type Preview =
  | { kind: 'notice'; key: string }
  | { kind: 'large' | 'loading' }
  | { kind: 'response'; response: ParsedResponse }

const props = defineProps<{ detail: RequestDetail; loadBodyFile?: typeof getBody }>()
const emit = defineEmits<{ raw: []; status: [value: ParsedResponse['status']] }>()
const { t } = useI18n()
const { copyToClipboard } = useClipboard()
const headingId = useId()
const jsonViewerId = `${headingId}-json`
const jsonHeading = useTemplateRef<HTMLHeadingElement[]>('jsonHeading')
const jsonSelection = shallowRef<{ index: number; source: FinalResponseJSON; trigger: HTMLButtonElement }>()
const autoPreviewLimit = 1024 * 1024
const body = computed(() => props.detail.client_response)
const captureEnded = computed(() => body.value.state === 'complete' || body.value.state === 'ended_after_terminal')
const partial = computed(() => body.value.state !== 'not_sent' && (!captureEnded.value || body.value.size > body.value.stored_size))
const preview = shallowRef<Preview>({ kind: 'loading' })
let controller: AbortController

const markdown = new Marked({
  gfm: true,
  breaks: true,
  renderer: {
    // Render raw tags as code so captured HTML remains readable without active markup.
    html({ block, raw, text }) {
      return block ? this.code({ type: 'code', raw, text }) : this.codespan({ type: 'codespan', raw, text })
    },
    image({ tokens }) {
      return this.parser.parseInline(tokens)
    },
    link({ tokens }) {
      return this.parser.parseInline(tokens)
    }
  }
})

function renderMarkdown(text: string): string | null {
  try {
    const html = DOMPurify.sanitize(markdown.parse(text, { async: false }), {
      ALLOWED_TAGS: ['p', 'br', 'strong', 'em', 'del', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'blockquote', 'ol', 'ul', 'li', 'pre', 'code', 'hr', 'table', 'thead', 'tbody', 'tr', 'th', 'td'],
      ALLOWED_ATTR: ['align', 'start'],
      ALLOW_ARIA_ATTR: false,
      ALLOW_DATA_ATTR: false
    })
    return html.trim() ? html : null
  } catch {
    return null
  }
}

const items = computed(() => preview.value.kind === 'response' ? preview.value.response.items.map((item) => {
  switch (item.kind) {
    case 'text': return { kind: item.kind, text: item.text, html: renderMarkdown(item.text) }
    case 'tool': return isJSONBody(item.arguments) ? { ...item, arguments: formatJSONBody(item.arguments) } : item
    case 'reasoning':
    case 'error': return { kind: item.kind, text: item.text }
  }
}) : [])

const responseJSON = computed(() => preview.value.kind === 'response' ? preview.value.response.json : undefined)
const activeJSON = computed(() => jsonSelection.value?.source)
const rawJSON = computed(() => activeJSON.value?.read() ?? '')
const formattedJSON = computed(() => activeJSON.value?.kind === 'rawStream' ? rawJSON.value : formatJSONBody(rawJSON.value))
const jsonOptions = computed(() => {
  if (!jsonSelection.value || preview.value.kind !== 'response') return []
  const { response } = preview.value
  const item = response.items[jsonSelection.value.index]
  return [item?.kind === 'tool' ? item.json : undefined, response.json, response.rawStream]
    .filter((source): source is FinalResponseJSON => source !== undefined)
})

function openJSON(index: number, event: MouseEvent) {
  if (jsonSelection.value?.index === index) {
    closeJSON()
    return
  }
  const item = items.value[index]
  const source = item?.kind === 'tool' ? item.json ?? responseJSON.value : undefined
  if (!source || !(event.currentTarget instanceof HTMLButtonElement)) return
  jsonSelection.value = { index, source, trigger: event.currentTarget }
  void nextTick(() => jsonHeading.value?.[0]?.focus())
}

function selectJSON(source: FinalResponseJSON) {
  if (jsonSelection.value) jsonSelection.value = { ...jsonSelection.value, source }
}

function closeJSON() {
  const trigger = jsonSelection.value?.trigger
  jsonSelection.value = undefined
  void nextTick(() => {
    const card = trigger?.closest('details')
    const focusTarget = card && !card.open ? card.querySelector('summary') : trigger
    focusTarget?.focus()
  })
}

const notice = computed(() => {
  switch (preview.value.kind) {
    case 'notice': return t(preview.value.key)
    case 'large': return t('admin.excelDashboard.finalResponse.large')
    case 'response':
      if (items.value.length) return ''
      return t(preview.value.response.status === 'unknown'
        ? 'admin.excelDashboard.finalResponse.unstructured'
        : 'admin.excelDashboard.finalResponse.noItems')
    default: return ''
  }
})

async function loadBody(id: string, metadata: BodyMetadata, signal: AbortSignal) {
  const current = () => !signal.aborted && props.detail.id === id && body.value === metadata
  preview.value = { kind: 'loading' }
  try {
    const { bytes } = await (props.loadBodyFile ?? getBody)(id, 'client_response', undefined, signal)
    if (!current()) return
    const text = decodeBody(bytes, metadata.content_type)
    if (text === null) {
      preview.value = { kind: 'notice', key: 'admin.excelDashboard.binaryBody' }
    } else if (!text.trim()) {
      preview.value = { kind: 'notice', key: 'admin.excelDashboard.emptyBody' }
    } else {
      preview.value = { kind: 'response', response: parseFinalResponse(text, metadata.content_type, { includeJSON: true }) }
    }
  } catch (error) {
    if (!current()) return
    const status = error && typeof error === 'object' && 'status' in error ? error.status : undefined
    preview.value = {
      kind: 'notice',
      key: status === 401 || status === 403 || status === 423
        ? 'admin.excelDashboard.finalResponse.forbidden'
        : 'admin.excelDashboard.bodyFailed'
    }
  }
}

function loadLargeBody() {
  if (preview.value.kind !== 'large') return
  void loadBody(props.detail.id, body.value, controller.signal)
}

watch([() => props.detail.id, body], ([id, metadata], _previous, onCleanup) => {
  jsonSelection.value = undefined
  const request = new AbortController()
  controller = request
  onCleanup(() => request.abort())
  if (metadata.stored_size === 0) {
    const empty = captureEnded.value && !partial.value
    preview.value = { kind: 'notice', key: empty ? 'admin.excelDashboard.emptyBody' : 'admin.excelDashboard.noBodyBytes' }
  } else if (hasBinaryMediaType(metadata)) {
    preview.value = { kind: 'notice', key: 'admin.excelDashboard.binaryBody' }
  } else if (metadata.stored_size > autoPreviewLimit) {
    preview.value = { kind: 'large' }
  } else {
    void loadBody(id, metadata, request.signal)
  }
}, { immediate: true })

watch(() => preview.value.kind === 'response' ? preview.value.response.status : 'unknown', (status) => {
  emit('status', status)
}, { immediate: true })
</script>

<style scoped>
.response-card {
  @apply min-w-0 rounded-xl border border-gray-200 bg-white text-gray-900 dark:border-[#2b394b] dark:bg-[#172334] dark:text-slate-100;
}

.card-heading {
  @apply flex cursor-pointer list-none items-center gap-2.5 rounded-xl px-4 py-3.5 font-semibold focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary-500 sm:px-5;
}

.card-heading::-webkit-details-marker {
  display: none;
}

.card-icon {
  @apply inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md font-mono text-sm font-semibold;
}

.disclosure-icon {
  @apply ml-auto shrink-0 text-gray-500 dark:text-slate-400;
}

details:not([open]) .disclosure-icon {
  transform: rotate(-90deg);
}

.response-code,
.reply-content :deep(pre) {
  @apply rounded-lg border border-gray-200 bg-gray-50 px-3 py-2 font-mono text-xs leading-6 text-gray-800 dark:border-[#2b394b] dark:bg-[#111c2a] dark:text-slate-200;
}

.reply-content {
  @apply leading-relaxed;
}

.reply-content > :deep(* + *) {
  @apply mt-2;
}

.reply-content :deep(h1),
.reply-content :deep(h2),
.reply-content :deep(h3),
.reply-content :deep(h4),
.reply-content :deep(h5),
.reply-content :deep(h6) {
  @apply font-semibold;
}

.reply-content :deep(ul),
.reply-content :deep(ol) {
  @apply pl-5;
}

.reply-content :deep(ul) {
  @apply list-disc;
}

.reply-content :deep(ol) {
  @apply list-decimal;
}

.reply-content :deep(blockquote) {
  @apply border-l-2 border-gray-300 pl-3 text-gray-600 dark:border-slate-500 dark:text-slate-300;
}

.reply-content :deep(pre) {
  @apply overflow-auto;
}

.reply-content :deep(table) {
  @apply w-full border-collapse text-sm;
}

.reply-content :deep(th),
.reply-content :deep(td) {
  @apply border-t border-gray-200 px-2.5 py-1.5 dark:border-[#2b394b] sm:px-3;
}

.reply-content :deep(th) {
  @apply bg-gray-50 font-medium text-gray-600 dark:bg-slate-700/20 dark:text-slate-300;
}

.reply-content :deep(th:not([align])) {
  text-align: start;
}
</style>
