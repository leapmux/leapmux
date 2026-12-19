import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerToolCall } from '~/test-support/toolCallFixture'
import { typedResult } from '../../../model/toolCall'
import { input } from '../../testUtils'
import '../plugin'

const TOOL = 'cognition.ai/inferenceToolName'

interface DevinFrame {
  status?: string
  text?: string
  content?: unknown[]
  meta?: Record<string, unknown>
  /** The fields that the Worker stored beside the closing line. */
  stored?: Record<string, unknown>
}

function textContent(text: string) {
  return {
    type: 'content',
    content: { type: 'text', text },
  }
}

function opening(name: string, rawInput: unknown, fields: Record<string, unknown> = {}) {
  return {
    sessionUpdate: 'tool_call',
    toolCallId: 'call_1',
    title: `Ran ${name}`,
    rawInput,
    _meta: { [TOOL]: name },
    ...fields,
  }
}

/** One finished call, read beside its opening frame. */
function finished(name: string, rawInput: unknown, frame: DevinFrame = {}, request: Record<string, unknown> = {}) {
  const status = frame.status ?? 'completed'
  const content = frame.content ?? (frame.text === undefined
    ? undefined
    : [
        textContent(frame.text),
      ])
  return providerToolCall(AgentProvider.DEVIN, {
    sessionUpdate: 'tool_call_update',
    toolCallId: 'call_1',
    status,
    ...(content
      ? { content }
      : {}),
    _meta: { [TOOL]: name, ...frame.meta },
  }, {
    role: 'result',
    spanType: 'tool_call_update',
    request: input(opening(name, rawInput, request), null, AgentProvider.DEVIN),
    ...(frame.stored
      ? {
          supplementalContent: {
            sessionUpdate: 'tool_call_update',
            toolCallId: 'call_1',
            status,
            ...frame.stored,
          },
        }
      : {}),
  })!
}

function running(name: string, rawInput: unknown, fields: Record<string, unknown> = {}) {
  return providerToolCall(AgentProvider.DEVIN, opening(name, rawInput, fields), { role: 'request', spanType: 'tool_call' })!
}

describe('devin shell calls', () => {
  const preview = {
    type: 'content',
    content: {
      type: 'resource',
      resource: { mimeType: 'text/x-shellscript', text: 'touch x', uri: 'tool://preview' },
    },
  }

  it('shows the command and not the title, which describes a finished call', () => {
    const call = running('exec', { command: 'touch x' }, {
      kind: 'execute',
      content: [preview],
      title: 'Ran touch',
    })
    expect(call.kind).toBe('execute')
    expect(call.request).toEqual({ command: 'touch x' })
    expect(call.title).not.toBe('Ran touch')
    expect(call.result).toBeUndefined()
  })

  it.each([
    [
      'a failed command',
      {
        text: 'nope',
        stored: {
          terminalExit: { exit_code: 3, signal: null },
        },
      },
      { output: 'nope', exitCode: 3 },
    ],
    [
      'a command that a signal ended',
      {
        text: 'partial',
        stored: {
          terminalExit: { exit_code: null, signal: 'SIGTERM' },
        },
      },
      { output: 'partial', signal: 'SIGTERM' },
    ],
    [
      'a command that printed nothing',
      {
        text: 'Exited with code 0',
        stored: {
          terminalExit: { exit_code: 0, signal: null },
        },
      },
      { output: '', exitCode: 0 },
    ],
    [
      'a command without a known exit',
      { text: 'out' },
      { output: 'out' },
    ],
    [
      'a command that LeapMux killed, whose closing line repeats the command as a preview',
      {
        content: [preview],
        stored: {
          terminalExit: { exit_code: -1, signal: null },
        },
      },
      { output: '', exitCode: -1 },
    ],
  ])('reads %s', (_name, frame, expected) => {
    const call = finished('exec', { command: 'touch x' }, frame, { kind: 'execute' })
    expect(typedResult(call as never)).toEqual({
      commands: [expected],
      unresolvedTerminals: [],
    })
  })

  it('shows the script of the script tool, whose whole argument is one text', () => {
    const script = 'console.log(6 * 7)'
    const call = finished('scripted_tools', script, { text: '42\n' })
    expect(call.kind).toBe('execute')
    expect(call.request).toEqual({ command: script })
    expect(call.result).toMatchObject({
      commands: [
        { output: '42\n' },
      ],
    })
    const failed = finished('scripted_tools', script, { status: 'failed', text: 'Error: boom' })
    expect(failed.status).toBe('failed')
    expect(failed.result).toMatchObject({
      commands: [
        { output: 'Error: boom' },
      ],
    })
  })
})

