<template>
  <div class="excel-request-detail-panel flex min-h-0 w-full min-w-0 max-w-full flex-1 flex-col bg-gray-50 dark:bg-[#101825] md:flex-row">
    <aside class="shrink-0 border-b border-gray-200 bg-white p-3 dark:border-[#2b394b] dark:bg-[#141e2d] md:w-56 md:overflow-y-auto md:border-b-0 md:border-r md:p-5 lg:w-[248px]">
      <nav role="tablist" :aria-label="t('admin.excelDashboard.detail.navigation')" class="grid grid-cols-3 gap-1 md:grid-cols-1 md:gap-2" @keydown="navigateTabs">
        <button
          v-for="tab in tabs"
          :id="`${panelId}-${tab.key}-tab`"
          :key="tab.key"
          type="button"
          role="tab"
          :aria-selected="activeTab === tab.key"
          :aria-controls="`${panelId}-${tab.key}`"
          :tabindex="activeTab === tab.key ? 0 : -1"
          :data-testid="`excel-detail-tab-${tab.key}`"
          class="flex min-w-0 items-center justify-center gap-2 rounded-lg px-2 py-3 text-sm font-medium transition-colors md:justify-start md:gap-3 md:px-4"
          :class="activeTab === tab.key
            ? 'bg-emerald-50 text-emerald-800 shadow-[inset_0_-2px_0_#34d399] dark:bg-[#183834] dark:text-[#90f0d4] md:shadow-[inset_3px_0_0_#34d399]'
            : 'text-gray-600 hover:bg-gray-100 dark:text-[#a2b1c5] dark:hover:bg-[#1c2a3c]'"
          @click="selectTab(tab.key)"
        >
          <span aria-hidden="true" class="shrink-0 font-mono text-base">{{ tab.icon }}</span>
          <span>{{ t(`admin.excelDashboard.detail.${tab.key}`) }}</span>
        </button>
      </nav>
      <details :open="metadataOpen" class="mt-3 border-t border-gray-200 pt-3 dark:border-[#2b394b] md:mt-8 md:pt-6" @toggle="metadataOpen = ($event.target as HTMLDetailsElement).open">
        <summary class="cursor-pointer text-sm font-semibold text-gray-700 dark:text-[#c7d2e0]" :tabindex="isDesktop ? -1 : 0" @click="isDesktop && $event.preventDefault()">
          {{ t('admin.excelDashboard.detail.requestInfo') }}
        </summary>
        <dl class="mt-4 space-y-4 text-xs text-gray-500 dark:text-[#8394ac]">
          <div>
            <dt>{{ t('admin.excelDashboard.requestId') }}</dt>
            <dd class="mt-1 flex min-w-0 items-center gap-2 text-gray-800 dark:text-[#c7d2e0]">
              <code class="min-w-0 flex-1 truncate" :title="detail.request_id || detail.id">{{ detail.request_id || detail.id }}</code>
              <button type="button" class="shrink-0 rounded p-1 hover:text-emerald-600 dark:hover:text-emerald-300" :aria-label="t('admin.excelDashboard.copyRequestId')" @click="copyToClipboard(detail.request_id || detail.id)"><Icon name="copy" size="sm" /></button>
            </dd>
          </div>
          <div v-if="detail.request_id && detail.request_id !== detail.id">
            <dt>{{ t('admin.excelDashboard.recordId') }}</dt>
            <dd class="mt-1 break-all font-mono text-gray-800 dark:text-[#c7d2e0]">{{ detail.id }}</dd>
          </div>
          <div>
            <dt>{{ t('admin.excelDashboard.columns.time') }}</dt>
            <dd class="mt-1 font-mono text-gray-800 dark:text-[#c7d2e0]"><time :datetime="detail.started_at">{{ formatTime(detail.started_at) }}</time></dd>
          </div>
          <div v-if="detail.finished_at">
            <dt>{{ t('admin.excelDashboard.finishedAt') }}</dt>
            <dd class="mt-1 font-mono text-gray-800 dark:text-[#c7d2e0]"><time :datetime="detail.finished_at">{{ formatTime(detail.finished_at) }}</time></dd>
          </div>
          <div>
            <dt>{{ t('admin.excelDashboard.columns.route') }}</dt>
            <dd class="mt-1 break-all font-mono text-gray-800 dark:text-[#c7d2e0]">{{ detail.method }} {{ detail.path }}</dd>
          </div>
          <div>
            <dt>{{ t('admin.excelDashboard.columns.account') }}</dt>
            <dd class="mt-1 break-words text-gray-800 dark:text-[#c7d2e0]">{{ detail.account_name || detail.account_id || '—' }}</dd>
          </div>
          <div v-if="detail.attribution === 'pre_routing_failure'" class="text-amber-700 dark:text-amber-200">{{ t('admin.excelDashboard.preRoutingFailure') }}</div>
        </dl>
      </details>
    </aside>

    <div ref="contentRef" class="min-h-0 w-full min-w-0 max-w-full flex-1 overflow-y-auto p-4 md:p-6 lg:p-8">
      <div class="mx-auto w-full min-w-0 max-w-6xl space-y-6">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h2 class="text-2xl font-semibold text-gray-900 dark:text-[#eaf0f7] lg:text-3xl">{{ t(`admin.excelDashboard.detail.${activeTab}`) }}</h2>
          <span data-testid="excel-detail-response-status" class="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium" :class="statusClass">
            <span aria-hidden="true" class="h-1.5 w-1.5 rounded-full bg-current"></span>{{ t(`admin.excelDashboard.detail.statuses.${responseStatus}`) }}
          </span>
        </div>
        <dl class="grid grid-cols-2 gap-y-4 rounded-xl border border-gray-200 bg-white p-4 dark:border-[#2b394b] dark:bg-[#172334] md:grid-cols-4 md:p-5">
          <div class="min-w-0 px-2 md:border-r md:border-gray-200 dark:md:border-[#2b394b]">
            <dt class="text-xs text-gray-500 dark:text-[#a2b1c5]">{{ t('admin.excelDashboard.columns.model') }}</dt>
            <dd class="mt-1 break-all font-mono text-sm text-gray-900 dark:text-[#eaf0f7]">{{ detail.model || '—' }}</dd>
          </div>
          <div class="min-w-0 px-2 md:border-r md:border-gray-200 dark:md:border-[#2b394b]">
            <dt class="text-xs text-gray-500 dark:text-[#a2b1c5]">{{ t('admin.excelDashboard.columns.status') }}</dt>
            <dd class="mt-1 font-mono text-sm text-gray-900 dark:text-[#eaf0f7]">{{ detail.status || '—' }}</dd>
          </div>
          <div class="min-w-0 px-2 md:border-r md:border-gray-200 dark:md:border-[#2b394b]">
            <dt class="text-xs text-gray-500 dark:text-[#a2b1c5]">{{ t('admin.excelDashboard.detail.totalDuration') }}</dt>
            <dd class="mt-1 font-mono text-sm text-gray-900 dark:text-[#eaf0f7]">{{ duration }}</dd>
          </div>
          <div class="min-w-0 px-2">
            <dt class="text-xs text-gray-500 dark:text-[#a2b1c5]">{{ t('admin.excelDashboard.columns.attempts') }}</dt>
            <dd class="mt-1 font-mono text-sm text-gray-900 dark:text-[#eaf0f7]">{{ detail.attempt_count ?? '—' }}</dd>
          </div>
        </dl>

        <section :id="`${panelId}-final`" v-show="activeTab === 'final'" role="tabpanel" :aria-labelledby="`${panelId}-final-tab`">
          <FinalResponsePane :detail="detail" :load-body-file="loadBodyFile" @status="responseStatus = $event" @raw="showClientResponse" />
        </section>
        <section v-if="visited.raw" :id="`${panelId}-raw`" v-show="activeTab === 'raw'" role="tabpanel" :aria-labelledby="`${panelId}-raw-tab`">
          <RequestBodies v-model:kind="rawKind" :detail="detail" :load-body-file="loadBodyFile" :active="activeTab === 'raw'" />
        </section>
        <section v-if="visited.diagnostics" :id="`${panelId}-diagnostics`" v-show="activeTab === 'diagnostics'" role="tabpanel" :aria-labelledby="`${panelId}-diagnostics-tab`">
          <RequestDiagnostics :detail="detail" />
        </section>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { formatDateTime } from '@/utils/format'
