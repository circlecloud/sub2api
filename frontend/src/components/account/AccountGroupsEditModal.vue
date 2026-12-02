<template>
  <BaseDialog
    :show="show && account !== null"
    :title="t('admin.accounts.editGroups')"
    :show-close-button="!submitting"
    :close-on-escape="!submitting && !showMixedChannelWarning"
    @close="handleClose"
  >
    <div class="space-y-4">
      <p class="text-sm text-gray-600 dark:text-gray-400">{{ account?.name }}</p>
      <p v-if="loading" class="text-sm text-gray-500" role="status">{{ t('common.loading') }}</p>
      <div v-else-if="loadError" class="space-y-2">
        <p class="text-sm text-red-600 dark:text-red-400" role="alert">{{ loadError }}</p>
        <button type="button" class="btn btn-secondary" @click="loadGroups">{{ t('common.tryAgain') }}</button>
      </div>
      <fieldset v-else :disabled="submitting || showMixedChannelWarning">
        <GroupSelector
          v-model="selectedGroupIds"
          :groups="selectableGroups"
          :platform="account?.platform"
          :mixed-scheduling="account?.extra?.mixed_scheduling === true"
        />
      </fieldset>
    </div>
    <template #footer>
      <div class="flex justify-end gap-3">
        <button type="button" class="btn btn-secondary" :disabled="submitting" @click="handleClose">
          {{ t('common.cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary"
          data-testid="account-groups-save"
          :disabled="loading || !!loadError || submitting || showMixedChannelWarning"
          :aria-busy="submitting"
          @click="handleSubmit"
        >
          {{ submitting ? t('admin.accounts.updating') : t('common.save') }}
        </button>
      </div>
    </template>
  </BaseDialog>
  <ConfirmDialog
    :show="showMixedChannelWarning"
    :title="t('admin.accounts.mixedChannelWarningTitle')"
    :message="mixedChannelWarningMessage"
    :danger="true"
    @confirm="confirmMixedChannelRisk"
    @cancel="clearMixedChannelWarning"
  />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import type { Account, AdminGroup, CheckMixedChannelResponse, Group } from '@/types'

const props = defineProps<{ show: boolean; account: Account | null }>()
const emit = defineEmits<{ close: []; updated: [account: Account]; 'groups-loaded': [groups: AdminGroup[]] }>()
const { t } = useI18n()
const appStore = useAppStore()
const groups = ref<Group[]>([])
const selectedGroupIds = ref<number[]>([])
const loading = ref(false)
const loadError = ref('')
const submitting = ref(false)
const showMixedChannelWarning = ref(false)
const mixedChannelWarningMessage = ref('')
let session = 0
let pendingConfirmation: { session: number; account: Account; groupIds: number[] } | null = null

const selectableGroups = computed(() => {
  const catalog = new Map(groups.value.map(group => [group.id, group]))
  const assignedIds = new Set(props.account?.group_ids ?? [])
  for (const group of props.account?.groups ?? []) {
    if (assignedIds.has(group.id) && !catalog.has(group.id)) catalog.set(group.id, group)
  }
  return [...catalog.values()]
})

const clearMixedChannelWarning = () => {
  showMixedChannelWarning.value = false
  mixedChannelWarningMessage.value = ''
  pendingConfirmation = null
}

const loadGroups = async () => {
  const currentSession = session
  loading.value = true
  loadError.value = ''
  try {
    const result = await adminAPI.groups.getAll({ include_inactive: true })
    if (currentSession === session) {
      groups.value = result
      emit('groups-loaded', result)
    }
  } catch (error) {
    if (currentSession === session) {
      loadError.value = extractApiErrorMessage(error, t('admin.accounts.failedToLoadGroups'))
    }
  } finally {
    if (currentSession === session) loading.value = false
  }
}

watch(() => [props.show, props.account?.id] as const, () => {
  session++
  clearMixedChannelWarning()
  submitting.value = false
  groups.value = []
  loadError.value = ''
  selectedGroupIds.value = [...(props.account?.group_ids ?? [])]
  if (props.show && props.account) void loadGroups()
}, { immediate: true })

// A risk confirmation belongs only to the selection that produced it.
watch(selectedGroupIds, clearMixedChannelWarning, { deep: true, flush: 'sync' })

const isCurrentSelection = (currentSession: number, account: Account, groupIds: number[]) => (
  currentSession === session && props.show && props.account?.id === account.id &&
  groupIds.length === selectedGroupIds.value.length &&
  groupIds.every((id, index) => id === selectedGroupIds.value[index])
)

const openMixedChannelWarning = (account: Account, groupIds: number[], currentSession: number, response?: CheckMixedChannelResponse, message?: string) => {
  if (!isCurrentSelection(currentSession, account, groupIds)) return
  pendingConfirmation = { session: currentSession, account, groupIds: [...groupIds] }
  mixedChannelWarningMessage.value = response?.details
    ? t('admin.accounts.mixedChannelWarning', {
        groupName: response.details.group_name || 'Unknown',
        currentPlatform: response.details.current_platform || 'Unknown',
        otherPlatform: response.details.other_platform || 'Unknown'
      })
    : message || response?.message || t('admin.accounts.failedToUpdate')
  showMixedChannelWarning.value = true
}

const submitGroups = async (account: Account, groupIds: number[], currentSession: number, confirmed = false) => {
  try {
    const updated = await adminAPI.accounts.update(account.id, {
      group_ids: [...groupIds],
      ...(confirmed ? { confirm_mixed_channel_risk: true } : {})
    })
    if (currentSession !== session) return
    appStore.showSuccess(t('admin.accounts.accountUpdated'))
    emit('updated', updated)
    emit('close')
  } catch (error: unknown) {
    if (currentSession !== session) return
    const warning = error as { status?: number; error?: string; message?: string }
    if (warning?.status === 409 && warning.error === 'mixed_channel_warning' &&
        (account.platform === 'anthropic' || account.platform === 'antigravity')) {
      openMixedChannelWarning(account, groupIds, currentSession, undefined, warning.message)
      return
    }
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.failedToUpdate')))
  }
}

const handleSubmit = async () => {
  if (!props.account || loading.value || loadError.value || submitting.value || showMixedChannelWarning.value) return
  const account = props.account
  const groupIds = [...selectedGroupIds.value]
  const currentSession = session
  submitting.value = true
  try {
    if (account.platform === 'anthropic' || account.platform === 'antigravity') {
      const result = await adminAPI.accounts.checkMixedChannelRisk({
        platform: account.platform,
        group_ids: [...groupIds],
        account_id: account.id
      })
      if (!isCurrentSelection(currentSession, account, groupIds)) return
      if (result.has_risk) {
        openMixedChannelWarning(account, groupIds, currentSession, result)
        return
      }
    }
    if (isCurrentSelection(currentSession, account, groupIds)) {
      await submitGroups(account, groupIds, currentSession)
    }
  } catch (error) {
    if (currentSession === session) appStore.showError(extractApiErrorMessage(error, t('admin.accounts.failedToUpdate')))
  } finally {
    if (currentSession === session) submitting.value = false
  }
}

const confirmMixedChannelRisk = async () => {
  const pending = pendingConfirmation
  clearMixedChannelWarning()
  if (!pending || submitting.value || !isCurrentSelection(pending.session, pending.account, pending.groupIds)) return
  submitting.value = true
  try {
    await submitGroups(pending.account, pending.groupIds, pending.session, true)
  } finally {
    if (pending.session === session) submitting.value = false
  }
}

const handleClose = () => {
  if (submitting.value) return
  clearMixedChannelWarning()
  emit('close')
}
</script>
