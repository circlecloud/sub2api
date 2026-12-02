import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount } from '@vue/test-utils'
import ProxiesView from '../ProxiesView.vue'

const { list, create, update, batchCreate, getAllWithCount, showError } = vi.hoisted(() => ({ list: vi.fn(), create: vi.fn(), update: vi.fn(), batchCreate: vi.fn(), getAllWithCount: vi.fn(), showError: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { proxies: { list, create, update, batchCreate, getAllWithCount } } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key }),
}))
const mountView = () => shallowMount(ProxiesView, {
  global: { stubs: {
    AppLayout: { template: '<div><slot /></div>' },
    TablePageLayout: { template: '<div><slot name="table" /></div>' },
    DataTable: { props: ['data'], template: '<div v-for="row in data" :key="row.id"><slot name="cell-actions" :row="row" /></div>' },
    BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
  } },
})
let wrapper: ReturnType<typeof mountView>
beforeEach(() => {
  vi.clearAllMocks()
  list.mockResolvedValue({ items: [{ id: 9, name: 'proxy', protocol: 'http', host: 'proxy.example', port: 8080, username: 'old-user', status: 'active' }], total: 1, pages: 1 })
  getAllWithCount.mockResolvedValue([])
  create.mockResolvedValue({})
  update.mockResolvedValue({})
  batchCreate.mockResolvedValue({ created: 1, skipped: 0 })
})
afterEach(() => wrapper?.unmount())
async function edit() {
  wrapper = mountView(); await flushPromises()
  await wrapper.findAll('button').find(button => button.text() === 'common.edit')!.trigger('click')
}
async function submit() {
  await wrapper.get('#edit-proxy-form').trigger('submit'); await flushPromises()
  expect(update).toHaveBeenCalledTimes(1)
  return update.mock.calls[0][1]
}

type ProxyForm = { name: string; protocol: string; host: string; port: number; username: string; password: string }
const view = () => wrapper.vm as unknown as {
  createForm: ProxyForm
  editForm: ProxyForm & { pool_links_text: string }
  showCreateModal: boolean
  createMode: 'standard' | 'batch'
  batchParseResult: { valid: number; invalid: number }
  protocolOptions: { value: string }[]
  protocolSelectOptions: { value: string }[]
  handleCreateProxy: () => Promise<void>
  parseProxyUrl: (line: string) => { password: string } | null
}
const ssProxy = { id: 9, name: 'ss-proxy', protocol: 'ss', host: 'proxy.example', port: 8388, username: 'aes-128-gcm', password: ' original password ', status: 'active' }
async function editSS(overrides = {}) {
  list.mockResolvedValue({ items: [{ ...ssProxy, ...overrides }], total: 1, pages: 1 })
  await edit()
}
async function createSS() {
  wrapper = mountView()
  await flushPromises()
  Object.assign(view().createForm, { name: 'ss-proxy', protocol: 'ss', host: 'proxy.example', port: 8388, username: 'aes-128-gcm', password: ' secret ' })
  view().showCreateModal = true
  await flushPromises()
}

