<template>
  <!-- 窄屏两列网格铺满宽度，sm 起恢复单行流式排布 -->
  <div class="grid min-w-0 w-full grid-cols-2 gap-3 sm:flex sm:w-auto sm:flex-wrap sm:items-center">
    <SearchInput
      :key="searchInputResetKey"
      :model-value="searchQuery"
      :placeholder="t('admin.accounts.searchAccounts')"
      class="col-span-2 min-w-0 w-full sm:w-52"
      @update:model-value="$emit('update:searchQuery', $event)"
      @search="$emit('change')"
    />

    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.platform"
      :aria-label="t('admin.accounts.allPlatforms')"
      class="min-w-0 w-full sm:w-40"
      :options="platformOptions"
      @update:model-value="updatePlatform"
      @change="$emit('change')"
    />
    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.type"
      :aria-label="t('admin.accounts.allTypes')"
      class="min-w-0 w-full sm:w-40"
      :options="typeOptions"
      @update:model-value="updateType"
      @change="$emit('change')"
    />
    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.openai_plan_type"
      :aria-label="t('admin.accounts.allOpenAIPlanTypes')"
      class="min-w-0 w-full sm:w-40"
      :options="openAIPlanTypeOptions"
      @update:model-value="updateOpenAIPlanTypeFilter"
      @change="$emit('change')"
    />
    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.shadow_type"
      :aria-label="t('admin.accounts.shadowFilter.allAccounts')"
      data-test="shadow-type-filter"
      class="min-w-0 w-full sm:w-40"
      :options="shadowTypeOptions"
      @update:model-value="value => emitFilters({ ...filters, shadow_type: normalizeFilterValue(value) })"
      @change="$emit('change')"
    />
    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.status"
      :aria-label="t('admin.accounts.allStatus')"
      class="min-w-0 w-full sm:w-40"
      :options="statusOptions"
      @update:model-value="updateStatus"
      @change="$emit('change')"
    />
    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.privacy_mode"
      :aria-label="t('admin.accounts.allPrivacyModes')"
      class="min-w-0 w-full sm:w-48"
      :options="privacyOptions"
      @update:model-value="updatePrivacyMode"
      @change="$emit('change')"
    />
    <Select
      dropdown-match-trigger
      wrap-option-labels
      :model-value="filters.has_refresh_token"
      :aria-label="t('admin.accounts.allRefreshTokenStates')"
      class="min-w-0 w-full sm:w-40"
      :options="refreshTokenOptions"
      @update:model-value="updateRefreshToken"
      @change="$emit('change')"
    />
    <AccountGroupFilterPopover
      class="col-span-2 min-w-0"
      :filters="filters"
      :groups="groups || []"
      @update:filters="updateGroupFilters"
      @change="$emit('change')"
    />
    <AccountLastUsedFilterPopover
      class="col-span-2 min-w-0"
      :filters="filters"
      @update:filters="updateLastUsedFilters"
      @change="$emit('change')"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import AccountGroupFilterPopover from './AccountGroupFilterPopover.vue'
import AccountLastUsedFilterPopover from './AccountLastUsedFilterPopover.vue'
import type { AdminGroup } from '@/types'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
const props = defineProps<{
  searchQuery: string
  filters: Record<string, any>
  groups?: AdminGroup[]
}>()

const emit = defineEmits<{
  (e: 'update:searchQuery', value: string): void
  (e: 'update:filters', value: Record<string, any>): void
  (e: 'change'): void
}>()

const { t } = useI18n()
const searchInputResetKey = ref(0)

const emitFilters = (nextFilters: Record<string, any>) => {
  emit('update:filters', nextFilters)
}

const normalizeFilterValue = (value: string | number | boolean | null) => {
  if (typeof value === 'string') return value
  if (value === null) return ''
  return String(value)
}

const updatePlatform = (value: string | number | boolean | null) => {
  emitFilters({ ...props.filters, platform: normalizeFilterValue(value) })
}

const updateType = (value: string | number | boolean | null) => {
  emitFilters({ ...props.filters, type: normalizeFilterValue(value) })
}

const updateOpenAIPlanTypeFilter = (value: string | number | boolean | null) => {
  emitFilters({ ...props.filters, openai_plan_type: normalizeFilterValue(value) })
}

