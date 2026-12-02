<template>
  <div ref="lastUsedFilterRef" class="relative w-full sm:w-80">
    <SplitTrigger
      class="w-full"
      :left-label="statusLabel"
      :right-label="rangeLabel"
      :left-open="showModeDropdown"
      :right-active="showDatePanel || currentLastUsedFilter === 'range'"
      :right-title="t('admin.accounts.lastUsedFilters.range')"
      trigger-test-id="account-last-used-filter-trigger"
      meta-test-id="last-used-range-trigger"
      @left-click="toggleModeDropdown"
      @right-click="toggleDatePanel"
    />

    <div
      v-if="showModeDropdown"
      data-test="last-used-mode-popover"
      class="absolute left-0 top-full z-30 mt-2 w-full rounded-xl border border-gray-200 bg-white p-3 shadow-xl dark:border-dark-600 dark:bg-dark-800"
      @click.stop
    >
      <div class="mb-3 text-xs text-gray-500 dark:text-dark-300">
        {{ t('admin.accounts.lastUsedFilters.range') }}
      </div>
      <div class="flex flex-wrap gap-2">
        <button
          type="button"
          data-test="last-used-mode-all"
          class="rounded-md border px-2.5 py-1 text-xs transition-colors"
          :class="currentMode === 'all'
            ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-500/10 dark:text-primary-300'
            : 'border-gray-200 text-gray-600 hover:border-primary-300 dark:border-dark-600 dark:text-dark-200'"
          @click="selectMode('all')"
        >
          {{ t('admin.accounts.lastUsedFilters.all') }}
        </button>
        <button
          type="button"
          data-test="last-used-mode-used"
          class="rounded-md border px-2.5 py-1 text-xs transition-colors"
          :class="currentMode === 'used'
            ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-500/10 dark:text-primary-300'
            : 'border-gray-200 text-gray-600 hover:border-primary-300 dark:border-dark-600 dark:text-dark-200'"
          @click="selectMode('used')"
        >
          {{ t('admin.accounts.lastUsedFilters.used') }}
        </button>
        <button
          type="button"
          data-test="last-used-mode-unused"
          class="rounded-md border px-2.5 py-1 text-xs transition-colors"
          :class="currentMode === 'unused'
            ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-500/10 dark:text-primary-300'
            : 'border-gray-200 text-gray-600 hover:border-primary-300 dark:border-dark-600 dark:text-dark-200'"
          @click="selectMode('unused')"
        >
          {{ t('admin.accounts.lastUsedFilters.unused') }}
        </button>
      </div>
    </div>

    <div
      v-if="showDatePanel"
      data-test="last-used-range-popover"
      class="absolute left-0 top-full z-30 mt-2 w-full rounded-xl border border-gray-200 bg-white p-3 shadow-xl dark:border-dark-600 dark:bg-dark-800"
      @click.stop
    >
      <DateRangePicker
        inline
        :start-date="draftStartDate"
        :end-date="draftEndDate"
        @update:startDate="updateDraftStartDate"
        @update:endDate="updateDraftEndDate"
        @change="applyDateRange"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import SplitTrigger from '@/components/common/SplitTrigger.vue'
import type { AccountTableParams } from '@/views/admin/accounts/query'

defineOptions({ name: 'AccountLastUsedFilterPopover' })

type AccountLastUsedFilterPatch = Partial<Pick<AccountTableParams, 'last_used_filter' | 'last_used_start_date' | 'last_used_end_date'>>
type AccountLastUsedFilterState = Pick<AccountTableParams, 'last_used_filter' | 'last_used_start_date' | 'last_used_end_date'>

const props = defineProps<{
  filters: Partial<AccountLastUsedFilterState>
}>()

const emit = defineEmits<{
  (e: 'update:filters', value: AccountLastUsedFilterPatch): void
  (e: 'change'): void
}>()

const { t, locale } = useI18n()

const lastUsedFilterRef = ref<HTMLElement | null>(null)
const showModeDropdown = ref(false)
const showDatePanel = ref(false)
const draftStartDate = ref('')
const draftEndDate = ref('')

