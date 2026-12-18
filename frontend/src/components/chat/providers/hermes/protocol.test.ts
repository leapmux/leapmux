import { describe, expect, it } from 'vitest'
import { hermesEventPayload, hermesJsonObject, hermesResultRequest, hermesToolOutcome, hermesToolRequest } from './protocol'
import { hermesEvent, hermesStoredCalls, hermesStoredResult, hermesToolComplete, hermesToolStart } from './testRows.fixtures'

describe('hermesEventPayload', () => {
  it('reads the payload of the stated event only', () => {
    expect(hermesEventPayload(hermesEvent('status.update', { kind: 'goal' }), 'status.update')).toEqual({ kind: 'goal' })
    expect(hermesEventPayload(hermesEvent('status.update', { kind: 'goal' }), 'tool.start')).toBeUndefined()
  })

  it.each([
    undefined,
    null,
    7,
    'text',
    [],
    {},
    { type: 'status.update' },
    { type: 'status.update', payload: 'text' },
  ])('reads nothing from %j', (row) => {
    expect(hermesEventPayload(row, 'status.update')).toBeUndefined()
  })
})

describe('hermesJsonObject', () => {
  it('reads an object and refuses any other text', () => {
    expect(hermesJsonObject('{"a":1}')).toEqual({ a: 1 })
    for (const text of [
      '',
      'text',
      '[1]',
      'null',
      '7',
      '{"a":',
    ])
      expect(hermesJsonObject(text)).toBeUndefined()
  })
})

describe('hermesToolRequest', () => {
  it('reads a live call', () => {
    expect(hermesToolRequest(hermesToolStart('terminal', { command: 'ls' }))).toEqual({
      id: 'call-1',
      name: 'terminal',
      args: { command: 'ls' },
    })
    expect(hermesToolRequest(hermesEvent('tool.start', { name: 'terminal' }))).toBeUndefined()
    expect(hermesToolRequest(hermesEvent('tool.start', { tool_id: 'call-1' }))).toBeUndefined()
  })

  it('reads the call of a stored message that the row shows', () => {
    const calls = [
      {
        id: 'a',
        name: 'terminal',
        args: { command: 'ls' },
      },
      { id: 'b', name: 'read_file', args: 'not json' },
    ]
    expect(hermesToolRequest(hermesStoredCalls(calls, 0))).toEqual({
      id: 'a',
      name: 'terminal',
      args: { command: 'ls' },
    })
    expect(hermesToolRequest(hermesStoredCalls(calls, 1))).toEqual({ id: 'b', name: 'read_file', args: {} })
    expect(hermesToolRequest(hermesStoredCalls(calls, 2))).toBeUndefined()
    expect(hermesToolRequest(hermesStoredCalls(calls))).toBeUndefined()
  })

  it('reads the inner call of a wrapper with one call', () => {
    const wrapped = (wrappedCalls: unknown) => hermesToolRequest(hermesStoredCalls([
      {
        id: 'a',
        name: 'tool_call',
        args: { calls: wrappedCalls },
      },
    ], 0))
    expect(wrapped([
      {
        name: 'todo_list',
        arguments: { todos: [] },
      },
    ])).toEqual({
      id: 'a',
      name: 'todo_list',
      args: { todos: [] },
    })
    expect(wrapped([
      { name: 'todo_list' },
    ])).toEqual({ id: 'a', name: 'todo_list', args: {} })
    for (const several of [
      [],
      [
        { name: 'a' },
        { name: 'b' },
      ],
      [{}],
      ['x'],
      'x',
    ]) {
      expect(wrapped(several)).toEqual({
        id: 'a',
        name: 'tool_call',
        args: { calls: several },
      })
    }
  })
})

describe('hermesToolOutcome', () => {
  it('reads a live result, which states its call again', () => {
    const outcome = hermesToolOutcome(hermesToolComplete('terminal', { command: 'ls' }, { exit_code: 0 }))
    expect(outcome).toMatchObject({ id: 'call-1', name: 'terminal', content: '{"exit_code":0}' })
    expect(hermesResultRequest(outcome!)).toEqual({
      id: 'call-1',
      name: 'terminal',
      args: { command: 'ls' },
    })
  })

  it('reads a stored result, which states no arguments', () => {
    const outcome = hermesToolOutcome(hermesStoredResult('a', 'terminal', { exit_code: 0 }))
    expect(outcome).toEqual({ id: 'a', name: 'terminal', content: '{"exit_code":0}' })
    expect(hermesResultRequest(outcome!)).toBeUndefined()
  })

  it.each([
    undefined,
    {},
    { role: 'tool' },
    { role: 'assistant', tool_call_id: 'a' },
    hermesEvent('tool.complete', { name: 'terminal' }),
  ])('reads no result from %j', (row) => {
    expect(hermesToolOutcome(row)).toBeUndefined()
  })
})
