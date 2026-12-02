import { computed, onBeforeUnmount, ref } from 'vue'

export interface TestAttachment {
  filename: string
  kind: 'image' | 'text'
  size: number
  dataURL: string
}

export const accountTestAttachmentAccept = 'image/png,image/jpeg,image/webp,image/gif,.json,.md,.txt,.csv,.log,.yaml,.yml,.xml'
const imageTypes = new Set(['image/png', 'image/jpeg', 'image/webp', 'image/gif'])
const textTypes = new Set(['', 'text/plain', 'text/markdown', 'text/x-markdown', 'text/csv', 'text/yaml', 'text/x-yaml', 'application/yaml', 'application/x-yaml', 'application/json', 'text/json', 'application/xml', 'text/xml'])
const fail = (key: string): never => { throw new Error(`admin.accounts.attachments.${key}`) }

export function attachmentPayload(items: TestAttachment[]) {
  const images = items.filter(item => item.kind === 'image').map(item => item.dataURL)
  const texts = items.filter(item => item.kind === 'text').map(item => ({ filename: item.filename, file_data: item.dataURL }))
  return {
    ...(images.length === 1 ? { image_data_url: images[0] } : images.length > 1 ? { image_data_urls: images } : {}),
    ...(texts.length ? { text_files: texts } : {})
  }
}

const readDataURL = (file: File) => new Promise<string>((resolve, reject) => {
  const reader = new FileReader()
  reader.onload = () => resolve(String(reader.result || ''))
  reader.onerror = () => reject(new Error('admin.accounts.grok.fileReadFailed'))
  reader.onabort = () => reject(new Error('admin.accounts.grok.fileReadFailed'))
  reader.readAsDataURL(file)
})

export async function readAttachmentBatch(files: File[], existing: TestAttachment[], singleImage = false, options: { preserveBlankText?: boolean } = {}): Promise<TestAttachment[]> {
  if (existing.length + files.length > 16) fail('tooMany')
  let imageCount = existing.filter(item => item.kind === 'image').length
  let imageBytes = existing.filter(item => item.kind === 'image').reduce((sum, item) => sum + item.size, 0)
  let textBytes = existing.filter(item => item.kind === 'text').reduce((sum, item) => sum + item.size, 0)
  const candidates = files.map(file => {
    const kind = imageTypes.has(file.type) ? 'image' : 'text'
    if (kind === 'image') {
      if (file.size > 6 * 1024 * 1024) throw new Error('admin.accounts.imageUploadTooLarge')
      if (singleImage && ++imageCount > 1) fail('singleImage')
      imageBytes += file.size
      if (imageBytes > 24 * 1024 * 1024) fail('imagesTooLarge')
    } else {
      if (!/\.(json|md|txt|csv|log|ya?ml|xml)$/i.test(file.name) || !textTypes.has(file.type.toLowerCase())) fail('invalidText')
      textBytes += file.size
      if (textBytes > 64 * 1024) fail('textTooLarge')
    }
    return { file, kind } as const
  })
  const result: TestAttachment[] = []
  for (const { file, kind } of candidates) {
    let dataURL = await readDataURL(file)
    if (kind === 'text') {
      let text: string
      try {
        const bytes = Uint8Array.from(atob(dataURL.slice(dataURL.indexOf(',') + 1)), char => char.charCodeAt(0))
        text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
      } catch { return fail('invalidText') }
      const hasBinaryControls = Array.from(text).some(char => {
        const code = char.charCodeAt(0)
        return (code < 32 && code !== 9 && code !== 10 && code !== 13) || code === 127
      })
      if (hasBinaryControls || /^\s*%PDF-/i.test(text)) fail('invalidText')
      if (!options.preserveBlankText && !text.trim()) continue
      // Browsers may omit the MIME type for local text files.
      dataURL = `data:${file.type || 'text/plain'};base64,${dataURL.slice(dataURL.indexOf(',') + 1)}`
    }
    result.push({ filename: file.name, kind, size: file.size, dataURL })
  }
  return result
}

export function useAccountTestAttachments(options: { enabled: () => boolean; singleImage?: () => boolean; preserveBlankText?: () => boolean; onError: (key: string) => void }) {
  const attachments = ref<TestAttachment[]>([])
  const isReadingImage = ref(false)
  const imageFileInput = ref<HTMLInputElement | null>(null)
  let version = 0
  const clearImageUpload = () => {
    version++
    isReadingImage.value = false
    attachments.value = []
    if (imageFileInput.value) imageFileInput.value.value = ''
  }
  const removeAttachment = (index: number) => {
    version++
    isReadingImage.value = false
    attachments.value.splice(index, 1)
  }
  const onImageFileChange = async (event: Event) => {
    const input = event.target as HTMLInputElement
    const files = Array.from(input.files || [])
    input.value = ''
    if (!files.length || !options.enabled() || isReadingImage.value) return
    const current = ++version
    isReadingImage.value = true
    try {
      const batch = await readAttachmentBatch(files, attachments.value, options.singleImage?.(), { preserveBlankText: options.preserveBlankText?.() })
      if (current === version) attachments.value.push(...batch)
    } catch (error) {
      if (current === version) options.onError(error instanceof Error ? error.message : 'admin.accounts.grok.fileReadFailed')
    } finally {
      if (current === version) isReadingImage.value = false
    }
  }
  onBeforeUnmount(clearImageUpload)
  return { attachments, isReadingImage, imageFileInput, clearImageUpload, removeAttachment, onImageFileChange, attachmentRequest: computed(() => attachmentPayload(attachments.value)) }
}
