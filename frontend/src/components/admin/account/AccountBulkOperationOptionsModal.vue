<template>
  <BaseDialog
    :show="show"
    :title="title"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-4">
      <div class="rounded-xl border border-primary-200 bg-primary-50 px-4 py-3 text-primary-800 dark:border-primary-700/40 dark:bg-primary-900/20 dark:text-primary-200">
        <p class="text-sm font-medium" data-test="bulk-operation-description">
          {{ t('admin.accounts.bulkActions.operationOptionsDescription', { action: actionLabel, scope: scopeLabel }) }}
        </p>
        <dl class="mt-3 grid grid-cols-1 gap-2 text-sm sm:grid-cols-2">
          <div class="rounded-lg bg-white/70 px-3 py-2 dark:bg-dark-800/40">
            <dt class="text-xs text-primary-600 dark:text-primary-300">
              {{ t('admin.accounts.bulkActions.operationOptionsTargetLabel') }}
            </dt>
            <dd class="mt-0.5 font-medium text-primary-900 dark:text-primary-100" data-test="bulk-operation-scope-label">
              {{ scopeLabel }}
            </dd>
          </div>
          <div class="rounded-lg bg-white/70 px-3 py-2 dark:bg-dark-800/40">
            <dt class="text-xs text-primary-600 dark:text-primary-300">
              {{ t('admin.accounts.bulkActions.operationOptionsActionLabel') }}
            </dt>
            <dd class="mt-0.5 font-medium text-primary-900 dark:text-primary-100" data-test="bulk-operation-action-label">
              {{ actionLabel }}
            </dd>
          </div>
        </dl>
      </div>

      <div class="space-y-1.5">
        <label class="text-sm font-medium text-gray-700 dark:text-gray-300" for="bulk-operation-concurrency-input">
          {{ t('admin.accounts.bulkActions.operationOptionsConcurrencyLabel') }}
        </label>
        <input
          id="bulk-operation-concurrency-input"
          v-model.number="concurrency"
          data-test="bulk-operation-concurrency-input"
          type="number"
          min="1"
          :max="resolvedMaxConcurrency"
          class="input w-full"
          @blur="clampConcurrencyInput"
        />
        <div class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.bulkActions.operationOptionsConcurrencyHint', { default: resolvedDefaultConcurrency, max: resolvedMaxConcurrency }) }}
        </div>
      </div>

      <div class="rounded-xl border border-gray-200 bg-gray-50 px-4 py-3 text-xs text-gray-600 dark:border-dark-500 dark:bg-dark-700/60 dark:text-gray-300">
        {{ t('admin.accounts.bulkActions.operationOptionsScopeHint', { scope: scopeLabel, count: targetCount }) }}
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-3">
        <button
          type="button"
          data-test="bulk-operation-cancel"
          class="rounded-lg bg-gray-100 px-4 py-2 text-sm font-medium text-gray-700 transition-colors hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-300 dark:hover:bg-dark-500"
          @click="handleClose"
        >
          {{ t('common.cancel') }}
        </button>
        <button
          type="button"
          data-test="bulk-operation-start"
          class="rounded-lg bg-primary-500 px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-primary-600"
          @click="handleConfirm"
        >
          {{ t('admin.accounts.bulkActions.operationOptionsStart') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'

const DEFAULT_CONCURRENCY = 5
const DEFAULT_MAX_CONCURRENCY = 50

const props = withDefaults(defineProps<{
  show: boolean
  title: string
  scopeLabel: string
  actionLabel: string
  targetCount: number
  defaultConcurrency?: number
  maxConcurrency?: number
}>(), {
  defaultConcurrency: DEFAULT_CONCURRENCY,
  maxConcurrency: DEFAULT_MAX_CONCURRENCY
})

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'confirm', concurrency: number): void
}>()

const { t } = useI18n()
const concurrency = ref<number | string>(DEFAULT_CONCURRENCY)

const normalizeMaxConcurrency = (value: number | undefined) => {
  const numeric = Number(value)
  if (!Number.isFinite(numeric)) return DEFAULT_MAX_CONCURRENCY
  return Math.max(1, Math.trunc(numeric))
}

const resolvedMaxConcurrency = computed(() => normalizeMaxConcurrency(props.maxConcurrency))

const normalizeConcurrency = (value: number | string | undefined, fallback: number) => {
  const numeric = Number(value)
  const candidate = Number.isFinite(numeric) ? Math.trunc(numeric) : fallback
  return Math.max(1, Math.min(resolvedMaxConcurrency.value, candidate))
}

const resolvedDefaultConcurrency = computed(() => {
  return normalizeConcurrency(props.defaultConcurrency, DEFAULT_CONCURRENCY)
})

const clampConcurrencyInput = () => {
  concurrency.value = normalizeConcurrency(concurrency.value, resolvedDefaultConcurrency.value)
}

const handleClose = () => {
  emit('close')
}

const handleConfirm = () => {
  clampConcurrencyInput()
  emit('confirm', Number(concurrency.value))
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      concurrency.value = resolvedDefaultConcurrency.value
    }
  },
  { immediate: true }
)
</script>