describe('Shadowsocks proxy forms', () => {
  it('preserves SS batch URL passwords and trims ordinary proxy passwords', async () => {
    wrapper = mountView()
    await flushPromises()
    expect(view().parseProxyUrl('SS://aes-128-gcm: secret @proxy.example:8388')?.password).toBe(' secret ')
    expect(view().parseProxyUrl('http://user: secret @proxy.example:8080')?.password).toBe('secret')
  })

  it('offers SS in filters and the shared create/edit protocol options', async () => {
    await createSS()
    expect(view().protocolOptions).toContainEqual(expect.objectContaining({ value: 'ss' }))
    expect(view().protocolSelectOptions).toContainEqual(expect.objectContaining({ value: 'ss' }))
  })

  it('shows a required encryption method and maps it to username without trimming the password', async () => {
    await createSS()
    expect(wrapper.get('#create-proxy-form').text()).toContain('admin.proxies.ssMethodHint')
    expect(wrapper.get('input[placeholder="admin.proxies.ssMethodPlaceholder"]').attributes()).toHaveProperty('required')
    expect(wrapper.get('#create-proxy-form input[type="password"]').attributes()).toHaveProperty('required')
    await wrapper.get('#create-proxy-form').trigger('submit')
    await flushPromises()
    expect(create).toHaveBeenCalledWith(expect.objectContaining({ protocol: 'ss', username: 'aes-128-gcm', password: ' secret ' }))
  })

  it.each([
    ['host', ' ', 'hostRequired'],
    ['port', 0, 'portInvalid'],
    ['port', 65536, 'portInvalid'],
    ['port', 1.5, 'portInvalid'],
    ['port', Number.NaN, 'portInvalid'],
    ['username', ' ', 'ssMethodRequired'],
    ['password', '', 'ssPasswordRequired'],
  ])('rejects invalid SS creation field %s=%s', async (field, value, error) => {
    await createSS()
    Object.assign(view().createForm, { [field]: value })
    await view().handleCreateProxy()
    expect(create).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith(`admin.proxies.${error}`)
  })

  it('prefills the SS method and password and omits an untouched password', async () => {
    await editSS()
    expect(wrapper.get('input[placeholder="admin.proxies.ssMethodPlaceholder"]').element).toHaveProperty('value', 'aes-128-gcm')
    expect(wrapper.get('#edit-proxy-form input[type="password"]').element).toHaveProperty('value', ' original password ')
    expect(wrapper.get('#edit-proxy-form').text()).toContain('admin.proxies.ssMethodHint')
    view().editForm.name = 'renamed'
    const payload = await submit()
    expect(payload.username).toBe('aes-128-gcm')
    expect(payload).not.toHaveProperty('password')
  })

  it('preserves whitespace in a replacement SS password', async () => {
    await editSS()
    await wrapper.get('#edit-proxy-form input[type="password"]').setValue(' replacement ')
    expect((await submit()).password).toBe(' replacement ')
  })

  it('rejects explicitly clearing an SS password', async () => {
    await editSS()
    await wrapper.get('#edit-proxy-form input[type="password"]').setValue('')
    await wrapper.get('#edit-proxy-form').trigger('submit')
    expect(update).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.proxies.ssPasswordRequired')
  })

  it('rejects clearing the SS method', async () => {
    await editSS()
    await wrapper.get('input[placeholder="admin.proxies.ssMethodPlaceholder"]').setValue(' ')
    await wrapper.get('#edit-proxy-form').trigger('submit')
    expect(update).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.proxies.ssMethodRequired')
  })

  it('requires credentials when switching HTTP to SS', async () => {
    await edit()
    view().editForm.protocol = 'ss'
    view().editForm.username = ''
    await flushPromises()
    await wrapper.get('#edit-proxy-form').trigger('submit')
    expect(showError).toHaveBeenLastCalledWith('admin.proxies.ssMethodRequired')
    view().editForm.username = 'aes-128-gcm'
    await wrapper.get('#edit-proxy-form').trigger('submit')
    expect(showError).toHaveBeenLastCalledWith('admin.proxies.ssPasswordRequired')
    expect(update).not.toHaveBeenCalled()
    await wrapper.get('#edit-proxy-form input[type="password"]').setValue(' secret ')
    expect(await submit()).toMatchObject({ protocol: 'ss', username: 'aes-128-gcm', password: ' secret ' })
  })

  it('keeps an existing password when switching HTTP to SS with a valid method', async () => {
    await editSS({ protocol: 'http', username: 'old-user' })
    view().editForm.protocol = 'ss'
    view().editForm.username = 'aes-128-gcm'
    const payload = await submit()
    expect(payload).toMatchObject({ protocol: 'ss', username: 'aes-128-gcm' })
    expect(payload).not.toHaveProperty('password')
  })

  it('restores optional fields when switching the create form from SS to HTTP', async () => {
    await createSS()
    view().createForm.protocol = 'http'
    await flushPromises()
    expect(wrapper.get('#create-proxy-form').text()).toContain('admin.proxies.username')
    expect(wrapper.get('#create-proxy-form').text()).not.toContain('admin.proxies.ssMethodHint')
    expect(wrapper.get('#create-proxy-form input[type="password"]').attributes()).not.toHaveProperty('required')
  })

  it('clears SS credentials when switching to a pool', async () => {
    await editSS()
    view().editForm.protocol = 'pool'
    view().editForm.pool_links_text = 'socks5h://proxy.example:1080'
    expect(await submit()).toMatchObject({ protocol: 'pool', host: '', port: 0, username: '', password: '' })
  })

  it('restores optional username semantics when switching SS to HTTP', async () => {
    await editSS()
    view().editForm.protocol = 'http'
    await flushPromises()
    expect(wrapper.get('#edit-proxy-form').text()).toContain('admin.proxies.username')
    expect(wrapper.get('#edit-proxy-form').text()).not.toContain('admin.proxies.ssMethodHint')
    view().editForm.username = ''
    await wrapper.get('#edit-proxy-form input[type="password"]').setValue('')
    expect(await submit()).toMatchObject({ protocol: 'http', username: '', password: '' })
  })

  it('clears SS credentials when switching to direct', async () => {
    await editSS()
    view().editForm.protocol = 'direct'
    expect(await submit()).toMatchObject({ protocol: 'direct', host: '', port: 0, username: '', password: '' })
  })
})

