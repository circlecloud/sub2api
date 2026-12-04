<template>
  <div v-if="items.length > 0" class="space-y-3">
    <div
      v-for="item in items"
      :key="item.id"
      data-test="bulk-operation-progress-item"
      class="rounded-xl border px-4 py-3 text-sm shadow-sm"
      :class="{
        'border-primary-200 bg-primary-50 text-primary-800 dark:border-primary-700/40 dark:bg-primary-900/20 dark:text-primary-200': item.status === 'running',
        'border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-700/40 dark:bg-emerald-900/20 dark:text-emerald-200': item.status === 'success',
        'border-red-200 bg-red-50 text-red-800 dark:border-red-700/40 dark:bg-red-900/20 dark:text-red-200': item.status === 'error',
        'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-700/40 dark:bg-amber-900/20 dark:text-amber-200': item.status === 'needs_action' || item.status === 'unknown'
      }"
    >
      <div class="flex items-center justify-between gap-3">
        <span class="font-medium">{{ item.label }}</span>
        <div class="flex shrink-0 items-center gap-2">
          <span v-if="typeof item.total === 'number'" class="text-xs">
            {{ item.processed ?? 0 }}/{{ item.total }}
          </span>
          <button
            type="button"
            data-test="bulk-operation-view-details"
            class="rounded-lg bg-white/70 px-2 py-1 text-xs font-medium transition-colors hover:bg-white dark:bg-dark-800/50 dark:hover:bg-dark-700"
            @click="emit('view-details', item)"
          >
            {{ t('admin.accounts.bulkActions.viewDetails') }}
          </button>
          <button
            type="button"
            data-test="bulk-operation-dismiss"
            class="rounded-lg bg-white/70 px-2 py-1 text-xs font-medium transition-colors hover:bg-white dark:bg-dark-800/50 dark:hover:bg-dark-700"
            :aria-label="dismissLabel(item)"
            :title="dismissLabel(item)"
            @click="emit('dismiss', item)"
          >
            ×
          </button>
        </div>
      </div>
      <div v-if="typeof item.total === 'number'" class="mt-2 h-1.5 overflow-hidden rounded-full bg-white/70 dark:bg-dark-700/70">
        <div
          class="h-full rounded-full bg-current transition-all duration-300"
          :style="{ width: `${progressPercent(item)}%` }"
        />
      </div>
      <div v-if="item.message" class="mt-1 text-xs opacity-80">
        {{ item.message }}
      </div>
      <div v-if="(!item.message || item.status === 'needs_action' || showUnknownCount(item)) && (typeof item.success === 'number' || typeof item.failed === 'number' || typeof item.skipped === 'number' || typeof item.needsAction === 'number' || typeof item.unknown === 'number')" class="mt-1 flex flex-wrap gap-3 text-xs opacity-80">
        <span v-if="typeof item.success === 'number'">
          {{ t('admin.accounts.bulkActions.progressSuccess', { count: item.success }) }}
        </span>
        <span v-if="typeof item.failed === 'number'">
          {{ t('admin.accounts.bulkActions.progressFailed', { count: item.failed }) }}
        </span>
        <span v-if="typeof item.skipped === 'number'">
          {{ t('admin.accounts.bulkActions.progressSkipped', { count: item.skipped }) }}
        </span>
        <span v-if="typeof item.needsAction === 'number'">
          {{ t('admin.accounts.bulkReauth.progressNeedsAction', { count: item.needsAction }) }}
        </span>
        <span v-if="showUnknownCount(item)" data-test="bulk-operation-progress-unknown">
          {{ t('admin.accounts.openaiLogin.batchCreate.progressUnknown', { count: item.unknown }) }}
        </span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { AccountBulkOperationProgressItem } from '@/views/admin/accounts/useAccountBulkOperations'

const props = defineProps<{
  items: AccountBulkOperationProgressItem[]
  cancelableItem?: AccountBulkOperationProgressItem | null
}>()

const emit = defineEmits<{
  (e: 'view-details', item: AccountBulkOperationProgressItem): void
  (e: 'dismiss', item: AccountBulkOperationProgressItem): void
}>()

const { t } = useI18n()

const dismissLabel = (item: AccountBulkOperationProgressItem) =>
  t(item === props.cancelableItem ? 'admin.accounts.bulkReauth.cancelBatchAndClose' : 'common.close')

const showUnknownCount = (item: AccountBulkOperationProgressItem) => {
  return typeof item.unknown === 'number' && (item.id === 'bulk-create' || item.unknown > 0)
}

const progressPercent = (item: AccountBulkOperationProgressItem) => {
  if (!item.total || item.total <= 0) return 0
  return Math.max(0, Math.min(100, Math.round(((item.processed ?? 0) / item.total) * 100)))
}
</script>
