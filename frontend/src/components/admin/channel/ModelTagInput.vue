<template>
  <div class="relative">
    <!-- Tags display -->
    <div class="flex flex-wrap gap-1.5 rounded-lg border border-gray-200 bg-white p-2 dark:border-dark-600 dark:bg-dark-800 min-h-[2.5rem]">
      <span
        v-for="(model, idx) in models"
        :key="idx"
        class="inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-sm"
        :class="tagClass?.(model) ?? (disabledModels?.includes(model) ? 'bg-gray-100 text-gray-400 dark:bg-dark-700' : getPlatformTagClass(props.platform || ''))"
      >
        {{ model }}
        <slot name="actions" :model="model" />
        <button
          v-if="!readonly"
          type="button"
          @click="removeModel(idx)"
          class="ml-0.5 rounded-full p-0.5 hover:bg-primary-200 dark:hover:bg-primary-800"
        >
          <Icon name="x" size="xs" />
        </button>
      </span>
      <input
        v-if="!readonly"
        :id="inputId"
        ref="inputRef"
        v-model="inputValue"
        type="text"
        class="flex-1 min-w-[120px] border-none bg-transparent text-sm outline-none placeholder:text-gray-400 dark:text-white"
        :placeholder="models.length === 0 ? placeholder : ''"
        @keydown.enter="handleEnter"
        @keydown.tab="handleTab"
        @keydown.backspace="handleBackspace"
        @keydown.escape="suggestionsOpen = false"
        @paste="handlePaste"
        @focus="openSuggestions"
        @click="openSuggestions"
        @blur="handleBlur"
        @compositionstart="composing = true"
        @compositionend="composing = false"
      />
    </div>
    <div
      v-if="showSuggestions"
      data-testid="model-suggestions"
      class="absolute z-20 mt-1 max-h-56 w-full overflow-auto rounded-lg border border-gray-200 bg-white p-1 shadow-lg dark:border-dark-600 dark:bg-dark-800"
    >
      <div v-if="suggestionsLoading" class="px-2 py-1.5 text-xs text-gray-400">
        {{ t('admin.channels.form.loadingGroupModels', '正在加载关联分组模型...') }}
      </div>
      <template v-else>
        <button
          v-for="model in filteredSuggestedModels"
          :key="model"
          type="button"
          :data-testid="`model-suggestion-${model}`"
          class="block w-full rounded px-2 py-1.5 text-left text-xs hover:bg-gray-100 dark:hover:bg-dark-700"
          :class="getPlatformTagClass(props.platform || '')"
          @mousedown.prevent="addSuggestedModel(model)"
        >
          {{ model }}
        </button>
        <div v-if="filteredSuggestedModels.length === 0" class="px-2 py-1.5 text-xs text-gray-400">
          {{ t('admin.channels.form.noGroupModels', '当前关联分组暂无可选模型') }}
        </div>
      </template>
    </div>
    <p v-if="!readonly && !hideHint" class="mt-1 text-xs text-gray-400">
      {{ rawPaste ? t('admin.channels.form.modelsPlaceholder') : t('admin.channels.form.modelInputHint', 'Press Enter to add, supports paste for batch import.') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { getPlatformTagClass } from './types'

const { t } = useI18n()

const props = defineProps<{
  models: string[]
  inputId?: string
  preserveWhitespace?: boolean
  rawPaste?: boolean
  readonly?: boolean
  hideHint?: boolean
  disabledModels?: string[]
  tagClass?: (model: string) => string
  maxModels?: number
  placeholder?: string
  platform?: string
  suggestedModels?: string[]
  suggestionsLoading?: boolean
  restrictToSuggestions?: boolean
}>()

const emit = defineEmits<{
  'update:models': [models: string[]]
  'open:suggestions': []
}>()

const inputValue = ref('')
const composing = ref(false)
const inputRef = ref<HTMLInputElement>()
const suggestionsOpen = ref(false)

const filteredSuggestedModels = computed(() => {
  const keyword = inputValue.value.trim().toLowerCase()
  return (props.suggestedModels || [])
    .map(model => model.trim())
    .filter(Boolean)
    .filter((model, index, all) => all.indexOf(model) === index)
    .filter(model => !props.models.includes(model))
    .filter(model => !keyword || model.toLowerCase().includes(keyword))
})

const showSuggestions = computed(() => !props.readonly && suggestionsOpen.value && (props.restrictToSuggestions || props.suggestionsLoading || (props.suggestedModels || []).length > 0))

function canAdd(model: string) {
  return !props.readonly && (!props.restrictToSuggestions || (!props.suggestionsLoading && props.suggestedModels?.some(item => item.trim() === model)))
}

function normalizeInput(value: string) {
  return props.preserveWhitespace ? value : value.trim()
}

function addModel() {
  const val = normalizeInput(inputValue.value)
  if (composing.value || !val || !canAdd(val)) return
  if (!props.models.includes(val)) {
    emit('update:models', [...props.models, val].slice(0, props.maxModels))
  }
  inputValue.value = ''
}

function handleEnter(event: KeyboardEvent) {
  if (event.isComposing) return
  event.preventDefault()
  addModel()
}

function handleTab(event: KeyboardEvent) {
  const model = inputValue.value.trim()
  if (event.isComposing || !model || !canAdd(model)) return
  event.preventDefault()
  addModel()
}

function openSuggestions() {
  suggestionsOpen.value = true
  emit('open:suggestions')
}

function handleBlur() {
  addModel()
  window.setTimeout(() => {
    suggestionsOpen.value = false
  }, 100)
}

function addSuggestedModel(model: string) {
  const trimmed = model.trim()
  if (!trimmed || !canAdd(trimmed)) return
  if (!props.models.includes(trimmed)) {
    emit('update:models', [...props.models, trimmed].slice(0, props.maxModels))
  }
  inputValue.value = ''
  suggestionsOpen.value = false
}

function removeModel(idx: number) {
  const newModels = [...props.models]
  newModels.splice(idx, 1)
  emit('update:models', newModels)
}

function handleBackspace(event: KeyboardEvent) {
  if (event.isComposing) return
  if (inputValue.value === '' && props.models.length > 0) {
    removeModel(props.models.length - 1)
  }
}

function handlePaste(e: ClipboardEvent) {
  if (props.rawPaste) return
  e.preventDefault()
  const text = e.clipboardData?.getData('text') || ''
  const items = text.split(/[,\n;]+/).map(normalizeInput).filter(item => item && canAdd(item))
  if (items.length === 0) return
  const unique = [...new Set([...props.models, ...items])]
  emit('update:models', unique.slice(0, props.maxModels))
  inputValue.value = ''
}

function commitPending() {
  addModel()
  return !composing.value && inputValue.value.trim() === ''
}

defineExpose({
  commitPending,
  getDraft: () => inputValue.value !== '' || composing.value ? JSON.stringify([inputValue.value, composing.value]) : '',
})
</script>
