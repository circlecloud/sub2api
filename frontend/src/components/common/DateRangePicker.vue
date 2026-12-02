<template>
  <div :class="['relative min-w-0 max-w-full', props.inline && 'w-full']" ref="containerRef">
    <button
      v-if="!props.inline"
      ref="triggerRef"
      type="button"
      @click="toggle"
      :class="['date-picker-trigger', isOpen && 'date-picker-trigger-open']"
    >
      <span class="date-picker-icon">
        <Icon name="calendar" size="sm" />
      </span>
      <span class="date-picker-value">
        <template v-if="displayRange">
          <span class="date-picker-value-endpoint">{{ displayRange.start }}</span>
          <span v-if="displayRange.end" class="date-picker-value-endpoint">- {{ displayRange.end }}</span>
        </template>
        <template v-else>{{ displayValue }}</template>
      </span>
      <span class="date-picker-chevron">
        <Icon
          name="chevronDown"
          size="sm"
          :class="['transition-transform duration-200', isOpen && 'rotate-180']"
        />
      </span>
    </button>

    <div v-if="props.inline" class="date-picker-dropdown date-picker-dropdown-inline">
      <div class="date-picker-presets">
        <button
          v-for="preset in presets"
          :key="preset.value"
          @click="selectPreset(preset)"
          :class="['date-picker-preset', isPresetActive(preset) && 'date-picker-preset-active']"
        >
          {{ t(preset.labelKey) }}
        </button>
      </div>

      <div class="date-picker-divider"></div>

      <div :class="['date-picker-custom', props.showTime && 'date-picker-custom-time']">
        <label class="date-picker-field">
          <span class="date-picker-label">{{ t(props.showTime ? 'dates.startDateTime' : 'dates.startDate') }}</span>
          <input
            :type="props.showTime ? 'datetime-local' : 'date'"
            :step="props.showTime ? 60 : undefined"
            v-model="localStartDate"
            :max="localEndDate || maximumDate"
            class="date-picker-input"
            :aria-invalid="validationMessage ? true : undefined"
            @input="onDateChange"
            @change="onDateChange"
          />
        </label>
        <div class="date-picker-separator" aria-hidden="true">
          <Icon name="arrowRight" size="sm" class="text-gray-400" />
        </div>
        <label class="date-picker-field">
          <span class="date-picker-label">{{ t(props.showTime ? 'dates.endDateTime' : 'dates.endDate') }}</span>
          <input
            :type="props.showTime ? 'datetime-local' : 'date'"
            :step="props.showTime ? 60 : undefined"
            v-model="localEndDate"
            :min="localStartDate"
            :max="maximumDate"
            class="date-picker-input"
            :aria-invalid="validationMessage ? true : undefined"
            @input="onDateChange"
            @change="onDateChange"
          />
        </label>
      </div>
      <p v-if="validationMessage" class="date-picker-error" role="alert">{{ validationMessage }}</p>

      <div class="date-picker-actions">
        <button @click="apply" :disabled="!isRangeValid" class="date-picker-apply">
          {{ t('dates.apply') }}
        </button>
      </div>
    </div>

    <Teleport v-else to="body">
      <Transition name="date-picker-dropdown">
        <div v-if="isOpen" ref="dropdownRef" class="date-picker-dropdown" :style="dropdownStyle">
          <!-- Quick presets -->
          <div class="date-picker-presets">
            <button
              v-for="preset in presets"
              :key="preset.value"
              @click="selectPreset(preset)"
              :class="['date-picker-preset', isPresetActive(preset) && 'date-picker-preset-active']"
            >
              {{ t(preset.labelKey) }}
            </button>
          </div>

          <div class="date-picker-divider"></div>

          <!-- Custom date range inputs -->
          <div :class="['date-picker-custom', props.showTime && 'date-picker-custom-time']">
            <label class="date-picker-field">
              <span class="date-picker-label">{{ t(props.showTime ? 'dates.startDateTime' : 'dates.startDate') }}</span>
              <input
                :type="props.showTime ? 'datetime-local' : 'date'"
                :step="props.showTime ? 60 : undefined"
                v-model="localStartDate"
                :max="localEndDate || maximumDate"
                class="date-picker-input"
                :aria-invalid="validationMessage ? true : undefined"
                @input="onDateChange"
                @change="onDateChange"
              />
            </label>
            <div class="date-picker-separator" aria-hidden="true">
              <Icon name="arrowRight" size="sm" class="text-gray-400" />
            </div>
            <label class="date-picker-field">
              <span class="date-picker-label">{{ t(props.showTime ? 'dates.endDateTime' : 'dates.endDate') }}</span>
              <input
                :type="props.showTime ? 'datetime-local' : 'date'"
                :step="props.showTime ? 60 : undefined"
                v-model="localEndDate"
                :min="localStartDate"
                :max="maximumDate"
                class="date-picker-input"
                :aria-invalid="validationMessage ? true : undefined"
                @input="onDateChange"
                @change="onDateChange"
              />
            </label>
          </div>
          <p v-if="validationMessage" class="date-picker-error" role="alert">{{ validationMessage }}</p>

          <!-- Apply button -->
          <div class="date-picker-actions">
            <button @click="apply" :disabled="!isRangeValid" class="date-picker-apply">
              {{ t('dates.apply') }}
            </button>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted, type CSSProperties } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { getFloatingPanelPosition } from '@/utils/floatingPanel'

