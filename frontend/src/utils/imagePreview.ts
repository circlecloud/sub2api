export interface PreviewMedia {
  url: string
  mimeType?: string
  dimensions?: string
  byteSize?: number
  imageRole?: 'original' | 'upscaled'
  imagePairId?: string
}

export interface ImagePreviewEvent {
  mime_type?: string
  byte_size?: number
  image_role?: 'original' | 'upscaled'
  image_pair_id?: string
}

// Count decoded bytes without allocating a decoded copy of large image payloads.
export function imagePreviewMetadata(url: string, event: ImagePreviewEvent = {}): PreviewMedia {
  const comma = url.startsWith('data:') ? url.indexOf(',') : -1
  const header = comma >= 0 ? url.slice(5, comma) : ''
  let byteSize: number | undefined
  if (comma >= 0 && /;base64$/i.test(header)) {
    let length = 0
    let padding = 0
    for (let i = comma + 1; i < url.length; i++) {
      const code = url.charCodeAt(i)
      if (code === 9 || code === 10 || code === 13 || code === 32) continue
      length++
      if (code === 61) padding++
    }
    byteSize = Math.max(0, Math.floor(length * 3 / 4) - padding)
  } else if (comma >= 0) {
    try {
      byteSize = new TextEncoder().encode(decodeURIComponent(url.slice(comma + 1))).length
    } catch { /* Malformed data URLs have unknown size. */ }
  }
  if (byteSize === undefined && Number.isSafeInteger(event.byte_size) && event.byte_size! >= 0) {
    byteSize = event.byte_size
  }
  return {
    url,
    mimeType: header.split(';')[0] || event.mime_type,
    byteSize,
    imageRole: event.image_role === 'original' || event.image_role === 'upscaled' ? event.image_role : undefined,
    imagePairId: event.image_pair_id || undefined
  }
}

export function imagePreviewDownload(image: PreviewMedia, index: number) {
  const mimeType = (image.url.startsWith('data:')
    ? image.url.slice(5, image.url.indexOf(',')).split(';')[0]
    : image.mimeType)?.toLowerCase()
  const extension = ({ 'image/png': 'png', 'image/jpeg': 'jpg', 'image/webp': 'webp', 'image/gif': 'gif', 'image/svg+xml': 'svg' } as Record<string, string>)[mimeType || '']
  if (!extension || !/^(?:data:image\/(?:png|jpeg|webp|gif|svg\+xml)[;,]|blob:)/i.test(image.url)) return undefined
  return { href: image.url, download: `account-test-image-${index + 1}.${extension}`, type: mimeType }
}

export function pairedPreviewImages(selected: PreviewMedia, images: PreviewMedia[]): PreviewMedia[] {
  if (!selected.imagePairId || !selected.imageRole) return [selected]
  const counterpart = images.find(image => image.imagePairId === selected.imagePairId &&
    image.imageRole === (selected.imageRole === 'original' ? 'upscaled' : 'original'))
  if (!counterpart) return [selected]
  return selected.imageRole === 'original' ? [selected, counterpart] : [counterpart, selected]
}
