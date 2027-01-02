import type { PickerActivationRequest } from './pickerActivation'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { deferred, settle } from '~/test-support/async'
import { createPickerActivation } from './pickerActivation'

const disposers: Array<() => void> = []

afterEach(() => {
  for (const dispose of disposers.splice(0))
    dispose()
})

/** The picker of a pane on screen. The test answers each call through `answers`, in the order of the calls. */
function mountPicker() {
  const answers: Array<ReturnType<typeof deferred<void>>> = []
  const setPicker = vi.fn((_request: PickerActivationRequest) => {
    const answer = deferred<void>()
    answers.push(answer)
    return answer.promise
  })
  const onError = vi.fn()
  const [onScreen, setOnScreen] = createSignal(true)
  const [reported, setReported] = createSignal('')
  const { picker, dispose } = createRoot(dispose => ({
    dispose,
    picker: createPickerActivation({
      workerId: () => 'worker-1',
      tabId: () => 'comp-1',
      onScreen,
      reportedActivationId: reported,
      canStart: () => true,
      setPicker,
      onError,
    }),
  }))
  disposers.push(dispose)
  return {
    picker,
    dispose,
    answers,
    onError,
    setOnScreen,
    setReported,
    /** Each call, as whether it starts the picker and which activation it is about. */
    calls: () => setPicker.mock.calls.map(([{ active, activationId }]) => ({ active, activationId })),
  }
}

describe('createPickerActivation', () => {
  it('stops its picker when the pane leaves the screen during the start, after the start', async () => {
    const { answers, calls, onError, picker, setOnScreen } = mountPicker()
    picker.toggle()
    const [start] = calls()
    expect(start).toEqual({ active: true, activationId: expect.stringMatching(/./) })
    setOnScreen(false)
    await settle()
    expect(calls()).toEqual([start])
    answers[0]!.resolve()
    await settle()
    expect(calls()).toEqual([start, { active: false, activationId: start!.activationId }])
    expect(onError).not.toHaveBeenCalled()
  })

  it('keeps the picker that starts when the user turns it off and on again during the start', async () => {
    const { answers, calls, picker, setReported } = mountPicker()
    picker.toggle()
    picker.toggle()
    picker.toggle()
    const [start] = calls()
    answers[0]!.resolve()
    await settle()
    expect(calls()).toEqual([start])
    expect(picker.busy()).toBe(false)
    setReported(start!.activationId)
    expect(picker.active()).toBe(true)
  })

  it('sends the stop that arrived during a start also when that start fails', async () => {
    const { answers, calls, onError, picker } = mountPicker()
    picker.toggle()
    picker.toggle()
    const [start] = calls()
    const lost = new Error('the reply was lost')
    // The Worker can have started the picker although its reply did not arrive.
    answers[0]!.reject(lost)
    await settle()
    expect(calls()).toEqual([start, { active: false, activationId: start!.activationId }])
    expect(onError).toHaveBeenCalledExactlyOnceWith(true, lost)
    answers[1]!.resolve()
    await settle()
    expect(picker.busy()).toBe(false)
  })

  it('stops its picker again when the pane goes away after a stop that failed', async () => {
    const { answers, calls, dispose, onError, picker, setReported } = mountPicker()
    picker.toggle()
    const [start] = calls()
    setReported(start!.activationId)
    answers[0]!.resolve()
    await settle()
    const stop = { active: false, activationId: start!.activationId }
    picker.stop()
    answers[1]!.reject(new Error('the Worker is offline'))
    await settle()
    expect(calls()).toEqual([start, stop])
    expect(onError).toHaveBeenCalledExactlyOnceWith(false, expect.objectContaining({ message: 'the Worker is offline' }))
    dispose()
    await settle()
    expect(calls()).toEqual([start, stop, stop])
  })

  it('stops nothing when the pane goes away after a stop that succeeded', async () => {
    const { answers, calls, dispose, picker, setReported } = mountPicker()
    picker.toggle()
    setReported(calls()[0]!.activationId)
    answers[0]!.resolve()
    await settle()
    picker.stop()
    answers[1]!.resolve()
    await settle()
    dispose()
    await settle()
    expect(calls()).toHaveLength(2)
  })
})
