<template>
  <div v-if="column === 'request_id'" class="min-w-0 space-y-1 text-left">
    <time :datetime="row.started_at" :title="row.started_at" class="block truncate text-sm">{{ formatDateTime(row.started_at, undefined, locale) || '—' }}</time>
    <div class="flex min-w-0 items-center gap-1">
      <button
        type="button"
        class="block min-w-0 truncate text-left font-mono text-xs text-primary-700 hover:underline dark:text-primary-300"
        :title="requestId"
        @click.stop="emit('select', row.id)"
      >{{ requestId }}</button>
      <button
        type="button"
        class="shrink-0 rounded p-1 text-gray-400 hover:text-primary-600 dark:hover:text-primary-300"
        :aria-label="t('admin.excelDashboard.copyRequestId')"
        :title="t('admin.excelDashboard.copyRequestId')"
        @click.stop="emit('copy', requestId)"
      ><Icon name="clipboard" size="sm" /></button>
    </div>
  </div>
  <span v-else-if="column === 'model'" class="block truncate font-mono text-xs" :title="row.model || undefined">{{ row.model || '—' }}</span>
  <span v-else-if="column === 'stream'">{{ row.stream === true ? t('admin.excelDashboard.streamValues.yes') : row.stream === false ? t('admin.excelDashboard.streamValues.no') : '—' }}</span>
  <template v-else-if="column === 'capture_state'">
    <span
      v-if="captureState"
      class="inline-block max-w-full whitespace-normal break-words rounded-full px-1.5 py-0.5 text-xs font-semibold"
      :class="captureClasses[captureState]"
      :title="captureState === 'error' && row.capture_state === 'incomplete' ? t('admin.excelDashboard.captureStates.incomplete') : undefined"
    >{{ t(`admin.excelDashboard.captureStates.${captureState}`) }}</span>
    <span v-else>—</span>
  </template>
  <span v-else-if="column === 'status' || column === 'upstream_status'" class="font-mono" :class="{ 'text-red-700 dark:text-red-300': (row[column] ?? 0) >= 400 }">
    {{ row[column] || '—' }}
  </span>
  <span v-else-if="column === 'duration'" class="whitespace-normal break-words font-mono text-xs">{{ formatDuration(row.started_at, now ?? Date.parse(row.finished_at)) }}</span>
  <span
    v-else-if="column === 'client_request_size' || column === 'upstream_request_size' || column === 'upstream_response_size' || column === 'client_response_size'"
    class="whitespace-normal break-words font-mono text-xs"
  >{{ formatSize(row[column]) }}</span>
  <span v-else-if="column === 'diagnostic_stages'" class="block max-w-64 truncate font-mono text-xs" :title="row.diagnostic_stages?.join(', ')">{{ row.diagnostic_stages?.join(', ') || '—' }}</span>
  <span v-else-if="column === 'path'" class="request-path block truncate font-mono text-xs" :title="`${row.method} ${row.path}`.trim()">
    <span v-if="row.method" class="mr-2 font-semibold">{{ row.method }}</span>
    <span>{{ row.path || '—' }}</span>
  </span>
  <template v-else-if="column === 'account_name'">
    <span v-if="row.attribution === 'pre_routing_failure'" class="text-amber-800 dark:text-amber-200">{{ t('admin.excelDashboard.preRoutingFailure') }}</span>
    <span v-else class="block truncate" :title="row.account_name || undefined">{{ row.account_name || row.account_id || '—' }}</span>
  </template>
  <template v-else-if="column === 'error_summary'">
    <div v-if="errorBriefs.length" class="space-y-0.5">
      <div v-for="brief in errorBriefs" :key="brief.source" class="request-error-brief truncate text-xs" :title="brief.text">{{ brief.text }}</div>
    </div>
    <span v-else>—</span>
  </template>
  <span v-else class="font-mono">{{ row[column] ?? '—' }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { formatDateTime } from '@/utils/format'
import type { CaptureState, RequestSummary } from './api'
import type { RequestColumn } from './columns'

const props = defineProps<{ row: RequestSummary; column: RequestColumn['key']; now?: number }>()
const emit = defineEmits<{ select: [id: string]; copy: [requestId: string] }>()
const { locale, t } = useI18n()
const requestId = computed(() => props.row.request_id || props.row.id)
const captureState = computed(() => props.row.has_error === true ? 'error' : props.row.capture_state)
const errorBriefs = computed(() => (props.row.error_summary ?? []).flatMap(({ source, message }) => {
  if ((source !== 'local' && source !== 'upstream') || typeof message !== 'string' || !message.trim()) return []
  return [{ source, text: `${t(`admin.excelDashboard.errorSources.${source}`)} · ${message}` }]
}))
const captureClasses: Record<CaptureState | 'error', string> = {
  error: 'bg-red-50 text-red-800 dark:bg-red-900/30 dark:text-red-200',
  incomplete: 'bg-amber-50 text-amber-800 dark:bg-amber-900/30 dark:text-amber-200',
  diagnostic: 'bg-blue-50 text-blue-800 dark:bg-blue-900/30 dark:text-blue-200',
  normal: 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-200'
}

function formatDuration(startedAt: string, end: number): string {
  const elapsed = end - Date.parse(startedAt)
  if (!Number.isFinite(elapsed) || elapsed < 0) return '—'
  return elapsed < 1000 ? `${elapsed} ms` : `${Number((elapsed / 1000).toFixed(2))} s`
}

function formatSize(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value) || value < 0) return '—'
  if (value < 1024) return `${value} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  const exponent = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length)
  return `${Number((value / 1024 ** exponent).toFixed(2))} ${units[exponent - 1]}`
}
</script>