describe('devin reads', () => {
  const view = '<file-view path="/p/a.txt" start_line="1" end_line="2" total_lines="2">\n  1|alpha\n  2|beta\n</file-view>'

  it('draws the lines that the Worker found in the store of Devin', () => {
    const call = finished('read', { file_path: '/p/a.txt', offset: 1, limit: 2 }, {
      text: '2 lines',
      stored: {
        rawOutput: { content: view },
      },
    }, { kind: 'read' })
    expect(call.kind).toBe('read')
    expect(call.request).toEqual({ path: '/p/a.txt', offset: 1, limit: 2 })
    expect(call.result).toMatchObject({
      lines: [
        { num: 1, text: 'alpha' },
        { num: 2, text: 'beta' },
      ],
    })
  })

  it('shows the summary until the text arrives', () => {
    expect(finished('read', { file_path: '/p/a.txt' }, { text: '2 lines' }, { kind: 'read' }).result).toEqual({ lines: null, fallbackContent: '2 lines' })
  })

  it.each([
    [
      'read',
      { file_path: '/p/i.png' },
    ],
    [
      'view_image',
      { path: '/p/i.png' },
    ],
  ])('draws the picture that %s loaded, and not its size', (name, args) => {
    const call = finished(name, args, {
      text: '64x64',
      stored: {
        rawOutput: {
          content: '[Image 1]\nOriginal image: 64x64 px.',
          images: [
            {
              base64_data: 'aGk=',
              mime_type: 'image/png',
              width: 64,
              height: 64,
            },
            { base64_data: '', mime_type: 'image/png' },
            { base64_data: 'aGk=', mime_type: 'text/html' },
            'broken',
          ],
        },
      },
    }, { kind: 'read' })
    expect(call.images).toEqual([
      { data: 'aGk=', mimeType: 'image/png', filePath: '/p/i.png' },
    ])
    expect(call.result).toEqual({ lines: null, fallbackContent: '' })
  })

  it('reads a notebook by its own path key', () => {
    const call = finished('notebook_read', { notebook_path: '/p/nb.ipynb' }, {
      text: 'Read 1 cell',
      stored: {
        rawOutput: { content: '<cell 0>1+1</cell 0>' },
      },
    }, { kind: 'read' })
    expect(call.request).toEqual({ path: '/p/nb.ipynb' })
    expect(call.result).toEqual({ lines: null, fallbackContent: '<cell 0>1+1</cell 0>' })
  })

  it('states the reason of a failed read', () => {
    const call = finished('read', { file_path: '/p/none.txt' }, { status: 'failed', text: 'Failed to read file' }, { kind: 'read' })
    expect(call.status).toBe('failed')
    expect(call.result).toMatchObject({ text: 'Failed to read file' })
  })
})

