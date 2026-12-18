import { describe, expect, it } from 'vitest'
import { CONTROL_ALLOW_CHOICE_ID, createControlAnswerState, createControlChoice, createControlSecret, createControlSwitch } from './types'

describe('createControlAnswerState', () => {
  it('starts each saved field empty and marks the state ready', () => {
    const state = createControlAnswerState()
    expect(state.selections()).toEqual({})
    expect(state.customTexts()).toEqual({})
    expect(state.currentPage()).toBe(0)
    expect(state.switches()).toEqual({})
    expect(state.choices()).toEqual({})
    expect(state.ready()).toBe(true)
  })

  // A partial seed is the shape that comes back from storage: an older record
  // carries no `switches` key at all, and it must not become `undefined`.
  it('fills the absent fields of a partial seed with the empty defaults', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Postgres'],
      },
    })
    expect(state.selections()).toEqual({
      0: ['Postgres'],
    })
    expect(state.customTexts()).toEqual({})
    expect(state.currentPage()).toBe(0)
    expect(state.switches()).toEqual({})
    expect(state.choices()).toEqual({})
  })

  it('seeds the pill choices like every other field', () => {
    const state = createControlAnswerState({
      choices: { 'control-permissions-pill': 'bypass' },
    })
    expect(state.choices()).toEqual({ 'control-permissions-pill': 'bypass' })
  })
})

describe('createControlSwitch', () => {
  it('reports an unset switch as unchecked', () => {
    const state = createControlAnswerState()
    expect(createControlSwitch(() => state, 'plan-clear-context-checkbox').checked()).toBe(false)
  })

  it('writes the switch through to the shared record', () => {
    const state = createControlAnswerState()
    const clear = createControlSwitch(() => state, 'plan-clear-context-checkbox')

    clear.set(true)

    expect(clear.checked()).toBe(true)
    expect(state.switches()).toEqual({ 'plan-clear-context-checkbox': true })
  })

  // Every switch of every control shares ONE map, so the ids are what keep them
  // apart. A write must leave its siblings alone rather than replace the map.
  it('keeps two switches of one record apart by id', () => {
    const state = createControlAnswerState()
    const preview = createControlSwitch(() => state, 'control-preview-checkbox')
    const clear = createControlSwitch(() => state, 'plan-clear-context-checkbox')

    preview.set(true)
    clear.set(true)
    preview.set(false)

    expect(preview.checked()).toBe(false)
    expect(clear.checked()).toBe(true)
  })

  // The record is captured ONCE, at creation. A caller that builds one inline in
  // JSX makes the prop a getter, and a per-access read would then mint a fresh
  // empty record and silently lose the choice the user just made.
  it('binds the record it was created with, not the one a later read returns', () => {
    const bound = createControlAnswerState()
    let read = bound
    const clear = createControlSwitch(() => read, 'plan-clear-context-checkbox')

    clear.set(true)
    read = createControlAnswerState()

    expect(clear.checked()).toBe(true)
    expect(bound.switches()).toEqual({ 'plan-clear-context-checkbox': true })
  })
})

describe('createControlChoice', () => {
  it('reports an unset choice as the fallback', () => {
    const state = createControlAnswerState()
    expect(createControlChoice(() => state, 'control-permissions-pill', 'default').choice()).toBe('default')
  })

  it('reads undefined before any selection when no fallback is passed', () => {
    const state = createControlAnswerState()
    const scope = createControlChoice(() => state, CONTROL_ALLOW_CHOICE_ID)
    expect(scope.choice()).toBeUndefined()

    scope.setChoice('always')
    expect(scope.choice()).toBe('always')
  })

  it('writes the choice through to the shared record', () => {
    const state = createControlAnswerState()
    const pill = createControlChoice(() => state, 'control-permissions-pill', 'default')

    pill.setChoice('bypass')

    expect(pill.choice()).toBe('bypass')
    expect(state.choices()).toEqual({ 'control-permissions-pill': 'bypass' })
  })

  // The permission pill's choice and a switch share one record but not one map,
  // so a choice write must leave the switches untouched and vice versa.
  it('keeps the choices map apart from the switches map', () => {
    const state = createControlAnswerState()
    const pill = createControlChoice(() => state, 'control-permissions-pill', 'default')
    const clear = createControlSwitch(() => state, 'plan-clear-context-checkbox')

    pill.setChoice('bypass')
    clear.set(true)

    expect(state.choices()).toEqual({ 'control-permissions-pill': 'bypass' })
    expect(state.switches()).toEqual({ 'plan-clear-context-checkbox': true })
  })

  // The record is captured ONCE, at creation, for the same reason as a switch:
  // an inline `createControlAnswerState()` prop is a getter, and a per-access
  // read would mint a fresh empty record and lose the user's selection.
  it('binds the record it was created with, not the one a later read returns', () => {
    const bound = createControlAnswerState()
    let read = bound
    const pill = createControlChoice(() => read, 'control-permissions-pill', 'default')

    pill.setChoice('smart')
    read = createControlAnswerState()

    expect(pill.choice()).toBe('smart')
    expect(bound.choices()).toEqual({ 'control-permissions-pill': 'smart' })
  })
})

describe('createControlSecret', () => {
  it('reads an unset secret as empty, and writes to the secrets alone', () => {
    const state = createControlAnswerState({
      choices: { other: 'kept' },
    })
    const secret = createControlSecret(() => state, 'dialog-text')
    expect(secret.secret()).toBe('')
    secret.setSecret('hunter2')
    expect(secret.secret()).toBe('hunter2')
    expect(state.secrets()).toEqual({ 'dialog-text': 'hunter2' })
    expect(state.choices(), 'no durable field holds the secret').toEqual({ other: 'kept' })
  })

  // A saved seed has no secrets, so a restored answer starts with none.
  it('starts every answer state with no secret', () => {
    expect(createControlAnswerState({
      choices: { a: 'b' },
      customTexts: { 0: 'x' },
    }).secrets()).toEqual({})
  })
})
