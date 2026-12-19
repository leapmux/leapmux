import type { ToolKind } from '~/components/chat/model/toolKind'
import type { ToolFailureFixture, ToolResultCheck, ToolResultFixture } from '~/test-support/toolVocabulary'
import { DEVIN_META, DEVIN_TOOL } from '~/generated/contracts/devin-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { input } from '../testUtils'
import { DEVIN_TOOL_NAME } from './toolKinds'

const CALL = 'call_1'

/** One text block of a tool update. */
function text(value: string) {
  return [
    {
      type: 'content',
      content: { type: 'text', text: value },
    },
  ]
}

interface DevinFixture {
  args: unknown
  /** The `kind` of the opening frame. Devin states it for some tools only. */
  kind?: string
  /** The content of the opening frame, which a closing line without content keeps. */
  opening?: unknown[]
  /** The summary in the closing line. */
  summary?: string
  content?: unknown[]
  meta?: Record<string, unknown>
  /** The text that the model read, which the Worker adds from the session store of Devin. */
  stored?: string
  /** The exit of a command, which the Worker adds from an earlier update. */
  exitCode?: number
  status?: string
}

/** One finished call with the frame that opened it, as Devin 3000.17.20 sent them. */
function devinCall(name: string, fixture: DevinFixture): ToolResultFixture {
  const status = fixture.status ?? 'completed'
  const content = fixture.content ?? (fixture.summary === undefined
    ? undefined
    : text(fixture.summary))
  return {
    payload: {
      sessionUpdate: 'tool_call_update',
      toolCallId: CALL,
      status,
      ...(content
        ? { content }
        : {}),
      _meta: { [DEVIN_META.InferenceToolName]: name, ...fixture.meta },
    },
    options: {
      role: 'result',
      spanType: 'tool_call_update',
      request: input({
        sessionUpdate: 'tool_call',
        toolCallId: CALL,
        title: `Ran ${name}`,
        ...(fixture.kind
          ? { kind: fixture.kind }
          : {}),
        ...(fixture.opening
          ? { content: fixture.opening }
          : {}),
        rawInput: fixture.args,
        _meta: { [DEVIN_META.InferenceToolName]: name },
      }, null, AgentProvider.DEVIN),
      supplementalContent: {
        sessionUpdate: 'tool_call_update',
        toolCallId: CALL,
        status,
        ...(fixture.stored !== undefined
          ? {
              rawOutput: { content: fixture.stored },
            }
          : {}),
        ...(fixture.exitCode !== undefined
          ? {
              terminalExit: { exit_code: fixture.exitCode, signal: null },
            }
          : {}),
      },
    },
  }
}

const PATCH_DIFF = [
  {
    type: 'diff',
    path: '/p/a.txt',
    oldText: 'alpha\n',
    newText: 'ALPHA\n',
  },
]
const MCP_TOOL = 'mcp__docs__echo'

