<template>
  <div class="space-y-6">
    <div
      class="overflow-x-auto rounded-2xl border border-gray-100 bg-white/80 p-1 shadow-sm backdrop-blur-sm dark:border-dark-700/50 dark:bg-dark-800/80"
      data-testid="image-settings-tabs"
    >
      <nav
        class="inline-flex min-w-full gap-1 sm:flex"
        :aria-label="t('admin.settings.tabs.firefly')"
        role="tablist"
      >
        <button
          v-for="tab in tabs"
          :id="`image-settings-tab-${tab}`"
          :key="tab"
          type="button"
          role="tab"
          :data-testid="`image-settings-tab-${tab}`"
          :aria-selected="activeTab === tab"
          :aria-controls="`image-settings-panel-${tab}`"
          :tabindex="activeTab === tab ? 0 : -1"
          :class="[
            'flex flex-1 items-center justify-center whitespace-nowrap rounded-xl px-3 py-2 text-sm font-medium transition-all duration-200',
            activeTab === tab
              ? 'bg-primary-500/10 text-primary-600 shadow-sm dark:bg-primary-400/15 dark:text-primary-400'
              : 'text-gray-500 hover:bg-black/[0.03] hover:text-gray-700 dark:text-dark-400 dark:hover:bg-white/[0.04] dark:hover:text-gray-300',
          ]"
          @click="activeTab = tab"
          @keydown="onTabKeydown($event, tab)"
        >
          <span class="inline-flex items-center gap-2">
            <AdobeExperienceCloudIcon v-if="tab === 'firefly'" size="md" />
            <Icon
              v-else
              :name="tab === 'objectStorage' ? 'cloud' : 'arrowsPointingOut'"
              size="sm"
              class="shrink-0"
              aria-hidden="true"
            />
            <span>{{ t(`admin.settings.imageGeneration.${tab}`) }}</span>
          </span>
        </button>
      </nav>
    </div>
    <div id="image-settings-panel-firefly" v-show="activeTab === 'firefly'" role="tabpanel" aria-labelledby="image-settings-tab-firefly">
      <SettingsFireFlyExtension ref="fireflyRef" />
    </div>
    <div id="image-settings-panel-objectStorage" v-show="activeTab === 'objectStorage'" role="tabpanel" aria-labelledby="image-settings-tab-objectStorage">
      <SettingsImageObjectStorage :settings="objectStorage" :proxies="proxies" />
    </div>
    <div id="image-settings-panel-upscale" v-show="activeTab === 'upscale'" role="tabpanel" aria-labelledby="image-settings-tab-upscale">
      <SettingsImageUpscale v-if="upscaleVisited" ref="upscaleRef" :groups="groups" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AdobeExperienceCloudIcon from '@/components/common/AdobeExperienceCloudIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import type { OpenAIChatImageObjectStorageSettings } from '@/api/admin/settings'
import type { AdminGroup, Proxy } from '@/types'
import SettingsFireFlyExtension from './SettingsFireFlyExtension.vue'
import SettingsImageObjectStorage from './SettingsImageObjectStorage.vue'
import SettingsImageUpscale from './SettingsImageUpscale.vue'

const props = defineProps<{
  objectStorage: OpenAIChatImageObjectStorageSettings
  proxies: Proxy[]
  groups: AdminGroup[]
  saveObjectStorage: () => Promise<void>
}>()
const { t } = useI18n()
const tabs = ['firefly', 'objectStorage', 'upscale'] as const
type ImageSettingsTab = typeof tabs[number]
const activeTab = ref<ImageSettingsTab>('firefly')
const upscaleVisited = ref(false)
const fireflyRef = ref<InstanceType<typeof SettingsFireFlyExtension> | null>(null)
const upscaleRef = ref<InstanceType<typeof SettingsImageUpscale> | null>(null)
watch(activeTab, (tab) => { if (tab === 'upscale') upscaleVisited.value = true })

async function onTabKeydown(event: KeyboardEvent, tab: ImageSettingsTab) {
  const direction = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0
  if (!direction && event.key !== 'Home' && event.key !== 'End') return
  event.preventDefault()
  activeTab.value = event.key === 'Home' ? tabs[0] : event.key === 'End' ? tabs[tabs.length - 1]! : tabs[(tabs.indexOf(tab) + direction + tabs.length) % tabs.length]!
  await nextTick()
  document.getElementById(`image-settings-tab-${activeTab.value}`)?.focus()
}

async function saveImageSettings() {
  if (activeTab.value === 'firefly') await fireflyRef.value?.saveFireFlySettings()
  else if (activeTab.value === 'objectStorage') await props.saveObjectStorage()
  else await upscaleRef.value?.saveSettings()
}

defineExpose({ saveImageSettings })
</script>
