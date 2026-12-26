import { describe, expect, it } from 'vitest'
import { ANTIGRAVITY_STEP_STATUS, ANTIGRAVITY_STEP_TYPE, ANTIGRAVITY_TOOL } from '~/generated/contracts/antigravity-protocol'
import { antigravityTodoItems } from './todo'
import { antigravityToolCall, antigravityToolRow } from './toolCall'
import { antigravityStep } from './toolCommon'

function updateStepsRaw(
  status: string,
  args: Record<string, unknown> | undefined,
  extra: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    type: ANTIGRAVITY_STEP_TYPE.Generic,
    status,
    metadata: {
      toolCall: {
        id: 'call-update-steps',
        name: ANTIGRAVITY_TOOL.UpdateSteps,
        ...(args !== undefined
          ? { argumentsJson: JSON.stringify(args) }
          : {}),
      },
    },
    ...extra,
  }
}

describe('antigravityTodoItems', () => {
  it('maps all five update_steps statuses from argumentsJson', () => {
    const step = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, {
      steps: [
        { status: 'done', title: 'Inspect stack state' },
        { status: 'in_progress', title: 'Rebase all branches' },
        { status: 'pending', title: 'Push updated stack' },
        { status: 'skipped', title: 'Skip optional check' },
        { status: 'failed', title: 'Run flaky test' },
      ],
    }))
    expect(step).not.toBeNull()
    expect(antigravityTodoItems(step!)).toEqual([
      { rowKey: '0:Inspect stack state', content: 'Inspect stack state', status: 'completed', activeForm: '' },
      { rowKey: '1:Rebase all branches', content: 'Rebase all branches', status: 'in_progress', activeForm: '' },
      { rowKey: '2:Push updated stack', content: 'Push updated stack', status: 'pending', activeForm: '' },
      { rowKey: '3:Skip optional check', content: 'Skip optional check', status: 'skipped', activeForm: '' },
      { rowKey: '4:Run flaky test', content: 'Run flaky test', status: 'failed', activeForm: '' },
    ])
  })

  it('falls back to generic.args.steps when argumentsJson is absent', () => {
    const step = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, undefined, {
      generic: {
        args: {
          steps: JSON.stringify([
            { status: 'done', title: 'First step' },
            { status: 'pending', title: '  Second step  ' },
          ]),
        },
      },
    }))
    expect(step).not.toBeNull()
    expect(antigravityTodoItems(step!)).toEqual([
      { rowKey: '0:First step', content: 'First step', status: 'completed', activeForm: '' },
      { rowKey: '1:Second step', content: 'Second step', status: 'pending', activeForm: '' },
    ])
  })

  it('returns null when steps are missing or not an array', () => {
    const missing = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, { other: true }))
    const badType = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, { steps: 'not-an-array' }))
    const badGeneric = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, undefined, {
      generic: { args: { steps: '{broken' } },
    }))
    expect(antigravityTodoItems(missing!)).toBeNull()
    expect(antigravityTodoItems(badType!)).toBeNull()
    expect(antigravityTodoItems(badGeneric!)).toBeNull()
  })

  it('drops malformed entries and blank titles while preserving index keys', () => {
    const step = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, {
      steps: [
        null,
        { status: 'pending', title: '   ' },
        { status: 'done', title: 'Keep me' },
      ],
    }))
    expect(antigravityTodoItems(step!)).toEqual([
      { rowKey: '2:Keep me', content: 'Keep me', status: 'completed', activeForm: '' },
    ])
  })
})

describe('antigravityToolCall update_steps', () => {
  it('returns a typed todo request for an open step and a typed todo result for a done step', () => {
    const args = {
      steps: [
        { status: 'done', title: 'Inspect stack' },
        { status: 'in_progress', title: 'Rebase branches' },
      ],
    }
    const open = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Pending, args))!
    const openCall = antigravityToolCall(antigravityToolRow(open))
    expect(openCall.kind).toBe('todo')
    expect(openCall.kind === 'todo' && openCall.request.items).toHaveLength(2)
    expect(openCall.result).toBeUndefined()

    const done = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, args, {
      generic: { result: { result: 'OK', stepRenderInfo: { hidden: true, title: 'Rebase branches' } } },
    }))!
    const doneCall = antigravityToolCall(antigravityToolRow(done))
    expect(doneCall.kind).toBe('todo')
    expect(doneCall.kind === 'todo' && doneCall.result).toEqual({
      items: [
        { rowKey: '0:Inspect stack', content: 'Inspect stack', status: 'completed', activeForm: '' },
        { rowKey: '1:Rebase branches', content: 'Rebase branches', status: 'in_progress', activeForm: '' },
      ],
    })
  })

  it('degrades to other when arguments omit steps', () => {
    const step = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Done, { note: 'unexpected' }, {
      generic: { result: { result: 'OK' } },
    }))!
    const call = antigravityToolCall(antigravityToolRow(step))
    expect(call.kind).toBe('other')
  })

  it('preserves the requested items and surfaces error text on failure', () => {
    const step = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Error, {
      steps: [],
    }, {
      generic: { result: { result: 'steps must not be empty' } },
    }))!
    const call = antigravityToolCall(antigravityToolRow(step))
    expect(call.kind).toBe('todo')
    expect(call.status).toBe('failed')
    expect(call.result).toEqual({ failure: true, text: 'steps must not be empty' })
  })

  it('keeps the requested items when a step is canceled with no error text', () => {
    const step = antigravityStep(updateStepsRaw(ANTIGRAVITY_STEP_STATUS.Canceled, {
      steps: [
        { status: 'done', title: 'Inspect stack' },
        { status: 'in_progress', title: 'Rebase branches' },
      ],
    }))!
    const call = antigravityToolCall(antigravityToolRow(step))
    expect(call.kind).toBe('todo')
    expect(call.status).toBe('cancelled')
    expect(call.kind === 'todo' && call.request.items).toHaveLength(2)
    expect(call.result).toBeUndefined()
  })
})