interface DatePreset {
  labelKey: string
  value: string
  getRange: () => { start: string; end: string }
}

interface Props {
  startDate: string
  endDate: string
  inline?: boolean
  showTime?: boolean
}

interface Emits {
  (e: 'update:startDate', value: string): void
  (e: 'update:endDate', value: string): void
  (e: 'change', range: { startDate: string; endDate: string; preset: string | null }): void
}

const props = withDefaults(defineProps<Props>(), {
  inline: false,
  showTime: false
})
const emit = defineEmits<Emits>()

const { t, locale } = useI18n()

const isOpen = ref(false)
const containerRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLElement | null>(null)
const dropdownRef = ref<HTMLElement | null>(null)
const dropdownStyle = ref<CSSProperties>({})
let visualViewport: VisualViewport | null = null
let resizeObserver: ResizeObserver | undefined
const localStartDate = ref(props.startDate)
const localEndDate = ref(props.endDate)
const activePreset = ref<string | null>(null)
const explicitPreset = ref<string | null>(null)

const clock = ref(Date.now())
let midnightTimer: ReturnType<typeof setTimeout> | undefined
const currentDate = () => new Date(clock.value)
const today = () => formatDateToString(currentDate())

// Preserve the existing next-day allowance in both input modes.
const maximumDate = computed(() => {
  const date = currentDate()
  date.setDate(date.getDate() + 1)
  return formatDateToString(date) + (props.showTime ? 'T23:59' : '')
})

const refreshClock = () => { clock.value = Date.now() }
const scheduleMidnightRefresh = () => {
  const now = new Date()
  const midnight = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1)
  midnightTimer = setTimeout(() => {
    refreshClock()
    scheduleMidnightRefresh()
  }, midnight.getTime() - now.getTime() + 1)
}

// Helper function to format date to YYYY-MM-DD using local timezone
const formatDateToString = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const formatDateTimeToString = (date: Date): string => {
  const hours = String(date.getHours()).padStart(2, '0')
  const minutes = String(date.getMinutes()).padStart(2, '0')
  return `${formatDateToString(date)}T${hours}:${minutes}`
}

// Round-trip every field: Date otherwise silently normalizes invalid days and DST gaps.
const parseLocalValue = (value: string, withTime = props.showTime): Date | null => {
  const pattern = withTime ? /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/ : /^\d{4}-\d{2}-\d{2}$/
  if (!pattern.test(value)) return null
  const date = new Date(`${value}${withTime ? ':00' : 'T00:00:00'}`)
  if (!Number.isFinite(date.getTime())) return null
  return (withTime ? formatDateTimeToString(date) : formatDateToString(date)) === value ? date : null
}

const isRangeValid = computed(() => {
  const start = parseLocalValue(localStartDate.value)
  const end = parseLocalValue(localEndDate.value)
  if (!start || !end) return false
  return props.showTime ? start < end : start <= end
})

const validationMessage = computed(() => {
  if (isRangeValid.value || !localStartDate.value || !localEndDate.value) return ''
  return t(props.showTime ? 'dates.invalidDateTimeRange' : 'dates.invalidDateRange')
})

