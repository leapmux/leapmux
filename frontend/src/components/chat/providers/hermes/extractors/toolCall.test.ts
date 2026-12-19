import type { ToolCall } from '../../../model/toolCall'
import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { hermesRow, hermesStoredCalls, hermesStoredResult, hermesToolComplete, hermesToolStart } from '../testRows.fixtures'
import { hermesToolCall } from './toolCall'
import '../plugin'

type Json = Record<string, unknown>

/** The call of a live result. The answers are the ones of Hermes 1.0.5. */
function finished(name: string, args: Json, answer: unknown, fields: Json = {}): ToolCall | null {
  return hermesToolCall(hermesRow(hermesToolComplete(name, args, answer, fields)))
}

const failure = { is_error: true }
const pixel = 'data:image/png;base64,iVBORw0KGgo='

describe('hermesToolCall', () => {
  it('keeps the request of a call before and after its result', () => {
    const args = { command: 'ls', workdir: '/srv' }
    const started = hermesToolCall(hermesRow(hermesToolStart('terminal', args)))
    expect(started).toMatchObject({
      id: 'call-1',
      name: 'terminal',
      kind: 'execute',
      status: 'in_progress',
      request: { command: 'ls', cwd: '/srv' },
    })
    expect(started).not.toHaveProperty('result')
    expect(finished('terminal', args, { output: '', exit_code: 0 })).toMatchObject({
      kind: 'execute',
      request: { command: 'ls', cwd: '/srv' },
    })
  })

  it('pairs a stored result with its call', () => {
    const request = hermesStoredCalls([
      {
        id: 'a',
        name: 'terminal',
        args: { command: 'ls' },
      },
      {
        id: 'b',
        name: 'tool_call',
        args: {
          calls: [
            {
              name: 'read_file',
              arguments: { path: 'a.txt' },
            },
          ],
        },
      },
    ], 1)
    expect(hermesToolCall(hermesRow(hermesStoredResult('b', 'tool_call', { content: '1|x' }), request))).toMatchObject({
      id: 'b',
      name: 'read_file',
      kind: 'read',
      status: 'completed',
      request: { path: 'a.txt' },
    })
    // Another call of the span states nothing about this one.
    expect(hermesToolCall(hermesRow(hermesStoredResult('c', 'terminal', { output: 'x', exit_code: 0 }), request))).toMatchObject({
      name: 'terminal',
      request: { command: '' },
    })
  })

  it('reads a stored failure from the completion that the Worker recorded', () => {
    expect(hermesToolCall(hermesRow(hermesStoredResult('a', 'read_file', { error: 'no such file' }), undefined, MessageCompletion.ERROR)))
      .toMatchObject({
        status: 'failed',
        result: { failure: true, text: 'no such file' },
      })
  })

  it('ends a call that the turn left without a result', () => {
    expect(hermesToolCall(hermesRow(hermesToolStart('terminal', { command: 'sleep 60' }), undefined, MessageCompletion.INTERRUPTED))).toMatchObject({ status: 'cancelled' })
    expect(hermesToolCall(hermesRow(hermesToolStart('terminal', { command: 'sleep 60' }), undefined, MessageCompletion.FINISHED))).toMatchObject({ status: 'incomplete' })
  })

  it('reads no call from a row without one', () => {
    expect(hermesToolCall(hermesRow({ content: 'Hi' }))).toBeNull()
  })
})

