import type { ToolVocabularyCheck } from '~/test-support/toolVocabulary'
import { describe, expect, it } from 'vitest'
import { DEVIN_META, DEVIN_TOOL } from '~/generated/contracts/devin-protocol'
import { documentedNamesThatReachAKind, staleGenericNames, undocumentedFallbacks } from '~/test-support/toolVocabulary'
import { acpToolCall } from '../acp/extractors/toolCall'
import { devinToolCallAdapter } from './extractors/toolCall'
import { DEVIN_TOOL_NAME, isDevinTool } from './toolKinds'

/** The smallest arguments a tool must state for its own kind to build. A file change states the file that it changes. */
const MINIMAL_INPUT: Readonly<Record<string, unknown>> = {
  [DEVIN_TOOL_NAME.Edit]: { file_path: '/p/a.ts', old_string: 'before', new_string: 'after' },
  [DEVIN_TOOL_NAME.NotebookEdit]: { notebook_path: '/p/nb.ipynb', new_source: '1' },
  [DEVIN_TOOL_NAME.Write]: { file_path: '/p/a.ts', content: 'export const a = 1\n' },
  [DEVIN_TOOL_NAME.ApplyPatch]: '*** Begin Patch\n*** End Patch',
  [DEVIN_TOOL_NAME.McpCallTool]: { server_name: 'docs', tool_name: 'echo', arguments: {} },
}

/** One call that still runs, as Devin announces it: a title in prose, the arguments, and the tool in `_meta`. */
function kindOf(name: string) {
  return acpToolCall({
    sessionUpdate: 'tool_call',
    toolCallId: 'devin-vocab',
    title: 'Running something',
    rawInput: MINIMAL_INPUT[name] ?? {},
    ...(name === DEVIN_TOOL_NAME.ApplyPatch
      ? {
          content: [
            {
              type: 'diff',
              path: '/p/a.ts',
              oldText: 'before',
              newText: 'after',
            },
          ],
        }
      : {}),
    _meta: { [DEVIN_META.InferenceToolName]: name },
  }, devinToolCallAdapter, undefined).kind
}

const CHECK: ToolVocabularyCheck = {
  names: [
    ...Object.values(DEVIN_TOOL_NAME),
    DEVIN_TOOL.RunSubagent,
  ],
  kindOf,
  generic: {
    [DEVIN_TOOL_NAME.McpCallTool]: 'It calls a tool of a Model Context Protocol server, and the row shows that tool on the MCP card.',
  },
  // A tool that a later release adds takes the card that identifies what ran when nothing else does.
  fallback: 'mcp',
}

describe('devin tool vocabulary', () => {
  it('covers every tool that the table lists', () => {
    expect(
      undocumentedFallbacks(CHECK),
      'A tool of Devin took the uncategorized card. State its kind in DEVIN_TOOL_KINDS, or remove the name that Devin no longer sends.',
    ).toEqual([])
  })

  it('keeps every documented fallback pinned to a tool that exists', () => {
    expect(staleGenericNames(CHECK)).toEqual([])
  })

  it('documents no fallback for a tool that reaches a kind', () => {
    expect(documentedNamesThatReachAKind(CHECK)).toEqual([])
  })

  it('leaves an unknown tool to the uncategorized card', () => {
    expect(kindOf('a_tool_from_a_later_release')).toBe('mcp')
  })

  // The name comes from the wire, so a member of `Object.prototype` must miss the table.
  it.each([
    '',
    'toString',
    'constructor',
    '__proto__',
    'EXEC',
  ])('knows no tool %j', (name) => {
    expect(isDevinTool(name)).toBe(false)
  })
})
