<template>
  <Teleport to="body">
    <div ref="overlay" role="dialog" aria-modal="true" :aria-label="t('admin.accounts.imageLightboxAlt')" tabindex="-1"
      class="fixed inset-0 z-[100] flex touch-none select-none flex-col overscroll-none bg-black/90 p-4 text-white" data-testid="image-viewer"
      @wheel.prevent.stop @touchmove.prevent.stop
      @pointerdown="onBackdropDown" @pointerup="onBackdropUp" @pointercancel="backdropPressed = false">
      <div class="mb-3 flex flex-wrap items-center justify-center gap-3">
        <button type="button" class="rounded bg-white/20 px-3 py-2" :aria-label="t('admin.accounts.imageZoomOut')" @click="zoom(scale / 1.25)">−</button>
        <span data-testid="image-zoom">{{ Math.round(scale * 100) }}%</span>
        <button type="button" class="rounded bg-white/20 px-3 py-2" :aria-label="t('admin.accounts.imageZoomIn')" @click="zoom(scale * 1.25)">+</button>
        <button type="button" class="rounded bg-white/20 px-3 py-2" @click="reset">{{ t('admin.accounts.imageZoomReset') }}</button>
        <button ref="closeButton" type="button" class="rounded bg-white/20 px-3 py-2" :aria-label="t('common.close')" data-testid="image-viewer-close" @click="emit('close')">×</button>
      </div>
      <p class="mb-3 text-center text-xs text-gray-300">{{ t('admin.accounts.imageViewerHint') }}</p>
      <div class="grid min-h-0 flex-1 gap-4" :class="images.length > 1 ? 'grid-rows-2 sm:grid-cols-2 sm:grid-rows-1' : 'grid-cols-1'">
        <section v-for="(image, index) in images" :key="index" class="flex min-h-0 min-w-0 flex-col">
          <div class="mb-2 text-center text-xs">
            <span v-if="image.imageRole">{{ t(image.imageRole === 'original' ? 'admin.accounts.imageOriginalLabel' : 'admin.accounts.imageUpscaledLabel') }} · </span>
            {{ image.mimeType || 'image/*' }}<span v-if="image.dimensions"> · {{ image.dimensions }}</span>
            · {{ image.byteSize === undefined ? t('admin.accounts.imageSizeUnknown') : formatBytes(image.byteSize) }}
          </div>
          <div class="relative min-h-0 flex-1 touch-none overflow-hidden rounded bg-black/30" :class="drag ? 'cursor-grabbing' : 'cursor-grab'"
            data-testid="image-viewer-stage" @wheel.prevent.stop="onWheel" @pointerdown="onPointerDown" @pointermove="onPointerMove"
            @pointerup="stopDrag" @pointercancel="stopDrag" @lostpointercapture="stopDrag">
            <img :src="image.url" :alt="t('admin.accounts.imageLightboxAlt')" draggable="false"
              class="pointer-events-none h-full w-full select-none object-contain" :style="{ transform }" />
          </div>
        </section>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatBytes } from '@/utils/format'
import type { PreviewMedia } from '@/utils/imagePreview'
import { useImageViewport } from '@/composables/useImageViewport'

const props = defineProps<{ images: PreviewMedia[] }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const { scale, transform, drag, reset, zoom, onWheel, onPointerDown, onPointerMove, stopDrag } = useImageViewport()
const overlay = ref<HTMLElement>()
const closeButton = ref<HTMLButtonElement>()
let backdropPressed = false
let previousFocus: HTMLElement | null = null
let previousOverflow = ''
let previousOverflowPriority = ''

function onBackdropDown(event: PointerEvent) {
  backdropPressed = event.button === 0 && event.target === event.currentTarget
}
function onBackdropUp(event: PointerEvent) {
  if (backdropPressed && event.target === event.currentTarget) emit('close')
  backdropPressed = false
}
function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopImmediatePropagation()
    emit('close')
  } else if (event.key === 'Tab') {
    const buttons = Array.from(overlay.value?.querySelectorAll<HTMLButtonElement>('button') || [])
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
    const next = (index + (event.shiftKey ? -1 : 1) + buttons.length) % buttons.length
    event.preventDefault()
    event.stopImmediatePropagation()
    buttons[next]?.focus()
  } else if (['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End'].includes(event.key)) {
    event.preventDefault()
    event.stopImmediatePropagation()
  }
}
// A late counterpart should retain the active comparison transform.
watch(() => props.images.map(image => image.imagePairId || image.url).join('|'), (value, old) => {
  if (value.split('|')[0] !== old.split('|')[0]) reset()
})
onMounted(() => {
  // Keep the parent dialog's class-based lock intact while owning only this inline override.
  previousOverflow = document.body.style.getPropertyValue('overflow')
  previousOverflowPriority = document.body.style.getPropertyPriority('overflow')
  document.body.style.setProperty('overflow', 'hidden')
  previousFocus = document.activeElement as HTMLElement | null
  closeButton.value?.focus()
  window.addEventListener('keydown', onKeydown, true)
})
onBeforeUnmount(() => {
  if (previousOverflow) document.body.style.setProperty('overflow', previousOverflow, previousOverflowPriority)
  else document.body.style.removeProperty('overflow')
  stopDrag()
  window.removeEventListener('keydown', onKeydown, true)
  previousFocus?.focus()
})
</script>