describe('commands', () => {
  it('shows the output, the exit code and the time of a command', () => {
    expect(finished('terminal', { command: 'ls' }, { output: 'a.txt', exit_code: 0, error: null })).toMatchObject({
      status: 'completed',
      result: {
        commands: [
          { output: 'a.txt', exitCode: 0, durationMs: 250 },
        ],
      },
    })
    expect(finished('terminal', { command: 'false' }, { output: 'oops', exit_code: 2, error: null }, failure)).toMatchObject({
      status: 'failed',
      result: {
        commands: [
          { output: 'oops', exitCode: 2 },
        ],
      },
    })
    expect(finished('terminal', { command: 'x' }, { output: '', exit_code: 1, error: 'no shell' }, failure)).toMatchObject({
      result: {
        commands: [
          { output: 'no shell' },
        ],
      },
    })
    expect(finished('terminal', { command: 'seq' }, { output: '1', exit_code: 0, output_total_chars: 90000 })).toMatchObject({
      result: {
        commands: [
          { truncated: true },
        ],
      },
    })
  })

  it('shows a command that the user refused as declined, with the words for the user', () => {
    expect(finished('terminal', { command: 'rm -rf build' }, {
      output: '',
      exit_code: -1,
      error: 'BLOCKED: Command denied by user. Do NOT retry this command.',
      status: 'blocked',
      user_summary: 'You denied this command — it did not run.',
    }, failure)).toMatchObject({
      status: 'declined',
      result: { failure: true, text: 'You denied this command — it did not run.' },
    })
  })

  it('shows a background command without an exit', () => {
    const call = finished('terminal', { command: 'npm run dev', background: true }, {
      output: 'Background process started',
      session_id: 'proc_1',
      pid: 42,
      exit_code: 0,
    })
    expect(call).toMatchObject({
      status: 'completed',
      resultMetadata: [
        { label: 'Background process', value: 'proc_1' },
      ],
      result: {
        commands: [
          { output: 'Background process started' },
        ],
      },
    })
    expect((call as ToolCall<'execute'>).result).not.toHaveProperty('commands.0.exitCode')
  })

  it('shows the Python of the code tools', () => {
    expect(finished('execute_code', { code: 'print(1)' }, { status: 'success', output: '1\n', exit_code: 0 })).toMatchObject({
      request: { command: 'print(1)', language: 'python' },
      result: {
        commands: [
          { output: '1\n', exitCode: 0 },
        ],
      },
    })
    expect(hermesToolCall(hermesRow(hermesToolStart('browser_exec', { code: '# Open' })))).toMatchObject({
      kind: 'execute',
      request: { language: 'python' },
    })
  })

  it('keeps an answer that Hermes cut or that is no JSON', () => {
    expect(finished('terminal', { command: 'x' }, { output: '{"output":"line', truncated: true })).toMatchObject({
      result: {
        commands: [
          { output: '{"output":"line', truncated: true },
        ],
      },
    })
    expect(finished('terminal', { command: 'x' }, 'plain')).toMatchObject({
      result: {
        commands: [
          { output: 'plain' },
        ],
      },
    })
    expect(finished('terminal', { command: 'x' }, 'broken', failure)).toMatchObject({
      status: 'failed',
      result: { failure: true, text: 'broken' },
    })
  })

  it.each([
    {
      action: 'list',
      answer: {
        processes: [
          { session_id: 'proc_1', status: 'running', command: 'sleep 5' },
        ],
      },
      request: { action: 'list' },
      result: { outcome: 'completed', output: 'proc_1  running  sleep 5' },
    },
    {
      action: 'list',
      answer: { processes: [] },
      request: { action: 'list' },
      result: { outcome: 'completed', output: 'No background processes' },
    },
    {
      action: 'poll',
      answer: { status: 'running', command: 'sleep 5', output_preview: 'tick' },
      request: { action: 'output' },
      result: { outcome: 'running', command: 'sleep 5', output: 'tick' },
    },
    {
      action: 'wait',
      answer: { status: 'exited', exit_code: 1, output: 'x' },
      request: { action: 'output', block: true },
      result: { outcome: 'failed', output: 'x' },
    },
    {
      action: 'log',
      answer: { status: 'exited', exit_code: 0, output: 'x' },
      request: { action: 'output' },
      result: { outcome: 'completed' },
    },
    {
      action: 'kill',
      answer: { status: 'killed', output: '' },
      request: { action: 'stop' },
      result: { outcome: 'stopped' },
    },
    {
      action: 'write',
      answer: { status: 'ok', message: 'Sent' },
      request: { action: 'input' },
      result: { output: 'Sent' },
    },
    {
      action: 'handoff',
      answer: { status: 'ok' },
      request: { action: 'other' },
      result: { output: '' },
    },
  ])('reads the process action $action', ({ action, answer, request, result }) => {
    expect(finished('process_manage', { action, session_id: 'proc_1' }, answer)).toMatchObject({
      kind: 'task',
      request: { ...request, taskId: 'proc_1' },
      result,
    })
  })
})