describe('devin file changes', () => {
  it('draws an edit from its complete diff', () => {
    const call = finished('edit', { file_path: '/p/a.txt', old_string: 'beta', new_string: 'BETA' }, {
      content: [
        {
          type: 'diff',
          path: '/p/a.txt',
          oldText: 'alpha\nbeta\n',
          newText: 'alpha\nBETA\n',
        },
      ],
    }, { kind: 'edit' })
    expect(call.kind).toBe('edit')
    expect(call.result).toMatchObject({
      changes: [
        { filePath: '/p/a.txt', oldStr: 'alpha\nbeta\n', newStr: 'alpha\nBETA\n' },
      ],
    })
  })

  it('takes a write as a write, although Devin calls it an edit', () => {
    const call = running('write', { file_path: '/p/new.txt', content: 'one\n' }, { kind: 'edit' })
    expect(call.kind).toBe('write')
    expect(call.request).toMatchObject({
      changes: [
        { filePath: '/p/new.txt', newStr: 'one\n' },
      ],
    })
  })

  it('draws every file of a patch, whose argument is one text', () => {
    const content = [
      {
        type: 'diff',
        path: '/p/a.txt',
        oldText: 'alpha\n',
        newText: 'ALPHA\n',
      },
      { type: 'diff', path: '/p/new.txt', newText: 'fresh\n' },
    ]
    const call = finished('apply_patch', '*** Begin Patch\n*** End Patch', { content }, { kind: 'edit', content })
    expect(call.kind).toBe('edit')
    expect(call.result).toMatchObject({
      changes: [
        { filePath: '/p/a.txt' },
        { filePath: '/p/new.txt', oldStr: '', newStr: 'fresh\n' },
      ],
    })
  })

  it('states the notebook of a cell that changed', () => {
    const call = running('notebook_edit', { notebook_path: '/p/nb.ipynb', cell_number: 0, new_source: '2+2' }, { kind: 'edit' })
    expect(call.kind).toBe('edit')
    expect(call.request).toMatchObject({
      changes: [
        { filePath: '/p/nb.ipynb', newStr: '2+2' },
      ],
    })
  })
})

describe('devin searches', () => {
  it('reads the matches of grep from the stored text', () => {
    const call = finished('grep', {
      pattern: 'b',
      query: 'b',
      path: '/p',
      output_mode: 'content',
    }, {
      content: [
        {
          type: 'content',
          content: { type: 'resource_link', name: 'a.txt', uri: 'file:///p/a.txt' },
        },
      ],
      stored: {
        rawOutput: { content: 'Found 1 match(es) for pattern \'b\' in /p:\n-- 1 matches in /p/a.txt\n2|beta' },
      },
    }, { kind: 'search' })
    expect(call.kind).toBe('grep')
    expect(call.request).toEqual({
      pattern: 'b',
      paths: ['/p'],
    })
    expect(call.result).toMatchObject({
      filenames: ['/p/a.txt'],
      matchCount: 1,
      mode: 'content',
    })
  })

  it('reads the files of find_file_by_name from the stored text', () => {
    const call = finished('find_file_by_name', { pattern: '**/*.txt', path: '/p' }, {
      stored: {
        rawOutput: { content: '/p/a.txt\n/p/b.txt' },
      },
    }, { kind: 'search' })
    expect(call.kind).toBe('glob')
    expect(call.result).toMatchObject({
      filenames: ['/p/a.txt', '/p/b.txt'],
    })
  })

  it('reads a web search and its pages', () => {
    const call = finished('web_search', { query: 'q' }, {
      text: 'Found 1 result(s) for "q"',
      meta: {
        'cognition.ai/resultUrls': ['https://example.invalid/a', 5],
      },
    }, { kind: 'fetch' })
    expect(call.kind).toBe('web_search')
    expect(call.request).toMatchObject({ query: 'q' })
    expect(call.result).toMatchObject({
      links: [
        { url: 'https://example.invalid/a' },
      ],
    })
  })

  it('reads the page of a fetch from the stored text', () => {
    const call = finished('webfetch', { url: 'https://example.invalid/a' }, {
      text: 'Fetched',
      stored: {
        rawOutput: { content: '# Page' },
      },
    }, { kind: 'fetch' })
    expect(call.kind).toBe('fetch')
    expect(call.request).toEqual({ url: 'https://example.invalid/a' })
    expect(call.result).toEqual({ result: '# Page' })
  })
})

