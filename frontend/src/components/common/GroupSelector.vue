<template>
  <div class="min-w-0">
    <label class="input-label">
      {{ props.label || t('admin.users.groups') }}
      <span class="font-normal text-gray-400">{{ t('common.selectedCount', { count: selectedGroupIds.length }) }}</span>
    </label>
    <div
      v-if="isSearchable"
      class="flex items-center gap-2 rounded-t-lg border border-b-0 border-gray-200 bg-gray-50 px-3 py-2 dark:border-dark-600 dark:bg-dark-800"
    >
      <Icon name="search" size="sm" class="shrink-0 text-gray-400" />
      <input
        v-model="searchText"
        type="text"
        :placeholder="t('common.searchPlaceholder')"
        class="min-w-0 flex-1 bg-transparent text-sm text-gray-900 placeholder:text-gray-400 focus:outline-none dark:text-gray-100 dark:placeholder:text-dark-400"
      />
    </div>
    <div
      :class="[
        'max-h-56 space-y-3 overflow-y-auto border border-gray-200 bg-gray-50 p-2 dark:border-dark-600 dark:bg-dark-800',
        isSearchable ? 'rounded-b-lg border-t-0' : 'rounded-lg'
      ]"
    >
      <section v-if="visibleVirtualGroups.length > 0" data-testid="group-selector-virtual-section" class="space-y-2">
        <div class="flex items-center justify-between gap-3 px-1 text-xs font-medium text-gray-500 dark:text-gray-400">
          <span>{{ t('admin.groups.virtual.title') }}</span>
          <span>{{ t('common.selectedCount', { count: selectedVisibleVirtualGroupCount }) }}</span>
        </div>
        <div class="grid grid-cols-1 gap-1 sm:grid-cols-2">
          <label
            v-for="virtualGroup in visibleVirtualGroups"
            :key="virtualGroup.id"
            :class="groupOptionClass"
            :title="virtualGroup.description || virtualGroup.name"
            data-testid="group-selector-option"
          >
            <input
              type="checkbox"
              :checked="isVirtualGroupFullySelected(virtualGroup)"
              :indeterminate="isVirtualGroupPartiallySelected(virtualGroup)"
              :data-testid="`group-selector-virtual-${virtualGroup.id}`"
              @change="handleVirtualGroupChange(virtualGroup, ($event.target as HTMLInputElement).checked)"
              class="h-3.5 w-3.5 shrink-0 rounded border-gray-300 text-primary-500 focus:ring-primary-500 dark:border-dark-500"
            />
            <span class="min-w-0 flex-1 truncate text-xs font-medium text-gray-700 dark:text-gray-200">
              {{ virtualGroup.name }}
            </span>
            <span class="shrink-0 rounded bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-500 dark:bg-dark-700 dark:text-gray-300">
              {{ t('admin.groups.virtual.shortLabel') }} · {{ getVirtualGroupMemberIds(virtualGroup).length }}
            </span>
          </label>
        </div>
      </section>

      <section v-if="filteredGroups.length > 0" data-testid="group-selector-real-section" class="space-y-2">
        <div class="flex items-center justify-between gap-3 px-1 text-xs font-medium text-gray-500 dark:text-gray-400">
          <span>{{ t('admin.groups.real.title') }}</span>
          <span>{{ t('common.selectedCount', { count: selectedVisibleRealGroupCount }) }}</span>
        </div>
        <div class="grid grid-cols-1 gap-1 sm:grid-cols-2">
          <label
            v-for="group in filteredGroups"
            :key="group.id"
            :class="groupOptionClass"
            :title="group.rate_multiplier == null ? group.name : t('admin.groups.rateAndAccounts', { rate: group.rate_multiplier, count: group.account_count || 0 })"
            data-testid="group-selector-option"
          >
            <input
              type="checkbox"
              :value="group.id"
              :checked="selectedGroupIds.includes(group.id)"
              @change="handleChange(group.id, ($event.target as HTMLInputElement).checked)"
              class="h-3.5 w-3.5 shrink-0 rounded border-gray-300 text-primary-500 focus:ring-primary-500 dark:border-dark-500"
            />
            <GroupBadge
              :name="group.name"
              :platform="group.platform"
              :subscription-type="group.subscription_type || undefined"
              :rate-multiplier="group.rate_multiplier == null ? undefined : group.rate_multiplier"
              class="min-w-0 flex-1"
            />
            <span class="shrink-0 text-xs text-gray-400">{{ group.account_count || 0 }}</span>
          </label>
        </div>
      </section>

      <div
        v-if="visibleVirtualGroups.length === 0 && filteredGroups.length === 0"
        class="py-2 text-center text-sm text-gray-500 dark:text-gray-400"
      >
        {{ t('common.noGroupsAvailable') }}
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import GroupBadge from './GroupBadge.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAuthStore } from '@/stores'
import { compatibleGroupPlatformsForAccount } from '@/utils/accountGroupCompatibility'
import type { Group, AccountPlatform, GroupPlatform, VirtualGroup } from '@/types'