const updateStatus = (value: string | number | boolean | null) => {
  emitFilters({ ...props.filters, status: normalizeFilterValue(value) })
}

const updatePrivacyMode = (value: string | number | boolean | null) => {
  emitFilters({ ...props.filters, privacy_mode: normalizeFilterValue(value) })
}

const updateRefreshToken = (value: string | number | boolean | null) => {
  emitFilters({ ...props.filters, has_refresh_token: normalizeFilterValue(value) })
}

type AccountGroupFilterPatch = {
  group: string
  group_exclude: string
  group_match: string
}

const updateGroupFilters = (patch: AccountGroupFilterPatch) => {
  emitFilters({ ...props.filters, ...patch })
}

type AccountLastUsedFilterPatch = {
  last_used_filter?: string
  last_used_start_date?: string
  last_used_end_date?: string
}

const updateLastUsedFilters = (patch: AccountLastUsedFilterPatch) => {
  emitFilters({ ...props.filters, ...patch })
}

const resetPendingSearch = () => {
  searchInputResetKey.value += 1
}

defineExpose({
  resetPendingSearch
})

const platformOptions = computed(() => [
  { value: '', label: t('admin.accounts.allPlatforms') },
  ...CONCRETE_PLATFORM_OPTIONS
])

const typeOptions = computed(() => [
  { value: '', label: t('admin.accounts.allTypes') },
  { value: 'oauth', label: t('admin.accounts.oauthType') },
  { value: 'setup-token', label: t('admin.accounts.setupToken') },
  { value: 'apikey', label: t('admin.accounts.apiKey') },
  { value: 'bedrock', label: 'AWS Bedrock' },
  { value: 'web', label: 'Web' },
  { value: 'firefly', label: 'FireFly' }
])

const openAIPlanTypeOptions = computed(() => [
  { value: '', label: t('admin.accounts.allOpenAIPlanTypes') },
  { value: 'free', label: 'Free' },
  { value: 'k12', label: 'K12' },
  { value: 'team', label: 'Team' },
  { value: 'self_serve_business_prolite', label: 'Team ProLite' },
  { value: 'self_serve_business_pro', label: 'Team Pro' },
  { value: 'plus', label: 'Plus' },
  { value: 'prolite', label: 'ProLite' },
  { value: 'pro', label: 'Pro' },
  { value: 'abnormal', label: t('admin.accounts.subscriptionAbnormal') }
])

const shadowTypeOptions = computed(() => [
  { value: '', label: t('admin.accounts.shadowFilter.allAccounts') },
  { value: 'none', label: t('admin.accounts.shadowFilter.regular') },
  { value: 'all', label: t('admin.accounts.shadowFilter.allShadows') },
  { value: 'spark', label: t('admin.accounts.shadowFilter.spark') },
  { value: 'excel', label: t('admin.accounts.shadowFilter.excel') },
  { value: 'siwc', label: t('admin.accounts.shadowFilter.siwc') }
])

const statusOptions = computed(() => [
  { value: '', label: t('admin.accounts.allStatus') },
  { value: 'active', label: t('admin.accounts.status.active') },
  { value: 'inactive', label: t('admin.accounts.status.inactive') },
  { value: 'error', label: t('admin.accounts.status.error') },
  { value: 'rate_limited', label: t('admin.accounts.status.rateLimited') },
  { value: 'temp_unschedulable', label: t('admin.accounts.status.tempUnschedulable') },
  { value: 'unschedulable', label: t('admin.accounts.status.unschedulable') }
])

const privacyOptions = computed(() => [
  { value: '', label: t('admin.accounts.allPrivacyModes') },
  { value: '__unset__', label: t('admin.accounts.privacyFilterUnset') },
  { value: 'training_off', label: t('admin.accounts.privacyFilterTrainingOff') },
  { value: 'training_set_cf_blocked', label: t('admin.accounts.privacyFilterCfBlocked') },
  { value: 'training_set_failed', label: t('admin.accounts.privacyFilterFailed') }
])

const refreshTokenOptions = computed(() => [
  { value: '', label: t('admin.accounts.allRefreshTokenStates') },
  { value: 'yes', label: t('admin.accounts.hasRefreshToken') },
  { value: 'no', label: t('admin.accounts.noRefreshToken') }
])
</script>