const calendarPresets: DatePreset[] = [
  {
    labelKey: 'dates.today',
    value: 'today',
    getRange: () => {
      const t = today()
      return { start: t, end: t }
    }
  },
  {
    labelKey: 'dates.yesterday',
    value: 'yesterday',
    getRange: () => {
      const d = currentDate()
      d.setDate(d.getDate() - 1)
      const yesterday = formatDateToString(d)
      return { start: yesterday, end: yesterday }
    }
  },
  {
    labelKey: 'dates.last24Hours',
    value: 'last24Hours',
    getRange: () => {
      const end = currentDate()
      const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
      return {
        start: formatDateToString(start),
        end: formatDateToString(end)
      }
    }
  },
  {
    labelKey: 'dates.last7Days',
    value: '7days',
    getRange: () => {
      const end = today()
      const d = currentDate()
      d.setDate(d.getDate() - 6)
      const start = formatDateToString(d)
      return { start, end }
    }
  },
  {
    labelKey: 'dates.last14Days',
    value: '14days',
    getRange: () => {
      const end = today()
      const d = currentDate()
      d.setDate(d.getDate() - 13)
      const start = formatDateToString(d)
      return { start, end }
    }
  },
  {
    labelKey: 'dates.last30Days',
    value: '30days',
    getRange: () => {
      const end = today()
      const d = currentDate()
      d.setDate(d.getDate() - 29)
      const start = formatDateToString(d)
      return { start, end }
    }
  },
  {
    labelKey: 'dates.thisMonth',
    value: 'thisMonth',
    getRange: () => {
      const now = currentDate()
      const start = formatDateToString(new Date(now.getFullYear(), now.getMonth(), 1))
      return { start, end: today() }
    }
  },
  {
    labelKey: 'dates.lastMonth',
    value: 'lastMonth',
    getRange: () => {
      const now = currentDate()
      const start = formatDateToString(new Date(now.getFullYear(), now.getMonth() - 1, 1))
      const end = formatDateToString(new Date(now.getFullYear(), now.getMonth(), 0))
      return { start, end }
    }
  }
]

const presets: DatePreset[] = calendarPresets.map(preset => ({
  ...preset,
  getRange: () => {
    if (!props.showTime) return preset.getRange()
    if (preset.value === 'last24Hours') {
      const end = new Date(Math.floor(clock.value / 60_000) * 60_000)
      const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
      return { start: formatDateTimeToString(start), end: formatDateTimeToString(end) }
    }
    const range = preset.getRange()
    const end = parseLocalValue(range.end, false)!
    // Calendar presets include the entire final day, even when a local day is 23/25 hours.
    end.setDate(end.getDate() + 1)
    return { start: `${range.start}T00:00`, end: formatDateTimeToString(end) }
  }
}))

const formatDate = (dateStr: string): string => {
  if (props.showTime) return dateStr.replace('T', ' ')
  const date = parseLocalValue(dateStr, false)
  if (!date) return dateStr
  const dateLocale = locale.value === 'zh' ? 'zh-CN' : 'en-US'
  return date.toLocaleDateString(dateLocale, { month: 'short', day: 'numeric' })
}

const displayRange = computed(() => {
  if (activePreset.value || !localStartDate.value || !localEndDate.value) return null
  return {
    start: formatDate(localStartDate.value),
    end: localStartDate.value === localEndDate.value ? null : formatDate(localEndDate.value)
  }
})

const displayValue = computed(() => {
  const preset = presets.find(preset => preset.value === activePreset.value)
  if (preset) return t(preset.labelKey)
  return t(props.showTime ? 'dates.selectDateTimeRange' : 'dates.selectDateRange')
})

const isPresetActive = (preset: DatePreset): boolean => {
  return activePreset.value === preset.value
}

const selectPreset = (preset: DatePreset) => {
  refreshClock()
  const range = preset.getRange()
  localStartDate.value = range.start
  localEndDate.value = range.end
  activePreset.value = preset.value
  explicitPreset.value = preset.value
}

const recognizePreset = () => {
  // Matching local values only determines the highlight, not the user's preset intent.
  activePreset.value = null
  for (const preset of presets) {
    const range = preset.getRange()
    if (range.start === localStartDate.value && range.end === localEndDate.value) {
      activePreset.value = preset.value
      break
    }
  }
}

const onDateChange = () => {
  explicitPreset.value = null
  recognizePreset()
}

const toggle = () => {
  if (props.inline) return
  if (!isOpen.value) {
    refreshClock()
    onDateChange()
  }
  isOpen.value = !isOpen.value
}

const apply = () => {
  if (!isRangeValid.value) return
  emit('update:startDate', localStartDate.value)
  emit('update:endDate', localEndDate.value)
  emit('change', {
    startDate: localStartDate.value,
    endDate: localEndDate.value,
    preset: props.showTime ? explicitPreset.value : activePreset.value
  })
  explicitPreset.value = null
  if (!props.inline) {
    isOpen.value = false
  }
}

const handleClickOutside = (event: MouseEvent) => {
  if (props.inline) return
  const target = event.target as Node
  if (!containerRef.value?.contains(target) && !dropdownRef.value?.contains(target)) {
    isOpen.value = false
  }
}

