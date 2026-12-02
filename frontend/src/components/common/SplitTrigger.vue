<template>
  <div :class="['split-trigger-root', !showRightSegment && 'split-trigger-root-single']">
    <button
      type="button"
      :data-test="triggerTestId"
      :class="[
        'split-trigger-left',
        !showRightSegment && 'split-trigger-left-single',
        isLeftOpen && 'split-trigger-left-open',
        isLeftDisabled && 'split-trigger-left-disabled'
      ]"
      :disabled="isLeftDisabled"
      :aria-expanded="isLeftOpen"
      :title="leftTitle"
      @click="handleLeftClick"
    >
      <span class="split-trigger-value">
        <slot>
          <slot name="left">
            {{ resolvedLeftLabel }}
          </slot>
        </slot>
      </span>
      <span class="split-trigger-icon">
        <Icon
          name="chevronDown"
          size="md"
          :class="['transition-transform duration-200', isLeftOpen && 'rotate-180']"
        />
      </span>
    </button>
    <button
      v-if="showRightSegment"
      type="button"
      :data-test="metaTestId"
      :class="[
        'split-trigger-right',
        isRightActive && 'split-trigger-right-active',
        isRightDisabled && 'split-trigger-right-disabled'
      ]"
      :disabled="isRightDisabled"
      :title="rightTitle"
      @click.stop="handleRightClick"
    >
      <span class="split-trigger-value">
        <slot name="meta">
          <slot name="right">
            {{ resolvedRightLabel }}
          </slot>
        </slot>
      </span>
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import Icon from '@/components/icons/Icon.vue'

defineOptions({ name: 'SplitTrigger' })

const props = withDefaults(defineProps<{
  label?: string
  metaLabel?: string
  disabled?: boolean
  metaDisabled?: boolean
  showMeta?: boolean
  triggerTestId?: string
  metaTestId?: string
  leftLabel?: string
  rightLabel?: string
  leftOpen?: boolean
  leftDisabled?: boolean
  rightActive?: boolean
  rightDisabled?: boolean
  leftTitle?: string
  rightTitle?: string
}>(), {
  label: '',
  metaLabel: '',
  disabled: false,
  metaDisabled: false,
  showMeta: true,
  triggerTestId: undefined,
  metaTestId: undefined,
  leftLabel: undefined,
  rightLabel: undefined,
  leftOpen: false,
  leftDisabled: false,
  rightActive: false,
  rightDisabled: false,
  leftTitle: '',
  rightTitle: ''
})

const emit = defineEmits<{
  (e: 'click', event: MouseEvent): void
  (e: 'meta-click', event: MouseEvent): void
  (e: 'left-click', event: MouseEvent): void
  (e: 'right-click', event: MouseEvent): void
}>()

const resolvedLeftLabel = computed(() => props.leftLabel ?? props.label)
const resolvedRightLabel = computed(() => props.rightLabel ?? props.metaLabel)
const showRightSegment = computed(() => props.showMeta)
const isLeftOpen = computed(() => props.leftOpen)
const isLeftDisabled = computed(() => props.disabled || props.leftDisabled)
const isRightActive = computed(() => props.rightActive)
const isRightDisabled = computed(() => props.disabled || props.metaDisabled || props.rightDisabled)

const handleLeftClick = (event: MouseEvent) => {
  emit('click', event)
  emit('left-click', event)
}

const handleRightClick = (event: MouseEvent) => {
  emit('meta-click', event)
  emit('right-click', event)
}
</script>

<style scoped>
.split-trigger-root {
  @apply grid w-full grid-cols-2 overflow-hidden rounded-xl;
  @apply bg-white dark:bg-dark-800;
  @apply border border-gray-200 dark:border-dark-600;
  @apply text-gray-900 dark:text-gray-100;
  @apply shadow-sm;
}

.split-trigger-root-single {
  @apply grid-cols-1;
}

.split-trigger-left,
.split-trigger-right {
  @apply flex min-w-0 items-center justify-between gap-2;
  @apply px-4 py-2.5 text-sm;
  @apply transition-all duration-200;
  @apply focus:border-primary-500 focus:outline-none focus:ring-2 focus:ring-primary-500/30;
}

.split-trigger-left {
  @apply cursor-pointer border-r border-gray-200 dark:border-dark-600;
  @apply hover:border-gray-300 dark:hover:border-dark-500;
}

.split-trigger-left-single {
  @apply border-r-0;
}

.split-trigger-left-open {
  @apply bg-primary-50/70 ring-2 ring-primary-500/30 dark:bg-dark-700/70;
}

.split-trigger-left-disabled {
  @apply cursor-not-allowed bg-gray-100 opacity-60 dark:bg-dark-900;
}

.split-trigger-right {
  @apply cursor-pointer justify-center;
  @apply hover:bg-gray-50 dark:hover:bg-dark-700;
}

.split-trigger-right-active {
  @apply bg-primary-500/10 text-primary-700 hover:bg-primary-500/15 dark:text-primary-300;
}

.split-trigger-right-disabled {
  @apply cursor-not-allowed bg-gray-50 text-gray-400 dark:bg-dark-900 dark:text-dark-400;
}

.split-trigger-value {
  @apply flex-1 truncate text-left;
}

.split-trigger-icon {
  @apply flex-shrink-0 text-gray-400 dark:text-dark-400;
}
</style>