describe('files', () => {
  it('reads the numbered lines of a file', () => {
    expect(finished('read_file', { path: 'a.txt', offset: 3, limit: 2 }, {
      content: '3|three\n4|',
      total_lines: 9,
      truncated: true,
      hint: 'Use offset=5 to continue reading',
    })).toMatchObject({
      kind: 'read',
      request: { path: 'a.txt', offset: 3, limit: 2 },
      result: {
        lines: [
          { num: 3, text: 'three' },
          { num: 4, text: '' },
        ],
        trailing: [
          { label: 'Hint', text: 'Use offset=5 to continue reading' },
        ],
      },
    })
  })

  it('keeps the listing of a directory and an empty file as text', () => {
    expect(finished('read_file', { path: '.' }, { is_directory: true, content: '/srv: 1 entry\n 12 a.py' })).toMatchObject({
      result: { lines: null, fallbackContent: '/srv: 1 entry\n 12 a.py' },
    })
    expect(finished('read_file', { path: 'empty' }, { content: '' })).toMatchObject({
      result: { lines: null, fallbackContent: '' },
    })
    expect(finished('read_file', { path: 'a' }, 'plain')).toMatchObject({
      result: { lines: null, fallbackContent: 'plain' },
    })
  })

  it('shows why a file could not be read', () => {
    expect(finished('read_file', { path: 'red.png' }, { error: 'Cannot read binary file' }, failure)).toMatchObject({
      status: 'failed',
      result: { failure: true, text: 'Cannot read binary file' },
    })
  })

  it('shows the written text', () => {
    const change = {
      filePath: 'a.txt',
      operation: 'add',
      oldStr: '',
      newStr: 'x\n',
    }
    expect(finished('write_file', { path: 'a.txt', content: 'x\n' }, { bytes_written: 2, resolved_path: '/srv/a.txt' })).toMatchObject({
      kind: 'write',
      request: {
        changes: [change],
      },
      result: {
        changes: [change],
      },
    })
    expect(finished('write_file', { path: 'a.txt', content: 'x' }, { error: 'Refusing to overwrite a.txt' }, failure)).toMatchObject({
      kind: 'write',
      status: 'failed',
      result: { text: 'Refusing to overwrite a.txt' },
    })
  })

  it('shows the edit that Hermes applied, and the requested one without a diff', () => {
    const args = {
      path: 'a.txt',
      old_string: 'alpha',
      new_string: 'ALPHA',
      replace_all: true,
    }
    expect(finished('patch', args, { success: true, diff: '--- a//srv/a.txt\n+++ b//srv/a.txt\n@@ -3 +3 @@\n-alpha\n+ALPHA\n', resolved_path: '/srv/a.txt' })).toMatchObject({
      kind: 'edit',
      request: {
        replaceAll: true,
        changes: [
          { filePath: 'a.txt', oldStr: 'alpha', newStr: 'ALPHA' },
        ],
      },
      result: {
        changes: [
          {
            filePath: '/srv/a.txt',
            structuredPatch: [
              { oldStart: 3 },
            ],
          },
        ],
      },
    })
    expect(finished('patch', args, { success: true })).toMatchObject({
      result: {
        changes: [
          { filePath: 'a.txt', oldStr: 'alpha' },
        ],
      },
    })
    expect(finished('patch', args, { success: false, error: 'Could not find a match' }, failure)).toMatchObject({
      status: 'failed',
      result: { text: 'Could not find a match' },
    })
  })

  it('reads the matches, the files and the counts of a search', () => {
    expect(finished('search_files', { pattern: 'x', path: 'src' }, {
      total_count: 5,
      matches: [
        { path: 'a.py', line: 1, content: 'x = 1' },
        { path: 'a.py', content: 'x' },
        { line: 3 },
      ],
    })).toMatchObject({
      kind: 'grep',
      request: {
        pattern: 'x',
        paths: ['src'],
      },
      result: {
        filenames: ['a.py'],
        lines: [
          { filePath: 'a.py', lineNumber: 1, text: 'x = 1' },
          { filePath: 'a.py', text: 'x' },
        ],
        numFiles: 1,
        numLines: 2,
        matchCount: 5,
        truncated: true,
        empty: false,
      },
    })
    expect(finished('search_files', { pattern: '*.py', target: 'files' }, {
      total_count: 2,
      files: ['b.py', 'a.py'],
    })).toMatchObject({
      kind: 'glob',
      result: {
        filenames: ['b.py', 'a.py'],
        truncated: false,
      },
    })
    expect(finished('search_files', { pattern: 'x', output_mode: 'count' }, {
      total_count: 4,
      counts: { 'b.py': 4 },
    })).toMatchObject({
      result: {
        mode: 'count',
        filenames: ['b.py'],
        content: 'b.py: 4',
        truncated: false,
      },
    })
    expect(finished('search_files', { pattern: 'x' }, { total_count: 0 })).toMatchObject({
      result: { empty: true },
    })
    expect(finished('search_files', { pattern: 'x' }, { note: 'other' })).toMatchObject({
      result: { unparsed: true },
    })
  })

  it('shows the picture that the model looked at', () => {
    expect(finished('vision_analyze', { image_url: '/srv/red.png', question: 'what' }, {
      _multimodal: true,
      content: [
        { type: 'text', text: 'Loaded.' },
        {
          type: 'image_url',
          image_url: { url: pixel },
        },
      ],
    })).toMatchObject({
      kind: 'read',
      request: { path: '/srv/red.png' },
      result: { fallbackContent: 'Loaded.' },
      images: [
        { url: pixel },
      ],
    })
    expect(finished('vision_analyze', { image_url: 'x' }, { success: true, analysis: 'A red square.' })).toMatchObject({
      result: { fallbackContent: 'A red square.' },
      images: [],
    })
  })

  it('shows a generated picture', () => {
    expect(finished('image_generate', { prompt: 'A cat' }, { success: true, image: 'https://img.test/cat.png' })).toMatchObject({
      kind: 'image',
      request: { prompt: 'A cat' },
      images: [
        { url: 'https://img.test/cat.png' },
      ],
    })
    expect(finished('image_generate', { prompt: 'A cat' }, { success: true, image: '/home/u/.hermes/cache/cat.png' })).toMatchObject({
      images: [
        { filePath: '/home/u/.hermes/cache/cat.png' },
      ],
    })
    expect(finished('image_generate', { prompt: 'A cat' }, { success: false, error: 'no key' }, failure)).toMatchObject({ status: 'failed', images: [] })
  })
})

