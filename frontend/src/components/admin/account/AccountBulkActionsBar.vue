<template>
  <div
    v-if="hasSelection"
    data-test="account-bulk-actions-bar"
    class="flex flex-col gap-3 rounded-lg bg-primary-50 p-3 dark:bg-primary-900/20 lg:flex-row lg:items-center lg:justify-between"
  >
    <div data-test="account-bulk-actions-summary" class="flex flex-wrap items-center gap-2">
      <span
        data-test="bulk-selection-summary"
        class="text-sm font-medium text-primary-900 dark:text-primary-100"
      >
        {{ t('admin.accounts.bulkActions.selected', { count: selectedIds.length }) }}
      </span>
      <button
        type="button"
        data-test="bulk-select-page"
        :disabled="disabled"
        class="text-xs font-medium text-primary-700 hover:text-primary-800 disabled:cursor-not-allowed disabled:opacity-60 dark:text-primary-300 dark:hover:text-primary-200"
        @click="emit('select-page')"
      >
        {{ t('admin.accounts.bulkActions.selectCurrentPage') }}
      </button>
      <span class="text-gray-300 dark:text-primary-800" aria-hidden="true">•</span>
      <button
        type="button"
        data-test="bulk-clear-selection"
        :disabled="disabled"
        class="text-xs font-medium text-primary-700 hover:text-primary-800 disabled:cursor-not-allowed disabled:opacity-60 dark:text-primary-300 dark:hover:text-primary-200"
        @click="emitClearSelected"
      >
        {{ t('admin.accounts.bulkActions.clear') }}
      </button>
    </div>

    <div v-if="hasSelection" data-test="account-bulk-actions-buttons" class="flex flex-wrap items-center gap-2">
      <button type="button" data-test="bulk-delete" :disabled="isSelectedDisabled" class="btn btn-danger btn-sm disabled:cursor-not-allowed disabled:opacity-60" @click="emit('delete')">
        {{ t('admin.accounts.bulkActions.delete') }}
      </button>
      <button type="button" data-test="bulk-reset-status" :disabled="isSelectedDisabled" class="btn btn-secondary btn-sm disabled:cursor-not-allowed disabled:opacity-60" @click="emit('reset-status')">
        {{ t('admin.accounts.bulkActions.resetStatus') }}
      </button>
      <button type="button" data-test="bulk-enable-scheduling" :disabled="isSelectedDisabled" class="btn btn-success btn-sm disabled:cursor-not-allowed disabled:opacity-60" @click="emit('toggle-schedulable', true)">
        {{ t('admin.accounts.bulkActions.enableScheduling') }}
      </button>
      <button type="button" data-test="bulk-disable-scheduling" :disabled="isSelectedDisabled" class="btn btn-warning btn-sm disabled:cursor-not-allowed disabled:opacity-60" @click="emit('toggle-schedulable', false)">
        {{ t('admin.accounts.bulkActions.disableScheduling') }}
      </button>
      <div ref="dropdownRef" class="relative inline-block">
        <button
          type="button"
          data-test="selected-bulk-operations-menu"
          :disabled="isSelectedDisabled"
          class="btn btn-primary btn-sm w-auto shrink-0 whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-60"
          aria-haspopup="menu"
          :aria-expanded="showOperationsDropdown"
          @click="toggleOperationsDropdown"
        >
          <span>{{ t('admin.accounts.bulkActions.menu') }}</span>
          <Icon name="chevronDown" size="sm" class="ml-1.5 shrink-0" />
        </button>

        <transition name="dropdown">
          <div
            v-if="showOperationsDropdown"
            ref="menuRef"
            data-test="selected-bulk-operations-dropdown"
            class="fixed z-50 origin-top-right overflow-y-auto break-words rounded-xl bg-white py-1 shadow-lg ring-1 ring-black/5 dark:bg-dark-800 [&_svg]:shrink-0 [&_span]:min-w-0"
            :style="dropdownStyle"
            role="menu"
          >
            <button
              type="button"
              data-test="bulk-edit-selected"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
              role="menuitem"
              @click="emitSelectedOperation('edit-selected')"
            >
              <Icon name="edit" size="sm" class="text-blue-600" />
              <span>{{ t('admin.accounts.bulkActions.editAccount') }}</span>
            </button>
            <button
              type="button"
              data-test="bulk-test-selected"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
              role="menuitem"
              @click="emitSelectedOperation('test-selected')"
            >
              <Icon name="play" size="sm" class="text-green-500" :stroke-width="2" />
              <span>{{ t('admin.accounts.bulkActions.testConnection') }}</span>
            </button>
            <button
              type="button"
              data-test="bulk-reauth-selected"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-blue-600 hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-60 dark:hover:bg-dark-700"
              role="menuitem"
              @click="emitSelectedOperation('reauth-selected')"
            >
              <Icon name="link" size="sm" />
              <span>{{ t('admin.accounts.reAuthorize') }}</span>
            </button>
            <button
              type="button"
              data-test="bulk-refresh-token"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-purple-600 hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-60 dark:hover:bg-dark-700"
              role="menuitem"
              @click="emitSelectedOperation('refresh-selected')"
            >
              <Icon name="refresh" size="sm" />
              <span>{{ t('admin.accounts.bulkActions.refreshToken') }}</span>
            </button>
            <button
              type="button"
              data-test="bulk-probe-upstream-billing"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-gray-700"
              role="menuitem"
              @click="emitSelectedOperation('probe-upstream-billing')"
            >
              <Icon name="refresh" size="sm" />
              <span>{{ t('admin.accounts.bulkActions.probeUpstreamBilling') }}</span>
            </button>
            <button
              type="button"
              data-test="bulk-refresh-usage-selected"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-sky-600 hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-60 dark:hover:bg-dark-700"
              role="menuitem"
              @click="emitSelectedOperation('refresh-usage-selected')"
            >
              <Icon name="refresh" size="sm" />
              <span>{{ t('admin.accounts.bulkActions.refreshUsageWindow') }}</span>
            </button>
            <button type="button" data-test="bulk-create-spark-shadow" :disabled="isSelectedDisabled" class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-amber-600 hover:bg-gray-100 dark:hover:bg-dark-700" role="menuitem" @click="emitSelectedOperation('create-spark-shadow')">
              <Icon name="sparkles" size="sm" />
              <span>{{ t('admin.accounts.createSparkShadow') }}</span>
            </button>
            <button type="button" data-test="bulk-create-excel-shadow" :disabled="isSelectedDisabled" class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700" role="menuitem" @click="emitSelectedOperation('create-excel-shadow')">
              <Icon name="sparkles" size="sm" />
              <span>{{ t('admin.accounts.createExcelShadow') }}</span>
            </button>
            <button
              type="button"
              data-test="bulk-set-privacy-selected"
              class="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700"
              role="menuitem"
              @click="emitSelectedOperation('set-privacy')"
            >
              <Icon name="shield" size="sm" />
              <span>{{ t('admin.accounts.bulkActions.setPrivacy') }}</span>
            </button>
          </div>
        </transition>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useAccountDropdownPosition } from '@/composables/useAccountDropdownPosition'