import { getBody, type BodyFile, type BodyKind, type RequestDetail } from './api'
import { hasBinaryMediaType } from './bodyText'
import FinalResponsePane from './FinalResponsePane.vue'
import RequestBodies from './RequestBodies.vue'
import RequestDiagnostics from './RequestDiagnostics.vue'

const props = defineProps<{ detail: RequestDetail }>()
const { locale, t } = useI18n()
const { copyToClipboard } = useClipboard()
const panelId = useId()
const tabs = [{ key: 'final', icon: '▱' }, { key: 'raw', icon: '{}' }, { key: 'diagnostics', icon: '☷' }] as const
const activeTab = ref<'final' | 'raw' | 'diagnostics'>('final')
const visited = reactive({ raw: false, diagnostics: false })
const rawKind = ref<BodyKind>(props.detail.attempts?.length ? 'upstream_response' : 'client_request')
const responseStatus = ref<'completed' | 'incomplete' | 'failed' | 'unknown'>('unknown')
const contentRef = ref<HTMLElement | null>(null)
const desktopQuery = window.matchMedia('(min-width: 768px)')
const isDesktop = ref(desktopQuery.matches)
const metadataOpen = ref(isDesktop.value)
const recordController = new AbortController()
let clientResponse: Promise<BodyFile> | undefined
const duration = computed(() => {
  const elapsed = Date.parse(props.detail.finished_at) - Date.parse(props.detail.started_at)
  if (!Number.isFinite(elapsed) || elapsed < 0) return '—'
  return elapsed < 1000 ? `${elapsed} ms` : `${Number((elapsed / 1000).toFixed(2))} s`
})
const statusClass = computed(() => ({
  completed: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-[#2c554b] dark:bg-[#193a32] dark:text-[#90e0c8]',
  incomplete: 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-200',
  failed: 'border-red-200 bg-red-50 text-red-800 dark:border-red-800 dark:bg-red-950/30 dark:text-red-200',
  unknown: 'border-gray-200 bg-gray-100 text-gray-600 dark:border-[#2b394b] dark:bg-[#172334] dark:text-[#a2b1c5]'
})[responseStatus.value])

function formatTime(value: string): string {
  return formatDateTime(value, undefined, locale.value)
}

async function selectTab(tab: typeof activeTab.value) {
  if (tab !== 'final') visited[tab] = true
  activeTab.value = tab
  await nextTick()
  if (contentRef.value) contentRef.value.scrollTop = 0
}

function navigateTabs(event: KeyboardEvent) {
  const index = tabs.findIndex((tab) => tab.key === activeTab.value)
  let next: number
  switch (event.key) {
    case 'ArrowDown': case 'ArrowRight': next = (index + 1) % tabs.length; break
    case 'ArrowUp': case 'ArrowLeft': next = (index - 1 + tabs.length) % tabs.length; break
    case 'Home': next = 0; break
    case 'End': next = tabs.length - 1; break
    default: return
  }
  event.preventDefault()
  void selectTab(tabs[next].key)
  document.getElementById(`${panelId}-${tabs[next].key}-tab`)?.focus()
}

function showClientResponse() {
  rawKind.value = 'client_response'
  void selectTab('raw')
}

const loadBodyFile: typeof getBody = (id, kind, attempt, signal) => {
  const metadata = props.detail.client_response
  const share = id === props.detail.id && kind === 'client_response' && attempt === undefined
    && (metadata.state === 'complete' || metadata.state === 'ended_after_terminal')
    && metadata.stored_size > 0 && metadata.stored_size <= 1024 * 1024 && !hasBinaryMediaType(metadata)
  if (!share) return getBody(id, kind, attempt, signal)
  if (signal.aborted || recordController.signal.aborted) return Promise.reject(new DOMException('Aborted', 'AbortError'))
  if (!clientResponse) {
    clientResponse = getBody(id, kind, undefined, recordController.signal).then((result) => {
      if (result.bytes.byteLength > 1024 * 1024) clientResponse = undefined
      return result
    }).catch((error) => {
      clientResponse = undefined
      throw error
    })
  }
  return clientResponse
}

function updateDesktop(event: MediaQueryListEvent) {
  isDesktop.value = event.matches
  metadataOpen.value = event.matches
}
onMounted(() => desktopQuery.addEventListener('change', updateDesktop))
onUnmounted(() => {
  desktopQuery.removeEventListener('change', updateDesktop)
  recordController.abort()
  clientResponse = undefined
})
</script>

<style scoped>
:global(.modal-content:has(.excel-request-detail-panel)) {
  width: min(1480px, calc(100vw - 1rem));
  max-width: 1480px;
  height: min(960px, calc(100dvh - 1rem));
  max-height: calc(100dvh - 1rem);
  overflow: hidden;
}
:global(.modal-content:has(.excel-request-detail-panel) > .modal-header) {
  @apply dark:border-[#2b394b] dark:bg-[#141e2d];
}
:global(.modal-content:has(.excel-request-detail-panel) > .modal-body) {
  display: flex;
  min-height: 0;
  padding: 0;
  overflow: hidden;
}
@media (min-width: 640px) {
  :global(.modal-content:has(.excel-request-detail-panel)) {
    width: min(1480px, calc(100vw - 2rem));
    height: min(960px, calc(100dvh - 2rem));
    max-height: calc(100dvh - 2rem);
  }
}
</style>