describe('web', () => {
  it('lists the pages of a search', () => {
    expect(finished('web_search', { query: 'x' }, {
      success: true,
      data: {
        web: [
          { url: 'https://a.test', title: 'A' },
          { url: 'https://b.test', title: '' },
        ],
      },
    })).toMatchObject({
      kind: 'web_search',
      request: { query: 'x' },
      result: {
        links: [
          { title: 'A', url: 'https://a.test' },
          { title: 'https://b.test', url: 'https://b.test' },
        ],
      },
    })
    expect(finished('web_search', { query: 'x' }, { success: true })).toMatchObject({
      result: { unparsed: true },
    })
  })

  it('shows the text of the pages, and why none loaded', () => {
    expect(finished('web_extract', {
      urls: ['https://a.test'],
    }, {
      results: [
        { url: 'https://a.test', title: 'A', content: 'Text' },
      ],
    })).toMatchObject({
      kind: 'fetch',
      request: { url: 'https://a.test' },
      result: { result: 'Text' },
    })
    expect(finished('web_extract', {
      urls: ['https://a.test', 'https://b.test'],
    }, {
      results: [
        { url: 'https://a.test', title: 'A', content: 'Text' },
        { url: 'https://b.test', error: 'Timeout' },
      ],
    })).toMatchObject({
      result: { result: '# A\n\nText\n\n# https://b.test\n\nTimeout' },
    })
    expect(finished('web_extract', {
      urls: ['http://10.0.0.1'],
    }, {
      results: [
        { url: 'http://10.0.0.1', error: 'Blocked: private address' },
      ],
    }, failure)).toMatchObject({
      status: 'failed',
      result: { text: 'Blocked: private address' },
    })
  })
})