describe('devin background work', () => {
  it.each([
    [
      'get_output',
      { shell_id: 'ad6d43', timeout: 300 },
      { action: 'output', taskId: 'ad6d43', timeoutMs: 300 },
      'completed',
    ],
    [
      'kill_shell',
      { shell_id: 'ad6d43' },
      { action: 'stop', taskId: 'ad6d43' },
      'stopped',
    ],
    [
      'write_to_process',
      { shell_id: 'ad6d43', text_input: 'y\n' },
      { action: 'input', taskId: 'ad6d43' },
      'completed',
    ],
    [
      'read_subagent',
      { agent_id: '11', block: true },
      { action: 'output', taskId: '11', block: true },
      'completed',
    ],
  ])('reads %s', (name, args, request, outcome) => {
    const call = finished(name, args, { text: 'done' })
    expect(call.kind).toBe('task')
    expect(call.request).toEqual(request)
    expect(call.result).toEqual({ outcome, output: 'done' })
    expect(running(name, args).result).toBeUndefined()
    expect(finished(name, args, { status: 'failed', text: 'no such shell' }).result).toMatchObject({ text: 'no such shell' })
  })

  it('takes the output of a shell from the stored text', () => {
    expect(finished('get_output', { shell_id: 'a' }, {
      stored: {
        rawOutput: { content: 'tick' },
      },
    }).result).toEqual({ outcome: 'completed', output: 'tick' })
  })
})

describe('devin subagents', () => {
  const task = {
    title: 'Explore files',
    task: 'look at a.txt',
    profile: 'subagent_explore',
    is_background: true,
    resume: '11',
  }

  it('keys the launch by its call, as the Worker does', () => {
    expect(running('run_subagent', task).request).toEqual({
      description: 'Explore files',
      prompt: 'look at a.txt',
      metadata: [
        { label: 'Profile', value: 'subagent_explore' },
        { label: 'Background', value: 'Yes' },
        { label: 'Resumes', value: '11' },
      ],
      registryKey: 'call_1',
    })
  })

  it.each([
    [
      'the report',
      'completed',
      'CHILD REPORT',
      { outcome: 'completed', body: 'CHILD REPORT' },
    ],
    [
      'a launch in the background',
      'completed',
      'Background subagent started.',
      { outcome: 'running', body: '' },
    ],
    [
      'a failure',
      'failed',
      'no profile',
      { outcome: 'failed', body: 'no profile' },
    ],
  ])('reads %s', (_name, status, text, expected) => {
    const call = finished('run_subagent', { title: '', task: 'x' }, { status, text })
    expect(call.kind).toBe('agent')
    expect(call.result).toMatchObject({
      agents: [
        { registryKey: 'call_1', ...expected },
      ],
    })
  })
})

describe('devin MCP calls', () => {
  const answer = [
    textContent('ECHO:hello'),
  ]

  it.each([
    [
      'the first frame',
      'mcp_call_tool',
      {
        server_name: 'docs',
        tool_name: 'echo',
        arguments: { text: 'hello' },
      },
    ],
    [
      'the validated frame',
      'mcp__docs__echo',
      { text: 'hello' },
    ],
    [
      'the merged arguments of both frames',
      'mcp__docs__echo',
      {
        server_name: 'docs',
        tool_name: 'echo',
        arguments: { text: 'hello' },
        text: 'hello',
      },
    ],
  ])('reads the server, the tool and the arguments from %s', (_name, name, args) => {
    const call = finished(name, args, { content: answer })
    expect(call.kind).toBe('mcp')
    expect(call.request).toEqual({
      server: 'docs',
      tool: 'echo',
      args: { text: 'hello' },
    })
    expect(call.result).toMatchObject({
      content: [
        { type: 'text', text: 'ECHO:hello' },
      ],
    })
  })

  it('keeps an argument that only looks like the record of the first frame', () => {
    const args = { server_name: 'another', tool_name: 'echo', arguments: {} }
    expect(finished('mcp__docs__echo', args, { content: answer }).request).toMatchObject({ server: 'docs', args })
  })

  it('states the reason of a failed call', () => {
    expect(finished('mcp__docs__echo', {}, { status: 'failed', text: 'it failed' }).result).toMatchObject({ text: 'it failed' })
  })

  it.each(['mcp__docs', 'mcp_list_tools', 'a_new_tool'])('gives %s the generic card', (name) => {
    const call = finished(name, { server_name: 'docs' }, { text: 'x' })
    expect(call.kind).toBe('mcp')
    expect(call.name).toBe(name)
    expect(call.request).toMatchObject({
      args: { server_name: 'docs' },
    })
  })
})