const handleEscape = (event: KeyboardEvent) => {
  if (props.inline) return
  if (event.key === 'Escape' && isOpen.value) {
    isOpen.value = false
  }
}

const updateDropdownPosition = () => {
  if (!isOpen.value || props.inline || !triggerRef.value) return
  const viewport = window.visualViewport
  const viewportWidth = viewport?.width ?? (document.documentElement.clientWidth || window.innerWidth)
  const viewportHeight = viewport?.height ?? window.innerHeight
  const offsetLeft = viewport?.offsetLeft ?? 0
  const offsetTop = viewport?.offsetTop ?? 0
  const rect = triggerRef.value.getBoundingClientRect()
  const anchor = { top: rect.top - offsetTop, bottom: rect.bottom - offsetTop, right: rect.right - offsetLeft }
  // Size before measuring: native date inputs and container queries depend on the final width.
  const initialPosition = getFloatingPanelPosition(anchor, viewportWidth, viewportHeight)
  const dropdown = dropdownRef.value
  if (dropdown) dropdown.style.width = `${initialPosition.width}px`
  const contentHeight = dropdown ? dropdown.scrollHeight + dropdown.offsetHeight - dropdown.clientHeight : 0
  const position = getFloatingPanelPosition(anchor, viewportWidth, viewportHeight, {
    minComfortableHeight: contentHeight || 240
  })
  // Keep the chosen edge visible when scrolling moves the trigger outside the viewport.
  const edge = Math.max(16, Math.min(position.top ?? position.bottom ?? 16, viewportHeight - 16))
  const layoutHeight = document.documentElement.clientHeight || window.innerHeight
  dropdownStyle.value = {
    top: position.top == null ? 'auto' : `${offsetTop + edge}px`,
    bottom: position.bottom == null ? 'auto' : `${layoutHeight - offsetTop - viewportHeight + edge}px`,
    left: `${offsetLeft + position.left}px`,
    width: `${position.width}px`,
    maxHeight: `${Math.min(position.maxHeight, Math.max(0, viewportHeight - edge - 16))}px`
  }
}

const stopPositionTracking = () => {
  resizeObserver?.disconnect()
  visualViewport?.removeEventListener('resize', updateDropdownPosition)
  visualViewport?.removeEventListener('scroll', updateDropdownPosition)
  visualViewport = null
  window.removeEventListener('resize', updateDropdownPosition)
  window.removeEventListener('scroll', updateDropdownPosition, true)
  document.removeEventListener('click', handleClickOutside)
  document.removeEventListener('keydown', handleEscape)
}

watch([isOpen, dropdownRef], ([open, dropdown]) => {
  stopPositionTracking()
  if (!open || !dropdown || props.inline || !triggerRef.value) return
  updateDropdownPosition()
  visualViewport = window.visualViewport
  visualViewport?.addEventListener('resize', updateDropdownPosition)
  visualViewport?.addEventListener('scroll', updateDropdownPosition)
  window.addEventListener('resize', updateDropdownPosition)
  window.addEventListener('scroll', updateDropdownPosition, true)
  document.addEventListener('click', handleClickOutside)
  document.addEventListener('keydown', handleEscape)
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver ??= new ResizeObserver(updateDropdownPosition)
    resizeObserver.observe(triggerRef.value)
    resizeObserver.observe(dropdown)
  }
}, { flush: 'post' })

// Restore the applied range after dismissal, including parent updates from Apply.
watch(isOpen, (open) => {
  if (open) return
  localStartDate.value = props.startDate
  localEndDate.value = props.endDate
  onDateChange()
}, { flush: 'post' })

// Observe both endpoints together so parent updates never recognize a half-updated range.
watch(
  () => [props.startDate, props.endDate, props.showTime] as const,
  ([start, end]) => {
    localStartDate.value = start
    localEndDate.value = end
    refreshClock()
    onDateChange()
  }
)
watch(clock, recognizePreset)

onDateChange()
onMounted(scheduleMidnightRefresh)

onUnmounted(() => {
  stopPositionTracking()
  clearTimeout(midnightTimer)
})
</script>

<style scoped>
.date-picker-trigger {
  @apply flex max-w-full items-center gap-2;
  @apply rounded-lg px-3 py-2 text-sm;
  @apply bg-white dark:bg-dark-800;
  @apply border border-gray-200 dark:border-dark-600;
  @apply text-gray-700 dark:text-gray-300;
  @apply transition-all duration-200;
  @apply focus:border-primary-500 focus:outline-none focus:ring-2 focus:ring-primary-500/30;
  @apply hover:border-gray-300 dark:hover:border-dark-500;
  @apply cursor-pointer;
}

