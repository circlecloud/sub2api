<template>
  <section class="space-y-4" data-testid="temp-unsched-fields">
    <div v-if="!conditionScene" class="mb-3 flex items-center justify-between">
      <div>
        <label class="input-label mb-0">{{ t('admin.accounts.tempUnschedulable.title') }}</label>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.tempUnschedulable.hint') }}
        </p>
      </div>
      <Toggle v-if="!hideEnabledToggle" data-testid="temp-unsched-toggle" :aria-label="t('admin.accounts.tempUnschedulable.title')" :model-value="enabled" @update:model-value="emit('update:enabled', $event)" />
    </div>
    <div v-if="enabled" class="space-y-3">
      <div v-if="!conditionScene" class="rounded-lg bg-blue-50 p-3 dark:bg-blue-900/20">
        <p class="text-xs text-blue-700 dark:text-blue-400">
          <Icon name="exclamationTriangle" size="sm" class="mr-1 inline" :stroke-width="2" />
          {{ t('admin.accounts.tempUnschedulable.notice') }}
        </p>
      </div>
      <div v-if="!conditionScene" class="flex flex-wrap gap-2">
        <button
          v-for="preset in presets"
          :key="preset.key"
          type="button"
          class="rounded-lg bg-gray-100 px-3 py-1.5 text-xs font-medium text-gray-600 transition-colors hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-300 dark:hover:bg-dark-500"
          :data-testid="`temp-unsched-preset-${preset.key}`"
          @click="add(preset.rule)"
        >
          + {{ t(`admin.accounts.tempUnschedulable.presets.${preset.key}Label`) }}
        </button>
      </div>
      <div v-if="modelValue.length > 0" class="space-y-3">
        <div
          v-for="(rule, index) in modelValue"
          :key="getRuleKey(rule)"
          class="rounded-lg border border-gray-200 p-3 dark:border-dark-600"
          :data-testid="`temp-unsched-rule-${index}`"
        >
          <div class="mb-2 flex items-center justify-between">
            <span class="text-xs font-medium text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.tempUnschedulable.ruleIndex', { index: index + 1 }) }}
            </span>
            <div class="flex items-center gap-2">
              <button
                type="button"
                :disabled="index === 0"
                :aria-label="t('admin.accounts.bulkEdit.moveUp')"
                class="rounded p-1 text-gray-400 transition-colors hover:text-gray-600 disabled:cursor-not-allowed disabled:opacity-40 dark:hover:text-gray-200"
                @click="move(index, -1)"
              >
                <Icon name="chevronUp" size="sm" :stroke-width="2" />
              </button>
              <button
                type="button"
                :disabled="index === modelValue.length - 1"
                :aria-label="t('admin.accounts.bulkEdit.moveDown')"
                class="rounded p-1 text-gray-400 transition-colors hover:text-gray-600 disabled:cursor-not-allowed disabled:opacity-40 dark:hover:text-gray-200"
                @click="move(index, 1)"
              >
                <Icon name="chevronDown" size="sm" :stroke-width="2" />
              </button>
              <button
                type="button"
                :aria-label="t('common.delete')"
                class="rounded p-1 text-red-500 transition-colors hover:text-red-600"
                @click="remove(index)"
              >
                <Icon name="x" size="sm" :stroke-width="2" />
              </button>
            </div>
          </div>
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label :for="fieldId(rule, 'error-code')" class="input-label">{{ t('admin.accounts.tempUnschedulable.errorCode') }}</label>
              <input
                :id="fieldId(rule, 'error-code')"
                :value="rule.error_code"
                type="text"
                :placeholder="t('admin.accounts.tempUnschedulable.errorCodePlaceholder')"
                :aria-describedby="fieldId(rule, 'error-code-hint')"
                class="input"
                :data-testid="`temp-unsched-error-code-${index}`"
                @input="update(index, 'error_code', ($event.target as HTMLInputElement).value)"
              />
              <p :id="fieldId(rule, 'error-code-hint')" class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ conditionScene ? conditionText('errorCodeHint') : t('admin.accounts.tempUnschedulable.errorCodeHint') }}
              </p>
            </div>
            <div>
              <label :for="fieldId(rule, 'duration')" class="input-label">{{ t('admin.accounts.tempUnschedulable.durationMinutes') }}</label>
              <input
                :id="fieldId(rule, 'duration')"
                :value="rule.duration_minutes"
                type="number"
                min="1"
                :max="conditionScene ? 1440 : undefined"
                :placeholder="t('admin.accounts.tempUnschedulable.durationPlaceholder')"
                class="input"
                :data-testid="`temp-unsched-duration-${index}`"
                @input="update(index, 'duration_minutes', ($event.target as HTMLInputElement).value === '' ? null : Number(($event.target as HTMLInputElement).value))"
              />
            </div>
            <template v-if="conditionScene">
              <label class="input-label" :for="fieldId(rule, 'window')">{{ conditionText('windowMinutes') }}
                <input :id="fieldId(rule, 'window')" :value="rule.window_minutes" type="number" min="1" max="1440" class="input mt-1" :data-testid="`temp-unsched-window-${index}`" @input="update(index, 'window_minutes', ($event.target as HTMLInputElement).value === '' ? null : Number(($event.target as HTMLInputElement).value))" />
              </label>
              <label class="input-label" :for="fieldId(rule, 'threshold')">{{ conditionText('threshold') }}
                <input :id="fieldId(rule, 'threshold')" :value="rule.threshold" type="number" min="1" max="1000" class="input mt-1" :data-testid="`temp-unsched-threshold-${index}`" @input="update(index, 'threshold', ($event.target as HTMLInputElement).value === '' ? null : Number(($event.target as HTMLInputElement).value))" />
              </label>
              <div class="sm:col-span-2">
                <label class="input-label" :for="fieldId(rule, 'on-trigger')">{{ conditionText('onTrigger') }}</label>
                <Select :id="fieldId(rule, 'on-trigger')" :model-value="rule.on_trigger ?? 'continue'" :options="onTriggerOptions" :aria-label="conditionText('onTrigger')" class="mt-1" :data-testid="`temp-unsched-on-trigger-${index}`" @update:model-value="update(index, 'on_trigger', $event as 'continue' | 'pause')" />
              </div>
            </template>
            <div class="sm:col-span-2">
              <p :id="fieldId(rule, 'scope-label')" class="input-label">{{ t('admin.accounts.tempUnschedulable.scope') }}</p>
              <div
                class="grid grid-cols-1 gap-2 sm:grid-cols-2"
                role="radiogroup"
                :aria-labelledby="fieldId(rule, 'scope-label')"
                :aria-describedby="conditionScene ? undefined : fieldId(rule, 'scope-hint')"
                :data-testid="`temp-unsched-scope-${index}`"
              >
                <label
                  v-for="option in scopeOptions"
                  :key="option.value"
                  :for="fieldId(rule, `scope-${option.value}`)"
                  :class="[
                    'flex cursor-pointer items-center gap-3 rounded-lg border-2 p-3 text-left transition-all focus-within:ring-2 focus-within:ring-primary-500 focus-within:ring-offset-2 dark:focus-within:ring-offset-dark-800',
                    getScope(rule) === option.value
                      ? 'border-primary-500 bg-primary-50 dark:bg-primary-900/20'
                      : 'border-gray-200 hover:border-gray-400 dark:border-dark-600 dark:hover:border-gray-600'
                  ]"
                >
                  <input
                    :id="fieldId(rule, `scope-${option.value}`)"
                    type="radio"
                    :name="fieldId(rule, 'scope')"
                    :value="option.value"
                    :checked="getScope(rule) === option.value"
                    :aria-labelledby="fieldId(rule, `scope-${option.value}-label`)"
                    :aria-describedby="fieldId(rule, `scope-${option.value}-description`)"
                    :data-testid="`temp-unsched-scope-${option.value}-${index}`"
                    class="sr-only"
                    @change="update(index, 'scope', option.value)"
                    @keydown="onScopeKeydown($event, index)"
                  />
                  <span
                    aria-hidden="true"
                    :class="[
                      'flex h-4 w-4 shrink-0 items-center justify-center rounded-full border-2',
                      getScope(rule) === option.value ? 'border-primary-500' : 'border-gray-300 dark:border-dark-500'
                    ]"
                  >
                    <span v-if="getScope(rule) === option.value" class="h-1.5 w-1.5 rounded-full bg-primary-500" />
                  </span>
                  <span>
                    <span :id="fieldId(rule, `scope-${option.value}-label`)" class="block text-sm font-medium text-gray-900 dark:text-white">{{ option.label }}</span>
                    <span :id="fieldId(rule, `scope-${option.value}-description`)" class="text-xs text-gray-500 dark:text-gray-400">{{ option.description }}</span>
                  </span>
                </label>
              </div>
              <p v-if="!conditionScene" :id="fieldId(rule, 'scope-hint')" class="input-hint">{{ t('admin.accounts.tempUnschedulable.scopeHint') }}</p>
            </div>
            <div class="sm:col-span-2">
              <label :for="fieldId(rule, 'keywords')" class="input-label">{{ t('admin.accounts.tempUnschedulable.keywords') }}</label>
              <input
                :id="fieldId(rule, 'keywords')"
                :value="rule.keywords"
                type="text"
                :placeholder="t('admin.accounts.tempUnschedulable.keywordsPlaceholder')"
                :aria-describedby="fieldId(rule, 'keywords-hint')"
                class="input"
                :data-testid="`temp-unsched-keywords-${index}`"
                @input="update(index, 'keywords', ($event.target as HTMLInputElement).value)"
              />
              <p :id="fieldId(rule, 'keywords-hint')" class="input-hint">{{ t('admin.accounts.tempUnschedulable.keywordsHint') }}</p>
            </div>
            <div class="sm:col-span-2">
              <label :for="fieldId(rule, 'description')" class="input-label">{{ t('admin.accounts.tempUnschedulable.description') }}</label>
              <input
                :id="fieldId(rule, 'description')"
                :value="rule.description"
                type="text"
                :placeholder="t('admin.accounts.tempUnschedulable.descriptionPlaceholder')"
                class="input"
                :data-testid="`temp-unsched-description-${index}`"
                @input="update(index, 'description', ($event.target as HTMLInputElement).value)"
              />
            </div>
          </div>
        </div>
      </div>
      <button
        type="button"
        class="w-full rounded-lg border-2 border-dashed border-gray-300 px-4 py-2 text-sm text-gray-600 transition-colors hover:border-gray-400 hover:text-gray-700 dark:border-dark-500 dark:text-gray-400 dark:hover:border-dark-400 dark:hover:text-gray-300"
        data-testid="temp-unsched-add"
        :disabled="conditionScene && modelValue.length >= 20"
        @click="add()"
      >
        <svg class="mr-1 inline h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" aria-hidden="true">
          <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4" />
        </svg>
        {{ t('admin.accounts.tempUnschedulable.addRule') }}
      </button>
    </div>
  </section>
