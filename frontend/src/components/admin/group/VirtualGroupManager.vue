<template>
  <button
    type="button"
    data-testid="virtual-group-manage-button"
    class="btn btn-secondary"
    :title="t('admin.groups.virtual.manage')"
    @click="openManagerModal"
  >
    <Icon name="grid" size="md" class="mr-2" />
    <span data-testid="virtual-group-manage-label">
      {{ t('admin.groups.virtual.manage') }}
    </span>
  </button>

  <BaseDialog
    :show="showManagerModal"
    :title="t('admin.groups.virtual.title')"
    width="extra-wide"
    @close="closeManagerModal"
  >
    <div class="space-y-4">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <p class="text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.groups.virtual.descriptionText') }}
        </p>
        <button
          type="button"
          data-testid="virtual-group-create-button"
          class="btn btn-primary w-full sm:w-auto"
          @click="openCreateModal"
        >
          <Icon name="plus" size="md" class="mr-2" />
          {{ t('admin.groups.virtual.create') }}
        </button>
      </div>

      <div v-if="loading" class="rounded-lg border border-gray-100 p-4 text-sm text-gray-500 dark:border-dark-700 dark:text-gray-400">
        {{ t('common.loading') }}
      </div>

      <div v-else-if="sortedVirtualGroups.length === 0" class="rounded-lg border border-dashed border-gray-300 p-4 text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
        {{ t('admin.groups.virtual.empty') }}
      </div>

      <div v-else class="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        <article
          v-for="virtualGroup in sortedVirtualGroups"
          :key="virtualGroup.id"
          class="rounded-lg border border-gray-200 p-3 dark:border-dark-700"
        >
          <div class="flex items-start justify-between gap-3">
            <div class="min-w-0">
              <h3 class="truncate font-medium text-gray-900 dark:text-white">
                {{ virtualGroup.name }}
              </h3>
              <p v-if="virtualGroup.description" class="mt-1 line-clamp-2 text-xs text-gray-500 dark:text-gray-400">
                {{ virtualGroup.description }}
              </p>
            </div>
            <div class="flex flex-shrink-0 items-center gap-1">
              <button
                type="button"
                class="rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 dark:text-dark-400 dark:hover:bg-dark-700"
                :title="t('admin.groups.virtual.edit')"
                @click="openEditModal(virtualGroup)"
              >
                <Icon name="edit" size="sm" />
              </button>
              <button
                type="button"
                class="rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:text-dark-400 dark:hover:bg-red-900/20 dark:hover:text-red-400"
                :title="t('admin.groups.virtual.delete')"
                @click="openDeleteDialog(virtualGroup)"
              >
                <Icon name="trash" size="sm" />
              </button>
            </div>
          </div>

          <div class="mt-3 flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
            <span class="rounded-full bg-gray-100 px-2 py-1 dark:bg-dark-700">
              {{ t('admin.groups.virtual.memberCount', { count: memberCount(virtualGroup) }) }}
            </span>
            <span class="rounded-full bg-gray-100 px-2 py-1 dark:bg-dark-700">
              {{ t('admin.groups.virtual.sortOrder', { order: virtualGroup.sort_order }) }}
            </span>
          </div>
        </article>
      </div>
    </div>
  </BaseDialog>

  <BaseDialog
    :show="showFormModal"
    :title="editingVirtualGroup ? t('admin.groups.virtual.edit') : t('admin.groups.virtual.create')"
    width="wide"
    @close="closeFormModal"
  >
    <form id="virtual-group-form" data-testid="virtual-group-form" class="space-y-5" @submit.prevent="handleSubmit">
      <div class="grid gap-4 sm:grid-cols-2">
        <div class="sm:col-span-2">
          <label for="virtual-group-name" class="input-label">
            {{ t('admin.groups.virtual.name') }}
          </label>
          <input
            id="virtual-group-name"
            v-model="form.name"
            type="text"
            class="input"
            :placeholder="t('admin.groups.virtual.namePlaceholder')"
            maxlength="80"
            required
          />
        </div>

        <div class="sm:col-span-2">
          <label for="virtual-group-description" class="input-label">
            {{ t('admin.groups.virtual.description') }}
          </label>
          <textarea
            id="virtual-group-description"
            v-model="form.description"
            class="input min-h-[88px]"
            :placeholder="t('admin.groups.virtual.descriptionPlaceholder')"
            maxlength="300"
          />
        </div>

        <div>
          <label for="virtual-group-sort-order" class="input-label">
            {{ t('admin.groups.virtual.sortOrderLabel') }}
          </label>
          <input
            id="virtual-group-sort-order"
            v-model.number="form.sort_order"
            type="number"
            class="input"
            step="1"
          />
        </div>
      </div>

      <div>
        <div class="mb-2 flex items-center justify-between gap-3">
          <label class="input-label mb-0">
            {{ t('admin.groups.virtual.memberGroups') }}
          </label>
          <span class="text-xs text-gray-500 dark:text-gray-400">
            {{ t('common.selectedCount', { count: form.group_ids.length }) }}
          </span>
        </div>

        <div v-if="realGroups.length === 0" class="rounded-lg border border-dashed border-gray-300 p-4 text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
          {{ t('admin.groups.virtual.noRealGroups') }}
        </div>

        <div v-else class="grid max-h-72 gap-2 overflow-y-auto rounded-lg border border-gray-200 p-3 dark:border-dark-700 sm:grid-cols-2">
          <label
            v-for="group in realGroups"
            :key="group.id"
            class="flex cursor-pointer items-start gap-3 rounded-lg p-2 transition-colors hover:bg-gray-50 dark:hover:bg-dark-700/60"
          >
            <input
              v-model="form.group_ids"
              type="checkbox"
              class="mt-1 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
              :value="group.id"
              :data-testid="`virtual-group-member-${group.id}`"
            />
            <span class="min-w-0">
              <span class="block truncate text-sm font-medium text-gray-800 dark:text-gray-100">
                {{ group.name }}
              </span>
              <span class="mt-1 flex items-center gap-1 text-xs text-gray-500 dark:text-gray-400">
                <PlatformIcon :platform="group.platform" size="xs" />
                {{ t(`admin.groups.platforms.${group.platform}`) }}
              </span>
            </span>
          </label>
        </div>
      </div>
    </form>

    <template #footer>
      <div class="flex flex-col-reverse gap-3 sm:flex-row sm:justify-end">
        <button type="button" class="btn btn-secondary w-full sm:w-auto" @click="closeFormModal">
          {{ t('common.cancel') }}
        </button>
        <button
          type="submit"
          form="virtual-group-form"
          class="btn btn-primary w-full sm:w-auto"
          :disabled="submitting"
        >
          <Icon v-if="submitting" name="refresh" size="sm" class="mr-2 animate-spin" />
          {{ submitting ? t('common.saving') : t('common.save') }}
        </button>
      </div>
    </template>
  </BaseDialog>

  <ConfirmDialog
    :show="showDeleteDialog"
    :title="t('admin.groups.virtual.delete')"
    :message="deleteConfirmMessage"
    :confirm-text="t('common.delete')"
    :cancel-text="t('common.cancel')"
    :danger="true"
    @confirm="confirmDelete"
    @cancel="closeDeleteDialog"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import type { AdminGroup, VirtualGroup, VirtualGroupPayload } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'