const formatDateInput = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const getDefaultLastUsedRange = () => {
  const end = new Date()
  const start = new Date()
  start.setDate(start.getDate() - 6)
  return {
    start: formatDateInput(start),
    end: formatDateInput(end)
  }
}

const currentLastUsedFilter = computed(() => {
  const raw = props.filters.last_used_filter
  return typeof raw === 'string' ? raw : ''
})

const currentMode = computed<'all' | 'used' | 'unused'>(() => {
  if (currentLastUsedFilter.value === 'unused') return 'unused'
  if (currentLastUsedFilter.value === 'range') return 'used'
  return 'all'
})

const lastUsedStartDate = computed(() => {
  const raw = props.filters.last_used_start_date
  return typeof raw === 'string' ? raw : ''
})

const lastUsedEndDate = computed(() => {
  const raw = props.filters.last_used_end_date
  return typeof raw === 'string' ? raw : ''
})

const statusLabel = computed(() => {
  if (currentMode.value === 'unused') return t('admin.accounts.lastUsedFilters.unused')
  if (currentMode.value === 'used') return t('admin.accounts.lastUsedFilters.used')
  return t('admin.accounts.lastUsedFilters.all')
})

const formatPreviewDate = (value: string) => {
  if (!value) return ''
  const date = new Date(`${value}T00:00:00`)
  if (Number.isNaN(date.getTime())) return value
  const dateLocale = locale.value === 'zh' ? 'zh-CN' : 'en-US'
  return date.toLocaleDateString(dateLocale, { month: 'short', day: 'numeric' })
}

const rangeLabel = computed(() => {
  if (currentLastUsedFilter.value !== 'range' || !lastUsedStartDate.value || !lastUsedEndDate.value) {
    return t('admin.accounts.lastUsedFilters.range')
  }
  return `${formatPreviewDate(lastUsedStartDate.value)} - ${formatPreviewDate(lastUsedEndDate.value)}`
})

const syncDraftRange = () => {
  const fallbackRange = getDefaultLastUsedRange()
  draftStartDate.value = lastUsedStartDate.value || fallbackRange.start
  draftEndDate.value = lastUsedEndDate.value || fallbackRange.end
}

const emitPatch = (patch: AccountLastUsedFilterPatch) => {
  emit('update:filters', patch)
  emit('change')
}

const selectMode = (mode: 'all' | 'used' | 'unused') => {
  showModeDropdown.value = false
  showDatePanel.value = false

  if (mode === 'all') {
    emitPatch({
      last_used_filter: '',
      last_used_start_date: '',
      last_used_end_date: ''
    })
    return
  }

  if (mode === 'unused') {
    emitPatch({
      last_used_filter: 'unused',
      last_used_start_date: '',
      last_used_end_date: ''
    })
    return
  }

  syncDraftRange()
  emitPatch({
    last_used_filter: 'range',
    last_used_start_date: draftStartDate.value,
    last_used_end_date: draftEndDate.value
  })
}

const toggleModeDropdown = () => {
  showDatePanel.value = false
  showModeDropdown.value = !showModeDropdown.value
}

const toggleDatePanel = () => {
  showModeDropdown.value = false
  syncDraftRange()
  showDatePanel.value = !showDatePanel.value
}

const updateDraftStartDate = (value: string) => {
  draftStartDate.value = value
}

const updateDraftEndDate = (value: string) => {
  draftEndDate.value = value
}

const applyDateRange = (range: { startDate: string; endDate: string; preset: string | null }) => {
  void range.preset
  showDatePanel.value = false
  emitPatch({
    last_used_filter: 'range',
    last_used_start_date: range.startDate,
    last_used_end_date: range.endDate
  })
}

const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as Node | null
  if (!target) return
  if (lastUsedFilterRef.value && !lastUsedFilterRef.value.contains(target)) {
    showModeDropdown.value = false
    showDatePanel.value = false
  }
}

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
})

onUnmounted(() => {
  document.removeEventListener('click', handleClickOutside)
})
</script>
