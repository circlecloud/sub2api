import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, mount } from '@vue/test-utils'
import { defineComponent, nextTick, ref } from 'vue'
import TempUnschedRulesFields from '../TempUnschedRulesFields.vue'
import type { TempUnschedRuleForm } from '@/utils/tempUnschedRules'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

function mountFields(rules: TempUnschedRuleForm[] = [], hideEnabledToggle = false, scene: 'temporary' | 'intelligence' = 'temporary') {
  return mount(defineComponent({
    components: { TempUnschedRulesFields },
    setup: () => ({ rules: ref(rules.map(rule => ({ ...rule }))), enabled: ref(true), hideEnabledToggle, scene }),
    template: '<TempUnschedRulesFields v-model="rules" v-model:enabled="enabled" :hide-enabled-toggle="hideEnabledToggle" :scene="scene" />'
  }), { attachTo: document.body, global: { stubs: { Icon: true } } })
}

function getRules(wrapper: ReturnType<typeof mountFields>) {
  return (wrapper.vm as unknown as { rules: TempUnschedRuleForm[] }).rules
}

function getScopeInput(wrapper: ReturnType<typeof mountFields>, scope: 'model' | 'account', index = 0) {
  return wrapper.get<HTMLInputElement>(`[data-testid="temp-unsched-scope-${scope}-${index}"]`)
}