.date-picker-trigger-open {
  @apply border-primary-500 ring-2 ring-primary-500/30;
}

.date-picker-icon {
  @apply shrink-0 text-gray-400 dark:text-dark-400;
}

.date-picker-value {
  @apply flex min-w-0 flex-wrap gap-x-1 text-left font-medium;
}

.date-picker-value-endpoint {
  white-space: nowrap;
}

.date-picker-chevron {
  @apply shrink-0 text-gray-400 dark:text-dark-400;
}

.date-picker-dropdown {
  container-type: inline-size;
  @apply fixed z-[100];
  @apply bg-white dark:bg-dark-800;
  @apply rounded-xl;
  @apply border border-gray-200 dark:border-dark-700;
  @apply shadow-lg shadow-black/10 dark:shadow-black/30;
  @apply overflow-y-auto;
}

.date-picker-dropdown-inline {
  @apply static w-full min-w-0 max-w-full rounded-none border-0 bg-transparent shadow-none;
}

.date-picker-presets {
  @apply grid grid-cols-2 gap-1 p-2;
}

.date-picker-preset {
  @apply rounded-md px-3 py-1.5 text-xs font-medium;
  @apply text-gray-600 dark:text-gray-400;
  @apply hover:bg-gray-100 dark:hover:bg-dark-700;
  @apply transition-colors duration-150;
}

.date-picker-preset-active {
  @apply bg-primary-100 dark:bg-primary-900/30;
  @apply text-primary-700 dark:text-primary-300;
}

.date-picker-divider {
  @apply border-t border-gray-100 dark:border-dark-700;
}

.date-picker-custom {
  @apply grid grid-cols-1 items-start gap-2 p-3;
}

.date-picker-field {
  @apply block min-w-0 w-full;
}

.date-picker-label {
  @apply mb-1 block text-xs font-medium text-gray-500 dark:text-gray-400;
}

.date-picker-input {
  min-inline-size: 100%;
  white-space: nowrap;
  @apply block box-border h-[34px] w-full max-w-full appearance-none rounded-md px-2 py-1.5 text-sm;
  @apply bg-gray-50 dark:bg-dark-700;
  @apply border border-gray-200 dark:border-dark-600;
  @apply text-gray-900 dark:text-gray-100;
  @apply focus:border-primary-500 focus:outline-none focus:ring-2 focus:ring-primary-500/30;
}

/* Keep native date/time fields on a single line, including iOS WebKit. */
.date-picker-input::-webkit-datetime-edit,
.date-picker-input::-webkit-datetime-edit-fields-wrapper {
  white-space: nowrap;
}

.date-picker-input::-webkit-date-and-time-value {
  display: block;
  white-space: nowrap;
  text-align: left;
}

.date-picker-input::-webkit-calendar-picker-indicator {
  @apply cursor-pointer opacity-60 hover:opacity-100;
  filter: invert(0.5);
}

.dark .date-picker-input::-webkit-calendar-picker-indicator {
  filter: none;
}

.date-picker-separator {
  @apply hidden items-end justify-center self-stretch pb-2;
}

/* Use the panel's actual width, not the viewport: inline panels may be much narrower. */
@container (min-width: 440px) {
  .date-picker-custom:not(.date-picker-custom-time) {
    grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
  }

  .date-picker-custom:not(.date-picker-custom-time) .date-picker-separator {
    display: flex;
  }
}

@container (min-width: 580px) {
  .date-picker-custom-time {
    grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
  }

  .date-picker-custom-time .date-picker-separator {
    display: flex;
  }
}

.date-picker-error {
  @apply px-3 pb-2 text-xs text-red-600 dark:text-red-400;
}

.date-picker-actions {
  @apply sticky bottom-0 z-10 flex justify-end bg-white p-2 pt-0 dark:bg-dark-800;
}

.date-picker-dropdown-inline .date-picker-actions {
  @apply static bg-transparent;
}

.date-picker-apply {
  @apply rounded-lg px-4 py-1.5 text-sm font-medium;
  @apply bg-primary-600 text-white;
  @apply hover:bg-primary-700;
  @apply transition-colors duration-150;
  @apply disabled:cursor-not-allowed disabled:opacity-50;
}

/* Dropdown animation */
.date-picker-dropdown-enter-active,
.date-picker-dropdown-leave-active {
  transition: all 0.2s ease;
}

.date-picker-dropdown-enter-from,
.date-picker-dropdown-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}
</style>
