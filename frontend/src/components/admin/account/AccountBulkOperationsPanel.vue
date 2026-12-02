<template>
  <div data-test="account-bulk-operations-panel" class="relative inline-block" ref="dropdownRef">
    <button
      type="button"
      data-test="bulk-operations-menu"
      class="btn btn-secondary w-auto shrink-0 whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-60"
      :disabled="isMenuDisabled"
      @click="toggleDropdown"
    >
      <span>{{ menuLabel }}</span>
      <Icon name="chevronDown" size="sm" class="ml-1.5 shrink-0" />
    </button>

    <transition name="dropdown">
      <div
        v-if="showDropdown"
        ref="menuRef"
        data-test="account-bulk-operations-menu"
        class="fixed z-50 origin-top-right overflow-y-auto break-words rounded-xl bg-white py-1 shadow-lg ring-1 ring-black/5 dark:bg-dark-800 [&_svg]:shrink-0 [&_span]:min-w-0"
        :style="dropdownStyle"
      >
        <button
          type="button"
          data-test="edit-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
          @click="emitBulkAction('edit-filtered')"
        >
          <Icon name="edit" size="sm" class="text-blue-600" />
          <span>{{ t('admin.accounts.bulkActions.editAccount') }}</span>
        </button>
        <button
          type="button"
          data-test="test-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
          @click="emitBulkAction('test-filtered')"
        >
          <Icon name="play" size="sm" class="text-green-500" :stroke-width="2" />
          <span>{{ t('admin.accounts.bulkActions.testConnection') }}</span>
        </button>
        <button
          type="button"
          data-test="reauth-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm text-blue-600 hover:bg-gray-100 dark:hover:bg-dark-700"
          @click="emitBulkAction('reauth-filtered')"
        >
          <Icon name="link" size="sm" />
          <span>{{ t('admin.accounts.reAuthorize') }}</span>
        </button>
        <button
          type="button"
          data-test="refresh-usage-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm text-sky-600 hover:bg-gray-100 dark:hover:bg-dark-700"
          @click="emitBulkAction('refresh-usage-filtered')"
        >
          <Icon name="refresh" size="sm" />
          <span>{{ t('admin.accounts.bulkActions.refreshUsage') }}</span>
        </button>
        <button
          type="button"
          data-test="enable-scheduling-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700"
          @click="emitBulkAction('enable-scheduling-filtered')"
        >
          <Icon name="play" size="sm" class="text-emerald-600" :stroke-width="2" />
          <span>{{ t('admin.accounts.bulkActions.enableScheduling') }}</span>
        </button>
        <button
          type="button"
          data-test="disable-scheduling-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm text-amber-600 hover:bg-gray-100 dark:hover:bg-dark-700"
          @click="emitBulkAction('disable-scheduling-filtered')"
        >
          <Icon name="xCircle" size="sm" class="text-amber-600" :stroke-width="2" />
          <span>{{ t('admin.accounts.bulkActions.disableScheduling') }}</span>
        </button>
        <button
          type="button"
          data-test="delete-filtered"
          class="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm text-red-600 hover:bg-red-50 dark:hover:bg-red-950/30"
          @click="emitBulkAction('delete-filtered')"
        >
          <Icon name="trash" size="sm" class="text-red-600" />
          <span>{{ t('admin.accounts.bulkActions.deleteFiltered') }}</span>
        </button>
      </div>
    </transition>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useAccountDropdownPosition } from '@/composables/useAccountDropdownPosition'

const props = withDefaults(defineProps<{
  filteredCount: number
  disabled?: boolean
}>(), {
  disabled: false
})

const emit = defineEmits<{
  (e: 'edit-filtered'): void
  (e: 'delete-filtered'): void
  (e: 'test-filtered'): void
  (e: 'reauth-filtered'): void
  (e: 'refresh-usage-filtered'): void
  (e: 'enable-scheduling-filtered'): void
  (e: 'disable-scheduling-filtered'): void
}>()

const { t } = useI18n()
const dropdownRef = ref<HTMLElement | null>(null)
const showDropdown = ref(false)
const menuRef = ref<HTMLElement | null>(null)
const dropdownStyle = useAccountDropdownPosition(showDropdown, dropdownRef, { mode: 'content', menu: menuRef, minWidthFromAnchor: true })

const isMenuDisabled = computed(() => props.disabled || props.filteredCount <= 0)
const menuLabel = computed(() => {
  const menuWithCountKey = 'admin.accounts.bulkActions.menuWithCount'
  const label = t(menuWithCountKey, { count: props.filteredCount })
  return label === menuWithCountKey ? t('admin.accounts.bulkActions.menu') : label
})

const closeDropdown = () => {
  showDropdown.value = false
}

const toggleDropdown = () => {
  if (isMenuDisabled.value) {
    closeDropdown()
    return
  }
  showDropdown.value = !showDropdown.value
}

type BulkActionEvent = 'edit-filtered' | 'delete-filtered' | 'test-filtered' | 'reauth-filtered' | 'refresh-usage-filtered' | 'enable-scheduling-filtered' | 'disable-scheduling-filtered'

const emitBulkAction = (event: BulkActionEvent) => {
  if (isMenuDisabled.value) {
    closeDropdown()
    return
  }
  closeDropdown()
  if (event === 'edit-filtered') {
    emit('edit-filtered')
    return
  }
  if (event === 'delete-filtered') {
    emit('delete-filtered')
    return
  }
  if (event === 'test-filtered') {
    emit('test-filtered')
    return
  }
  if (event === 'reauth-filtered') {
    emit('reauth-filtered')
    return
  }
  if (event === 'refresh-usage-filtered') {
    emit('refresh-usage-filtered')
    return
  }
  if (event === 'enable-scheduling-filtered') {
    emit('enable-scheduling-filtered')
    return
  }
  emit('disable-scheduling-filtered')
}

const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as Node | null
  if (target && dropdownRef.value && !dropdownRef.value.contains(target)) {
    closeDropdown()
  }
}

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
})

onBeforeUnmount(() => {
  document.removeEventListener('click', handleClickOutside)
})
</script>
