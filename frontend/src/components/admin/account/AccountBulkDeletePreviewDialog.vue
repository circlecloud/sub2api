<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.bulkActions.deleteFilteredTitle')"
    width="wide"
    :close-on-escape="!previewing && !confirming"
    @close="handleClose"
  >
    <div class="space-y-4 text-sm">
      <p class="text-gray-600 dark:text-gray-300">
        {{ t('admin.accounts.bulkActions.deleteFilteredDescription') }}
      </p>

      <div
        v-if="preview"
        data-test="account-delete-filtered-preview"
        class="rounded-xl border border-red-200 bg-red-50/70 px-4 py-3 dark:border-red-900/60 dark:bg-red-950/20"
      >
        <p class="text-base font-semibold text-red-700 dark:text-red-300">
          {{ t('admin.accounts.bulkActions.deleteFilteredMatched', { count: matchedCount }) }}
        </p>

        <dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-xs text-gray-700 dark:text-gray-300">
          <dt>{{ t('admin.accounts.bulkActions.deleteFilteredParents') }}</dt>
          <dd data-test="delete-filtered-parent-count">{{ parentCount }}</dd>
          <dt>{{ t('admin.accounts.bulkActions.deleteFilteredShadows') }}</dt>
          <dd data-test="delete-filtered-shadow-count">{{ shadowCount }}</dd>
          <dt>{{ t('admin.accounts.bulkActions.deleteFilteredGroups') }}</dt>
          <dd data-test="delete-filtered-group-count">{{ displaySummary('group_count') }}</dd>
          <dt>{{ t('admin.accounts.bulkActions.deleteFilteredScheduled') }}</dt>
          <dd data-test="delete-filtered-scheduled-count">{{ displaySummary('scheduled_count') }}</dd>
          <dt>{{ t('admin.accounts.bulkActions.deleteFilteredUsage') }}</dt>
          <dd data-test="delete-filtered-usage-count">{{ displaySummary('usage_count') }}</dd>
          <dt>{{ t('admin.accounts.bulkActions.deleteFilteredMonitor') }}</dt>
          <dd data-test="delete-filtered-monitor-count">{{ displaySummary('monitor_count') }}</dd>
        </dl>

        <p class="mt-3 rounded-lg bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:bg-amber-950/30 dark:text-amber-200">
          {{ t('admin.accounts.bulkActions.deleteFilteredUsageLogsRetained') }}
        </p>
        <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.bulkActions.deleteFilteredTokenHint') }}
        </p>
      </div>

      <p
        v-else
        data-test="account-delete-filtered-no-preview"
        class="rounded-xl border border-dashed border-gray-300 px-4 py-3 text-xs text-gray-500 dark:border-dark-600 dark:text-gray-400"
      >
        {{ t('admin.accounts.bulkActions.deleteFilteredNeedPreview') }}
      </p>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-3">
        <p v-if="previewError" data-test="account-delete-filtered-error" class="mr-auto text-xs text-red-600 dark:text-red-400">
          {{ previewError }}
        </p>
        <button type="button" class="btn btn-secondary" :disabled="previewing || confirming" @click="handleClose">
          {{ t('common.cancel') }}
        </button>
        <button
          type="button"
          data-test="account-delete-filtered-preview-action"
          class="btn btn-secondary"
          :disabled="previewing || confirming"
          @click="$emit('preview')"
        >
          {{ previewing ? t('admin.accounts.bulkActions.deleteFilteredPreviewing') : t('admin.accounts.bulkActions.deleteFilteredPreview') }}
        </button>
        <button
          type="button"
          data-test="account-delete-filtered-confirm"
          class="btn btn-danger"
          :disabled="!preview || previewing || confirming || matchedCount <= 0"
          @click="$emit('confirm')"
        >
          {{ confirming ? t('admin.accounts.bulkActions.deleteFilteredDeleting') : t('admin.accounts.bulkActions.deleteFilteredConfirm') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { AccountBatchDeletePreview } from '@/api/admin/accounts'

const props = withDefaults(defineProps<{
  show: boolean
  preview: AccountBatchDeletePreview | null
  previewing?: boolean
  confirming?: boolean
  previewError?: string
}>(), {
  previewing: false,
  confirming: false,
  previewError: ''
})

const emit = defineEmits<{
  (event: 'close'): void
  (event: 'preview'): void
  (event: 'confirm'): void
}>()

const { t } = useI18n()

const matchedCount = computed(() => Number(props.preview?.matched_count ?? 0))
const parentCount = computed(() => (
  props.preview?.accounts?.filter(account => !account.is_shadow).length ?? 0
))
const shadowCount = computed(() => Number(
  props.preview?.summary?.shadow_count ??
  props.preview?.accounts?.filter(account => account.is_shadow).length ??
  0
))

const summaryFallbackKeys = {
  group_count: 'admin.accounts.bulkActions.deleteFilteredGroupImpact',
  scheduled_count: 'admin.accounts.bulkActions.deleteFilteredScheduledImpact',
  usage_count: 'admin.accounts.bulkActions.deleteFilteredUsageImpact',
  monitor_count: 'admin.accounts.bulkActions.deleteFilteredMonitorImpact'
} as const

const displaySummary = (key: keyof typeof summaryFallbackKeys) => {
  const value = props.preview?.summary?.[key]
  return value == null ? t(summaryFallbackKeys[key]) : String(value)
}

const handleClose = () => {
  if (props.previewing || props.confirming) return
  emit('close')
}
</script>
