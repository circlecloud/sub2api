import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createIntelligenceTip, type IntelligenceTipTarget } from '../useIntelligenceTip'

let tip: ReturnType<typeof createIntelligenceTip>
let wrapper: ReturnType<typeof mount>
const target = (patch: Partial<IntelligenceTipTarget> = {}): IntelligenceTipTarget => ({
  trigger: document.createElement('button'), accountId: 1, request: 'alias', upstreamModel: 'route', source: 'running',
  status: () => undefined, scope: () => undefined, details: vi.fn(), refresh: vi.fn(), pending: vi.fn(), terminal: vi.fn(), ...patch,
})
beforeEach(() => {
  vi.useFakeTimers()
  wrapper = mount(defineComponent({ setup() { tip = createIntelligenceTip(); return () => h('div') } }))
})
afterEach(() => { wrapper.unmount(); vi.useRealTimers() })

describe('intelligence tooltip terminal interactions', () => {
  it('keeps a pending close through reanchoring and layout changes', async () => {
    const selected = target()
    tip.open(selected)
    tip.leave(selected.trigger)
    tip.reanchor(document.createElement('button'))
    await vi.advanceTimersByTimeAsync(151)
    expect(tip.target.value).toBeUndefined()
  })

  it('closes passive progress and ignores layout hover until actual mouse movement', () => {
    const selected = target()
    tip.open(selected)
    expect(tip.finishRunning()).toBe(true)
    tip.open(target({ source: 'history' }))
    expect(tip.target.value).toBeUndefined()
    expect(tip.mouse()).toBe(true)
    const moved = target({ source: 'history' })
    tip.open(moved)
    expect(tip.target.value).toBe(moved)
  })

  it('allows keyboard focus on another target after passive progress closes', () => {
    tip.open(target())
    tip.finishRunning()
    const keyboard = target({ request: 'another-model', upstreamModel: 'another-route', source: 'model' })
    tip.open(keyboard, false, true)
    expect(tip.target.value).toBe(keyboard)
    expect(tip.finishRunning()).toBe(false)
  })

  it.each(['click', 'focus'] as const)('retains %s progress at terminal without cancelling leave intent during reanchor', async source => {
    const selected = target()
    tip.open(selected, source === 'click', source === 'focus')
    expect(tip.finishRunning()).toBe(false)
    tip.reanchor(document.createElement('button'))
    expect(tip.target.value).toBeDefined()
    tip.leave()
    await vi.advanceTimersByTimeAsync(151)
    expect(!!tip.target.value).toBe(source === 'click')
  })

  it.each(['model', 'history', 'running'] as const)('switches the same anchor from a task to %s semantics before toggling a repeated click', source => {
    const selected = target({ taskId: 'first' })
    tip.open(selected, true)
    const next = { ...selected, source, taskId: 'second' }
    tip.open(next, true)
    expect(tip.target.value).toBe(next)
    tip.open(next, true)
    expect(tip.target.value).toBeUndefined()
  })

  it('keeps the selected task on passive hover of its model anchor while allowing explicit selection', () => {
    const selected = target({ taskId: 'admitted' })
    tip.open(selected, true)
    const model = { ...selected, source: 'model' as const }
    tip.open(model)
    expect(tip.target.value).toBe(selected)
    tip.open(model, false, true)
    expect(tip.target.value).toBe(model)
    tip.open(selected, true)
    tip.open(model, true)
    expect(tip.target.value).toBe(model)
  })

  it('keeps a pending run selected when its task ID arrives and its projection is replaced', () => {
    const run = { pending: true, taskId: undefined as string | undefined }
    const selected = target({ source: 'model', taskId: 'previous' })
    tip.open(selected, true)
    tip.selectRunning(selected.trigger, run)
    expect(tip.target.value).toMatchObject({ source: 'running', round: undefined, taskId: undefined, run })
    run.taskId = 'admitted'
    tip.bindRunningTask(run.taskId)
    expect(tip.target.value).toMatchObject({ source: 'running', taskId: 'admitted', run })
    tip.open({ ...selected, source: 'running', taskId: 'replacement', run: undefined }, true)
    expect(tip.target.value?.taskId).toBe('replacement')
  })

  it('keeps touch focus suppressed until a click or mouse input', () => {
    tip.touch()
    const selected = target()
    tip.open(selected, false, true)
    expect(tip.target.value).toBeUndefined()
    tip.open(selected, true)
    expect(tip.target.value).toBe(selected)
  })
})
