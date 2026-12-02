<template>
  <div>
    <div class="flex items-center justify-between gap-4">
      <div class="min-w-0 flex-1">
        <label v-if="label" class="input-label mb-0">{{ label }}</label>
        <p v-if="description" class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{ description }}
        </p>
      </div>
      <button
        type="button"
        role="switch"
        :aria-checked="modelValue"
        :aria-label="label || description || 'OpenAI images backend scheduling toggle'"
        :disabled="disabled"
        @click="toggle"
        :class="[
          'relative inline-flex h-6 w-11 flex-shrink-0 rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
          modelValue ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600',
          disabled ? 'cursor-not-allowed opacity-60' : 'cursor-pointer'
        ]"
      >
        <span
          :class="[
            'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
            modelValue ? 'translate-x-5' : 'translate-x-0'
          ]"
        />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
interface Props {
  modelValue: boolean
  disabled?: boolean
  label?: string
  description?: string
}

const props = withDefaults(defineProps<Props>(), {
  disabled: false,
  label: '',
  description: ''
})

const emit = defineEmits<{
  (e: 'update:modelValue', value: boolean): void
}>()

const toggle = () => {
  if (props.disabled) return
  emit('update:modelValue', !props.modelValue)
}
</script>