const emit = defineEmits<{
  (e: 'updated'): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const submitting = ref(false)
const virtualGroups = ref<VirtualGroup[]>([])
const realGroups = ref<AdminGroup[]>([])
const showManagerModal = ref(false)
const showFormModal = ref(false)
const showDeleteDialog = ref(false)
const editingVirtualGroup = ref<VirtualGroup | null>(null)
const deletingVirtualGroup = ref<VirtualGroup | null>(null)

const form = reactive<VirtualGroupPayload>({
  name: '',
  description: '',
  group_ids: [],
  sort_order: 0
})

const sortedVirtualGroups = computed(() => {
  return [...virtualGroups.value].sort((a, b) => {
    if (a.sort_order !== b.sort_order) return a.sort_order - b.sort_order
    const nameCompare = a.name.localeCompare(b.name)
    if (nameCompare !== 0) return nameCompare
    return a.id.localeCompare(b.id)
  })
})

const deleteConfirmMessage = computed(() => {
  if (!deletingVirtualGroup.value) return ''
  return t('admin.groups.virtual.deleteConfirm', { name: deletingVirtualGroup.value.name })
})

const extractErrorMessage = (error: unknown, fallback: string) => {
  const maybeError = error as { response?: { data?: { detail?: string; message?: string } }; message?: string }
  return maybeError.response?.data?.detail || maybeError.response?.data?.message || maybeError.message || fallback
}

const resetForm = () => {
  form.name = ''
  form.description = ''
  form.group_ids = []
  form.sort_order = 0
}

const loadData = async () => {
  loading.value = true
  try {
    const [loadedVirtualGroups, loadedRealGroups] = await Promise.all([
      adminAPI.virtualGroups.list(),
      adminAPI.groups.getAll({ include_inactive: true })
    ])
    virtualGroups.value = loadedVirtualGroups
    realGroups.value = [...loadedRealGroups].sort((a, b) => {
      if (a.sort_order !== b.sort_order) return a.sort_order - b.sort_order
      const nameCompare = a.name.localeCompare(b.name)
      if (nameCompare !== 0) return nameCompare
      return a.id - b.id
    })
  } catch (error) {
    appStore.showError(extractErrorMessage(error, t('admin.groups.virtual.failedToLoad')))
  } finally {
    loading.value = false
  }
}

const memberCount = (virtualGroup: VirtualGroup) => {
  const existingIds = new Set(realGroups.value.map(group => group.id))
  return virtualGroup.group_ids.filter(id => existingIds.has(id)).length
}

const openManagerModal = async () => {
  showManagerModal.value = true
  await loadData()
}

const closeManagerModal = () => {
  showManagerModal.value = false
}

const openCreateModal = () => {
  editingVirtualGroup.value = null
  resetForm()
  showFormModal.value = true
}

const openEditModal = (virtualGroup: VirtualGroup) => {
  editingVirtualGroup.value = virtualGroup
  form.name = virtualGroup.name
  form.description = virtualGroup.description || ''
  form.group_ids = [...virtualGroup.group_ids]
  form.sort_order = virtualGroup.sort_order
  showFormModal.value = true
}

const closeFormModal = () => {
  showFormModal.value = false
  editingVirtualGroup.value = null
  resetForm()
}

const openDeleteDialog = (virtualGroup: VirtualGroup) => {
  deletingVirtualGroup.value = virtualGroup
  showDeleteDialog.value = true
}

const closeDeleteDialog = () => {
  showDeleteDialog.value = false
  deletingVirtualGroup.value = null
}

const buildPayload = (): VirtualGroupPayload => ({
  name: form.name.trim(),
  description: form.description?.trim() || '',
  group_ids: [...new Set(form.group_ids.map(id => Number(id)).filter(id => Number.isFinite(id) && id > 0))],
  sort_order: Number.isFinite(Number(form.sort_order)) ? Number(form.sort_order) : 0
})

const handleSubmit = async () => {
  const payload = buildPayload()
  if (!payload.name) {
    appStore.showError(t('admin.groups.virtual.nameRequired'))
    return
  }

  submitting.value = true
  try {
    if (editingVirtualGroup.value) {
      await adminAPI.virtualGroups.update(editingVirtualGroup.value.id, payload)
      appStore.showSuccess(t('admin.groups.virtual.updated'))
    } else {
      await adminAPI.virtualGroups.create(payload)
      appStore.showSuccess(t('admin.groups.virtual.created'))
    }
    closeFormModal()
    await loadData()
    emit('updated')
  } catch (error) {
    appStore.showError(extractErrorMessage(error, t('admin.groups.virtual.failedToSave')))
  } finally {
    submitting.value = false
  }
}

const confirmDelete = async () => {
  if (!deletingVirtualGroup.value) return

  submitting.value = true
  try {
    await adminAPI.virtualGroups.delete(deletingVirtualGroup.value.id)
    appStore.showSuccess(t('admin.groups.virtual.deleted'))
    closeDeleteDialog()
    await loadData()
    emit('updated')
  } catch (error) {
    appStore.showError(extractErrorMessage(error, t('admin.groups.virtual.failedToDelete')))
  } finally {
    submitting.value = false
  }
}
</script>