</template>
<script setup lang="ts">
import { computed, toRaw, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import { defaultIntelligenceConditionForm, type TempUnschedRuleForm } from '@/utils/tempUnschedRules'
const props = defineProps<{ enabled: boolean; modelValue: TempUnschedRuleForm[]; hideEnabledToggle?: boolean; scene?: 'temporary' | 'intelligence' }>()
const emit = defineEmits<{ 'update:enabled': [boolean]; 'update:modelValue': [TempUnschedRuleForm[]] }>()
const { t } = useI18n()
const conditionScene = computed(() => props.scene === 'intelligence')
const conditionText = (key: string) => t(`admin.settings.openaiIntelligenceDetection.conditions.${key}`)
const onTriggerOptions = computed(() => [
  { value: 'continue', label: conditionText('continue') },
  { value: 'pause', label: conditionText('pause') },
])
const instanceId = useId()
const scopeOptions = computed(() => [
  { value: 'model' as const, label: t('admin.accounts.tempUnschedulable.scopeModel'), description: conditionScene.value ? conditionText('scopeModelDesc') : t('admin.accounts.tempUnschedulable.scopeModelDesc') },
  { value: 'account' as const, label: t('admin.accounts.tempUnschedulable.scopeAccount'), description: conditionScene.value ? conditionText('scopeAccountDesc') : t('admin.accounts.tempUnschedulable.scopeAccountDesc') }
])
const ruleKeys = new WeakMap<TempUnschedRuleForm, number>()
let nextKey = 0
function getRuleKey(rule: TempUnschedRuleForm) {
  const raw = toRaw(rule)
  if (!ruleKeys.has(raw)) ruleKeys.set(raw, nextKey++)
  return ruleKeys.get(raw)!
}
function fieldId(rule: TempUnschedRuleForm, field: string) {
  return `${instanceId}-${getRuleKey(rule)}-${field}`
}
function getScope(rule: TempUnschedRuleForm) {
  return rule.scope ?? (conditionScene.value || rule.error_code === 401 ? 'account' : 'model')
}
function onScopeKeydown(event: KeyboardEvent, index: number) {
  const input = event.target as HTMLInputElement
  if (input.matches(':disabled')) return
  let scope: 'model' | 'account'
  switch (event.key) {
    case 'ArrowLeft':
    case 'ArrowRight':
    case 'ArrowUp':
    case 'ArrowDown':
      scope = input.value === 'model' ? 'account' : 'model'
      break
    case 'Home':
      scope = 'model'
      break
    case 'End':
      scope = 'account'
      break
    default:
      return
  }
  event.preventDefault()
  input.closest('[role="radiogroup"]')?.querySelector<HTMLInputElement>(`input[value="${scope}"]`)?.focus()
  if (scope !== getScope(props.modelValue[index])) update(index, 'scope', scope)
}
const presets = computed(() => [
  { key: 'transport', rule: { error_code: 0, keywords: 'timeout, connection, tls, dns, proxy', duration_minutes: 10, description: t('admin.accounts.tempUnschedulable.presets.transportDesc') } },
  { key: 'overload', rule: { error_code: 529, keywords: 'overloaded, too many', duration_minutes: 60, description: t('admin.accounts.tempUnschedulable.presets.overloadDesc') } },
  { key: 'rateLimit', rule: { error_code: 429, keywords: 'rate limit, too many requests', duration_minutes: 10, description: t('admin.accounts.tempUnschedulable.presets.rateLimitDesc') } },
  { key: 'unavailable', rule: { error_code: 503, keywords: 'unavailable, maintenance', duration_minutes: 30, description: t('admin.accounts.tempUnschedulable.presets.unavailableDesc') } }
])
function add(rule?: TempUnschedRuleForm) {
  if (conditionScene.value && props.modelValue.length >= 20) return
  const value = rule ?? (conditionScene.value ? defaultIntelligenceConditionForm() : { error_code: null, keywords: '', duration_minutes: 30, description: '' })
  emit('update:modelValue', [...props.modelValue, { ...value, scope: value.scope ?? 'model' }])
}
function remove(index: number) { emit('update:modelValue', props.modelValue.filter((_, i) => i !== index)) }
function update<K extends keyof TempUnschedRuleForm>(index: number, key: K, value: TempUnschedRuleForm[K]) {
  const rows = [...props.modelValue]
  const previous = rows[index]
  rows[index] = { ...previous, [key]: value }
  ruleKeys.set(rows[index], getRuleKey(previous))
  emit('update:modelValue', rows)
}
function move(index: number, direction: number) {
  const rows = [...props.modelValue]
  const target = index + direction
  if (target < 0 || target >= rows.length) return
  ;[rows[index], rows[target]] = [rows[target], rows[index]]
  emit('update:modelValue', rows)
}
</script>
