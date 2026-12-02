import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import JSONRawMethodNameInput from '../JSONRawMethodNameInput.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

function mountName(name: string) {
  const wrapper = mount(JSONRawMethodNameInput, {
    props: {
      modelValue: name, inputId: 'method', testId: 'method-name',
      'onUpdate:modelValue': (value: string) => { void wrapper.setProps({ modelValue: value }) },
    },
  })
  return wrapper
}

describe('JSON RAW method name input', () => {
  it('preserves existing CR/LF/Tab names without edits and uses an ordinary one-row textarea', async () => {
    const name = 'Excel.\r\nRun\t'
    const wrapper = mountName(name)
    const input = wrapper.get<HTMLTextAreaElement>('[data-testid="method-name"]')
    expect(input.element.tagName).toBe('TEXTAREA')
    expect(input.attributes('rows')).toBe('1')
    expect(input.element.value).toBe('Excel.\nRun\t')
    expect(wrapper.props('modelValue')).toBe(name)
    expect(wrapper.vm.getDraft()).toBe(JSON.stringify([name, false]))
    expect(wrapper.find('details').exists()).toBe(false)
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(() => wrapper.vm.validate()).not.toThrow()
    const next = 'Excel.\nExecute\t'
    await input.setValue(next)
    expect(wrapper.props('modelValue')).toBe('Excel.\r\nExecute\t')
    expect(() => wrapper.vm.validate()).not.toThrow()
    wrapper.unmount()
  })

  it('keeps original CRLF and CR outside edits and preserves the editing caret', async () => {
    const wrapper = mountName('Excel.\r\nRun\rTail')
    const input = wrapper.get<HTMLTextAreaElement>('[data-testid="method-name"]')
    input.element.setRangeText('New', 0, 0, 'end')
    await input.trigger('input')
    expect(wrapper.props('modelValue')).toBe('NewExcel.\r\nRun\rTail')
    expect(input.element.value).toBe('NewExcel.\nRun\nTail')
    expect(input.element.selectionStart).toBe(3)
    expect(input.element.selectionEnd).toBe(3)
    await input.trigger('compositionstart')
    await input.setValue('NewExcel.\n执行\nTail')
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    expect(wrapper.props('modelValue')).toBe('NewExcel.\r\nRun\rTail')
    await input.trigger('compositionend')
    expect(wrapper.props('modelValue')).toBe('NewExcel.\r\n执行\rTail')
    expect(() => wrapper.vm.validate()).not.toThrow()
    wrapper.unmount()
  })

  it('edits literal backslashes, quotes and surrounding spaces without parsing or trimming', async () => {
    const literal = 'Excel.\\r\\nRun\\t'
    const wrapper = mountName(literal)
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="method-name"]').element.value).toBe(literal)
    for (const value of [' "Excel.Unfinished', ' Excel.Run ', literal]) {
      await wrapper.get('[data-testid="method-name"]').setValue(value)
      expect(wrapper.props('modelValue')).toBe(value)
      expect(() => wrapper.vm.validate()).not.toThrow()
    }
    wrapper.unmount()
  })

  it('retains IME drafts and blocks saving without overwriting the committed method name', async () => {
    const wrapper = mountName('Excel.Run')
    const input = wrapper.get('[data-testid="method-name"]')
    const before = wrapper.vm.getDraft()
    await input.trigger('compositionstart')
    await input.setValue('Excel.执行')
    expect(wrapper.vm.getDraft()).not.toBe(before)
    expect(wrapper.props('modelValue')).toBe('Excel.Run')
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    await input.trigger('compositionend')
    expect(wrapper.props('modelValue')).toBe('Excel.执行')
    expect(() => wrapper.vm.validate()).not.toThrow()
    await wrapper.setProps({ errorMessage: 'invalid method' })
    expect(() => wrapper.vm.validate()).toThrow('invalid method')
    expect(wrapper.get('[data-testid="json-raw-method-name-error"]').text()).toBe('invalid method')
    wrapper.vm.resetDraft()
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="method-name"]').element.value).toBe('Excel.执行')
    wrapper.unmount()
  })
})
