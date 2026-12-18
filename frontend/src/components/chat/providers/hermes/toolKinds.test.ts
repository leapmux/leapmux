import type { ToolVocabularyCheck } from '~/test-support/toolVocabulary'
import { describe, expect, it } from 'vitest'
import { HERMES_TOOL } from '~/generated/contracts/hermes-protocol'
import { documentedNamesThatReachAKind, staleGenericNames, undocumentedFallbacks } from '~/test-support/toolVocabulary'
import { hermesToolKind } from './toolKinds'

const CHECK: ToolVocabularyCheck = {
  names: Object.values(HERMES_TOOL),
  kindOf: name => hermesToolKind(name),
  generic: {},
  // A name that the contract does not list belongs to an MCP server or a plugin.
  fallback: 'mcp',
}

describe('hermes tool vocabulary', () => {
  it('covers every tool that the contract lists', () => {
    expect(undocumentedFallbacks(CHECK), 'Give the tool a kind in HERMES_TOOL_KINDS.').toEqual([])
    expect(staleGenericNames(CHECK)).toEqual([])
    expect(documentedNamesThatReachAKind(CHECK)).toEqual([])
  })

  it('reads the job of a tool with several jobs from its arguments', () => {
    expect(hermesToolKind('search_files', { pattern: 'x' })).toBe('grep')
    expect(hermesToolKind('search_files', { target: 'content' })).toBe('grep')
    expect(hermesToolKind('search_files', { target: 'files' })).toBe('glob')
    expect(hermesToolKind('delegate_task', { tasks: [] })).toBe('agent')
    expect(hermesToolKind('delegate_task', { action: 'spawn' })).toBe('agent')
    expect(hermesToolKind('delegate_task', { action: 'list' })).toBe('agents')
    expect(hermesToolKind('delegate_task', { action: 'steer' })).toBe('message')
    expect(hermesToolKind('delegate_task', { action: 'continue' })).toBe('message')
    expect(hermesToolKind('delegate_task', { action: 'stop' })).toBe('task')
  })

  it('draws an unlisted tool as a tool of a server', () => {
    expect(hermesToolKind('mcp__probe__echo')).toBe('mcp')
    expect(hermesToolKind('computer_use')).toBe('mcp')
  })
})