describe('devin dialogs', () => {
  const questions = {
    questions: [
      {
        question: 'Which colour?',
        header: 'Colour',
        options: [
          { label: 'Red', description: 'Warm' },
        ],
        multiSelect: false,
      },
      {
        question: 'Which sizes?',
        header: 'Sizes',
        options: [
          { label: 'S' },
        ],
        multiSelect: true,
      },
    ],
  }

  it('reads one answer for each question', () => {
    const call = finished('ask_user_question', questions, { text: 'Colour: Red: dark\nSizes: S, L' })
    expect(call.kind).toBe('question')
    expect(call.request).toMatchObject({
      questions: [
        { question: 'Which colour?' },
        { question: 'Which sizes?' },
      ],
    })
    expect(call.result).toEqual({
      answers: [
        { header: 'Colour', answer: 'Red: dark' },
        { header: 'Sizes', answer: 'S, L' },
      ],
    })
  })

  it('keeps the whole answer when it does not state each question', () => {
    expect(finished('ask_user_question', questions, { text: 'Something else' }).result).toEqual({
      answers: [
        { header: 'Colour', answer: 'Something else' },
      ],
    })
  })

  it('reads a refusal of any tool as declined', () => {
    const meta = { 'cognition.ai/rejected': true }
    const plan = finished('exit_plan_mode', {}, { status: 'failed', text: 'Tool execution was rejected', meta }, { kind: 'switch_mode' })
    expect(plan.kind).toBe('switch_mode')
    expect(plan.status).toBe('declined')
    expect(plan.request).toMatchObject({ declinedTitle: 'Plan sent back' })
    expect(finished('exec', { command: 'x' }, { status: 'failed', text: 'rejected', meta }).status).toBe('declined')
    expect(finished('exec', { command: 'x' }, { status: 'failed', text: 'broken' }).status).toBe('failed')
  })

  it('reads a call that the user stopped as cancelled', () => {
    const meta = { 'cognition.ai/canceled': true }
    const stopped = finished('exec', { command: 'sleep 60' }, { status: 'failed', text: 'Canceled by user', meta })
    expect(stopped.status).toBe('cancelled')
    // A refusal states more than a stop, so it wins.
    expect(finished('exec', { command: 'x' }, {
      status: 'failed',
      text: 'rejected',
      meta: { ...meta, 'cognition.ai/rejected': true },
    }).status).toBe('declined')
    expect(finished('exec', { command: 'x' }, { status: 'completed', text: 'done', meta }).status).toBe('completed')
  })

  it('reads an approved plan', () => {
    const call = finished('exit_plan_mode', {}, {}, { kind: 'switch_mode' })
    expect(call.status).toBe('completed')
    expect(call.request).toMatchObject({ mode: 'Code' })
  })

  it('shows the instructions of a skill', () => {
    const call = finished('skill', { command: 'invoke', skill: 'greet' }, {
      stored: {
        rawOutput: { content: 'Say hello.' },
      },
    })
    expect(call.kind).toBe('skill')
    expect(call.request).toMatchObject({ name: 'greet' })
    expect(call.result).toEqual({ text: 'Say hello.', format: 'markdown' })
  })
})

it('leaves a call without the name of its tool to the shared reader', () => {
  const call = providerToolCall(AgentProvider.DEVIN, {
    sessionUpdate: 'tool_call',
    toolCallId: 'call_1',
    title: 'Reading',
    kind: 'read',
    rawInput: { path: '/p/a' },
  }, { role: 'request' })
  expect(call?.kind).toBe('read')
})
