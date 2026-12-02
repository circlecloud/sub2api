<template>
  <BaseDialog
    :show="show"
    :title="t('admin.users.userApiKeys')"
    width="wide"
    :close-on-escape="!saving && editingKeyId === null"
    :show-close-button="!saving"
    @close="handleClose"
  >
    <div v-if="user" class="space-y-4">
      <div class="flex items-center gap-3 rounded-xl bg-gray-50 p-4 dark:bg-dark-700">
        <div class="flex h-10 w-10 items-center justify-center rounded-full bg-primary-100 dark:bg-primary-900/30">
          <span class="text-lg font-medium text-primary-700 dark:text-primary-300">{{ user.email.charAt(0).toUpperCase() }}</span>
        </div>
        <div>
          <p class="font-medium text-gray-900 dark:text-white">{{ user.email }}</p>
          <p class="text-sm text-gray-500 dark:text-dark-400">{{ user.username }}</p>
        </div>
      </div>
      <div v-if="loading" class="flex justify-center py-8" role="status">{{ t('common.loading') }}</div>
      <div v-else-if="keysLoadError" class="space-y-2 py-8 text-center">
        <p class="text-sm text-red-600 dark:text-red-400" role="alert">{{ t('admin.users.failedToLoadApiKeys') }}</p>
        <button type="button" class="btn btn-secondary" @click="startSession">{{ t('common.tryAgain') }}</button>
      </div>
      <div v-else-if="apiKeys.length === 0" class="py-8 text-center"><p class="text-sm text-gray-500">{{ t('admin.users.noApiKeys') }}</p></div>
      <div v-else class="max-h-96 space-y-3 overflow-y-auto">
        <div v-for="key in apiKeys" :key="key.id" class="rounded-xl border border-gray-200 bg-white p-4 dark:border-dark-600 dark:bg-dark-800">
          <div class="mb-1 flex items-center gap-2">
            <span class="font-medium text-gray-900 dark:text-white">{{ key.name }}</span>
            <span :class="['badge text-xs', key.status === 'active' ? 'badge-success' : 'badge-danger']">{{ key.status }}</span>
          </div>
          <div class="flex min-w-0 items-center gap-1.5">
            <code class="truncate font-mono text-sm text-gray-500" :data-testid="`admin-api-key-text-${key.id}`">{{ formatKey(key.key) }}</code>
            <button
              type="button"
              class="shrink-0 rounded-lg p-1 text-gray-400 transition-colors hover:bg-gray-100 hover:text-gray-600 dark:hover:bg-dark-700 dark:hover:text-gray-300"
              :class="copiedKeyId === key.id ? 'text-green-500' : ''"
              :title="copiedKeyId === key.id ? t('keys.copied') : t('keys.copyToClipboard')"
              :aria-label="t('keys.copyToClipboard')"
              :data-testid="`admin-api-key-copy-${key.id}`"
              @click.stop="copyKey(key)"
            ><Icon :name="copiedKeyId === key.id ? 'check' : 'copy'" size="sm" /></button>
          </div>
          <div class="mt-3 flex flex-wrap gap-4 text-xs text-gray-500">
            <div class="flex min-w-0 items-center gap-1">
              <span class="shrink-0 whitespace-nowrap">{{ t('admin.users.group') }}:</span>
              <button
                type="button"
                class="-mx-1 -my-0.5 flex min-w-0 flex-wrap items-center gap-1 rounded-md px-1 py-0.5 transition-colors hover:bg-gray-100 disabled:opacity-50 dark:hover:bg-dark-700"
                :disabled="saving"
                :aria-label="`${t('keys.selectGroup')}: ${key.name}`"
                :data-testid="`admin-api-key-group-${key.id}`"
                @click="openGroupEditor(key)"
              >
                <template v-for="row in keyGroupRows(key)" :key="row.id">
                  <GroupBadge v-if="row.group" class="max-w-full" v-bind="groupBadgeProps(row.group)" />
                  <span v-else>{{ t('keys.unknownGroup', { id: row.id }) }}</span>
                </template>
                <span v-if="keyGroupRows(key).length === 0" class="italic text-gray-400">{{ t('admin.users.none') }}</span>
                <Icon name="chevronDown" size="xs" class="text-gray-400" />
              </button>
            </div>
            <div>{{ t('admin.users.columns.created') }}: {{ formatDateTime(key.created_at) }}</div>
          </div>
        </div>
      </div>
    </div>
  </BaseDialog>

  <BaseDialog
    :show="show && editingKey !== null"
    :title="t('keys.selectGroup')"
    width="normal"
    :close-on-escape="!saving"
    :show-close-button="!saving"
    :z-index="60"
    @close="closeGroupEditor"
  >
    <div v-if="editingKey" class="space-y-4" data-testid="admin-api-key-group-dialog">
      <p class="text-sm font-medium text-gray-900 dark:text-white">{{ editingKey.name }}</p>
      <div v-if="groupDataLoading" class="text-sm text-gray-500" role="status">{{ t('common.loading') }}</div>
      <div v-if="groupDataError" class="space-y-2">
        <p class="text-sm text-red-600 dark:text-red-400" role="alert">{{ t('admin.users.failedToLoadKeyGroups') }}</p>
        <button type="button" class="btn btn-secondary" :disabled="saving || groupDataLoading" @click="reloadGroups">{{ t('common.tryAgain') }}</button>
      </div>
      <KeyGroupProviderFilter
        v-model="provider"
        :groups="editCandidates"
        :disabled="editorDisabled"
        name="admin-key-provider"
      />
      <OrderedKeyGroupPicker
        :key="editorVersion"
        :model-value="draftGroupIds"
        :groups="editCandidates"
        :known-groups="knownGroups"
        :provider="provider"
        :preview-enabled="show && !availableLoading && !availableLoadError"
        :preview-context="previewContext"
        :preview-available-groups="availableGroups"
        :model-loader="groupModelLoader"
        :grant-required-group-ids="grantRequiredGroupIds"
        :user-group-rates="user?.group_rates ?? {}"
        :disabled="editorDisabled"
        @update:model-value="updateDraft"
      />
      <p v-if="saveError" class="text-sm text-red-600 dark:text-red-400" role="alert">{{ saveError }}</p>
    </div>
    <template #footer>
      <div class="flex flex-wrap justify-end gap-3">
        <button
          v-if="editingKey && getKeyRouteGroupIds(editingKey).length > 0"
          type="button"
          class="btn btn-danger mr-auto"
          :disabled="saving"
          data-testid="admin-api-key-unbind"
          @click="unbindGroup"
        >{{ t('admin.users.unbindKeyGroup') }}</button>
        <button type="button" class="btn btn-secondary" :disabled="saving" data-testid="admin-api-key-group-cancel" @click="closeGroupEditor">{{ t('common.cancel') }}</button>
        <button type="button" class="btn btn-primary" :disabled="editorDisabled || groupDataError || draftGroupIds.length === 0" data-testid="admin-api-key-group-save" @click="saveGroups">{{ saving ? t('keys.saving') : t('common.save') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useClipboard } from '@/composables/useClipboard'
import { adminAPI } from '@/api/admin'
import type { UpdateApiKeyRoutingRequest } from '@/api/admin/apiKeys'
import { formatDateTime } from '@/utils/format'
import { isKeyGroupSelectable, type KeyGroupProvider } from '@/utils/keyGroupProviders'
import { getKeyRouteGroupIds, mergeKeyRouteGroups } from '@/views/user/keysViewRouting'
import type { AdminUser, AdminGroup, ApiKey, Group } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import KeyGroupProviderFilter from '@/components/keys/KeyGroupProviderFilter.vue'
import OrderedKeyGroupPicker from '@/components/keys/OrderedKeyGroupPicker.vue'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{ show: boolean; user: AdminUser | null }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()
const apiKeys = ref<ApiKey[]>([])
const allGroups = ref<AdminGroup[]>([])
const availableGroups = ref<Group[]>([])
const loading = ref(false)
const keysLoadError = ref(false)
const groupsLoading = ref(false)
const groupsLoadError = ref(false)
const availableLoading = ref(false)
const availableLoadError = ref(false)
const editingKeyId = ref<number | null>(null)
const draftGroupIds = ref<number[]>([])
const provider = ref<KeyGroupProvider | null>(null)
const saving = ref(false)
const saveError = ref('')
const sessionVersion = ref(0)
const editorVersion = ref(0)
const copiedKeyId = ref<number | null>(null)
let sessionController: AbortController | null = null
let groupsController: AbortController | null = null
let availableController: AbortController | null = null
let saveController: AbortController | null = null
let copyTimer: ReturnType<typeof setTimeout> | undefined

const editingKey = computed(() => apiKeys.value.find((key) => key.id === editingKeyId.value) ?? null)
const groupDataLoading = computed(() => groupsLoading.value || availableLoading.value)
const groupDataError = computed(() => groupsLoadError.value || availableLoadError.value)
const editorDisabled = computed(() => saving.value || groupDataLoading.value)
const editCandidates = computed(() => {
  const grantable = allGroups.value.filter((group) => group.status === 'active' && group.subscription_type === 'standard' && group.is_exclusive)
  return [...new Map([...grantable, ...availableGroups.value].filter(isKeyGroupSelectable).map((group) => [group.id, group])).values()]
})
const knownGroups = computed(() => mergeKeyRouteGroups(editingKey.value, [...allGroups.value, ...availableGroups.value]))
const grantRequiredGroupIds = computed(() => {
  const availableIds = new Set(availableGroups.value.filter(isKeyGroupSelectable).map((group) => group.id))
  return editCandidates.value.filter((group) => !availableIds.has(group.id)).map((group) => group.id)
})
const previewContext = computed(() => `${sessionVersion.value}:${editorVersion.value}:${editingKeyId.value}`)
const isCurrentSession = (version: number, userId: number) => version === sessionVersion.value && props.show
  && props.user?.id === userId && sessionController !== null && !sessionController.signal.aborted
const groupModelLoader = computed(() => {
  const userId = props.user?.id
  const version = sessionVersion.value
  return (groupId: number, options?: { signal?: AbortSignal }) => {
    if (!userId || !isCurrentSession(version, userId) || !availableGroups.value.some((group) => group.id === groupId && isKeyGroupSelectable(group))) {
      return Promise.reject(new Error('Group models are unavailable'))
    }
    return adminAPI.users.getGroupModels(userId, groupId, options)
  }
})
const keyGroupRows = (key: ApiKey) => {
  const known = new Map(mergeKeyRouteGroups(key, [...allGroups.value, ...availableGroups.value]).map((group) => [group.id, group]))
  return getKeyRouteGroupIds(key).slice(0, 1).map((id) => ({ id, group: known.get(id) }))
}
const groupBadgeProps = (group: Group) => ({
  name: group.name,
  platform: group.platform,
  subscriptionType: group.subscription_type,
  rateMultiplier: group.rate_multiplier,
  userRateMultiplier: props.user?.group_rates?.[group.id] ?? null,
  peakRateEnabled: group.peak_rate_enabled,
  peakStart: group.peak_start,
  peakEnd: group.peak_end,
  peakRateMultiplier: group.peak_rate_multiplier
})
const formatKey = (key: string) => key.length > 31 ? `${key.slice(0, 20)}...${key.slice(-8)}` : key
const copyKey = async (key: ApiKey) => {
  const version = sessionVersion.value
  const success = await copyToClipboard(key.key, t('keys.copied'))
  if (version !== sessionVersion.value || !props.show) return
  if (copyTimer) clearTimeout(copyTimer)
  copiedKeyId.value = success ? key.id : null
  if (success) copyTimer = setTimeout(() => { copiedKeyId.value = null }, 2000)
}
const clearEditor = () => {
  editingKeyId.value = null
  draftGroupIds.value = []
  provider.value = null
  saveError.value = ''
  editorVersion.value += 1
}
const resetSession = () => {
  sessionVersion.value += 1
  for (const controller of [sessionController, groupsController, availableController, saveController]) controller?.abort()
  sessionController = groupsController = availableController = saveController = null
  if (copyTimer) clearTimeout(copyTimer)
  copiedKeyId.value = null
  apiKeys.value = []
  allGroups.value = []
  availableGroups.value = []
  loading.value = groupsLoading.value = availableLoading.value = saving.value = false
  keysLoadError.value = groupsLoadError.value = availableLoadError.value = false
  clearEditor()
}
const loadKeys = async (userId: number, version: number, signal: AbortSignal) => {
  loading.value = true
  keysLoadError.value = false
  try {
    const data = await adminAPI.users.getUserApiKeys(userId, { signal })
    if (isCurrentSession(version, userId)) apiKeys.value = data.items ?? []
  } catch {
    if (isCurrentSession(version, userId)) keysLoadError.value = true
  } finally {
    if (isCurrentSession(version, userId)) loading.value = false
  }
}
const loadGroups = async (userId: number, version: number) => {
  if (!isCurrentSession(version, userId)) return
  groupsController?.abort()
  const controller = new AbortController()
  groupsController = controller
  groupsLoading.value = true
  groupsLoadError.value = false
  const isCurrent = () => isCurrentSession(version, userId) && groupsController === controller && !controller.signal.aborted
  try {
    const groups = await adminAPI.groups.getAll({ signal: controller.signal })
    if (isCurrent()) allGroups.value = groups
  } catch {
    if (isCurrent()) groupsLoadError.value = true
  } finally {
    if (isCurrent()) groupsLoading.value = false
  }
}
const loadAvailableGroups = async (userId: number, version: number) => {
  if (!isCurrentSession(version, userId)) return
  availableController?.abort()
  const controller = new AbortController()
  availableController = controller
  availableLoading.value = true
  availableLoadError.value = false
  const isCurrent = () => isCurrentSession(version, userId) && availableController === controller && !controller.signal.aborted
  try {
    const groups = await adminAPI.users.getAvailableGroups(userId, { signal: controller.signal })
    if (isCurrent()) availableGroups.value = groups
  } catch {
    if (isCurrent()) {
      availableGroups.value = []
      availableLoadError.value = true
    }
  } finally {
    if (isCurrent()) availableLoading.value = false
  }
}
const reloadGroups = () => {
  if (!props.user || saving.value || groupDataLoading.value) return
  void loadGroups(props.user.id, sessionVersion.value)
  void loadAvailableGroups(props.user.id, sessionVersion.value)
}
const startSession = () => {
  resetSession()
  if (!props.show || !props.user) return
  sessionController = new AbortController()
  const userId = props.user.id
  const version = sessionVersion.value
  void loadKeys(userId, version, sessionController.signal)
  void loadGroups(userId, version)
  void loadAvailableGroups(userId, version)
}
const openGroupEditor = (key: ApiKey) => {
  if (saving.value || !props.show || !apiKeys.value.some((item) => item.id === key.id)) return
  clearEditor()
  editingKeyId.value = key.id
  draftGroupIds.value = [...getKeyRouteGroupIds(key)]
}
const closeGroupEditor = () => {
  if (!saving.value) clearEditor()
}
const updateDraft = (ids: number[]) => {
  if (!editorDisabled.value) draftGroupIds.value = [...new Set(ids)]
}
const persistGroups = async (payload: UpdateApiKeyRoutingRequest) => {
  if (saving.value || !editingKey.value || !props.user || !props.show) return
  const userId = props.user.id
  const keyId = editingKey.value.id
  const version = sessionVersion.value
  const editor = editorVersion.value
  const controller = new AbortController()
  saveController = controller
  saving.value = true
  saveError.value = ''
  const isCurrent = () => isCurrentSession(version, userId) && editor === editorVersion.value
    && editingKeyId.value === keyId && saveController === controller && !controller.signal.aborted
  try {
    const result = await adminAPI.apiKeys.updateApiKeyGroup(keyId, payload, { signal: controller.signal })
    if (!isCurrent()) return
    apiKeys.value = apiKeys.value.map((key) => key.id === keyId ? { ...key, ...result.api_key } : key)
    if (result.auto_granted_group_access && result.granted_group_name) {
      appStore.showSuccess(t('admin.users.groupChangedWithGrant', { group: result.granted_group_name }))
    } else {
      appStore.showSuccess(t('admin.users.groupChangedSuccess'))
    }
    if (result.auto_granted_group_access) await loadAvailableGroups(userId, version)
    if (isCurrent()) clearEditor()
  } catch (error: unknown) {
    if (!isCurrent()) return
    const apiError = error as { response?: { data?: { detail?: string } }; message?: string }
    saveError.value = apiError?.response?.data?.detail || apiError?.message || t('admin.users.groupChangeFailed')
    appStore.showError(saveError.value)
  } finally {
    if (saveController === controller) {
      saveController = null
      saving.value = false
    }
  }
}
const saveGroups = () => {
  if (editorDisabled.value || groupDataError.value || draftGroupIds.value.length === 0) return
  void persistGroups({ group_id: draftGroupIds.value[0], multi_group_routing_enabled: true, billing_group_ids: [...draftGroupIds.value] })
}
const unbindGroup = () => {
  if (!editingKey.value || getKeyRouteGroupIds(editingKey.value).length === 0) return
  void persistGroups({ group_id: 0, multi_group_routing_enabled: false, billing_group_ids: [] })
}
const handleClose = () => {
  if (saving.value || editingKeyId.value !== null) return
  resetSession()
  emit('close')
}

watch([() => props.show, () => props.user?.id], startSession, { immediate: true })
onBeforeUnmount(resetSession)
</script>