describe('TempUnschedRulesFields', () => {
  it('reuses ordered rule editing for condition detection without changing the temporary scene', async () => {
    const wrapper = mountFields([], true, 'intelligence')
    expect(wrapper.find('[data-testid="temp-unsched-preset-transport"]').exists()).toBe(false)
    await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
    expect(getRules(wrapper)[0]).toMatchObject({ error_code: 429, keywords: 'Rate limit exceeded', window_minutes: 5, threshold: 10, scope: 'model', on_trigger: 'continue' })
    await wrapper.get('[data-testid="temp-unsched-window-0"]').setValue(7)
    await wrapper.get('[data-testid="temp-unsched-threshold-0"]').setValue(12)
    const action = wrapper.get('[data-testid="temp-unsched-on-trigger-0"] button')
    expect(action.text()).toBe('admin.settings.openaiIntelligenceDetection.conditions.continue')
    expect(action.attributes('aria-label')).toBe('admin.settings.openaiIntelligenceDetection.conditions.onTrigger')
    expect(wrapper.get(`label[for="${action.attributes('id')}"]`).text()).toBe('admin.settings.openaiIntelligenceDetection.conditions.onTrigger')
    await action.trigger('click')
    const options = Array.from(document.body.querySelectorAll<HTMLElement>('[role="option"]'))
    expect(options.map(option => option.textContent?.trim())).toEqual(['admin.settings.openaiIntelligenceDetection.conditions.continue', 'admin.settings.openaiIntelligenceDetection.conditions.pause'])
    await new DOMWrapper(options[1]!).trigger('click')
    expect(action.text()).toBe('admin.settings.openaiIntelligenceDetection.conditions.pause')
    await getScopeInput(wrapper, 'account').setValue(true)
    await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
    await wrapper.findAll('[aria-label="admin.accounts.bulkEdit.moveDown"]')[0]!.trigger('click')
    expect(getRules(wrapper)[1]).toMatchObject({ window_minutes: 7, threshold: 12, scope: 'account', on_trigger: 'pause' })
    const ordinary = mountFields()
    await ordinary.get('[data-testid="temp-unsched-add"]').trigger('click')
    expect(ordinary.find('[data-testid="temp-unsched-window-0"]').exists()).toBe(false)
    expect(getRules(ordinary)[0]).not.toHaveProperty('on_trigger')
  })

  it('displays continue for a condition with no saved trigger action', () => {
    const wrapper = mountFields([{ error_code: 429, duration_minutes: 30, keywords: '', description: '' }], true, 'intelligence')
    expect(wrapper.get('[data-testid="temp-unsched-on-trigger-0"] button').text()).toBe('admin.settings.openaiIntelligenceDetection.conditions.continue')
    expect(getRules(wrapper)[0]).not.toHaveProperty('on_trigger')
  })

  it('can hide the enabled toggle and keeps an empty global rule list editable', async () => {
    const wrapper = mountFields([], true)
    expect(wrapper.find('[data-testid="temp-unsched-toggle"]').exists()).toBe(false)
    await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
    expect(getRules(wrapper)).toHaveLength(1)
    await wrapper.get('[aria-label="common.delete"]').trigger('click')
    expect(getRules(wrapper)).toEqual([])
    await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
    expect(getRules(wrapper)).toHaveLength(1)
    expect(wrapper.getComponent(TempUnschedRulesFields).emitted('update:enabled')).toBeUndefined()
  })

  it('renders the notice, compact presets, responsive cards and field-adjacent help', async () => {
    const wrapper = mountFields()
    const preset = wrapper.get('[data-testid="temp-unsched-preset-transport"]')
    expect(preset.text()).toBe('+ admin.accounts.tempUnschedulable.presets.transportLabel')
    expect(preset.classes()).toEqual(expect.arrayContaining(['text-xs', 'py-1.5', 'dark:bg-dark-600']))
    const notice = wrapper.findAll('p').find(item => item.text() === 'admin.accounts.tempUnschedulable.notice')!
    expect(notice.classes()).toEqual(expect.arrayContaining(['text-blue-700', 'dark:text-blue-400']))
    expect(notice.element.parentElement?.classList.contains('bg-blue-50')).toBe(true)
    expect(notice.element.parentElement?.classList.contains('dark:bg-blue-900/20')).toBe(true)

    await preset.trigger('click')
    const row = wrapper.get('[data-testid="temp-unsched-rule-0"]')
    expect(row.classes()).toEqual(expect.arrayContaining(['border-gray-200', 'dark:border-dark-600']))
    const errorCode = wrapper.get('[data-testid="temp-unsched-error-code-0"]')
    const duration = wrapper.get('[data-testid="temp-unsched-duration-0"]')
    expect(errorCode.element.parentElement?.parentElement).toBe(duration.element.parentElement?.parentElement)
    expect(errorCode.element.parentElement?.parentElement?.classList.contains('grid-cols-1')).toBe(true)
    expect(errorCode.element.parentElement?.parentElement?.classList.contains('sm:grid-cols-2')).toBe(true)
    const errorHelp = errorCode.element.nextElementSibling!
    expect(errorHelp.textContent?.trim()).toBe('admin.accounts.tempUnschedulable.errorCodeHint')
    expect(errorCode.attributes('aria-describedby')).toBe(errorHelp.id)
    expect(errorCode.attributes('placeholder')).toBe('admin.accounts.tempUnschedulable.errorCodePlaceholder')
    expect(duration.attributes('placeholder')).toBe('admin.accounts.tempUnschedulable.durationPlaceholder')

    const scopeGroup = wrapper.get('[data-testid="temp-unsched-scope-0"]')
    expect(scopeGroup.attributes('role')).toBe('radiogroup')
    expect(scopeGroup.classes()).toEqual(expect.arrayContaining(['grid-cols-1', 'sm:grid-cols-2']))
    expect(scopeGroup.findAll('input[type="radio"]')).toHaveLength(2)
    for (const [index, scope] of ['Model', 'Account'].entries()) {
      const card = scopeGroup.findAll('label')[index]
      expect(card.text()).toContain(`admin.accounts.tempUnschedulable.scope${scope}`)
      expect(card.text()).toContain(`admin.accounts.tempUnschedulable.scope${scope}Desc`)
    }
    expect(scopeGroup.element.nextElementSibling?.textContent?.trim()).toBe('admin.accounts.tempUnschedulable.scopeHint')
    expect(scopeGroup.attributes('aria-describedby')).toBe(scopeGroup.element.nextElementSibling?.id)
    const keywords = wrapper.get('[data-testid="temp-unsched-keywords-0"]')
    expect(keywords.attributes('placeholder')).toBe('admin.accounts.tempUnschedulable.keywordsPlaceholder')
    expect(keywords.element.nextElementSibling?.textContent?.trim()).toBe('admin.accounts.tempUnschedulable.keywordsHint')
    expect(keywords.attributes('aria-describedby')).toBe(keywords.element.nextElementSibling?.id)
    expect(wrapper.get('[data-testid="temp-unsched-description-0"]').attributes('placeholder')).toBe('admin.accounts.tempUnschedulable.descriptionPlaceholder')
    expect(wrapper.get('[data-testid="temp-unsched-add"]').classes()).toEqual(expect.arrayContaining(['w-full', 'border-dashed', 'dark:border-dark-500']))
  })

  it('edits a stable focused row, preserves ordering and supports removal', async () => {
    const wrapper = mountFields()
    await wrapper.get('[data-testid="temp-unsched-preset-transport"]').trigger('click')
    await wrapper.get('[data-testid="temp-unsched-preset-rateLimit"]').trigger('click')
    expect(getRules(wrapper)[0].error_code).toBe(0)
    expect(getScopeInput(wrapper, 'model').element.checked).toBe(true)
    await getScopeInput(wrapper, 'account').setValue(true)
    const input = wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-keywords-0"]')
    input.element.focus()
    await input.setValue('network; timeout')
    expect(wrapper.get('[data-testid="temp-unsched-keywords-0"]').element).toBe(input.element)
    expect(document.activeElement).toBe(input.element)
    const scopeName = getScopeInput(wrapper, 'account').attributes('name')
    expect(wrapper.findAll('[aria-label="admin.accounts.bulkEdit.moveUp"]')[0].attributes('disabled')).toBeDefined()
    expect(wrapper.findAll('[aria-label="admin.accounts.bulkEdit.moveDown"]')[1].attributes('disabled')).toBeDefined()
    await wrapper.findAll('[aria-label="admin.accounts.bulkEdit.moveDown"]')[0].trigger('click')
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-error-code-0"]').element.value).toBe('429')
    expect(wrapper.get('[data-testid="temp-unsched-keywords-1"]').element).toBe(input.element)
    expect(getScopeInput(wrapper, 'account', 1).attributes('name')).toBe(scopeName)
    await wrapper.findAll('[aria-label="admin.accounts.bulkEdit.moveUp"]')[1].trigger('click')
    expect(wrapper.get('[data-testid="temp-unsched-keywords-0"]').element).toBe(input.element)
    await wrapper.findAll('[aria-label="common.delete"]')[1].trigger('click')
    expect(wrapper.find('[data-testid="temp-unsched-keywords-1"]').exists()).toBe(false)
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-keywords-0"]').element.value).toBe('network; timeout')
    expect(getScopeInput(wrapper, 'account').element.checked).toBe(true)
    await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue('429,503')
    expect(getRules(wrapper)[0].error_code).toBe('429,503')
    await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue('')
    expect(getRules(wrapper)[0].error_code).toBe('')
  })

  it('selects scope from either card label and with arrow keys while keeping rows independent', async () => {
    const wrapper = mountFields([
      { error_code: 401, duration_minutes: 180, keywords: '', description: '' },
      { error_code: 401, duration_minutes: 30, keywords: '', description: '', scope: 'model' }
    ])
    expect(getScopeInput(wrapper, 'account').element.checked).toBe(true)
    expect(getScopeInput(wrapper, 'model', 1).element.checked).toBe(true)
    expect(getScopeInput(wrapper, 'model').attributes('name')).not.toBe(getScopeInput(wrapper, 'model', 1).attributes('name'))
    expect(wrapper.getComponent(TempUnschedRulesFields).emitted('update:modelValue')).toBeUndefined()

    getScopeInput(wrapper, 'model').element.closest('label')!.click()
    await nextTick()
    expect(getRules(wrapper)[0].scope).toBe('model')
    expect(getScopeInput(wrapper, 'model').element.checked).toBe(true)
    expect(getScopeInput(wrapper, 'model').element.closest('label')?.classList.contains('border-primary-500')).toBe(true)
    getScopeInput(wrapper, 'account').element.closest('label')!.click()
    await nextTick()
    expect(getRules(wrapper)[0].scope).toBe('account')
    expect(getScopeInput(wrapper, 'account').element.checked).toBe(true)

    for (const [key, from, to] of [
      ['ArrowRight', 'account', 'model'],
      ['ArrowDown', 'model', 'account'],
      ['ArrowLeft', 'account', 'model'],
      ['ArrowUp', 'model', 'account'],
      ['Home', 'account', 'model'],
      ['End', 'model', 'account']
    ] as const) {
      await getScopeInput(wrapper, from).trigger('keydown', { key })
      expect(getRules(wrapper)[0].scope).toBe(to)
      expect(getScopeInput(wrapper, to).element.checked).toBe(true)
      expect(document.activeElement).toBe(getScopeInput(wrapper, to).element)
    }
    expect(getScopeInput(wrapper, 'model', 1).element.checked).toBe(true)
    expect(getRules(wrapper)[1].scope).toBe('model')
  })

  it('adds a 30-minute rule and preserves stored values across enable toggles', async () => {
    const stored: TempUnschedRuleForm = { error_code: 403, duration_minutes: 180, keywords: 'permission', description: 'stored', scope: 'account' }
    const wrapper = mountFields([stored])
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-duration-0"]').element.value).toBe('180')
    await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
    expect(getRules(wrapper)).toEqual([stored, { error_code: null, duration_minutes: 30, keywords: '', description: '', scope: 'model' }])
    await wrapper.get('[data-testid="temp-unsched-duration-1"]').setValue('')
    expect(getRules(wrapper)[1].duration_minutes).toBeNull()
    await wrapper.get('[data-testid="temp-unsched-duration-1"]').setValue(45)
    await wrapper.get('[data-testid="temp-unsched-description-1"]').setValue('new rule')
    const rules = getRules(wrapper)
    await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="temp-unsched-rule-0"]').exists()).toBe(false)
    expect(getRules(wrapper)).toEqual(rules)
    await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-duration-0"]').element.value).toBe('180')
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-duration-1"]').element.value).toBe('45')
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-description-1"]').element.value).toBe('new rule')
    expect(getScopeInput(wrapper, 'account').element.checked).toBe(true)
  })
})