const props = withDefaults(defineProps<{
  selectedIds: number[]
  disabled?: boolean
}>(), {
  disabled: false
})

const emit = defineEmits<{
  (e: 'delete'): void
  (e: 'edit-selected'): void
  (e: 'test-selected'): void
  (e: 'reauth-selected'): void
  (e: 'clear-selected'): void
  (e: 'select-page'): void
  (e: 'toggle-schedulable', value: boolean): void
  (e: 'reset-status'): void
  (e: 'refresh-selected'): void
  (e: 'probe-upstream-billing'): void
  (e: 'refresh-usage-selected'): void
  (e: 'set-privacy'): void
  (e: 'create-spark-shadow'): void
  (e: 'create-excel-shadow'): void
}>()

const { t } = useI18n()
const dropdownRef = ref<HTMLElement | null>(null)
const showOperationsDropdown = ref(false)
const menuRef = ref<HTMLElement | null>(null)
const dropdownStyle = useAccountDropdownPosition(showOperationsDropdown, dropdownRef, { mode: 'content', menu: menuRef })
const hasSelection = computed(() => props.selectedIds.length > 0)
const isSelectedDisabled = computed(() => props.disabled || !hasSelection.value)

type SelectedBulkOperationEvent = 'edit-selected' | 'test-selected' | 'reauth-selected' | 'refresh-selected' | 'probe-upstream-billing' | 'refresh-usage-selected' | 'set-privacy' | 'create-spark-shadow' | 'create-excel-shadow'

const closeOperationsDropdown = () => {
  showOperationsDropdown.value = false
}

const toggleOperationsDropdown = () => {
  if (isSelectedDisabled.value) {
    closeOperationsDropdown()
    return
  }
  showOperationsDropdown.value = !showOperationsDropdown.value
}

const emitSelectedOperation = (event: SelectedBulkOperationEvent) => {
  if (isSelectedDisabled.value) {
    closeOperationsDropdown()
    return
  }

  closeOperationsDropdown()
  if (event === 'edit-selected') {
    emit('edit-selected')
    return
  }
  if (event === 'test-selected') {
    emit('test-selected')
    return
  }
  if (event === 'reauth-selected') {
    emit('reauth-selected')
    return
  }
  if (event === 'refresh-selected') {
    emit('refresh-selected')
    return
  }
  if (event === 'probe-upstream-billing') {
    emit('probe-upstream-billing')
    return
  }
  if (event === 'refresh-usage-selected') {
    emit('refresh-usage-selected')
    return
  }
  if (event === 'create-spark-shadow') {
    emit('create-spark-shadow')
    return
  }
  if (event === 'create-excel-shadow') {
    emit('create-excel-shadow')
    return
  }
  emit('set-privacy')
}

const emitClearSelected = () => {
  emit('clear-selected')
}

const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as Node | null
  if (target && dropdownRef.value && !dropdownRef.value.contains(target)) {
    closeOperationsDropdown()
  }
}

watch(isSelectedDisabled, (disabled) => {
  if (disabled) closeOperationsDropdown()
})

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
})

onBeforeUnmount(() => {
  document.removeEventListener('click', handleClickOutside)
})
</script>
