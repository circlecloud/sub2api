<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.bulkActions.detailsTitle')"
    width="wide"
    @close="emit('close')"
  >
    <div class="space-y-4">
      <div class="rounded-xl border border-gray-200 bg-gray-50 px-4 py-3 dark:border-dark-500 dark:bg-dark-700/60">
        <div class="text-sm font-medium text-gray-900 dark:text-gray-100" data-test="bulk-operation-details-label">
          {{ item?.label || '-' }}
        </div>
        <p v-if="item?.message" class="mt-1 text-sm text-gray-600 dark:text-gray-300" data-test="bulk-operation-details-message">
          {{ item.message }}
        </p>
      </div>

      <div class="rounded-xl border border-gray-200 bg-white px-4 py-3 dark:border-dark-500 dark:bg-dark-800" data-test="bulk-operation-details-summary">
        <div class="text-xs font-medium uppercase tracking-wide text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.bulkActions.detailsSummary') }}
        </div>
        <div class="mt-2 grid grid-cols-2 gap-3 text-sm" :class="showUnknownCount ? 'sm:grid-cols-7' : 'sm:grid-cols-6'">
          <div>
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bulkActions.detailsProcessed') }}</div>
            <div class="font-semibold text-gray-900 dark:text-gray-100">{{ summary.processed }}</div>
          </div>
          <div>
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bulkActions.detailsTotal') }}</div>
            <div class="font-semibold text-gray-900 dark:text-gray-100">{{ summary.total }}</div>
          </div>
          <div>
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bulkActions.detailsSuccessCount') }}</div>
            <div class="font-semibold text-emerald-600 dark:text-emerald-300">{{ summary.success }}</div>
          </div>
          <div>
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bulkActions.detailsFailedCount') }}</div>
            <div class="font-semibold text-red-600 dark:text-red-300">{{ summary.failed }}</div>
          </div>
          <div>
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bulkReauth.skipped') }}</div>
            <div class="font-semibold text-slate-600 dark:text-slate-300">{{ summary.skipped }}</div>
          </div>
          <div>
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bulkReauth.needsAction') }}</div>
            <div class="font-semibold text-amber-600 dark:text-amber-300">{{ summary.needsAction }}</div>
          </div>
          <div v-if="showUnknownCount" data-test="bulk-operation-details-unknown">
            <div class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.openaiLogin.batchCreate.unknown') }}</div>
            <div class="font-semibold text-amber-600 dark:text-amber-300">{{ summary.unknown }}</div>
          </div>
        </div>
        <p v-if="summary.unknown" class="mt-2 text-xs text-amber-700 dark:text-amber-300">
          {{ t('admin.accounts.openaiLogin.batchCreate.unknownHint') }}
        </p>
      </div>
      <p v-if="item?.id === 'bulk-create' || item?.id === 'bulk-reauth'" class="text-xs text-gray-500 dark:text-gray-400" data-test="bulk-operation-details-close-hint">
        {{ t('admin.accounts.openaiLogin.batchCreate.closeDetailsHint') }}
      </p>

      <div class="space-y-2">
        <div v-if="logRows.length === 0" class="rounded-xl border border-dashed border-gray-300 px-4 py-6 text-center text-sm text-gray-500 dark:border-dark-500 dark:text-gray-400" data-test="bulk-operation-details-empty">
          {{ t('admin.accounts.bulkActions.detailsNoLogs') }}
        </div>
        <ul v-else class="max-h-96 space-y-2 overflow-y-auto pr-1" data-test="bulk-operation-details-logs">
          <li
            v-for="{ log, sourceIndex } in logRows"
            :key="`${log.taskKey ?? log.accountId ?? sourceIndex}-${sourceIndex}`"
            class="rounded-lg border border-gray-200 px-3 py-2 text-sm dark:border-dark-500"
            :data-test="logDataTest(log.status)"
            :class="logClass(log.status)"
          >
            <div class="flex flex-wrap items-center gap-2">
              <span class="font-medium">
                {{ log.accountName || t('admin.accounts.bulkActions.detailsAccount', { id: log.taskKey ?? log.accountId ?? sourceIndex + 1 }) }}
              </span>
              <span class="rounded-full bg-white/70 px-2 py-0.5 text-xs font-medium dark:bg-dark-800/60">
                {{ logStatusLabel(log.status, log.mode) }}
              </span>
              <button
                v-if="(log.actionAvailable || log.detailAvailable) && (log.taskKey != null || log.accountId != null)"
                type="button"
                class="rounded-lg bg-white/80 px-2 py-1 text-xs font-medium text-amber-700 transition-colors hover:bg-white dark:bg-dark-800/60 dark:text-amber-200"
                :data-test="`bulk-operation-open-auth-${log.taskKey ?? log.accountId}`"
                @click="openAuthorization(log.taskKey ?? log.accountId)"
              >
                {{ log.actionAvailable ? t('admin.accounts.bulkReauth.openAuthorization') : t('admin.accounts.bulkActions.viewDetails') }}
              </button>
            </div>
            <div v-if="log.status === 'needs_action'" class="mt-1 text-xs font-medium opacity-90">
              {{ t('admin.accounts.bulkReauth.needsActionHint') }}
            </div>
            <div v-if="log.currentStep || log.requestUrl" class="mt-1 space-y-0.5 text-xs opacity-90">
              <div v-if="log.currentStep" class="break-words">
                {{ t('admin.accounts.bulkReauth.currentStep') }}: {{ log.currentStep }}
              </div>
              <div v-if="log.requestUrl" class="break-all">
                {{ t('admin.accounts.bulkReauth.requestUrl') }}: {{ log.requestUrl }}
              </div>
            </div>
            <div class="mt-1 break-words text-xs opacity-90">
              {{ log.message }}
            </div>
          </li>
        </ul>
      </div>
    </div>
    <template #footer>
      <div v-if="item" class="flex flex-wrap items-center justify-end gap-3" data-test="bulk-operation-details-footer">
        <p v-if="retryNeedsCredentials" class="mr-auto text-xs text-gray-500 dark:text-gray-400" data-test="bulk-operation-retry-credentials-hint">
          {{ t('admin.accounts.bulkActions.retryNeedsCredentials') }}
        </p>
        <button
          type="button"
          data-test="bulk-operation-retry"
          class="btn btn-primary disabled:cursor-not-allowed disabled:opacity-60"
          :disabled="retryUnavailable"
          :aria-busy="retrying"
          @click="handleRetry"
        >
          <Icon v-if="retrying" name="refresh" size="sm" class="mr-2 animate-spin" />
          {{ retryLabel }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AccountBulkLoginTaskKey, AccountBulkOperationProgressItem } from '@/views/admin/accounts/useAccountBulkOperations'