const base64 = (value: string) => Buffer.from(value, 'utf8').toString('base64')
const urlBase64 = (value: string) => Buffer.from(value, 'utf8').toString('base64url')
const batchSS = { protocol: 'ss', host: 'proxy.example', port: 8388, username: 'aes-128-gcm', password: 'secret' }
async function quickAdd(line: string) {
  wrapper = mountView()
  await flushPromises()
  view().showCreateModal = true
  view().createMode = 'batch'
  await flushPromises()
  await wrapper.get('textarea').setValue(line)
}
async function submitQuickAdd() {
  await wrapper.findAll('button').find(button => button.text() === 'admin.proxies.importProxies')!.trigger('click')
  await flushPromises()
}

describe('quick add SS share links', () => {
  it.each([
    ['SIP002 standard', `ss://${base64('aes-128-gcm:secret')}@proxy.example:8388`, batchSS],
    ['SIP002 padded', `ss://${base64('aes-128-gcm:secret!')}@proxy.example:8388`, { ...batchSS, password: 'secret!' }],
    ['SIP002 unpadded', `ss://${base64('aes-128-gcm:secret!').replace(/=+$/, '')}@proxy.example:8388/`, { ...batchSS, password: 'secret!' }],
    ['standard alphabet', `ss://${base64('aes-128-gcm:>>>???')}@proxy.example:8388`, { ...batchSS, password: '>>>???' }],
    ['URL-safe padded', `ss://${base64('aes-128-gcm:>>>???!').replace(/\+/g, '-').replace(/\//g, '_')}@proxy.example:8388`, { ...batchSS, password: '>>>???!' }],
    ['legacy standard', `ss://${base64('aes-128-gcm:secret@proxy.example:8388')}`, batchSS],
    ['legacy unpadded', `ss://${base64('aes-128-gcm:secret@proxy.example:8388').replace(/=+$/, '')}`, batchSS],
    ['empty remark', 'ss://aes-128-gcm:secret@proxy.example:8388#', batchSS],
    ['blank remark', 'ss://aes-128-gcm:secret@proxy.example:8388#%20', batchSS],
    ['SIP002 URL-safe', `ss://${urlBase64('aes-128-gcm:>>>???')}@proxy.example:8388`, { ...batchSS, password: '>>>???' }],
    ['legacy URL-safe', `ss://${urlBase64('aes-128-gcm:>>>???@proxy.example:8388')}`, { ...batchSS, password: '>>>???' }],
    ['Chinese remark', `ss://${base64('aes-128-gcm:secret')}@proxy.example:8388#%E9%A6%99%E6%B8%AF%20%E8%8A%82%E7%82%B9`, { ...batchSS, name: '香港 节点' }],
    ['legacy remark', `ss://${base64('aes-128-gcm:secret@proxy.example:8388')}#香港`, { ...batchSS, name: '香港' }],
    ['plain remark and whitespace', 'ss://aes-128-gcm: secret @proxy.example:8388#%E9%A6%99%E6%B8%AF', { ...batchSS, password: ' secret ', name: '香港' }],
    ['plain without remark', 'SS://aes-128-gcm: secret @proxy.example:8388', { ...batchSS, password: ' secret ' }],
    ['SIP002 IPv6', `ss://${base64('aes-128-gcm: secret ')}@[2001:db8::1]:8388`, { ...batchSS, host: '2001:db8::1', password: ' secret ' }],
    ['legacy IPv6', `ss://${base64('aes-128-gcm:secret@[2001:db8::1]:8388')}`, { ...batchSS, host: '2001:db8::1' }],
    ['plain IPv6', 'ss://aes-128-gcm:secret@[::1]:8388', { ...batchSS, host: '::1' }],
    ['UTF-8 credentials', `ss://${base64('aes-128-gcm: 密码 ')}@proxy.example:8388`, { ...batchSS, password: ' 密码 ' }],
    ...['http', 'https', 'socks5', 'socks5h'].map(protocol => [protocol, `${protocol}:// user : secret @proxy.example:8388`, { ...batchSS, protocol, username: 'user' }]),
    ['HTTP without credentials', 'http://proxy.example:8388', { ...batchSS, protocol: 'http', username: '', password: '' }],
  ])('submits %s through the batch API', async (_label, line, expected) => {
    await quickAdd(line as string)
    expect(view().batchParseResult).toMatchObject({ valid: 1, invalid: 0 })
    await submitQuickAdd()
    expect(batchCreate).toHaveBeenCalledTimes(1)
    expect(batchCreate).toHaveBeenCalledWith([expected])
  })

  it.each([
    'ss://!!!@proxy.example:8388',
    'ss://a@proxy.example:8388',
    'ss://YWJj====@proxy.example:8388',
    'ss:///w==@proxy.example:8388',
    `ss://${base64('aes-128-gcm:secret!').replace(/==$/, '=')}@proxy.example:8388`,
    'ss://aes-128-gcm:secret@[1234]:8388',
    'ss://aes-128-gcm:secret@proxy.example:8388/path',
    'ss://!!!!',
    `ss://${base64('aes-128-gcm:')}@proxy.example:8388`,
    `ss://${base64(':secret')}@proxy.example:8388`,
    `ss://${base64('missing-colon')}@proxy.example:8388`,
    'ss://proxy.example:8388',
    'ss://aes-128-gcm:@proxy.example:8388',
    'ss://:secret@proxy.example:8388',
    'ss://aes-128-gcm:secret@proxy.example:0',
    'ss://aes-128-gcm:secret@proxy.example:65536',
    'ss://aes-128-gcm:secret@bad host:8388',
    'ss://aes-128-gcm:secret@proxy.example:8388#%ZZ',
    `ss://${base64('aes-128-gcm:secret')}@proxy.example:8388/?plugin=obfs-local`,
    `ss://${base64('aes-128-gcm:secret@proxy.example:8388')}?plugin=obfs-local`,
    'ss://aes-128-gcm:secret@proxy.example:8388?plugin=obfs-local',
    `ss://${base64('aes-128-gcm:secret')}@proxy.example:8388/?plugin=obfs-local@other:8388`,
    'ss://aes-128-gcm:secret@proxy.example:8388?plugin=obfs-local@other:8388',
  ])('counts invalid link without throwing: %s', async line => {
    await quickAdd(line)
    expect(view().batchParseResult).toMatchObject({ valid: 0, invalid: 1 })
    await submitQuickAdd()
    expect(batchCreate).not.toHaveBeenCalled()
  })
})

describe('proxy credential updates', () => {
  it('sends an explicit empty username when cleared', async () => {
    await edit()
    const username = wrapper.findAll<HTMLInputElement>('#edit-proxy-form input').find(input => input.element.value === 'old-user')!
    await username.setValue('')
    const payload = await submit()
    expect(payload.username).toBe('')
    expect(payload).not.toHaveProperty('password')
  })

  it('sends an explicit empty password when the user clears the field', async () => {
    await edit()
    await wrapper.get('#edit-proxy-form input[type="password"]').setValue('')
    expect((await submit()).password).toBe('')
  })

  it('omits an untouched password when saving other settings', async () => {
    await edit()
    const payload = await submit()
    expect(payload.username).toBe('old-user')
    expect(payload).not.toHaveProperty('password')
  })

  it('keeps trimming a replacement password', async () => {
    await edit()
    await wrapper.get('#edit-proxy-form input[type="password"]').setValue(' new-password ')
    expect((await submit()).password).toBe('new-password')
  })
})
