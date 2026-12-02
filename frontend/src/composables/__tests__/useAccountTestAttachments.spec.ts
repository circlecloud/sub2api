import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { attachmentPayload, readAttachmentBatch, useAccountTestAttachments, type TestAttachment } from '../useAccountTestAttachments'

const image = (name = 'a.png', size = 1) => new File([new Uint8Array(size)], name, { type: 'image/png' })
const text = (body = '中文', name = 'a.txt', type = 'text/plain') => new File([body], name, { type })
const existing = (kind: 'image' | 'text', size: number): TestAttachment => ({ kind, size, filename: 'existing', dataURL: 'data:image/png;base64,AA==' })
afterEach(() => vi.unstubAllGlobals())

describe('account test attachments', () => {
  it('preserves order and uses compatible payloads', async () => {
    expect(attachmentPayload([])).toEqual({})
    const first = await readAttachmentBatch([image(), text(), image('b.png')], [])
    expect(first.map(item => item.filename)).toEqual(['a.png', 'a.txt', 'b.png'])
    expect(attachmentPayload(first)).toEqual({ image_data_urls: [first[0]!.dataURL, first[2]!.dataURL], text_files: [{ filename: 'a.txt', file_data: first[1]!.dataURL }] })
    expect(attachmentPayload(first.slice(0, 1))).toEqual({ image_data_url: first[0]!.dataURL })
  })

  it.each(['json', 'md', 'txt', 'csv', 'log', 'yaml', 'yml', 'xml'])('accepts UTF-8 %s with missing browser MIME', async ext => {
    const files = await readAttachmentBatch([text('中文内容', `file.${ext}`, '')], [])
    expect(files[0]!.dataURL).toMatch(/^data:text\/plain;base64,/)
  })

  it.each([
    'text/plain', 'text/markdown', 'text/x-markdown', 'text/csv', 'text/yaml', 'text/x-yaml',
    'application/yaml', 'application/x-yaml', 'application/json', 'text/json', 'application/xml', 'text/xml'
  ])('preserves UTF-8 contents, whitespace and filenames for the existing text MIME %s', async type => {
    const body = '\n中文内容 𠮷\n  indented text\t\n '
    const files = await readAttachmentBatch([text(body, '说明.txt', type)], [])
    const payload = attachmentPayload(files)
    expect(payload.text_files).toHaveLength(1)
    expect(payload.text_files![0]!.filename).toBe('说明.txt')
    const dataURL = payload.text_files![0]!.file_data
    expect(dataURL).toMatch(new RegExp(`^data:${type};base64,`))
    const bytes = Uint8Array.from(atob(dataURL.slice(dataURL.indexOf(',') + 1)), char => char.charCodeAt(0))
    expect(new TextDecoder('utf-8', { fatal: true }).decode(bytes)).toBe(body)
  })

  it.each([
    new File([new Uint8Array([0xff, 0xfe])], 'a.txt', { type: 'text/plain' }),
    text('%PDF-1.4', 'a.txt'), text('a\0b'), text('hello', 'a.exe'), text('hello', 'a.txt', 'application/pdf')
  ])('rejects unsafe text: $name', async file => {
    await expect(readAttachmentBatch([file], [])).rejects.toThrow('invalidText')
  })

  it('ignores whitespace and applies cumulative text limits', async () => {
    expect(await readAttachmentBatch([text(' \n\t')], [])).toEqual([])
    expect(await readAttachmentBatch([text('a'.repeat(65536))], [])).toHaveLength(1)
    await expect(readAttachmentBatch([text('a')], [existing('text', 65536)])).rejects.toThrow('textTooLarge')
  })

  it.each(['', ' \n\t  '])('preserves blank text %j only when the text-test option is enabled', async body => {
    const file = text(body, 'notes.txt')
    const retained = await readAttachmentBatch([file], [], false, { preserveBlankText: true })
    expect(retained).toHaveLength(1)
    expect(retained[0]).toMatchObject({ filename: 'notes.txt', kind: 'text', size: file.size })
    expect(attachmentPayload(retained)).toEqual({ text_files: [{ filename: 'notes.txt', file_data: `data:text/plain;base64,${btoa(body)}` }] })
    expect(await readAttachmentBatch([file], [])).toEqual([])
    expect(await readAttachmentBatch([file], [], false, { preserveBlankText: false })).toEqual([])
  })

  it('uses the current mode option when reading blank text', async () => {
    let preserveBlankText = false
    let state!: ReturnType<typeof useAccountTestAttachments>
    const wrapper = mount(defineComponent({ setup() { state = useAccountTestAttachments({ enabled: () => true, preserveBlankText: () => preserveBlankText, onError: vi.fn() }); return () => null } }))
    const select = () => state.onImageFileChange({ target: { files: [text(' \n', 'notes.txt')], value: '' } } as unknown as Event)
    await select()
    expect(state.attachments.value).toEqual([])
    preserveBlankText = true
    await select()
    expect(state.attachmentRequest.value).toEqual({ text_files: [{ filename: 'notes.txt', file_data: 'data:text/plain;base64,IAo=' }] })
    wrapper.unmount()
  })

  it('allows 16 mixed files, rejects 17 including existing drafts', async () => {
    const batch = await readAttachmentBatch([...Array.from({ length: 8 }, () => image()), ...Array.from({ length: 8 }, () => text())], [])
    expect(batch).toHaveLength(16)
    await expect(readAttachmentBatch([text()], batch)).rejects.toThrow('tooMany')
    expect(await readAttachmentBatch([text()], batch.slice(1))).toHaveLength(1)
    await expect(readAttachmentBatch(Array.from({ length: 17 }, () => image()), [])).rejects.toThrow('tooMany')
  })

  it('enforces image budgets and Grok single-image limit', async () => {
    await expect(readAttachmentBatch([image('large.png', 6 * 1024 * 1024 + 1)], [])).rejects.toThrow('imageUploadTooLarge')
    await expect(readAttachmentBatch([image()], [existing('image', 24 * 1024 * 1024)])).rejects.toThrow('imagesTooLarge')
    await expect(readAttachmentBatch([image(), image()], [], true)).rejects.toThrow('singleImage')
    expect(await readAttachmentBatch([image(), text()], [], true)).toHaveLength(2)
  })

  it('appends atomically, preserves drafts on failure and supports remove/clear', async () => {
    let state!: ReturnType<typeof useAccountTestAttachments>
    const onError = vi.fn()
    const wrapper = mount(defineComponent({ setup() { state = useAccountTestAttachments({ enabled: () => true, onError }); return () => null } }))
    const select = (files: File[]) => state.onImageFileChange({ target: { files, value: '' } } as unknown as Event)
    await select([image()])
    await select([text()])
    await select([image('b.png'), text('%PDF-1.4')])
    expect(state.attachments.value.map(item => item.filename)).toEqual(['a.png', 'a.txt'])
    expect(onError).toHaveBeenCalled()
    state.removeAttachment(0)
    expect(state.attachments.value[0]!.kind).toBe('text')
    state.clearImageUpload()
    expect(state.attachments.value).toEqual([])
    wrapper.unmount()
  })

  it('keeps drafts across mode capability gates and ignores selections while disabled', async () => {
    let enabled = true
    let state!: ReturnType<typeof useAccountTestAttachments>
    const onError = vi.fn()
    const wrapper = mount(defineComponent({ setup() { state = useAccountTestAttachments({ enabled: () => enabled, onError }); return () => null } }))
    const select = (files: File[]) => state.onImageFileChange({ target: { files, value: '' } } as unknown as Event)
    await select([image()])
    enabled = false
    await select([text('hidden selection')])
    expect(state.attachments.value.map(item => item.filename)).toEqual(['a.png'])
    expect(state.isReadingImage.value).toBe(false)
    enabled = true
    await select([text('中文\n  content', '说明.md', 'text/markdown')])
    expect(state.attachments.value.map(item => item.filename)).toEqual(['a.png', '说明.md'])
    expect(state.attachmentRequest.value).toMatchObject({ image_data_url: state.attachments.value[0]!.dataURL, text_files: [{ filename: '说明.md', file_data: state.attachments.value[1]!.dataURL }] })
    expect(onError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['clear', 'remove', 'unmount'])('isolates late reads after %s', async action => {
    let finishRead!: () => void
    vi.stubGlobal('FileReader', class { result = 'data:image/png;base64,AA=='; onload = () => {}; readAsDataURL() { finishRead = () => this.onload() } })
    let state!: ReturnType<typeof useAccountTestAttachments>
    const wrapper = mount(defineComponent({ setup() { state = useAccountTestAttachments({ enabled: () => true, onError: vi.fn() }); return () => null } }))
    const pending = state.onImageFileChange({ target: { files: [image()], value: '' } } as unknown as Event)
    expect(state.isReadingImage.value).toBe(true)
    if (action === 'clear') state.clearImageUpload()
    else if (action === 'remove') state.removeAttachment(0)
    else wrapper.unmount()
    finishRead()
    await pending
    await flushPromises()
    expect(state.attachments.value).toEqual([])
    expect(state.isReadingImage.value).toBe(false)
    wrapper.unmount()
  })
})