describe('conversation', () => {
  const tasks = [
    { goal: 'Look around', context: 'Use the map' },
    { goal: 'Check the attic' },
  ]

  it('lists the subagents that a call started', () => {
    const answer = {
      status: 'dispatched',
      subagent_ids: ['sa-1', 'sa-2'],
    }
    expect(finished('delegate_task', { tasks }, answer)).toMatchObject({
      kind: 'agent',
      request: { description: '2 subagents', prompt: '1. Look around\nUse the map\n\n2. Check the attic' },
      result: {
        agents: [
          { description: 'Look around', agentId: 'sa-1', outcome: 'running' },
          { description: 'Check the attic', agentId: 'sa-2' },
        ],
      },
    })
    expect(hermesToolCall(hermesRow(hermesToolStart('delegate_task', {
      tasks: tasks.slice(0, 1),
    })))).toMatchObject({
      request: { description: 'Look around', prompt: 'Look around\n\nUse the map' },
    })
    expect(hermesToolCall(hermesRow(hermesToolStart('delegate_task')))).toMatchObject({
      request: { description: '', prompt: '' },
    })
    expect(finished('delegate_task', { tasks }, { status: 'completed' })).toMatchObject({
      result: { unparsed: true },
    })
  })

  it('reads the other jobs of the delegation tool', () => {
    expect(finished('delegate_task', { action: 'list' }, {
      subagents: [
        { subagent_id: 'sa-1', status: 'running', goal: 'Look' },
      ],
    })).toMatchObject({
      kind: 'agents',
      result: { text: 'sa-1  running  Look' },
    })
    expect(finished('delegate_task', { action: 'list' }, { subagents: [] })).toMatchObject({
      result: { text: 'No running subagents' },
    })
    expect(finished('delegate_task', { action: 'steer', subagent_id: 'sa-1', message: 'Hurry' }, { message: 'Queued' })).toMatchObject({
      kind: 'message',
      request: { to: 'sa-1', text: 'Hurry' },
      result: { text: 'Queued' },
    })
    expect(finished('delegate_task', { action: 'stop', subagent_id: 'sa-1' }, { message: 'Stopped' })).toMatchObject({
      kind: 'task',
      request: { action: 'stop', taskId: 'sa-1' },
      result: { outcome: 'stopped', output: 'Stopped' },
    })
  })

  it('shows the questions and the answers', () => {
    const questions = [
      {
        question: 'Color?',
        choices: ['Red', 'Blue'],
      },
      {
        question: 'Toppings?',
        choices: ['A'],
        multi_select: true,
      },
      { question: 'Name?' },
    ]
    expect(finished('clarify', { questions }, {
      responses: [
        { question: 'Color?', status: 'answered', user_response: 'Blue' },
        {
          question: 'Toppings?',
          user_response: ['A', 'B'],
        },
        { question: 'Name?', status: 'skipped', user_response: null },
      ],
    })).toMatchObject({
      kind: 'question',
      request: {
        questions: [
          {
            question: 'Color?',
            options: [
              { label: 'Red' },
              { label: 'Blue' },
            ],
          },
          { question: 'Toppings?' },
          { question: 'Name?', options: [] },
        ],
      },
      result: {
        answers: [
          { header: 'Color?', answer: 'Blue' },
          { header: 'Toppings?', answer: 'A, B' },
          { header: 'Name?', answer: null },
        ],
      },
    })
  })

  it('shows the whole to-do list of the answer', () => {
    const call = finished('todo_list', {
      todos: [
        { id: '2', content: 'Second', status: 'completed' },
      ],
      merge: true,
    }, {
      todos: [
        { id: '1', content: 'First', status: 'in_progress' },
        { id: '2', content: 'Second', status: 'completed' },
        { content: 'Third', status: 'cancelled' },
      ],
    })
    expect(call).toMatchObject({
      kind: 'todo',
      request: {
        items: [
          {
            id: '2',
            rowKey: '2',
            content: 'Second',
            status: 'completed',
          },
        ],
      },
      result: {
        items: [
          { id: '1', status: 'in_progress' },
          { id: '2', status: 'completed' },
          { rowKey: '2:Third', status: 'deleted' },
        ],
      },
    })
    expect(finished('todo_list', {}, 'plain')).toMatchObject({
      request: { items: [] },
      result: { unparsed: true },
    })
  })

  it('reads the knowledge tools', () => {
    expect(finished('skill_view', { name: 'github', file_path: 'a.md' }, { name: 'github', content: '# GitHub' })).toMatchObject({
      kind: 'skill',
      request: { name: 'github' },
      result: { text: '# GitHub', format: 'markdown' },
    })
    expect(finished('skills_list', {}, {
      skills: [
        { name: 'github', description: 'Use gh.' },
      ],
    })).toMatchObject({
      kind: 'skill',
      request: {},
      result: { text: '- **github**: Use gh.' },
    })
    expect(finished('memory', { target: 'memory', operations: [] }, { message: 'Applied 1 operation(s).' })).toMatchObject({
      kind: 'memory',
      result: { text: 'Applied 1 operation(s).' },
    })
    expect(finished('session_search', { query: 'ERR' }, {
      results: [
        { when: 'Today', title: 'Fix', snippet: 'a\n  b' },
        { session_id: 's2' },
      ],
    })).toMatchObject({
      kind: 'search',
      request: { pattern: 'ERR' },
      result: { content: 'Today · Fix · a b\ns2', numLines: 2 },
    })
    expect(finished('tool_search', {
      queries: ['echo', 'form'],
    }, {
      results: [
        {
          matches: ['mcp__p__echo'],
        },
        {
          matches: ['mcp__p__echo', 'mcp__p__form'],
        },
        {},
      ],
    })).toMatchObject({
      request: { pattern: 'echo, form' },
      result: { content: 'mcp__p__echo\nmcp__p__form' },
    })
    expect(finished('tool_describe', {
      names: ['todo_list'],
    }, {
      tools: { todo_list: {} },
    })).toMatchObject({
      request: { pattern: 'todo_list' },
      result: { content: 'todo_list' },
    })
    expect(finished('tool_search', {
      queries: ['x'],
    }, 'plain')).toMatchObject({
      result: { unparsed: true },
    })
  })

  it.each([
    ['create', 'create'],
    ['remove', 'delete'],
    ['list', 'list'],
    ['pause', 'other'],
  ])('reads the schedule action %s as %s', (action, expected) => {
    expect(finished('cronjob_manage', { action, job_id: 'j1', schedule: '0 9 * * *' }, { success: true, message: 'Done' })).toMatchObject({
      kind: 'trigger',
      request: { action: expected, triggerId: 'j1', schedule: '0 9 * * *' },
      result: { text: 'Done' },
    })
  })
})

