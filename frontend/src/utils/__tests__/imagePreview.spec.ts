import { describe, expect, it } from 'vitest'
import { imagePreviewDownload, imagePreviewMetadata, pairedPreviewImages } from '../imagePreview'

describe('image preview metadata', () => {
  it.each([
    ['data:image/png;base64,QUJD', 3],
    ['data:image/jpeg;base64,YQ==', 1],
    ['data:image/webp;base64,YWI=', 2],
    ['data:image/png;base64,YW\nI=', 2],
    ['data:image/png;base64,YWI', 2],
    ['data:image/svg+xml,%3Csvg%3E', 5]
  ])('counts decoded file bytes for %s', (url, bytes) => {
    expect(imagePreviewMetadata(url).byteSize).toBe(bytes)
  })
  it.each([
    ['image/png', 'png'], ['image/jpeg', 'jpg'], ['image/webp', 'webp'], ['image/gif', 'gif'], ['image/svg+xml', 'svg']
  ])('keeps original %s bytes and download extension', (mime, extension) => {
    const url = `data:${mime};base64,QUJD`
    const image = imagePreviewMetadata(url, { mime_type: 'image/png' })
    expect(imagePreviewDownload(image, 1)).toEqual({ href: url, download: `account-test-image-2.${extension}`, type: mime })
  })
  it('keeps encoded SVG MIME and excludes executable download URLs', () => {
    const url = 'data:image/svg+xml,%3Csvg%3E%3C%2Fsvg%3E'
    expect(imagePreviewDownload(imagePreviewMetadata(url), 0)).toMatchObject({ href: url, download: 'account-test-image-1.svg', type: 'image/svg+xml' })
    for (const value of ['javascript:alert(1)', 'data:text/html;base64,QUJD', 'file:///tmp/image.svg']) {
      expect(imagePreviewDownload({ url: value, mimeType: 'image/svg+xml' }, 0)).toBeUndefined()
    }
  })
  it('downloads existing image blobs unchanged and keeps remote URLs out of navigation links', () => {
    expect(imagePreviewDownload({ url: 'blob:https://example.test/image', mimeType: 'image/svg+xml' }, 0))
      .toEqual({ href: 'blob:https://example.test/image', download: 'account-test-image-1.svg', type: 'image/svg+xml' })
    for (const url of ['https://images.example.test/result.svg', 'http://images.example.test/missing.gif']) {
      expect(imagePreviewDownload({ url, mimeType: 'image/svg+xml' }, 0)).toBeUndefined()
    }
  })
  it('uses actual data URL format and bytes rather than upstream estimates', () => {
    expect(imagePreviewMetadata('data:image/png;base64,YQ==', { mime_type: 'image/webp', byte_size: 50 }))
      .toMatchObject({ mimeType: 'image/png', byteSize: 1 })
  })
  it('uses trustworthy remote byte metadata and keeps unknown sizes unknown', () => {
    expect(imagePreviewMetadata('https://example.test/a.png', { byte_size: 102400 }).byteSize).toBe(102400)
    for (const byte_size of [undefined, -1, Infinity, NaN, 2.5]) {
      expect(imagePreviewMetadata('https://example.test/a.png', { byte_size }).byteSize).toBeUndefined()
    }
  })
  it('handles large base64 without decoded allocation', () => {
    expect(imagePreviewMetadata(`data:image/png;base64,${'QUJD'.repeat(100000)}`).byteSize).toBe(300000)
  })
  it('pairs only explicit roles in the same pair and orders originals first', () => {
    const original = imagePreviewMetadata('one', { image_pair_id: 'a', image_role: 'original' })
    const unrelated = imagePreviewMetadata('two', { image_pair_id: 'b', image_role: 'upscaled' })
    const upscaled = imagePreviewMetadata('three', { image_pair_id: 'a', image_role: 'upscaled' })
    expect(pairedPreviewImages(original, [original, unrelated])).toEqual([original])
    expect(pairedPreviewImages(upscaled, [original, unrelated, upscaled])).toEqual([original, upscaled])
    const plain = imagePreviewMetadata('four')
    expect(pairedPreviewImages(plain, [original, upscaled, plain])).toEqual([plain])
  })
})