let cachedVirtualGroups: VirtualGroup[] | null = null
let virtualGroupsLoadingPromise: Promise<VirtualGroup[]> | null = null

const loadVirtualGroupsOnce = async () => {
  if (cachedVirtualGroups) {
    return cachedVirtualGroups
  }
  if (!virtualGroupsLoadingPromise) {
    virtualGroupsLoadingPromise = adminAPI.virtualGroups.list()
      .then((groups) => {
        cachedVirtualGroups = groups
        return groups
      })
      .catch(() => {
        cachedVirtualGroups = []
        return []
      })
      .finally(() => {
        virtualGroupsLoadingPromise = null
      })
  }
  return virtualGroupsLoadingPromise
}

const { t } = useI18n()
const authStore = useAuthStore()

interface Props {
  modelValue: number[] | null
  groups: (Group & { account_count?: number })[]
  virtualGroups?: VirtualGroup[]
  label?: string
  platform?: AccountPlatform | GroupPlatform // Optional account platform filter
  mixedScheduling?: boolean // For antigravity accounts: allow anthropic/gemini groups
  searchable?: boolean | 'auto'
}

const props = withDefaults(defineProps<Props>(), {
  searchable: 'auto'
})
const emit = defineEmits<{
  'update:modelValue': [value: number[]]
}>()

const searchText = ref('')
const groupOptionClass = 'flex min-w-0 cursor-pointer items-center gap-2 rounded border border-gray-200 bg-white px-2 py-1.5 transition-colors hover:bg-gray-50 dark:border-dark-700 dark:bg-dark-800/80 dark:hover:bg-dark-700'
const autoLoadedVirtualGroups = ref<VirtualGroup[]>([])
const selectedGroupIds = computed<number[]>(() => (Array.isArray(props.modelValue) ? props.modelValue : []))
const effectiveVirtualGroups = computed(() => props.virtualGroups ?? autoLoadedVirtualGroups.value)
const dedupeGroupIds = (ids: number[]) => [...new Set(ids)]

const isSearchable = computed(() => {
  if (props.searchable === 'auto') return props.groups.length > 10
  return props.searchable
})

// Filter groups by account/group platform compatibility if specified
const filteredGroups = computed(() => {
  let result = authStore.isSimpleMode
    ? props.groups.filter((g) => g.platform !== 'composite')
    : props.groups
  const compatiblePlatforms = compatibleGroupPlatformsForAccount(props.platform, props.mixedScheduling)
  if (compatiblePlatforms) {
    result = result.filter((g) => compatiblePlatforms.includes(g.platform))
  }
  if (isSearchable.value && searchText.value) {
    const q = searchText.value.toLowerCase()
    result = result.filter(
      (g) => g.name.toLowerCase().includes(q) || g.description?.toLowerCase().includes(q)
    )
  }
  return result
})