describe('tools of a server', () => {
  it('shows the text of the server', () => {
    expect(finished('mcp__probe__echo', { text: 'hi' }, { result: 'ECHO:hi' })).toMatchObject({
      kind: 'mcp',
      request: {
        server: 'probe',
        tool: 'echo',
        args: { text: 'hi' },
      },
      result: {
        content: [
          { type: 'text', text: 'ECHO:hi' },
        ],
      },
    })
    expect(finished('mcp__probe__echo', {}, { error: 'boom' }, failure)).toMatchObject({
      status: 'failed',
      result: {
        content: [
          { type: 'text', text: 'boom' },
        ],
      },
    })
    expect(finished('computer_use', { action: 'click' }, { success: true })).toMatchObject({
      kind: 'mcp',
      request: { server: '', tool: 'computer_use' },
    })
  })

  it('shows the pictures of the server in their order', () => {
    expect(finished('mcp__probe__picture', {}, {
      _multimodal: true,
      content: [
        { type: 'text', text: '{"result":"here is a picture"}' },
        {
          type: 'image_url',
          image_url: { url: pixel },
        },
      ],
    })).toMatchObject({
      result: {
        content: [
          { type: 'text', text: 'here is a picture' },
          {
            type: 'image',
            source: { url: pixel },
          },
        ],
      },
      images: [],
    })
  })

  it('keeps a cut answer, and a wrapper with several calls', () => {
    expect(finished('mcp__probe__big', {}, { output: '{"result": "BIG', truncated: true })).toMatchObject({
      result: {
        content: [
          { type: 'text', text: '{"result": "BIG' },
        ],
      },
    })
    const calls = [
      { name: 'a' },
      { name: 'b' },
    ]
    expect(hermesToolCall(hermesRow(hermesStoredCalls([
      {
        id: 'x',
        name: 'tool_call',
        args: { calls },
      },
    ], 0)))).toMatchObject({
      kind: 'mcp',
      request: {
        tool: 'tool_call',
        args: { calls },
      },
    })
  })
})