const props = withDefaults(defineProps<{
  show: boolean
  item: AccountBulkOperationProgressItem | null
  retryCount?: number
  retryDisabled?: boolean
  retrying?: boolean
  retryNeedsCredentials?: boolean
}>(), {
  retryCount: 0,
  retryDisabled: true,
  retrying: false,
  retryNeedsCredentials: false
})

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'retry'): void
  (e: 'open-auth', taskKey: AccountBulkLoginTaskKey): void
}>()

const { t } = useI18n()
const retryLabel = computed(() => props.retrying
  ? t('admin.accounts.bulkActions.retrying')
  : t(props.item?.id === 'bulk-create' ? 'admin.accounts.bulkActions.retryFailedAndUnknown' : 'admin.accounts.bulkActions.retryFailed', { count: props.retryCount }))
const retryUnavailable = computed(() => {
  return !props.item || props.retryDisabled || props.retrying || props.retryCount <= 0 ||
    props.item.status === 'running' || props.item.status === 'needs_action'
})
const handleRetry = () => {
  if (!retryUnavailable.value) emit('retry')
}

const summary = computed(() => ({
  processed: props.item?.processed ?? 0,
  total: props.item?.total ?? 0,
  success: props.item?.success ?? 0,
  failed: props.item?.failed ?? 0,
  skipped: props.item?.skipped ?? 0,
  needsAction: props.item?.needsAction ?? 0,
  unknown: props.item?.unknown ?? 0
}))

const logRows = computed(() => {
  const rows = (props.item?.logs ?? []).map((log, sourceIndex) => ({ log, sourceIndex }))
  return [
    ...rows.filter(({ log }) => log.status === 'needs_action'),
    ...rows.filter(({ log }) => log.status !== 'needs_action')
  ]
})
const showUnknownCount = computed(() => props.item?.id === 'bulk-create' || summary.value.unknown > 0)

const openAuthorization = (taskKey: AccountBulkLoginTaskKey | undefined) => {
  if (taskKey != null) emit('open-auth', taskKey)
}

type LogStatus = NonNullable<AccountBulkOperationProgressItem['logs']>[number]['status']

const logDataTest = (status: LogStatus) => {
  if (status === 'running') return 'bulk-operation-log-running'
  if (status === 'error') return 'bulk-operation-log-error'
  if (status === 'needs_action') return 'bulk-operation-log-needs-action'
  if (status === 'skipped') return 'bulk-operation-log-skipped'
  if (status === 'unknown') return 'bulk-operation-log-unknown'
  return 'bulk-operation-log-success'
}

const logClass = (status: LogStatus) => {
  if (status === 'running') return 'bg-primary-50 text-primary-600 dark:bg-primary-900/20 dark:text-primary-300'
  if (status === 'error') return 'bg-red-50 text-red-600 dark:bg-red-900/20 dark:text-red-300'
  if (status === 'needs_action' || status === 'unknown') return 'bg-amber-50 text-amber-700 dark:bg-amber-900/20 dark:text-amber-200'
  if (status === 'skipped') return 'bg-slate-50 text-slate-600 dark:bg-slate-900/20 dark:text-slate-300'
  return 'bg-emerald-50 text-emerald-600 dark:bg-emerald-900/20 dark:text-emerald-300'
}

const logStatusLabel = (status: LogStatus, mode?: 'reauth' | 'create') => {
  if (status === 'running') return t(mode === 'create' ? 'admin.accounts.openaiLogin.batchCreate.running' : 'admin.accounts.bulkReauth.running')
  if (status === 'error') return t('admin.accounts.bulkActions.detailsError')
  if (status === 'needs_action') return t('admin.accounts.bulkReauth.needsAction')
  if (status === 'skipped') return t('admin.accounts.bulkReauth.skipped')
  if (status === 'unknown') return t('admin.accounts.openaiLogin.batchCreate.unknown')
  return t('admin.accounts.bulkActions.detailsSuccess')
}
</script>