const CALLS: Readonly<Record<string, DevinFixture>> = {
  [DEVIN_TOOL_NAME.ApplyPatch]: {
    args: '*** Begin Patch\n*** Update File: a.txt\n@@\n-alpha\n+ALPHA\n*** End Patch',
    kind: 'edit',
    opening: PATCH_DIFF,
    content: PATCH_DIFF,
  },
  [DEVIN_TOOL_NAME.AskUserQuestion]: {
    args: {
      questions: [
        {
          question: 'Which colour?',
          header: 'Colour',
          options: [
            { label: 'Red', description: 'Warm' },
          ],
          multiSelect: false,
        },
      ],
    },
    summary: 'Colour: Red',
  },
  [DEVIN_TOOL_NAME.Edit]: {
    args: { file_path: '/p/a.txt', old_string: 'alpha', new_string: 'ALPHA' },
    kind: 'edit',
    opening: PATCH_DIFF,
  },
  [DEVIN_TOOL_NAME.Exec]: {
    args: { command: 'echo nope; exit 3' },
    kind: 'execute',
    summary: 'nope',
    exitCode: 3,
  },
  [DEVIN_TOOL_NAME.ExitPlanMode]: { args: {}, kind: 'switch_mode' },
  [DEVIN_TOOL_NAME.FindFileByName]: {
    args: { query: '**/*.txt', path: '/p' },
    kind: 'search',
    stored: '/p/a.txt\n/p/new.txt',
  },
  [DEVIN_TOOL_NAME.GetOutput]: {
    args: { shell_id: '687d83', timeout: 300 },
    stored: 'tick 1\ntick 2',
  },
  [DEVIN_TOOL_NAME.Grep]: {
    args: { query: 'BETA', path: '/p' },
    kind: 'search',
    stored: 'Found 1 match(es) for pattern \'BETA\' in /p:\n-- 1 matches in /p/a.txt\n2|BETA',
  },
  [DEVIN_TOOL_NAME.KillShell]: {
    args: { shell_id: '687d83' },
  },
  [DEVIN_TOOL_NAME.NotebookEdit]: {
    args: { notebook_path: '/p/nb.ipynb', cell_number: 0, new_source: '2+2' },
    kind: 'edit',
  },
  [DEVIN_TOOL_NAME.NotebookRead]: {
    args: { notebook_path: '/p/nb.ipynb' },
    kind: 'read',
    summary: 'Read 1 cell from /p/nb.ipynb',
    stored: '<cell 0><cell_type>code</cell_type><language>python</language>1+1</cell 0>\n',
  },
  [DEVIN_TOOL_NAME.Read]: {
    args: { file_path: '/p/a.txt' },
    kind: 'read',
    summary: '1 line',
    stored: '<file-view path="/p/a.txt" start_line="1" end_line="1" total_lines="1">\n  1|alpha\n</file-view>',
  },
  [DEVIN_TOOL_NAME.ReadSubagent]: {
    args: { agent_id: '51c72b24' },
    summary: 'CHILD REPORT',
  },
  [DEVIN_TOOL_NAME.ScriptedTools]: { args: 'console.log(6 * 7)', summary: '42\n' },
  [DEVIN_TOOL_NAME.Skill]: {
    args: { command: 'invoke', skill: 'greet' },
    stored: 'Instructions for the "greet" skill:\n\nSay hello.',
  },
  [DEVIN_TOOL_NAME.ViewImage]: {
    args: { path: '/p/i.png' },
    kind: 'read',
    summary: '1x1',
  },
  [DEVIN_TOOL_NAME.WebFetch]: {
    args: { url: 'https://example.invalid/a' },
    kind: 'fetch',
    stored: '# Page',
  },
  [DEVIN_TOOL_NAME.WebSearch]: {
    args: { query: 'mock query' },
    kind: 'fetch',
    summary: 'Found 1 result(s) for "mock query"',
    stored: '# Web Search Results for "mock query"\n\n## 1. Mock result\nURL: https://example.invalid/a\n\nA mock summary.\n',
  },
  [DEVIN_TOOL_NAME.Write]: {
    args: { file_path: '/p/new.txt', content: 'one\n' },
    kind: 'edit',
  },
  [DEVIN_TOOL_NAME.WriteToProcess]: {
    args: { shell_id: '687d83', text_input: 'hello\n' },
    kind: 'execute',
    summary: 'Sent to shell 687d83',
  },
  [DEVIN_TOOL.RunSubagent]: {
    args: { title: 'Explore files', task: 'look at a.txt', profile: 'subagent_general' },
    summary: 'CHILD REPORT',
  },
  [MCP_TOOL]: {
    args: {
      server_name: 'docs',
      tool_name: 'echo',
      arguments: { text: 'hello' },
      text: 'hello',
    },
    summary: 'ECHO:hello',
  },
}

/** One failed call of each kind. Devin states the reason as the text of the closing line. */
const FAILED: ReadonlyArray<[name: string, kind: ToolKind]> = [
  [DEVIN_TOOL_NAME.AskUserQuestion, 'question'],
  [DEVIN_TOOL_NAME.Edit, 'edit'],
  [DEVIN_TOOL_NAME.Exec, 'execute'],
  [DEVIN_TOOL_NAME.ExitPlanMode, 'switch_mode'],
  [DEVIN_TOOL_NAME.FindFileByName, 'glob'],
  [DEVIN_TOOL_NAME.GetOutput, 'task'],
  [DEVIN_TOOL_NAME.Grep, 'grep'],
  [DEVIN_TOOL_NAME.Read, 'read'],
  [DEVIN_TOOL_NAME.Skill, 'skill'],
  [DEVIN_TOOL_NAME.WebFetch, 'fetch'],
  [DEVIN_TOOL_NAME.WebSearch, 'web_search'],
  [DEVIN_TOOL_NAME.Write, 'write'],
  [DEVIN_TOOL.RunSubagent, 'agent'],
  [MCP_TOOL, 'mcp'],
]

const REASON = 'The tool call failed for a synthetic reason.'

/** The names whose fixture the adapter builds without the kind table. */
export const DEVIN_BRANCH_TOOLS = { [DEVIN_TOOL.RunSubagent]: 'agent', [MCP_TOOL]: 'mcp' } as const satisfies Record<string, ToolKind>

export const DEVIN_TOOL_RESULTS: ToolResultCheck = {
  provider: AgentProvider.DEVIN,
  fixtures: Object.fromEntries(Object.entries(CALLS).map(([name, fixture]) => [
    name,
    devinCall(name, fixture),
  ])),
  failures: FAILED.map(([name, kind]): ToolFailureFixture => ({
    name,
    kind,
    status: 'failed',
    ...devinCall(name, {
      args: CALLS[name]?.args,
      ...(CALLS[name]?.kind
        ? { kind: CALLS[name].kind }
        : {}),
      status: 'failed',
      summary: REASON,
    }),
  })),
  noFailure: {},
  noResult: {},
  unparsed: {},
}