watch(
  () => [authStore.isSimpleMode, props.groups, props.modelValue] as const,
  () => {
    if (!authStore.isSimpleMode || props.groups.length === 0) return
    const visibleIDs = new Set(props.groups.filter((group) => group.platform !== 'composite').map((group) => group.id))
    const cleaned = selectedGroupIds.value.filter((id) => visibleIDs.has(id))
    if (cleaned.length !== selectedGroupIds.value.length) emit('update:modelValue', cleaned)
  },
  { immediate: true, deep: true }
)

const getVirtualGroupSortOrder = (virtualGroup: VirtualGroup) => Number.isFinite(Number(virtualGroup.sort_order)) ? Number(virtualGroup.sort_order) : 0
const getVirtualGroupName = (virtualGroup: VirtualGroup) => virtualGroup.name ?? ''
const getVirtualGroupId = (virtualGroup: VirtualGroup) => String(virtualGroup.id ?? '')

const visibleVirtualGroups = computed(() => {
  return [...effectiveVirtualGroups.value]
    .sort((a, b) => {
      const sortOrderCompare = getVirtualGroupSortOrder(a) - getVirtualGroupSortOrder(b)
      if (sortOrderCompare !== 0) return sortOrderCompare
      const nameCompare = getVirtualGroupName(a).localeCompare(getVirtualGroupName(b))
      if (nameCompare !== 0) return nameCompare
      return getVirtualGroupId(a).localeCompare(getVirtualGroupId(b))
    })
    .filter((virtualGroup) => getVirtualGroupMemberIds(virtualGroup).length > 0)
})

const getVirtualGroupMemberIds = (virtualGroup: VirtualGroup) => {
  const visibleRealGroupIds = new Set(filteredGroups.value.map((group) => group.id))
  const groupIds = Array.isArray(virtualGroup.group_ids) ? virtualGroup.group_ids : []
  return dedupeGroupIds(groupIds.filter((id) => visibleRealGroupIds.has(id)))
}

const isVirtualGroupFullySelected = (virtualGroup: VirtualGroup) => {
  const memberIds = getVirtualGroupMemberIds(virtualGroup)
  return memberIds.length > 0 && memberIds.every((id) => selectedGroupIds.value.includes(id))
}

const isVirtualGroupPartiallySelected = (virtualGroup: VirtualGroup) => {
  const memberIds = getVirtualGroupMemberIds(virtualGroup)
  const selectedCount = memberIds.filter((id) => selectedGroupIds.value.includes(id)).length
  return selectedCount > 0 && selectedCount < memberIds.length
}

const selectedVisibleRealGroupCount = computed(() =>
  filteredGroups.value.filter((group) => selectedGroupIds.value.includes(group.id)).length
)
const selectedVisibleVirtualGroupCount = computed(() =>
  visibleVirtualGroups.value.filter(isVirtualGroupFullySelected).length
)

const handleVirtualGroupChange = (virtualGroup: VirtualGroup, checked: boolean) => {
  const memberIds = getVirtualGroupMemberIds(virtualGroup)
  const nextValue = checked
    ? dedupeGroupIds([...selectedGroupIds.value, ...memberIds])
    : selectedGroupIds.value.filter((id) => !memberIds.includes(id))
  emit('update:modelValue', nextValue)
}

const handleChange = (groupId: number, checked: boolean) => {
  const currentValue = selectedGroupIds.value
  const newValue = checked
    ? dedupeGroupIds([...currentValue, groupId])
    : currentValue.filter((id) => id !== groupId)
  emit('update:modelValue', newValue)
}

onMounted(async () => {
  if (props.virtualGroups !== undefined) {
    return
  }
  autoLoadedVirtualGroups.value = await loadVirtualGroupsOnce()
})
</script>
