import type { MockModelToolCall } from './mockModelScript'
import type { AntigravitySwarmArguments, QuestionRequest, TodoStatus } from './providerToolCalls'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { DatabaseSync } from 'node:sqlite'
import { fileURLToPath } from 'node:url'
import { runInNewContext } from 'node:vm'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import {
  ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE,
  antigravityFinishToolCall,
  antigravityManageTaskToolCall,
  antigravityPostMessageToolCall,
  antigravityRunWorkflowToolCall,
  antigravitySendMessageToolCall,
  antigravitySwarmToolCall,
  askUserQuestionToolCall,
  backgroundBashToolCall,
  bashToolCall,
  blockGoalToolCall,
  catalogWorkflowToolNames,
  claudeSkillToolCall,
  claudeSubagentHandbackToolCall,
  claudeTaskCreateToolCall,
  claudeTaskUpdateToolCall,
  codeExecutionToolCall,
  codexEscalatedCommandToolCall,
  codexExecToolCall,
  codexWaitAgentToolCall,
  codexWaitCellToolCall,
  commandCodeTaskCreateToolCall,
  commandCodeTaskUpdateToolCall,
  completeGoalToolCall,
  copilotApplyPatchToolCall,
  copilotAsyncBashToolCall,
  createGoalToolCall,
  DEEPSEEK_HARNESS_GOAL_ID_CAPTURE,
  deepseekHarnessEscalatedBashToolCall,
  deepseekHarnessGetGoalToolCall,
  deepseekHarnessReadImageToolCall,
  deepseekHarnessRunCodeToolCall,
  deepseekHarnessUpdateGoalToolCall,
  editToolCall,
  enterPlanModeToolCall,
  exitPlanModeFromFileToolCall,
  exitPlanModeToolCall,
  grokBackgroundExecuteToolCall,
  hasToolFor,
  hermesDelegateToolCall,
  mcpToolCall,
  museSubmitResultToolCall,
  ohMyPiAskFormToolCall,
  ohMyPiTodoToolCall,
  ohMyPiYieldToolCall,
  opencodeRequestSecretToolCall,
  piCodemodeToolCall,
  piEditorProbeToolCall,
  piMcpResourceToolCall,
  piTodoToolCall,
  piWorkflowToolCall,
  readToolCall,
  spawnSubagentBatchToolCall,
  spawnSubagentToolCall,
  updateTodosToolCall,
  WORKFLOW_TOOL_NAMES,
  workflowToolNames,
  writeAntigravityPlan,
  writeToolCall,
  zcodeCreateWorkflowToolCall,
  zcodeGetWorkflowRunToolCall,
  zcodeNodeImageToolCall,
  zcodeReadRangeToolCall,
  zcodeWaitForMcpServersToolCall,
  zcodeWorkflowSkillToolCall,
} from './providerToolCalls'
import { quotePosixShellArgument } from './shellArguments'

describe('native Codex code-mode result metadata', () => {
  it.each([0, 7])('retains the actual computed exit %s and output from the generated shell wrapper', async (exitCode) => {
    const program = `process.stdout.write('CALCULATED'+String(40+2));process.stderr.write('STDERR'+String(70+7));process.exitCode=${exitCode}`
    const executable = process.platform === 'win32'
      ? JSON.stringify(process.execPath)
      : quotePosixShellArgument(process.execPath)
    const command = `${executable} -e ${JSON.stringify(program)}`
    const outputs: unknown[] = []
    const call = bashToolCall(AgentProvider.CODEX, 'native-exit', command)
    await runInNewContext(`(async () => { ${call.input} })()`, {
      tools: {
        exec_command: async (request: { cmd: string }) => {
          const result = spawnSync(request.cmd, { shell: true, encoding: 'utf8' })
          if (result.error)
            throw result.error
          return { output: `${result.stdout}${result.stderr}`, exit_code: result.status, wall_time_seconds: 0 }
        },
      },
      text: (value: unknown) => outputs.push(value),
    })
    expect(outputs).toHaveLength(1)
    expect(outputs).toEqual([
      JSON.stringify({ output: 'CALCULATED42STDERR77', exit_code: exitCode, wall_time_seconds: 0 }),
    ])
  })

  it('retains the escalated command result instead of discarding its native status', async () => {
    const outputs: unknown[] = []
    const call = codexEscalatedCommandToolCall('native-escalated', 'printf native-result')
    await runInNewContext(`(async () => { ${call.input} })()`, {
      tools: {
        exec_command: async (request: { cmd: string, sandbox_permissions: string }) => {
          expect(request.cmd).toBe('printf native-result')
          expect(request.sandbox_permissions).toBe('require_escalated')
          return { output: 'native-result', exit_code: 0, wall_time_seconds: 0 }
        },
      },
      text: (value: unknown) => outputs.push(value),
    })
    expect(outputs).toEqual([
      JSON.stringify({ output: 'native-result', exit_code: 0, wall_time_seconds: 0 }),
    ])
  })

  it('retains native read output and its zero exit status', async () => {
    const outputs: unknown[] = []
    const call = readToolCall(AgentProvider.CODEX, 'native-read', '/private/file with spaces.txt')
    await runInNewContext(`(async () => { ${call.input} })()`, {
      tools: {
        exec_command: async (request: { cmd: string }) => {
          expect(request.cmd).toBe('cat \'/private/file with spaces.txt\'')
          return { output: 'native file\n', exit_code: 0 }
        },
      },
      text: (value: unknown) => outputs.push(value),
    })
    expect(outputs).toEqual([
      JSON.stringify({ output: 'native file\n', exit_code: 0 }),
    ])
  })
})

describe('native added-file patch encoding', () => {
  it.each([AgentProvider.CODEX])('does not add a blank line for a final LF in provider %s', async (provider) => {
    const call = writeToolCall(provider, 'native-add', { path: 'exact.txt', content: 'computed42\n' })
    let actualPatch: unknown
    if (provider === AgentProvider.CODEX) {
      await runInNewContext(`(async () => { ${call.input} })()`, {
        tools: {
          apply_patch: async (patch: unknown) => {
            actualPatch = patch
            return {}
          },
        },
        text: () => {},
      })
    }
    else {
      actualPatch = call.arguments?.patchText
    }
    expect(actualPatch).toBe('*** Begin Patch\n*** Add File: exact.txt\n+computed42\n*** End Patch')
  })
  it.each([
    { content: '', body: '' },
    { content: '\n', body: '+\n' },
    { content: 'a\n\n', body: '+a\n+\n' },
    { content: ' a \nb\n', body: '+ a \n+b\n' },
    { content: 'a\nb', body: '+a\n+b\n' },
  ])('preserves every intentional added line for %j', ({ content, body }) => {
    const call = writeToolCall(AgentProvider.CODEX, 'native-add', { path: 'exact.txt', content })
    expect(patchTextOf(call)).toBe(`*** Begin Patch\n*** Add File: exact.txt\n${body}*** End Patch`)
  })
})

describe('zcodeReadRangeToolCall', () => {
  it.each([
    { offset: 0, limit: 1 },
    { offset: 1, limit: 1 },
    { offset: Number.MAX_SAFE_INTEGER, limit: Number.MAX_SAFE_INTEGER },
  ])('passes the exact source-valid native Read range %j', (range) => {
    expect(zcodeReadRangeToolCall('native-fresh-read', '/private/native file.txt', range))
      .toEqual({
        id: 'native-fresh-read',
        name: 'Read',
        arguments: { file_path: '/private/native file.txt', ...range },
      })
  })
  it.each([
    { offset: -1, limit: 1 },
    { offset: 0.5, limit: 1 },
    { offset: Number.MAX_SAFE_INTEGER + 1, limit: 1 },
    { offset: Number.NaN, limit: 1 },
    { offset: 1, limit: 0 },
    { offset: 1, limit: -1 },
    { offset: 1, limit: 0.5 },
    { offset: 1, limit: Number.POSITIVE_INFINITY },
  ])('refuses a range outside the native integer schema: %j', (range) => {
    expect(() => zcodeReadRangeToolCall('native-fresh-read', '/private/native file.txt', range)).toThrow('The native ZCode Read range requires a nonnegative integer offset and a positive integer limit.')
  })
})

describe('codeExecutionToolCall', () => {
  it.each([
    { provider: AgentProvider.CODEX, name: 'exec', field: 'input' },
    { provider: AgentProvider.PI, name: 'codemode', field: 'code' },
    { provider: AgentProvider.COMMAND_CODE, name: 'codemode', field: 'code' },
    { provider: AgentProvider.OH_MY_PI, name: 'eval', field: 'code' },
    { provider: AgentProvider.ZCODE, name: 'mcp__node_repl__js', field: 'code' },
    { provider: AgentProvider.OPENCODE, name: 'execute', field: 'code' },
    { provider: AgentProvider.CLAUDE_CODE, name: 'Workflow', field: 'script' },
    { provider: AgentProvider.QODER, name: 'Workflow', field: 'script' },
    { provider: AgentProvider.ANTIGRAVITY_CLI, name: 'run_workflow', field: 'Script' },
    { provider: AgentProvider.DEVIN, name: 'scripted_tools', field: 'script' },
  ])('preserves native source text for $provider', ({ provider, name, field }) => {
    const source = 'const value = "출력";\nreturn value;'
    const call = codeExecutionToolCall(provider, 'native-code', source)
    expect(call.id).toBe('native-code')
    expect(call.name).toBe(name)
    if (field === 'deferred') {
      expect(call.arguments).toEqual({
        toolName: 'REPL',
        params: { code: source },
      })
    }
    else {
      expect(field === 'input'
        ? call.input
        : call.arguments?.[field]).toBe(source)
    }
  })

  it('refuses a provider without an audited native executor', () => {
    expect(() => codeExecutionToolCall(AgentProvider.GITHUB_COPILOT, 'native-code', '')).toThrow('no audited native code executor')
  })
})

describe('piCodemodeToolCall', () => {
  it.each([
    { label: 'empty', code: '' },
    { label: 'Unicode', code: 'text("실제 출력");\n' },
    {
      label: 'large',
      code: 'text("line");\n'.repeat(2_000),
    },
  ])('preserves every character of the $label native script', ({ code }) => {
    expect(piCodemodeToolCall('native-mcp-script', code)).toEqual({
      id: 'native-mcp-script',
      name: 'codemode',
      arguments: { code },
    })
  })
})

describe('piMcpResourceToolCall', () => {
  it.each([
    { operation: 'list' as const, name: 'list_mcp_resources' },
    { operation: 'templates' as const, name: 'list_mcp_resource_templates' },
  ])('uses the native $operation resource catalog', ({ operation, name }) => {
    expect(piMcpResourceToolCall('resource', { operation, server: 'probe' })).toEqual({
      id: 'resource',
      name,
      arguments: { server: 'probe' },
    })
  })

  it('preserves an exact resource URI in the native read', () => {
    expect(piMcpResourceToolCall('resource', { operation: 'read', server: 'probe', uri: 'probe://text/출력?zero=0' }))
      .toEqual({
        id: 'resource',
        name: 'read_mcp_resource',
        arguments: { server: 'probe', uri: 'probe://text/출력?zero=0' },
      })
  })

  it('refuses absent call identity, server identity, and read URI', () => {
    expect(() => piMcpResourceToolCall('', { operation: 'list', server: 'probe' })).toThrow('requires a call ID')
    expect(() => piMcpResourceToolCall('resource', { operation: 'list', server: '' })).toThrow('requires a call ID')
    expect(() => piMcpResourceToolCall('resource', { operation: 'read', server: 'probe' })).toThrow('URI for a read')
  })
})

describe('piEditorProbeToolCall', () => {
  it('uses the exact disposable editor extension vocabulary', () => {
    expect(piEditorProbeToolCall('native-editor')).toEqual({ id: 'native-editor', name: 'editor_probe', arguments: {} })
  })
})

describe('claudeSubagentHandbackToolCall', () => {
  it.each(['', '  Original report.\nSecond line: 실제 내용 🧪\t  '])('preserves the exact native report: %j', (message) => {
    expect(claudeSubagentHandbackToolCall('native-handback', message)).toEqual({
      id: 'native-handback',
      name: 'SubagentHandback',
      arguments: { message },
    })
  })
})

describe('the Copilot edit and write builders', () => {
  it('sends an edit as one Update File hunk through the freeform apply_patch tool', () => {
    expect(editToolCall(AgentProvider.GITHUB_COPILOT, 'copilot-edit', { path: '/work/a.txt', before: 'OLD', after: 'NEW' })).toEqual({
      id: 'copilot-edit',
      name: 'apply_patch',
      input: '*** Begin Patch\n*** Update File: /work/a.txt\n@@\n-OLD\n+NEW\n*** End Patch',
    })
  })

  it('sends a write as one Add File patch, and keeps no line for the final line break', () => {
    expect(writeToolCall(AgentProvider.GITHUB_COPILOT, 'copilot-write', { path: '/work/b.txt', content: 'first\nsecond\n' })).toEqual({
      id: 'copilot-write',
      name: 'apply_patch',
      input: '*** Begin Patch\n*** Add File: /work/b.txt\n+first\n+second\n*** End Patch',
    })
  })
})

describe('WORKFLOW_TOOL_NAMES', () => {
  it('holds each workflow tool name of the table once, in order', () => {
    expect(WORKFLOW_TOOL_NAMES).toEqual([
      'CreateWorkflow',
      'Execute',
      'SubagentWorkflow',
      'Workflow',
      'delegate_task',
      'run_workflow',
      'scripted_tools',
      'workflow',
    ])
  })

  it.each([
    {
      provider: AgentProvider.CLAUDE_CODE,
      call: codeExecutionToolCall(AgentProvider.CLAUDE_CODE, 'w', 'return 1'),
    },
    {
      provider: AgentProvider.QODER,
      call: codeExecutionToolCall(AgentProvider.QODER, 'w', 'return 1'),
    },
    {
      provider: AgentProvider.PI,
      call: piWorkflowToolCall('w', 'return 1'),
    },
    {
      provider: AgentProvider.ZCODE,
      call: zcodeCreateWorkflowToolCall('w', 'probe', 'return 1'),
    },
    {
      provider: AgentProvider.GROK_BUILD,
      call: grokBackgroundExecuteToolCall('w', 'return 1'),
    },
    {
      provider: AgentProvider.DEEPSEEK_HARNESS,
      call: codeExecutionToolCall(AgentProvider.DEEPSEEK_HARNESS, 'w', 'return 1'),
    },
    {
      provider: AgentProvider.HERMES,
      call: hermesDelegateToolCall('w', [
        { description: 'First work', prompt: 'Find the bug.' },
        { description: 'Second work', prompt: 'Fix the bug.' },
      ]),
    },
    {
      provider: AgentProvider.ANTIGRAVITY_CLI,
      call: antigravityRunWorkflowToolCall('w', { description: 'Probe', script: 'print(1)', cwd: '/work' }),
    },
  ])('lists the tool of the workflow builder of $provider', ({ provider, call }) => {
    expect(workflowToolNames(provider)).toContain(call.name)
    expect(WORKFLOW_TOOL_NAMES).toContain(call.name)
  })

  it.each([
    AgentProvider.GITHUB_COPILOT,
    AgentProvider.OPENCODE,
  ])('states no workflow tool for %s, whose grouping spec proves none', (provider) => {
    expect(hasToolFor(provider, 'workflowTools')).toBe(false)
    expect(workflowToolNames(provider)).toEqual([])
  })
})

describe('copilotApplyPatchToolCall', () => {
  it('preserves the native multiline freeform patch input', () => {
    const patch = '*** Begin Patch\n*** Update File: /project/native.ts\n@@\n-before\n+after\n*** End Patch\n'
    expect(copilotApplyPatchToolCall('native-patch', patch)).toEqual({ id: 'native-patch', name: 'apply_patch', input: patch })
  })

  it('preserves empty native input for the runtime refusal', () => {
    expect(copilotApplyPatchToolCall('empty-patch', '')).toEqual({ id: 'empty-patch', name: 'apply_patch', input: '' })
  })
})

describe('piWorkflowToolCall', () => {
  it('preserves the native metadata and two-stage workflow source', () => {
    const script = 'export const meta = { name: \'Probe\', description: \'Run two native stages.\' };\nphase(\'First\');\nconst first = await agent(\'Run the first stage.\');\nphase(\'Second\');\nreturn [first, await agent(\'Run the second stage.\')];'
    expect(piWorkflowToolCall('native-workflow', script)).toEqual({
      id: 'native-workflow',
      name: 'SubagentWorkflow',
      arguments: { script },
    })
  })

  it('preserves an empty script for native metadata validation', () => {
    expect(piWorkflowToolCall('empty-workflow', '').arguments).toEqual({ script: '' })
  })
})

describe('zcode MCP tool calls', () => {
  it('uses the actual native catalog tool ID and preserves empty, zero, and false arguments', () => {
    expect(mcpToolCall(AgentProvider.ZCODE, 'native-ask', { server: 'form_probe', tool: 'ask', input: {} }))
      .toEqual({ id: 'native-ask', name: 'mcp__form_probe__ask', arguments: {} })
    expect(mcpToolCall(AgentProvider.ZCODE, 'native-echo', {
      server: 'form_probe',
      tool: 'echo',
      input: { count: 0, enabled: false, text: '' },
    }))
      .toEqual({
        id: 'native-echo',
        name: 'mcp__form_probe__echo',
        arguments: { count: 0, enabled: false, text: '' },
      })
  })
})

describe('readToolCall', () => {
  it.skipIf(process.platform === 'win32')('reads an actual Codex file path with spaces and shell metacharacters as one argument', async () => {
    const scratch = fileURLToPath(new URL('../../../../.tmp/', import.meta.url))
    mkdirSync(scratch, { recursive: true })
    const directory = mkdtempSync(join(scratch, 'codex-read-argument-'))
    const path = join(directory, 'source $(printf WRONG_PATH) with spaces.txt')
    const expected = 'ACTUAL_NATIVE_FILE_CONTENT\n'
    writeFileSync(path, expected)
    try {
      const call = readToolCall(AgentProvider.CODEX, 'native-read', path)
      if (call.input === undefined)
        throw new Error('The native Codex read has no executable input.')
      let output: string | undefined
      await runInNewContext(`(async () => { ${call.input} })()`, {
        tools: {
          exec_command: async (options: { cmd: string }) => ({
            output: execFileSync('/bin/sh', ['-c', options.cmd], { cwd: directory, encoding: 'utf8' }),
            exit_code: 0,
          }),
        },
        text: (value: string) => { output = value },
      })
      expect(typeof output).toBe('string')
      if (output === undefined)
        throw new Error('The actual native Read wrapper emitted no result.')
      expect(JSON.parse(output)).toEqual({ output: expected, exit_code: 0 })
    }
    finally {
      rmSync(directory, { recursive: true, force: true })
    }
  })
  it('uses the file tool that Antigravity gives its subagents', () => {
    expect(readToolCall(AgentProvider.ANTIGRAVITY_CLI, 'child-read', '/work/child.txt')).toEqual({
      id: 'child-read',
      name: 'read_file',
      arguments: { Path: '/work/child.txt' },
    })
  })
})

describe('codexExecToolCall', () => {
  it('preserves the native freeform JavaScript source without adding function arguments', () => {
    const source = 'const values = await Promise.all([tools.first(), tools.second()]);\ntext(values)'
    expect(codexExecToolCall('native-exec', source)).toEqual({ id: 'native-exec', name: 'exec', input: source })
  })

  it('keeps an empty native source distinct from missing custom input', () => {
    expect(codexExecToolCall('empty', '')).toEqual({ id: 'empty', name: 'exec', input: '' })
  })
})

describe('codexWaitAgentToolCall', () => {
  it('uses the native collaboration namespace for an empty agent wait', () => {
    expect(codexWaitAgentToolCall('empty-agent-wait', 1)).toEqual({
      id: 'empty-agent-wait',
      name: 'wait_agent',
      namespace: 'collaboration',
      arguments: { timeout_ms: 1 },
    })
  })

  it('omits the timeout so the native handler selects its default', () => {
    expect(codexWaitAgentToolCall('default-agent-wait').arguments).toEqual({})
  })

  it.each([
    0,
    -1,
    Number.MIN_SAFE_INTEGER,
    Number.MAX_SAFE_INTEGER,
  ])('preserves the integer timeout %s for native validation', (timeoutMs) => {
    expect(codexWaitAgentToolCall('native-timeout', timeoutMs).arguments).toEqual({ timeout_ms: timeoutMs })
  })

  it.each([
    0.5,
    Number.NaN,
    Number.POSITIVE_INFINITY,
    Number.NEGATIVE_INFINITY,
    Number.MAX_SAFE_INTEGER + 1,
  ])('rejects a timeout that JSON cannot preserve as a safe integer: %s', (timeoutMs) => {
    expect(() => codexWaitAgentToolCall('invalid-timeout', timeoutMs)).toThrow('must be a safe integer')
  })
})

describe('image-read tool calls', () => {
  it('uses the installed ZCode Node schema and escapes image labels', () => {
    const label = 'image "); nodeRepl.write("forged'
    expect(zcodeNodeImageToolCall('zcode-image', 'AQID', label)).toEqual({
      id: 'zcode-image',
      name: 'mcp__node_repl__js',
      arguments: {
        code: `nodeRepl.write(${JSON.stringify(label)}); await nodeRepl.emitImage({ base64: "AQID", mimeType: 'image/png' })`,
        title: `Show ${label}`,
      },
    })
  })

  it('builds the Claude Skill call', () => {
    expect(claudeSkillToolCall('skill-1', 'keybindings-help')).toEqual({
      id: 'skill-1',
      name: 'Skill',
      arguments: { skill: 'keybindings-help' },
    })
  })

  it('loads ZCode dynamic workflows before a named inline run', () => {
    expect(zcodeWorkflowSkillToolCall('load-skill')).toEqual({
      id: 'load-skill',
      name: 'Skill',
      arguments: { skill: 'dynamic-workflows' },
    })
    expect(zcodeCreateWorkflowToolCall('create-run', 'e2e-probe', 'return { conclusion: "done" }')).toEqual({
      id: 'create-run',
      name: 'CreateWorkflow',
      arguments: { name: 'e2e-probe', script: 'return { conclusion: "done" }' },
    })
  })

  it('reads the same native ZCode workflow with its exact run identity', () => {
    expect(zcodeGetWorkflowRunToolCall('read-native-run', 'workflow-run-42')).toEqual({
      id: 'read-native-run',
      name: 'GetWorkflowRun',
      arguments: { run_id: 'workflow-run-42' },
    })
  })

  it.each([
    '',
    '   ',
    '\0',
    undefined,
    null,
    0,
    false,
  ])('rejects an absent or malformed native workflow identity: %j', (value) => {
    expect(() => Reflect.apply(zcodeGetWorkflowRunToolCall, undefined, [value, 'workflow-run-42'])).toThrow('call ID and run ID')
    expect(() => Reflect.apply(zcodeGetWorkflowRunToolCall, undefined, ['read-native-run', value])).toThrow('call ID and run ID')
  })
})

describe('Copilot native tool calls', () => {
  it('builds the installed exit_plan_mode request', () => {
    expect(exitPlanModeToolCall(AgentProvider.GITHUB_COPILOT, 'copilot-plan', 'Review the change.')).toEqual({
      id: 'copilot-plan',
      name: 'exit_plan_mode',
      arguments: {
        summary: 'Review the change.',
        actions: ['autopilot', 'interactive', 'exit_only'],
        recommendedAction: 'interactive',
      },
    })
  })

  it('builds the installed MCP tool request', () => {
    expect(mcpToolCall(AgentProvider.GITHUB_COPILOT, 'copilot-form', { server: 'form_probe', tool: 'ask', input: {} })).toEqual({
      id: 'copilot-form',
      name: 'form_probe-ask',
      arguments: {},
    })
  })
})

describe('grokBackgroundExecuteToolCall', () => {
  it('starts the cell in the background', () => {
    expect(grokBackgroundExecuteToolCall('run', 'await host.agent("Go.").wait()')).toEqual({
      id: 'run',
      name: 'Execute',
      arguments: { code: 'await host.agent("Go.").wait()', background: true },
    })
  })
})

/**
 * Every provider this project supports. Read off the proto enum rather than
 * written out, so a provider added there fails this file until the vocabulary
 * table answers for it -- the runtime half of the `satisfies` clause, which
 * only covers the keys the table already spells.
 */
const PROVIDERS = (Object.values(AgentProvider) as unknown[])
  .filter((value): value is AgentProvider => typeof value === 'number' && value !== AgentProvider.UNSPECIFIED)

describe('catalogWorkflowToolNames', () => {
  it('keeps a provider\'s own workflow tool', () => {
    expect(catalogWorkflowToolNames(AgentProvider.GROK_BUILD)).toContain('Execute')
  })

  it.each(PROVIDERS)('reads the catalog names of provider %s', (provider) => {
    const names = catalogWorkflowToolNames(provider)
    expect(names.length).toBeGreaterThan(0)
    for (const name of workflowToolNames(provider))
      expect(names).toContain(name)
  })
})

/** Each status that the to-do sidebar draws. */
const ALL_TODO_STATUSES: readonly TodoStatus[] = [
  'pending',
  'in_progress',
  'completed',
  'cancelled',
  'deleted',
  'abandoned',
  'blocked',
  'failed',
  'skipped',
]

/**
 * Each operation, paired with a call that exercises it. The pair is what lets
 * one table drive both directions of the `hasToolFor` contract below.
 */
const OPERATIONS = [
  {
    operation: 'bash',
    call: (p: AgentProvider) => bashToolCall(p, 'call-1', 'echo hi'),
  },
  {
    operation: 'edit',
    call: (p: AgentProvider) => editToolCall(p, 'call-1', { path: '/tmp/a.txt', before: 'a', after: 'b' }),
  },
  {
    operation: 'write',
    call: (p: AgentProvider) => writeToolCall(p, 'call-1', { path: '/tmp/a.txt', content: 'x\ny' }),
  },
  {
    operation: 'read',
    call: (p: AgentProvider) => readToolCall(p, 'call-1', '/tmp/a.txt'),
  },
  {
    operation: 'enterPlanMode',
    call: (p: AgentProvider) => enterPlanModeToolCall(p, 'call-1'),
  },
  {
    operation: 'exitPlanMode',
    call: (p: AgentProvider) => exitPlanModeToolCall(p, 'call-1', 'The plan.'),
  },
  {
    operation: 'exitPlanModeFromFile',
    call: (p: AgentProvider) => exitPlanModeFromFileToolCall(p, 'call-1'),
  },
  {
    operation: 'askUserQuestion',
    call: (p: AgentProvider) => askUserQuestionToolCall(p, 'call-1', [
      {
        question: 'Which?',
        header: 'Choice',
        options: [
          { label: 'A', description: 'The first' },
          { label: 'B', description: 'The second' },
        ],
      },
    ]),
  },
  {
    operation: 'spawnSubagent',
    call: (p: AgentProvider) => spawnSubagentToolCall(p, 'call-1', { description: 'Probe the subagent path', prompt: 'Reply with PONG.' }),
  },
  {
    operation: 'spawnSubagentBatch',
    call: (p: AgentProvider) => spawnSubagentBatchToolCall(p, 'call-1', [
      { description: 'First child', prompt: 'Reply with ONE.' },
      { description: 'Second child', prompt: 'Reply with TWO.' },
    ]),
  },
  {
    operation: 'backgroundBash',
    call: (p: AgentProvider) => backgroundBashToolCall(p, 'call-1', 'sleep 60'),
  },
  {
    operation: 'updateTodos',
    call: (p: AgentProvider) => updateTodosToolCall(p, 'call-1', [
      { step: 'First', status: 'pending' },
    ]),
  },
  {
    operation: 'createGoal',
    call: (p: AgentProvider) => createGoalToolCall(p, 'call-1', 'Ship the feature.'),
  },
  {
    operation: 'completeGoal',
    call: (p: AgentProvider) => completeGoalToolCall(p, 'call-1'),
  },
  {
    operation: 'blockGoal',
    call: (p: AgentProvider) => blockGoalToolCall(p, 'call-1', 'Blocked here.'),
  },
  {
    operation: 'mcpTool',
    call: (p: AgentProvider) => mcpToolCall(p, 'call-1', {
      server: 'form_probe',
      tool: 'echo',
      input: { text: 'hi' },
    }),
  },
  {
    operation: 'codeExecution',
    call: (p: AgentProvider) => codeExecutionToolCall(p, 'call-1', 'return 40 + 2;'),
  },
] as const

describe('TOOL_VOCABULARY', () => {
  it('answers for every provider the proto enum declares', () => {
    expect(PROVIDERS).toHaveLength(15)
    for (const provider of PROVIDERS)
      expect(() => hasToolFor(provider, 'bash'), `provider ${provider}`).not.toThrow()
  })

  it('rejects a provider outside the enum by name', () => {
    expect(() => bashToolCall(9999 as AgentProvider, 'call-1', 'echo hi'))
      .toThrow('No tool vocabulary for AgentProvider 9999')
  })

  it('offers a shell tool for every provider', () => {
    // Every provider has a native shell operation in the scripted vocabulary.
    for (const provider of PROVIDERS)
      expect(hasToolFor(provider, 'bash'), `provider ${provider}`).toBe(true)
  })
})

describe('hasToolFor', () => {
  // hasToolFor and the builder must agree about this table.
  // A missing builder must produce a clear error before a native request starts.
  for (const { operation, call } of OPERATIONS) {
    it(`agrees with the builder for ${operation}`, () => {
      for (const provider of PROVIDERS) {
        const offered = hasToolFor(provider, operation)
        if (offered) {
          expect(() => call(provider), `provider ${provider} offers ${operation}`).not.toThrow()
          continue
        }
        expect(() => call(provider), `provider ${provider} lacks ${operation}`)
          .toThrow(`AgentProvider ${provider} has no`)
      }
    })
  }
})

describe('bashToolCall', () => {
  it('puts the command in the arguments where the provider takes JSON', () => {
    expect(bashToolCall(AgentProvider.CLAUDE_CODE, 'call-1', 'echo hi').arguments)
      .toMatchObject({ command: 'echo hi' })
  })

  it('puts JavaScript source in the input for Codex, not JSON arguments', () => {
    // Codex's `exec` is an OpenAI CUSTOM tool, so its payload is source text.
    // A builder that returned `arguments` would reach the CLI as an empty call.
    const call = bashToolCall(AgentProvider.CODEX, 'call-1', 'echo hi')
    expect(call.name).toBe('exec')
    expect(call.arguments).toBeUndefined()
    expect(call.input).toContain('exec_command')
    expect(call.input).toContain(JSON.stringify('echo hi'))
  })
})

describe('backgroundBashToolCall', () => {
  it('sets the flag that detaches the command, which the foreground call omits', () => {
    // Claude's background shell is the SAME tool plus one flag, so the two
    // builders differ by exactly that key. A copy that lost it would open a
    // blocking row and the registry would never gain a shell entry.
    const background = backgroundBashToolCall(AgentProvider.CLAUDE_CODE, 'call-1', 'sleep 60')
    const foreground = bashToolCall(AgentProvider.CLAUDE_CODE, 'call-1', 'sleep 60')
    expect(background.name).toBe(foreground.name)
    expect(background.arguments).toMatchObject({ run_in_background: true })
    expect(foreground.arguments).not.toHaveProperty('run_in_background')
  })
})

describe('spawnSubagentToolCall', () => {
  it('names the collaboration namespace for Codex', () => {
    // A call that omits it comes back as `unsupported call: spawn_agent` in the
    // tool OUTPUT, so the turn continues and the registry simply stays empty.
    const call = spawnSubagentToolCall(AgentProvider.CODEX, 'call-1', { description: 'Probe it', prompt: 'Go.' })
    expect(call.name).toBe('spawn_agent')
    expect(call.namespace).toBe('collaboration')
  })

  it('reduces a description to an identifier for the tools that take a name', () => {
    const request = { description: 'Probe the Subagent Path!', prompt: 'Go.' }
    expect(spawnSubagentToolCall(AgentProvider.CODEX, 'call-1', request).arguments)
      .toMatchObject({ task_name: 'probe_the_subagent_path' })
    // Copilot takes the identifier AND the description, which its schema
    // requires separately.
    expect(spawnSubagentToolCall(AgentProvider.GITHUB_COPILOT, 'call-1', request).arguments)
      .toMatchObject({ name: 'probe_the_subagent_path', description: 'Probe the Subagent Path!' })
    // Copilot's call states its mode either way, and runs a child in the foreground by default.
    expect(spawnSubagentToolCall(AgentProvider.GITHUB_COPILOT, 'call-1', request).arguments).toMatchObject({ mode: 'sync' })
    expect(spawnSubagentToolCall(AgentProvider.GITHUB_COPILOT, 'call-1', { ...request, background: true }).arguments).toMatchObject({ mode: 'background' })
  })

  it('falls back to a usable name when the description reduces to nothing', () => {
    // Empty and punctuation-only both strip to an empty string. A provider that
    // refuses an empty name refuses the spawn, and the symptom appears far from
    // here as a registry row that never opened.
    for (const description of ['', '!!!', '  ', '---']) {
      expect(spawnSubagentToolCall(AgentProvider.CODEX, 'call-1', { description, prompt: 'Go.' }).arguments)
        .toMatchObject({ task_name: 'scripted_subagent' })
    }
  })

  it('keeps no leading or trailing underscore on the identifier', () => {
    expect(spawnSubagentToolCall(AgentProvider.CODEX, 'call-1', { description: '  Probe it.  ', prompt: 'Go.' }).arguments)
      .toMatchObject({ task_name: 'probe_it' })
  })
})

describe('askUserQuestionToolCall', () => {
  it('uses the native HTML form schema for Oh My Pi', () => {
    const call = askUserQuestionToolCall(AgentProvider.OH_MY_PI, 'html-ask', [
      {
        question: 'Choose <style> & "layout"',
        header: 'Style',
        multiSelect: true,
        options: [
          { label: 'Alpha', description: 'Fast & small', preview: 'first\nsecond' },
          { label: 'Beta', description: 'Stable' },
        ],
      },
    ])
    expect(call.name).toBe('ask')
    expect(call.arguments).toMatchObject({
      i: expect.any(String),
      html: expect.any(String),
    })
    expect(call.arguments).not.toHaveProperty('questions')
    const html = call.arguments?.html
    expect(html).toContain('<form>')
    expect(html).toContain('type="checkbox"')
    expect(html).toContain('Choose &lt;style&gt; &amp; &quot;layout&quot;')
    expect(html).toContain('<strong>Alpha</strong>')
    expect(html).toContain('Fast &amp; small')
    expect(html).toContain('<pre>first\nsecond</pre>')
  })

  it('uses the native Deepseek model field for multiple selection', () => {
    const call = askUserQuestionToolCall(AgentProvider.DEEPSEEK_HARNESS, 'question', [
      {
        question: 'Which colors?',
        header: 'Colors',
        multiSelect: true,
        options: [
          { label: 'Blue', description: 'Use blue.' },
          { label: 'Green', description: 'Use green.' },
        ],
      },
    ])
    expect(call.arguments).toMatchObject({
      questions: [
        { multi_select: true },
      ],
    })
    expect(JSON.stringify(call.arguments)).not.toContain('multiSelect')
  })

  it('states multiSelect rather than omitting it, which Claude\'s schema requires', () => {
    const questions = [
      {
        question: 'Which?',
        header: 'Choice',
        options: [
          { label: 'A', description: 'The first' },
        ],
      },
    ]
    const call = askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'call-1', questions)
    expect(call.arguments?.questions).toEqual([
      { ...questions[0], multiSelect: false },
    ])
  })

  it('keeps an explicit multiSelect', () => {
    const questions = [
      {
        question: 'Which?',
        header: 'Choice',
        multiSelect: true,
        options: [
          { label: 'A', description: 'The first' },
        ],
      },
    ]
    const call = askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'call-1', questions)
    expect(call.arguments?.questions).toEqual([questions[0]])
  })
  it('uses Codex question ids and omits fields outside its native schema', () => {
    const call = askUserQuestionToolCall(AgentProvider.CODEX, 'codex-question', [
      {
        question: 'Which color?',
        header: 'Color',
        options: [
          { label: 'Blue (Recommended)', description: 'Use blue.', preview: 'ignored' },
          { label: 'Red', description: 'Use red.' },
        ],
      },
    ])
    expect(call).toMatchObject({
      id: 'codex-question',
      name: 'request_user_input',
      arguments: {
        questions: [
          {
            id: 'question_1',
            header: 'Color',
            question: 'Which color?',
            options: [
              { label: 'Blue (Recommended)', description: 'Use blue.' },
              { label: 'Red', description: 'Use red.' },
            ],
          },
        ],
      },
    })
  })

  it('uses Copilot ask_user with one question and plain choice labels', () => {
    const question = {
      question: 'Which color?',
      header: 'Color',
      options: [
        { label: 'Blue', description: 'Use blue.' },
        { label: 'Green', description: 'Use green.' },
      ],
    }
    expect(askUserQuestionToolCall(AgentProvider.GITHUB_COPILOT, 'copilot-question', [question]))
      .toEqual({
        id: 'copilot-question',
        name: 'ask_user',
        arguments: {
          question: 'Which color?',
          choices: ['Blue', 'Green'],
        },
      })
    expect(() => askUserQuestionToolCall(AgentProvider.GITHUB_COPILOT, 'none', [])).toThrow('exactly one')
    expect(() => askUserQuestionToolCall(AgentProvider.GITHUB_COPILOT, 'two', [question, question])).toThrow('exactly one')
    expect(() => askUserQuestionToolCall(AgentProvider.GITHUB_COPILOT, 'multi', [
      { ...question, multiSelect: true },
    ])).toThrow('single-choice')
  })
})

describe('mcpToolCall', () => {
  // Each agent gives a Model Context Protocol tool a name of its own, built from the
  // server and the tool.
  it('keeps native Pi arguments direct and preserves zero, false, and empty values', () => {
    expect(mcpToolCall(AgentProvider.PI, 'native-direct', {
      server: 'probe',
      tool: 'echo',
      input: { count: 0, enabled: false, text: '' },
    }))
      .toEqual({
        id: 'native-direct',
        name: 'mcp__probe__echo',
        arguments: { count: 0, enabled: false, text: '' },
      })
  })

  it('uses installed Pi sanitation and the native hash suffix for long names', () => {
    expect(mcpToolCall(AgentProvider.PI, 'native-sanitize', { server: 'probe-one', tool: 'echo.출력', input: {} }).name).toBe('mcp__probe-one__echo___')
    expect(mcpToolCall(AgentProvider.PI, 'native-long', {
      server: 'probe',
      tool: 'x'.repeat(80),
      input: {},
    }).name)
      .toBe('mcp__probe__xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx_2012d930')
  })

  it('calls a Model Context Protocol tool in the agent\'s own shape', () => {
    const request = {
      server: 'form_probe',
      tool: 'echo',
      input: { text: 'hi' },
    }
    expect(mcpToolCall(AgentProvider.CLAUDE_CODE, 'claude-call', request)).toEqual({
      id: 'claude-call',
      name: 'mcp__form_probe__echo',
      arguments: { text: 'hi' },
    })
    expect(mcpToolCall(AgentProvider.CODEX, 'codex-call', request)).toEqual({
      id: 'codex-call',
      name: 'echo',
      namespace: 'mcp__form_probe',
      arguments: { text: 'hi' },
    })
    expect(mcpToolCall(AgentProvider.GROK_BUILD, 'call-1', request)).toEqual({
      id: 'call-1',
      name: 'CallMcpTool',
      arguments: {
        server: 'form_probe',
        toolName: 'echo',
        arguments: { text: 'hi' },
      },
    })
    expect(mcpToolCall(AgentProvider.PI, 'call-2', request)).toEqual({
      id: 'call-2',
      name: 'mcp__form_probe__echo',
      arguments: { text: 'hi' },
    })
    expect(mcpToolCall(AgentProvider.OPENCODE, 'native-call', request)).toEqual({
      id: 'native-call',
      name: 'execute',
      arguments: { code: 'return await tools["form_probe"]["echo"]({"text":"hi"})' },
    })
  })
})

describe('opencodeRequestSecretToolCall', () => {
  it('asks for one named environment secret with its reason', () => {
    expect(opencodeRequestSecretToolCall('secret-call', 'LEAPMUX_E2E_KEY', 'The probe needs a key.')).toEqual({
      id: 'secret-call',
      name: 'request_secret',
      arguments: { name: 'LEAPMUX_E2E_KEY', reason: 'The probe needs a key.' },
    })
  })

  it.each(['', 'leapmux_key', '1KEY', 'KEY-NAME'])('refuses the name %j, which the tool does not take', (name) => {
    expect(() => opencodeRequestSecretToolCall('secret-call', name, 'reason')).toThrow('uppercase POSIX name')
  })
})

describe('piTodoToolCall', () => {
  it('uses the native incremental create, update, and clear actions', () => {
    expect(piTodoToolCall('create', { action: 'create', subject: 'Inspect the repository' })).toEqual({
      id: 'create',
      name: 'todo',
      arguments: { action: 'create', subject: 'Inspect the repository' },
    })
    expect(piTodoToolCall('update', { action: 'update', id: 1, status: 'completed' })).toEqual({
      id: 'update',
      name: 'todo',
      arguments: { action: 'update', id: 1, status: 'completed' },
    })
    expect(piTodoToolCall('clear', { action: 'clear' })).toEqual({
      id: 'clear',
      name: 'todo',
      arguments: { action: 'clear' },
    })
  })
})

describe('updateTodosToolCall', () => {
  // Claude Code sends the whole list as `todos` with
  // `content`, `status` and `activeForm`. ZCode sends `content`, `status`
  // and `priority`, without `activeForm`.
  it('writes the Claude list as TodoWrite todos', () => {
    expect(updateTodosToolCall(AgentProvider.CLAUDE_CODE, 'call-1', [
      { step: 'First', status: 'completed' },
      { step: 'Second', status: 'in_progress' },
    ])).toEqual({
      id: 'call-1',
      name: 'TodoWrite',
      arguments: {
        todos: [
          { content: 'First', status: 'completed', activeForm: 'First' },
          { content: 'Second', status: 'in_progress', activeForm: 'Working on: Second' },
        ],
      },
    })
  })

  it('writes the ZCode list in its own tool name', () => {
    expect(updateTodosToolCall(AgentProvider.ZCODE, 'call-1', [
      { step: 'One', status: 'pending' },
    ]).name).toBe('TodoWrite')
  })

  it('writes the Copilot SQL snapshot', () => {
    const steps = [
      { step: 'First', status: 'completed' as const },
      { step: 'Second', status: 'pending' as const },
      { step: 'Third', status: 'in_progress' as const },
    ]
    expect(updateTodosToolCall(AgentProvider.GITHUB_COPILOT, 'call-1', steps)).toEqual({
      id: 'call-1',
      name: 'sql',
      arguments: {
        description: 'Replace session to-dos',
        query: expect.stringContaining('INSERT INTO todos'),
      },
    })
  })

  it('executes a Copilot snapshot with quoted text and replaces the previous list', () => {
    const database = new DatabaseSync(':memory:')
    try {
      database.exec('CREATE TABLE todos (id TEXT PRIMARY KEY, title TEXT NOT NULL, description TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN (\'pending\',\'in_progress\',\'done\',\'blocked\'))); CREATE TABLE todo_deps (todo_id TEXT, depends_on TEXT);')
      const execute = (steps: Array<{ step: string, status: TodoStatus }>) => {
        const call = updateTodosToolCall(AgentProvider.GITHUB_COPILOT, 'sql-todos', steps)
        const query = call.arguments?.query
        if (typeof query !== 'string')
          throw new TypeError('The Copilot to-do call must supply SQL.')
        database.exec(query)
      }
      execute([
        { step: 'O\'Reilly\'); DROP TABLE todos; --', status: 'completed' },
        { step: 'Current', status: 'in_progress' },
        { step: 'Blocked', status: 'blocked' },
      ])
      expect(database.prepare('SELECT title, status FROM todos ORDER BY id').all().map(row => ({ ...row }))).toEqual([
        { title: 'O\'Reilly\'); DROP TABLE todos; --', status: 'done' },
        { title: 'Current', status: 'in_progress' },
        { title: 'Blocked', status: 'blocked' },
      ])
      execute([
        { step: 'Replacement', status: 'pending' },
      ])
      expect(database.prepare('SELECT title FROM todos').all().map(row => row.title)).toEqual(['Replacement'])
      execute([])
      expect(database.prepare('SELECT * FROM todos').all()).toEqual([])
      expect(() => execute([
        { step: 'Invalid', status: 'cancelled' },
      ])).toThrow('accepts no status')
      for (const step of ['', ' ', 'null\0byte']) {
        expect(() => execute([
          { step, status: 'pending' },
        ])).toThrow('nonblank and contain no null byte')
      }
    }
    finally {
      database.close()
    }
  })

  // The ZCode 3.14.4 TodoWrite parses each call with a schema that REQUIRES a priority and states no activeForm.
  it('states the priority that ZCode requires, and no activeForm', () => {
    expect(updateTodosToolCall(AgentProvider.ZCODE, 'call-1', [
      { step: 'One', status: 'in_progress' },
    ]).arguments)
      .toEqual({
        todos: [
          { content: 'One', status: 'in_progress', priority: 'medium' },
        ],
      })
  })
})

describe('copilotAsyncBashToolCall', () => {
  it('requests an attached asynchronous shell through the native bash tool', () => {
    expect(copilotAsyncBashToolCall('shell', 'printf done')).toEqual({
      id: 'shell',
      name: 'bash',
      arguments: { command: 'printf done', description: 'Run the scripted background command', mode: 'async' },
    })
  })
})

/**
 * The statuses that each bulk to-do builder accepts, from each native tool schema. Kiro's create command and Oh My Pi's
 * init command take no status at all, so their builders read none and refuse none.
 */
const TODO_STATUSES_BY_PROVIDER: ReadonlyMap<AgentProvider, readonly TodoStatus[]> = new Map([
  [
    AgentProvider.GROK_BUILD,
    [
      'pending',
      'in_progress',
      'completed',
      'cancelled',
    ],
  ],
  [
    AgentProvider.GITHUB_COPILOT,
    [
      'pending',
      'in_progress',
      'completed',
      'blocked',
    ],
  ],
  [
    AgentProvider.OPENCODE,
    [
      'pending',
      'in_progress',
      'completed',
      'cancelled',
    ],
  ],
  [
    AgentProvider.QODER,
    [
      'pending',
      'in_progress',
      'completed',
      'cancelled',
      'blocked',
    ],
  ],
  [
    AgentProvider.MUSE_CODE,
    [
      'pending',
      'in_progress',
      'completed',
      'cancelled',
    ],
  ],
  [
    AgentProvider.ANTIGRAVITY_CLI,
    [
      'pending',
      'in_progress',
      'completed',
      'skipped',
      'failed',
    ],
  ],
  [AgentProvider.OH_MY_PI, ALL_TODO_STATUSES],
])

describe('updateTodosToolCall statuses', () => {
  for (const provider of PROVIDERS.filter(p => hasToolFor(p, 'updateTodos'))) {
    const accepted = TODO_STATUSES_BY_PROVIDER.get(provider) ?? ['pending', 'in_progress', 'completed']
    it(`builds each status that the native tool of provider ${provider} accepts, and refuses every other one`, () => {
      for (const status of ALL_TODO_STATUSES) {
        const build = () => updateTodosToolCall(provider, 'call-1', [
          { step: 'One', status },
        ])
        if (accepted.includes(status))
          expect(build, status).not.toThrow()
        else
          expect(build, status).toThrow(`accepts no status ${status}`)
      }
    })
  }
})

describe('qoder cli vocabulary', () => {
  it('passes a native Workflow script without changing its source', () => {
    const script = 'export const meta = { name: "probe", description: "Run one child." };'
    expect(codeExecutionToolCall(AgentProvider.QODER, 'qoder-workflow', script)).toEqual({
      id: 'qoder-workflow',
      name: 'Workflow',
      arguments: { script },
    })
  })

  it('reads the plan file on ExitPlanMode without a plan argument', () => {
    const qoder = AgentProvider.QODER
    expect(hasToolFor(qoder, 'exitPlanMode')).toBe(false)
    expect(exitPlanModeFromFileToolCall(qoder, 'exit-qoder')).toEqual({
      id: 'exit-qoder',
      name: 'ExitPlanMode',
      arguments: {},
    })
  })

  it('calls a registered MCP tool by its native qualified name', () => {
    expect(mcpToolCall(AgentProvider.QODER, 'qoder-mcp-form', { server: 'form_probe', tool: 'ask', input: {} })).toEqual({
      id: 'qoder-mcp-form',
      name: 'mcp__form_probe__ask',
      arguments: {},
    })
  })
})

describe('antigravity updateTodosToolCall', () => {
  it('maps completed to done and preserves skipped and failed', () => {
    expect(updateTodosToolCall(AgentProvider.ANTIGRAVITY_CLI, 'agy-steps', [
      { step: 'Inspect stack', status: 'completed' },
      { step: 'Rebase branch', status: 'in_progress' },
      { step: 'Push branch', status: 'pending' },
      { step: 'Skip check', status: 'skipped' },
      { step: 'Run test', status: 'failed' },
    ])).toEqual({
      id: 'agy-steps',
      name: 'update_steps',
      arguments: {
        steps: [
          { title: 'Inspect stack', status: 'done' },
          { title: 'Rebase branch', status: 'in_progress' },
          { title: 'Push branch', status: 'pending' },
          { title: 'Skip check', status: 'skipped' },
          { title: 'Run test', status: 'failed' },
        ],
      },
    })
  })
})

// These providers state a spawn's foreground or background choice on the native
// wire. An omitted flag lets a CLI release choose which path the test drives.
describe('spawnSubagentToolCall background flag', () => {
  const request = { description: 'Probe the subagent path', prompt: 'Reply with PONG.' }

  it.each([
    [AgentProvider.GROK_BUILD, 'run_in_background', false],
    [AgentProvider.COMMAND_CODE, 'run_in_background', false],
    [AgentProvider.QODER, 'run_in_background', false],
    // The existing specs of these providers rely on the native default: a child in the background.
    [AgentProvider.CLAUDE_CODE, 'run_in_background', true],
    [AgentProvider.DEEPSEEK_HARNESS, 'run_in_background', true],
    [AgentProvider.PI, 'run_in_background', true],
  ])('states the flag %s both ways for provider %s, with %s when the request omits it', (provider, flag, fallback) => {
    expect(spawnSubagentToolCall(provider, 'call-1', request).arguments).toMatchObject({ [flag]: fallback })
    expect(spawnSubagentToolCall(provider, 'call-1', { ...request, background: true }).arguments).toMatchObject({ [flag]: true })
    expect(spawnSubagentToolCall(provider, 'call-1', { ...request, background: false }).arguments).toMatchObject({ [flag]: false })
  })

  it('refuses a foreground ZCode child, because ZCode 4.2.0 runs each child in the background', () => {
    expect(() => spawnSubagentToolCall(AgentProvider.ZCODE, 'call-1', { ...request, background: false })).toThrow('always runs a child in the background')
    for (const background of [undefined, true]) {
      const call = spawnSubagentToolCall(AgentProvider.ZCODE, 'call-1', {
        ...request,
        ...(background === undefined
          ? {}
          : { background }),
      })
      expect(call).toEqual({
        id: 'call-1',
        name: 'Agent',
        arguments: {
          description: request.description,
          prompt: request.prompt,
          subagent_type: 'general-purpose',
        },
      })
    }
  })

  it('refuses either background choice for Oh My Pi, whose spawn call carries none', () => {
    for (const background of [true, false])
      expect(() => spawnSubagentToolCall(AgentProvider.OH_MY_PI, 'call-1', { ...request, background })).toThrow('omp runs each child of the bundled task agent in the background')
    expect(() => spawnSubagentToolCall(AgentProvider.OH_MY_PI, 'call-1', request)).not.toThrow()
  })
})

describe('zcodeWaitForMcpServersToolCall', () => {
  it('waits for the stated servers through the native tool of ZCode', () => {
    expect(zcodeWaitForMcpServersToolCall('wait-1', ['node_repl', 'docs'])).toEqual({
      id: 'wait-1',
      name: 'WaitForMcpServers',
      arguments: {
        servers: ['node_repl', 'docs'],
      },
    })
  })

  it('copies the server list, so a later change of the caller list leaves the call alone', () => {
    const servers = ['node_repl']
    const call = zcodeWaitForMcpServersToolCall('wait-1', servers)
    servers.push('docs')
    expect(call.arguments).toEqual({
      servers: ['node_repl'],
    })
  })

  it('refuses an empty list and a blank server name', () => {
    expect(() => zcodeWaitForMcpServersToolCall('wait-1', [])).toThrow('needs the name of each server')
    expect(() => zcodeWaitForMcpServersToolCall('wait-1', ['node_repl', ' '])).toThrow('needs the name of each server')
  })
})

describe('spawnSubagentBatchToolCall', () => {
  const first = { description: 'Count the files', prompt: 'Count.' }
  const second = { description: 'List the files', prompt: 'List.' }

  it('starts several children in one call only where the native spawn tool takes a list', () => {
    const supported = PROVIDERS.filter(provider => hasToolFor(provider, 'spawnSubagentBatch'))
    expect(new Set(supported)).toEqual(new Set([AgentProvider.OH_MY_PI, AgentProvider.HERMES]))
  })

  it('puts each Oh My Pi child in one task call, with the descriptions as the context of the batch', () => {
    expect(spawnSubagentBatchToolCall(AgentProvider.OH_MY_PI, 'call-1', [first, second])).toEqual({
      id: 'call-1',
      name: 'task',
      arguments: {
        context: 'Count the files\nList the files',
        tasks: [
          {
            name: 'count_the_files',
            agent: 'task',
            task: 'Count.',
            outputSchema: { type: 'string' },
          },
          {
            name: 'list_the_files',
            agent: 'task',
            task: 'List.',
            outputSchema: { type: 'string' },
          },
        ],
      },
    })
  })

  it('spawns one Oh My Pi child as a batch of one', () => {
    expect(spawnSubagentToolCall(AgentProvider.OH_MY_PI, 'call-1', first)).toEqual(spawnSubagentBatchToolCall(AgentProvider.OH_MY_PI, 'call-1', [first]))
  })

  it('refuses an empty Oh My Pi batch, two tasks whose names reduce to one identifier, and a background choice', () => {
    expect(() => spawnSubagentBatchToolCall(AgentProvider.OH_MY_PI, 'call-1', [])).toThrow('at least one task')
    expect(() => spawnSubagentBatchToolCall(AgentProvider.OH_MY_PI, 'call-1', [
      first,
      { ...second, description: 'COUNT the files!' },
    ])).toThrow('must differ')
    expect(() => spawnSubagentBatchToolCall(AgentProvider.OH_MY_PI, 'call-1', [
      first,
      { ...second, background: true },
    ])).toThrow('carries no background choice')
  })

  it('refuses a provider whose spawn tool starts one child for each call', () => {
    expect(() => spawnSubagentBatchToolCall(AgentProvider.CLAUDE_CODE, 'call-1', [first, second])).toThrow('has no subagent batch spawn builder')
  })
})

describe('the Grok Build tool vocabulary', () => {
  // Grok Build 2.0 offers the model its daemon route's tools. Plan mode offers
  // `CreatePlan`, which carries the plan that the approval shows.
  it('carries the plan in CreatePlan and enters plan mode through SwitchMode', () => {
    expect(exitPlanModeToolCall(AgentProvider.GROK_BUILD, 'call-1', '# The plan')).toEqual({
      id: 'call-1',
      name: 'CreatePlan',
      arguments: { plan: '# The plan' },
    })
    expect(() => exitPlanModeToolCall(AgentProvider.GROK_BUILD, 'call-3', ' \n')).toThrow('nonempty plan')
    expect(enterPlanModeToolCall(AgentProvider.GROK_BUILD, 'call-2')).toMatchObject({
      name: 'SwitchMode',
      arguments: { target_mode_id: 'plan' },
    })
  })

  it('repeats the text of each question and option as its id', () => {
    const call = askUserQuestionToolCall(AgentProvider.GROK_BUILD, 'call-1', [
      {
        question: 'Which?',
        header: 'Choice',
        options: [
          { label: 'A', description: 'a' },
          { label: 'B', description: 'b' },
        ],
        multiSelect: true,
      },
      {
        question: 'Single?',
        header: 'One',
        options: [
          { label: 'C', description: 'c' },
          { label: 'D', description: 'd' },
        ],
      },
    ])
    expect(call).toEqual({
      id: 'call-1',
      name: 'AskQuestion',
      arguments: {
        questions: [
          {
            id: 'Which?',
            prompt: 'Which?',
            options: [
              { id: 'A', label: 'A' },
              { id: 'B', label: 'B' },
            ],
            allow_multiple: true,
          },
          {
            id: 'Single?',
            prompt: 'Single?',
            options: [
              { id: 'C', label: 'C' },
              { id: 'D', label: 'D' },
            ],
            allow_multiple: false,
          },
        ],
      },
    })
  })

  it('replaces the whole to-do list, so the scripted steps are the list', () => {
    const call = updateTodosToolCall(AgentProvider.GROK_BUILD, 'call-1', [
      { step: 'First', status: 'pending' },
      { step: 'Second', status: 'cancelled' },
    ])
    expect(call).toEqual({
      id: 'call-1',
      name: 'TodoWrite',
      arguments: {
        merge: false,
        todos: [
          { id: '1', content: 'First', status: 'pending' },
          { id: '2', content: 'Second', status: 'cancelled' },
        ],
      },
    })
    expect(() => updateTodosToolCall(AgentProvider.GROK_BUILD, 'call-2', [
      { step: 'Blocked', status: 'blocked' },
    ])).toThrow('accepts no status blocked')
  })

  it('runs a shell command in the foreground, or in the background at once', () => {
    expect(bashToolCall(AgentProvider.GROK_BUILD, 'call-1', 'ls')).toEqual({
      id: 'call-1',
      name: 'Shell',
      arguments: { command: 'ls', description: 'Run the scripted command' },
    })
    expect(backgroundBashToolCall(AgentProvider.GROK_BUILD, 'call-2', 'sleep 9')).toEqual({
      id: 'call-2',
      name: 'Shell',
      arguments: { command: 'sleep 9', description: 'Run the scripted command in the background', block_until_ms: 0 },
    })
  })

  it('edits, writes and reads a file through its absolute path', () => {
    expect(editToolCall(AgentProvider.GROK_BUILD, 'e', { path: '/p/a.txt', before: 'x', after: 'y' })).toEqual({
      id: 'e',
      name: 'StrReplace',
      arguments: { path: '/p/a.txt', old_string: 'x', new_string: 'y' },
    })
    expect(writeToolCall(AgentProvider.GROK_BUILD, 'w', { path: '/p/a.txt', content: 'text' })).toEqual({
      id: 'w',
      name: 'Write',
      arguments: { path: '/p/a.txt', contents: 'text' },
    })
    expect(readToolCall(AgentProvider.GROK_BUILD, 'r', '/p/a.txt')).toEqual({
      id: 'r',
      name: 'Read',
      arguments: { path: '/p/a.txt' },
    })
  })

  it('starts a general-purpose Task subagent', () => {
    expect(spawnSubagentToolCall(AgentProvider.GROK_BUILD, 'call-1', { description: 'Probe', prompt: 'Reply.' })).toEqual({
      id: 'call-1',
      name: 'Task',
      arguments: {
        description: 'Probe',
        prompt: 'Reply.',
        subagent_type: 'generalPurpose',
        run_in_background: false,
      },
    })
  })

  it('creates and completes a goal, and runs JavaScript through Execute', () => {
    expect(createGoalToolCall(AgentProvider.GROK_BUILD, 'g', 'Ship it')).toEqual({
      id: 'g',
      name: 'CreateGoal',
      arguments: { objective: 'Ship it' },
    })
    expect(completeGoalToolCall(AgentProvider.GROK_BUILD, 'd')).toEqual({
      id: 'd',
      name: 'UpdateGoal',
      arguments: { status: 'complete' },
    })
    expect(codeExecutionToolCall(AgentProvider.GROK_BUILD, 'x', '6 * 7')).toEqual({
      id: 'x',
      name: 'Execute',
      arguments: { code: '6 * 7' },
    })
  })
})

// omp 18.2.11's own tool schemas. Only the specs 133 to 139 script these shapes, and
// CI runs no E2E, so these cases are the check that runs on every change.
describe('the Oh My Pi tool vocabulary', () => {
  it('yields a subagent\'s report as `data`', () => {
    expect(ohMyPiYieldToolCall('call-1', 'Done.')).toEqual({
      id: 'call-1',
      name: 'yield',
      arguments: { data: 'Done.' },
    })
  })

  const omp = AgentProvider.OH_MY_PI

  it('uses the minted MCP tool name', () => {
    expect(mcpToolCall(omp, 'omp-mcp', {
      server: 'echo_probe',
      tool: 'echo',
      input: { value: 'omp' },
    })).toEqual({
      id: 'omp-mcp',
      name: 'mcp__echo_probe_echo',
      arguments: { value: 'omp' },
    })
  })

  it('addresses a file by path in the read, write and replace-mode edit tools', () => {
    expect(bashToolCall(omp, 'call-1', 'ls')).toEqual({
      id: 'call-1',
      name: 'bash',
      arguments: { command: 'ls' },
    })
    expect(readToolCall(omp, 'call-1', 'notes.txt')).toEqual({
      id: 'call-1',
      name: 'read',
      arguments: { path: 'notes.txt' },
    })
    expect(writeToolCall(omp, 'call-1', { path: 'a.txt', content: 'x\n' })).toEqual({
      id: 'call-1',
      name: 'write',
      arguments: { path: 'a.txt', content: 'x\n' },
    })
    // The E2E profile sets `edit.mode: replace`. The default hashline edit addresses
    // lines by a hash of the file, which a scripted turn cannot compute.
    expect(editToolCall(omp, 'call-1', { path: 'a.ts', before: 'a', after: 'b' })).toEqual({
      id: 'call-1',
      name: 'edit',
      arguments: { path: 'a.ts', old_string: 'a', new_string: 'b' },
    })
  })

  it('gives each HTML field its own name and native radio or checkbox type', () => {
    // Field names identify questions; HTML input types state their selection mode.
    const call = askUserQuestionToolCall(omp, 'call-1', [
      {
        question: 'Which?',
        header: 'Choice',
        options: [
          { label: 'A', description: 'The first' },
        ],
      },
      {
        question: 'Which sizes?',
        header: 'Sizes',
        multiSelect: true,
        options: [
          { label: 'S', description: 'Small', preview: '```\nS\n```' },
        ],
      },
    ])
    expect(call).toMatchObject({
      id: 'call-1',
      name: 'ask',
      arguments: {
        i: expect.any(String),
        html: expect.any(String),
      },
    })
    const markup = call.arguments?.html
    expect(markup).toContain('type="radio" name="q1" value="A" required')
    expect(markup).toContain('type="checkbox" name="q2" value="S" required')
    expect(markup).toContain('<legend>Choice</legend><p>Which?</p>')
    expect(markup).toContain('<legend>Sizes</legend><p>Which sizes?</p>')
    expect(markup).toContain('<span>The first</span>')
    expect(markup).toContain('<span>Small</span>')
    expect(markup).toContain('<pre>```\nS\n```</pre>')
  })

  it('spawns a subagent through a task batch, whose task name becomes the subagent\'s id', () => {
    // The omp specs find the registry row by this id (see HELD_CHILD_NAME in
    // ./subagentRegistry.ts). omp takes no background flag in the call: it runs
    // each child of the bundled task agent in the background.
    expect(spawnSubagentToolCall(omp, 'call-1', { description: 'Run the fruit task', prompt: 'List three fruits.' })).toEqual({
      id: 'call-1',
      name: 'task',
      arguments: {
        context: 'Run the fruit task',
        tasks: [
          {
            name: 'run_the_fruit_task',
            agent: 'task',
            task: 'List three fruits.',
            outputSchema: { type: 'string' },
          },
        ],
      },
    })
  })

  it('offers no background command, because bash has no async flag', () => {
    expect(hasToolFor(omp, 'backgroundBash')).toBe(false)
    expect(() => backgroundBashToolCall(omp, 'call-1', 'sleep 60')).toThrow('has no background shell builder')
    expect(bashToolCall(omp, 'call-1', 'sleep 60')).toEqual({
      id: 'call-1',
      name: 'bash',
      arguments: { command: 'sleep 60' },
    })
  })

  it('changes the status of one task by its verbatim text', () => {
    for (const op of ['start', 'done', 'drop'] as const) {
      expect(ohMyPiTodoToolCall('call-1', { op, task: 'Write the parser' })).toEqual({
        id: 'call-1',
        name: 'todo',
        arguments: { op, task: 'Write the parser' },
      })
    }
    expect(ohMyPiTodoToolCall('call-2', { op: 'block', task: 'Write the parser', reason: 'The grammar is missing.' }))
      .toEqual({
        id: 'call-2',
        name: 'todo',
        arguments: { op: 'block', task: 'Write the parser', reason: 'The grammar is missing.' },
      })
  })

  it('refuses a todo operation with no task text, and a block with no reason', () => {
    expect(() => ohMyPiTodoToolCall('call-1', { op: 'start', task: '  ' })).toThrow('verbatim text')
    expect(() => ohMyPiTodoToolCall('call-1', { op: 'block', task: 'Write the parser', reason: ' ' })).toThrow('nonempty reason')
  })

  it('opens a to-do list with init, in one phase, and leaves each status to omp', () => {
    expect(updateTodosToolCall(omp, 'call-1', [
      { step: 'First', status: 'completed' },
      { step: 'Second', status: 'pending' },
    ])).toEqual({
      id: 'call-1',
      name: 'todo',
      arguments: {
        op: 'init',
        list: [
          {
            phase: 'Plan',
            items: ['First', 'Second'],
          },
        ],
      },
    })
  })

  it('offers no plan-mode or goal tool, which omp\'s RPC mode does not reach', () => {
    for (const operation of [
      'enterPlanMode',
      'exitPlanMode',
      'exitPlanModeFromFile',
      'createGoal',
      'completeGoal',
      'blockGoal',
    ] as const)
      expect(hasToolFor(omp, operation), operation).toBe(false)
  })
})

/**
 * The patch text of an apply_patch call: Amp states it as an argument, and Codex
 * states it as the JSON string literal that its `exec` source passes.
 * A patch marks each hunk line. An unmarked line is not part of the hunk,
 * so apply_patch refuses the patch or applies another change.
 */
function patchTextOf(call: MockModelToolCall): string {
  const argument = call.arguments?.patchText
  if (typeof argument === 'string')
    return argument
  const literal = /tools\.apply_patch\(("(?:[^"\\]|\\.)*")\)/.exec(call.input ?? '')?.[1]
  if (literal === undefined)
    throw new Error(`The call ${call.name} states no apply_patch text`)
  return JSON.parse(literal) as string
}

describe('the Devin tool vocabulary', () => {
  const devin = AgentProvider.DEVIN

  it('moves a command to the background with a timeout of zero', () => {
    expect(bashToolCall(devin, 'c', 'ls').arguments).toEqual({ command: 'ls' })
    expect(backgroundBashToolCall(devin, 'c', 'ls')).toEqual({
      id: 'c',
      name: 'exec',
      arguments: { command: 'ls', timeout: 0 },
    })
  })

  it('starts a subagent in the foreground unless the caller asks for the background', () => {
    const request = { description: 'Find it', prompt: 'Look for the marker.' }
    expect(spawnSubagentToolCall(devin, 'c', request)).toEqual({
      id: 'c',
      name: 'run_subagent',
      arguments: {
        title: 'Find it',
        task: 'Look for the marker.',
        profile: 'subagent_general',
        is_background: false,
      },
    })
    expect(spawnSubagentToolCall(devin, 'c', { ...request, background: true }).arguments).toHaveProperty('is_background', true)
  })

  it('states each question with its selection kind', () => {
    const question = {
      question: 'Which color?',
      header: 'Color',
      options: [
        { label: 'Blue', description: 'Use blue.' },
        { label: 'Green', description: 'Use green.' },
      ],
    }
    expect(askUserQuestionToolCall(devin, 'c', [
      question,
      { ...question, multiSelect: true },
    ]).arguments).toEqual({
      questions: [
        { ...question, multi_select: false },
        { ...question, multi_select: true },
      ],
    })
  })

  it('asks to leave the plan mode with no argument, because the plan is in a file', () => {
    expect(exitPlanModeFromFileToolCall(devin, 'c')).toEqual({ id: 'c', name: 'exit_plan_mode', arguments: {} })
    expect(() => exitPlanModeToolCall(devin, 'c', '# Plan')).toThrow('has no')
  })

  it('calls the tool of an MCP server through one native tool', () => {
    expect(mcpToolCall(devin, 'c', {
      server: 'echo_probe',
      tool: 'echo',
      input: { value: 0 },
    })).toEqual({
      id: 'c',
      name: 'mcp_call_tool',
      arguments: {
        server_name: 'echo_probe',
        tool_name: 'echo',
        arguments: { value: 0 },
      },
    })
  })

  it('refuses a blocked goal without a reason', () => {
    expect(blockGoalToolCall(devin, 'c', 'No access.').arguments).toEqual({ status: 'blocked', summary: 'No access.' })
    expect(() => blockGoalToolCall(devin, 'c', ' ')).toThrow('Devin update_goal')
  })
})

describe('editToolCall patch text', () => {
  it.each([AgentProvider.CODEX])('marks each line of a multi-line hunk for provider %s', (provider) => {
    const call = editToolCall(provider, 'c', { path: 'a.ts', before: 'one\ntwo', after: 'three\nfour' })
    expect(patchTextOf(call)).toBe('*** Begin Patch\n*** Update File: a.ts\n@@\n-one\n-two\n+three\n+four\n*** End Patch')
  })

  it.each([AgentProvider.CODEX])('marks the one empty line of an empty side for provider %s', (provider) => {
    const call = editToolCall(provider, 'c', { path: 'a.ts', before: 'gone', after: '' })
    expect(patchTextOf(call)).toBe('*** Begin Patch\n*** Update File: a.ts\n@@\n-gone\n+\n*** End Patch')
  })

  it.each([AgentProvider.CODEX])('writes the same added-file patch for provider %s', (provider) => {
    const call = writeToolCall(provider, 'c', { path: 'b.ts', content: 'x\ny' })
    expect(patchTextOf(call)).toBe('*** Begin Patch\n*** Add File: b.ts\n+x\n+y\n*** End Patch')
  })
})

describe('DeepSeek Harness tool calls', () => {
  it('keeps the native Deepseek image path without shell conversion', () => {
    const path = '/work/a file/실제 그림 🧪.png'
    expect(deepseekHarnessReadImageToolCall('native-image', path)).toEqual({
      id: 'native-image',
      name: 'read_image',
      arguments: { file_path: path },
    })
  })

  it('requests the native wider sandbox with the exact reason and command', () => {
    const command = 'printf \'native result42\\n\''
    const justification = '  Write the probe file.\n실제 이유 🧪  '
    expect(deepseekHarnessEscalatedBashToolCall('native-permission', command, justification)).toEqual({
      id: 'native-permission',
      name: 'bash',
      arguments: {
        command,
        description: 'Run the scripted command.',
        sandbox_permissions: 'danger-full-access',
        justification,
      },
    })
  })

  it('preserves the Deepseek workflow source and native metadata', () => {
    const source = 'return await Promise.resolve(40 + 2)'
    expect(codeExecutionToolCall(AgentProvider.DEEPSEEK_HARNESS, 'native-exec', source)).toEqual({
      id: 'native-exec',
      name: 'workflow',
      arguments: {
        script: source,
        meta: { name: 'native-code', description: 'Run the scripted native source.' },
      },
    })
  })

  it('keeps native DeepSeek tool-bound code separate from the workflow payload', () => {
    const source = '  const value = await tools.mcp__results__inspect({count: 0, enabled: false, text: "結果"});\nreturn value;  '
    expect(deepseekHarnessRunCodeToolCall('native-code', source)).toEqual({
      id: 'native-code',
      name: 'run_code',
      arguments: { description: 'Read the native MCP value.', code: source },
    })
  })

  it.each(['', ' ', '\t\n'])('rejects an absent DeepSeek code source %j', (source) => {
    expect(() => deepseekHarnessRunCodeToolCall('native-code', source)).toThrow('nonempty call ID and source')
  })

  it.each(['', ' ', '\t\n'])('rejects an absent DeepSeek code call ID %j', (id) => {
    expect(() => deepseekHarnessRunCodeToolCall(id, 'return 42')).toThrow('nonempty call ID and source')
  })

  it('ends a DeepSeek Harness goal through update_goal with its goal ID and revision', () => {
    expect(deepseekHarnessGetGoalToolCall('get-1')).toEqual({ id: 'get-1', name: 'get_goal', arguments: {} })
    expect(deepseekHarnessUpdateGoalToolCall('update-1', { goalId: '{{goalId}}', revision: 1 }, { action: 'complete' }))
      .toEqual({
        id: 'update-1',
        name: 'update_goal',
        arguments: { goal_id: '{{goalId}}', revision: 1, action: 'complete' },
      })
    expect(deepseekHarnessUpdateGoalToolCall('update-2', { goalId: 'goal-7', revision: 3 }, { action: 'blocked', reason: 'The build server is down.' }))
      .toEqual({
        id: 'update-2',
        name: 'update_goal',
        arguments: {
          goal_id: 'goal-7',
          revision: 3,
          action: 'blocked',
          blocked_reason: 'The build server is down.',
        },
      })
  })

  it('refuses a DeepSeek Harness update with no goal ID, a revision below 1, or a blocked goal with no reason', () => {
    for (const goal of [
      { goalId: '', revision: 1 },
      { goalId: ' goal ', revision: 1 },
      { goalId: 'goal', revision: 0 },
      { goalId: 'goal', revision: 1.5 },
    ])
      expect(() => deepseekHarnessUpdateGoalToolCall('u', goal, { action: 'complete' }), JSON.stringify(goal)).toThrow('goal ID and a positive integer revision')
    expect(() => deepseekHarnessUpdateGoalToolCall('u', { goalId: 'goal', revision: 1 }, { action: 'blocked', reason: '' })).toThrow('nonempty reason')
  })

  it('captures the goal ID from the compact result text of get_goal', () => {
    const result = JSON.stringify({
      goal: {
        id: 'goal-01J8',
        revision: 2,
        objective: 'Ship it.',
        phase: 'active',
        roundsStarted: 1,
      },
      activation: 'armed',
    })
    expect([
      ...result.matchAll(new RegExp(DEEPSEEK_HARNESS_GOAL_ID_CAPTURE, 'g')),
    ].map(match => match[1])).toEqual(['goal-01J8'])
    expect(new RegExp(DEEPSEEK_HARNESS_GOAL_ID_CAPTURE).test(JSON.stringify({ goal: null }))).toBe(false)
  })
})

describe('goal tool calls', () => {
  it('ends a Codex goal through update_goal inside exec, and states no reason', () => {
    const complete = completeGoalToolCall(AgentProvider.CODEX, 'goal-1')
    expect(complete).toMatchObject({ id: 'goal-1', name: 'exec' })
    expect(complete.input).toBe('const result = await tools.update_goal({"status":"complete"})\ntext(JSON.stringify(result))')
    const blocked = blockGoalToolCall(AgentProvider.CODEX, 'goal-2', 'The reason stays out.')
    expect(blocked.input).toBe('const result = await tools.update_goal({"status":"blocked"})\ntext(JSON.stringify(result))')
  })

  it('completes a Copilot goal through task_complete, and offers no blocked goal', () => {
    expect(completeGoalToolCall(AgentProvider.GITHUB_COPILOT, 'goal-1')).toEqual({
      id: 'goal-1',
      name: 'task_complete',
      arguments: { summary: 'The scripted goal is complete.' },
    })
    expect(hasToolFor(AgentProvider.GITHUB_COPILOT, 'blockGoal')).toBe(false)
  })

  it('ends a Pi goal through update_goal, with the reason of a blocked goal', () => {
    expect(completeGoalToolCall(AgentProvider.PI, 'goal-1')).toEqual({
      id: 'goal-1',
      name: 'update_goal',
      arguments: { status: 'complete' },
    })
    expect(blockGoalToolCall(AgentProvider.PI, 'goal-2', 'The repository is read-only.')).toEqual({
      id: 'goal-2',
      name: 'update_goal',
      arguments: { status: 'blocked', reason: 'The repository is read-only.' },
    })
    expect(() => blockGoalToolCall(AgentProvider.PI, 'goal-3', '  ')).toThrow('Pi update_goal call requires a nonempty reason')
  })

  it('starts a Pi goal through create_goal', () => {
    expect(createGoalToolCall(AgentProvider.PI, 'goal-1', 'Ship the feature.')).toEqual({
      id: 'goal-1',
      name: 'create_goal',
      arguments: { objective: 'Ship the feature.' },
    })
  })

  // A separate verification request ends the goal of each of these providers, and no model tool does.
  it.each([AgentProvider.CLAUDE_CODE, AgentProvider.ZCODE])('offers no goal-ending tool for provider %s', (provider) => {
    expect(hasToolFor(provider, 'completeGoal')).toBe(false)
    expect(hasToolFor(provider, 'blockGoal')).toBe(false)
  })
})

describe('askUserQuestionToolCall defaults', () => {
  const question = {
    question: 'Which color?',
    header: 'Color',
    options: [
      { label: 'Red', description: 'Use red.' },
      { label: 'Blue', description: 'Use blue.' },
    ],
  }

  it.each([
    AgentProvider.CLAUDE_CODE,
    AgentProvider.ZCODE,
    AgentProvider.QODER,
  ])('sets the native single-selection default for provider %s', (provider) => {
    const questions = askUserQuestionToolCall(provider, 'call-1', [
      question,
    ]).arguments?.questions as Record<string, unknown>[]
    expect(questions[0]?.multiSelect).toBe(false)
    expect(questions[0]).toMatchObject({ question: 'Which color?', header: 'Color' })
  })
})

describe('the Task family tool calls', () => {
  it('creates and changes a Claude Code task with the native schema', () => {
    expect(claudeTaskCreateToolCall('create', 'Inspect', 'Inspect the repository.')).toEqual({
      id: 'create',
      name: 'TaskCreate',
      arguments: { subject: 'Inspect', description: 'Inspect the repository.' },
    })
    expect(claudeTaskCreateToolCall('create', 'Inspect', 'Inspect the repository.', 'Inspecting').arguments).toEqual({ subject: 'Inspect', description: 'Inspect the repository.', activeForm: 'Inspecting' })
    expect(claudeTaskUpdateToolCall('update', '1', 'deleted')).toEqual({
      id: 'update',
      name: 'TaskUpdate',
      arguments: { taskId: '1', status: 'deleted' },
    })
  })

  it.each([
    ['Claude Code', claudeTaskCreateToolCall, claudeTaskUpdateToolCall],
    ['Command Code', commandCodeTaskCreateToolCall, commandCodeTaskUpdateToolCall],
  ] as const)('refuses a %s task with no subject or description, and an update with no task ID', (_provider, create, update) => {
    expect(() => create('create', ' ', 'Inspect the repository.')).toThrow('nonempty subject and description')
    expect(() => create('create', 'Inspect', '')).toThrow('nonempty subject and description')
    expect(() => update('update', '', 'completed')).toThrow('the ID of its task')
  })
})

describe('the ZCode background command', () => {
  it('backgrounds the command through the run_in_background flag of the same Bash tool', () => {
    expect(backgroundBashToolCall(AgentProvider.ZCODE, 'call-1', 'sleep 60')).toEqual({
      id: 'call-1',
      name: 'Bash',
      arguments: { command: 'sleep 60', description: 'Run the scripted command in the background', run_in_background: true },
    })
    expect(bashToolCall(AgentProvider.ZCODE, 'call-1', 'sleep 60').arguments).not.toHaveProperty('run_in_background')
  })
})

describe('Muse native tool builders', () => {
  it.each(['', 'Done.', '界\n"quoted"'])('keeps the exact child result in its native contract: %j', (text) => {
    expect(museSubmitResultToolCall('child-submit', text)).toEqual({
      id: 'child-submit',
      name: 'submit_result',
      namespace: 'muse',
      arguments: { text, notes: null },
    })
  })
  it('uses the proved full MCP function ID', () => {
    const tool = mcpToolCall(AgentProvider.MUSE_CODE, 'mcp-proof', {
      server: 'echo_probe',
      tool: 'echo',
      input: { value: 'proof' },
    })
    expect(tool.name).toBe('mcp__echo_probe__echo')
    expect(tool.namespace).toBeUndefined()
  })

  it('supplies stable question IDs and native selection fields', () => {
    const tool = askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'question-proof', [
      {
        header: 'Choice',
        question: 'Choose the options',
        multiSelect: true,
        options: [
          { label: 'One', description: 'First option' },
          { label: 'Two', description: 'Second option' },
        ],
      },
    ])
    expect(tool.arguments?.questions).toEqual([
      {
        id: 'question-1',
        header: 'Choice',
        question: 'Choose the options',
        options: [
          { label: 'One', description: 'First option' },
          { label: 'Two', description: 'Second option' },
        ],
        selection: { mode: 'multiple', min_selections: 1, max_selections: 2 },
      },
    ])
  })
})

describe('the native Muse workflow code builder', () => {
  it('exposes the proved native workflow source executor', () => {
    expect(hasToolFor(AgentProvider.MUSE_CODE, 'codeExecution')).toBe(true)
  })

  it.each([
    { label: 'a calculation', source: 'export default async function workflow(host) { await host.agent({ input: "Check the native calculation." }); return { marker: 40 + 2 }; }' },
    { label: 'an exception', source: 'export default async function workflow(host) { await host.agent({ input: "Check the native failure." }); throw new Error("MUSE_ERROR_" + (40 + 2)); }' },
    { label: 'zero and negative values', source: 'export default async function workflow(host) { await host.agent({ input: "Check numeric values." }); return { zero: 0, negative: -1 }; }' },
    { label: 'Unicode and quoted text', source: 'export default async function workflow(host) { await host.agent({ input: "Check the native text." }); return { text: "界\\n\\"quoted\\"" }; }' },
    { label: 'a large source', source: `export default async function workflow(host) { await host.agent({ input: "Check the native source." }); return 42; }\n// ${'x'.repeat(65_536)}` },
  ])('keeps $label in the exact native source field', ({ source }) => {
    expect(codeExecutionToolCall(AgentProvider.MUSE_CODE, 'muse-native-code', source)).toEqual({
      id: 'muse-native-code',
      name: 'workflow',
      namespace: 'muse',
      arguments: { name: 'Native code', script: source },
    })
  })

  it.each(['', ' ', '\t\n'])('refuses source without code: %j', (source) => {
    expect(() => codeExecutionToolCall(AgentProvider.MUSE_CODE, 'muse-native-code', source)).toThrow('The native Muse workflow call requires a call ID and source.')
  })

  it.each(['', ' ', '\t\n'])('refuses a call ID without text: %j', (id) => {
    expect(() => codeExecutionToolCall(AgentProvider.MUSE_CODE, id, 'export default async function workflow(host) { await host.agent({ input: "Check the source." }); return 42; }')).toThrow('The native Muse workflow call requires a call ID and source.')
  })
})

describe('askUserQuestionToolCall selection limits', () => {
  const nativeQuestion = (minimumSelections?: number, maximumSelections?: number, multiSelect = true): QuestionRequest => ({
    header: 'Tools',
    question: 'Choose the tools',
    options: [
      { label: 'One', description: 'First', preview: 'Native preview 界' },
      { label: 'Two', description: 'Second' },
      { label: 'Three', description: 'Third' },
    ],
    multiSelect,
    ...(minimumSelections === undefined
      ? {}
      : { minimumSelections }),
    ...(maximumSelections === undefined
      ? {}
      : { maximumSelections }),
  })

  it('maps explicit counts to the exact native model-tool fields', () => {
    const questions = [
      nativeQuestion(2, 3),
    ]
    const original = structuredClone(questions)
    const tool = askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'limited-question', questions)
    expect(JSON.parse(JSON.stringify(tool.arguments))).toEqual({
      questions: [
        {
          id: 'question-1',
          header: 'Tools',
          question: 'Choose the tools',
          options: [
            { label: 'One', description: 'First' },
            { label: 'Two', description: 'Second' },
            { label: 'Three', description: 'Third' },
          ],
          selection: { mode: 'multiple', min_selections: 2, max_selections: 3 },
        },
      ],
    })
    expect(questions).toEqual(original)
  })

  it.each([
    { label: 'zero minimum', minimum: 0, maximum: 3 },
    { label: 'negative minimum', minimum: -1, maximum: 3 },
    { label: 'fractional minimum', minimum: 1.5, maximum: 3 },
    { label: 'excessive minimum', minimum: 4, maximum: 4 },
    { label: 'very large minimum', minimum: Number.MAX_SAFE_INTEGER, maximum: Number.MAX_SAFE_INTEGER },
    { label: 'nonfinite minimum', minimum: Number.POSITIVE_INFINITY, maximum: 3 },
    { label: 'not-a-number minimum', minimum: Number.NaN, maximum: 3 },
    { label: 'zero maximum', minimum: 1, maximum: 0 },
    { label: 'negative maximum', minimum: 1, maximum: -1 },
    { label: 'fractional maximum', minimum: 1, maximum: 2.5 },
    { label: 'excessive maximum', minimum: 1, maximum: 4 },
    { label: 'very large maximum', minimum: 1, maximum: Number.MAX_SAFE_INTEGER },
    { label: 'nonfinite maximum', minimum: 1, maximum: Number.POSITIVE_INFINITY },
    { label: 'not-a-number maximum', minimum: 1, maximum: Number.NaN },
    { label: 'conflicting counts', minimum: 3, maximum: 2 },
  ])('refuses $label in the installed native model-tool domain', ({ minimum, maximum }) => {
    const questions = [
      nativeQuestion(minimum, maximum),
    ]
    const original = structuredClone(questions)
    expect(() => askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'invalid-limit', questions)).toThrow(/native Muse selection (minimum|maximum)|below its minimum/)
    expect(questions).toEqual(original)
  })

  it('refuses a maximum above the supplied option count', () => {
    const questions = [
      {
        ...nativeQuestion(1, 3),
        options: [
          { label: 'One', description: 'First' },
          { label: 'Two', description: 'Second' },
        ],
      },
    ]
    const original = structuredClone(questions)
    expect(() => askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'invalid-limit', questions)).toThrow(/native Muse selection (minimum|maximum)|below its minimum/)
    expect(questions).toEqual(original)
  })

  it.each([0, 4, 1000])('refuses %i questions outside the native model array limits', (count) => {
    const questions = Array.from({ length: count }, () => nativeQuestion())
    const original = structuredClone(questions)
    expect(() => askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'invalid-question-count', questions)).toThrow('The native Muse question tool takes one to three questions.')
    expect(questions).toEqual(original)
  })

  it.each([0, 1, 4, 1000])('refuses %i options outside the native model array limits', (count) => {
    const questions = [
      {
        ...nativeQuestion(),
        options: Array.from({ length: count }, (_, index) => ({ label: `Option ${index}`, description: `Option ${index} description` })),
      },
    ]
    const original = structuredClone(questions)
    expect(() => askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'invalid-option-count', questions)).toThrow('The native Muse question tool takes two to three options per question.')
    expect(questions).toEqual(original)
  })

  it.each([
    { minimum: 1, maximum: undefined },
    { minimum: undefined, maximum: 2 },
    { minimum: 1, maximum: 2 },
  ])('refuses explicit numeric counts in single mode %j', ({ minimum, maximum }) => {
    const questions = [
      nativeQuestion(minimum, maximum, false),
    ]
    const original = structuredClone(questions)
    expect(() => askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'single-limit', questions)).toThrow('The native Muse single-selection question states no counts.')
    expect(questions).toEqual(original)
  })

  it('keeps the existing omitted-count defaults without multiple-mode previews', () => {
    const questions = [
      nativeQuestion(),
    ]
    const original = structuredClone(questions)
    const tool = askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'default-counts', questions)
    expect(tool.arguments).toMatchObject({
      questions: [
        {
          selection: { mode: 'multiple', min_selections: 1, max_selections: 3 },
        },
      ],
    })
    expect(JSON.stringify(tool.arguments)).not.toContain('preview')
    expect(questions).toEqual(original)
  })

  it('preserves single-mode previews and leaves its numeric counts absent', () => {
    const questions = [
      nativeQuestion(undefined, undefined, false),
    ]
    const original = structuredClone(questions)
    const tool = askUserQuestionToolCall(AgentProvider.MUSE_CODE, 'single-preview', questions)
    expect(tool.arguments).toMatchObject({
      questions: [
        {
          options: [
            {
              preview: { format: 'markdown', content: 'Native preview 界' },
            },
            { label: 'Two', description: 'Second' },
            { label: 'Three', description: 'Third' },
          ],
        },
      ],
    })
    expect(JSON.stringify(tool.arguments)).not.toContain('min_selections')
    expect(JSON.stringify(tool.arguments)).not.toContain('max_selections')
    expect(questions).toEqual(original)
  })

  it.each(PROVIDERS.filter(provider => provider !== AgentProvider.MUSE_CODE && hasToolFor(provider, 'askUserQuestion')))('refuses explicit counts for the builder without this capability %j', (provider) => {
    const questions = [
      nativeQuestion(1, 2),
    ]
    const original = structuredClone(questions)
    expect(() => askUserQuestionToolCall(provider, 'unsupported-counts', questions)).toThrow('question builder accepts no explicit selection counts')
    expect(questions).toEqual(original)
  })
})

describe('native question shape limits', () => {
  const question: QuestionRequest = {
    question: 'Choose a color.',
    header: 'Color',
    options: [
      { label: 'Blue', description: 'Use blue.' },
      { label: 'Green', description: 'Use green.' },
    ],
  }

  it.each([AgentProvider.CODEX])('refuses multiple selection instead of dropping it for %s', (provider) => {
    expect(() => askUserQuestionToolCall(provider, 'multiple', [
      { ...question, multiSelect: true },
    ])).toThrow('single-choice')
  })
})

describe('codexWaitCellToolCall', () => {
  it('passes the exact native cell ID without replacing it with a guessed identifier', () => {
    expect(codexWaitCellToolCall('await-cell', '42')).toEqual({
      id: 'await-cell',
      name: 'wait',
      arguments: { cell_id: '42' },
    })
    expect(codexWaitCellToolCall('await-captured-cell', '{{codeCell}}').arguments).toEqual({ cell_id: '{{codeCell}}' })
  })

  it.each([
    ['', '1'],
    ['wait', ''],
    ['wait', '  '],
  ])('rejects an absent call or cell identity: %j', (id, cellId) => {
    expect(() => codexWaitCellToolCall(id!, cellId!)).toThrow('requires a call ID and cell ID')
  })
})

describe('antigravitySendMessageToolCall', () => {
  it('uses the native recipient and message fields', () => {
    expect(antigravitySendMessageToolCall('message-1', 'native-conversation', 'Continue')).toEqual({
      id: 'message-1',
      name: 'send_message',
      arguments: { Recipient: 'native-conversation', Message: 'Continue' },
    })
  })
})

describe('antigravityRunWorkflowToolCall', () => {
  it('passes the description, the inline script and the working directory in the native argument names', () => {
    expect(antigravityRunWorkflowToolCall('workflow-1', { description: 'Review', script: 'print(1)', cwd: '/work' })).toEqual({
      id: 'workflow-1',
      name: 'run_workflow',
      arguments: { Description: 'Review', Script: 'print(1)', Cwd: '/work' },
    })
  })
})

describe('antigravityManageTaskToolCall', () => {
  it('passes the action and the task in the native argument names', () => {
    expect(antigravityManageTaskToolCall('kill-1', 'kill', '{{taskId}}')).toEqual({
      id: 'kill-1',
      name: 'manage_task',
      arguments: { Action: 'kill', TaskId: '{{taskId}}' },
    })
  })
})

describe('antigravitySwarmToolCall', () => {
  it('passes a title action in the native lowercase argument names', () => {
    expect(antigravitySwarmToolCall('title-1', { action: 'title', title: 'the parser rewrite' })).toEqual({
      id: 'title-1',
      name: 'swarm',
      arguments: { action: 'title', title: 'the parser rewrite' },
    })
  })

  it('passes the worker name and its brief for an add action', () => {
    expect(antigravitySwarmToolCall('add-1', { action: 'add', name: 'parser', brief: 'You own src/parser.rs.' })).toEqual({
      id: 'add-1',
      name: 'swarm',
      arguments: { action: 'add', name: 'parser', brief: 'You own src/parser.rs.' },
    })
  })

  it('passes the worker name for a kill action', () => {
    expect(antigravitySwarmToolCall('kill-1', { action: 'kill', name: 'parser' })).toEqual({
      id: 'kill-1',
      name: 'swarm',
      arguments: { action: 'kill', name: 'parser' },
    })
  })

  it('copies the request, so a later change to the request leaves the call unchanged', () => {
    const request: AntigravitySwarmArguments = { action: 'title', title: 'first' }
    const call = antigravitySwarmToolCall('title-2', request)
    request.title = 'second'
    expect(call.arguments).toEqual({ action: 'title', title: 'first' })
  })
})

describe('antigravityPostMessageToolCall', () => {
  it('posts to one channel of the board', () => {
    expect(antigravityPostMessageToolCall('post-1', { text: '@coordinator [done]', channel: 'parser' })).toEqual({
      id: 'post-1',
      name: 'post_message',
      arguments: { text: '@coordinator [done]', channel: 'parser' },
    })
  })

  it('posts to the whole board with no channel argument', () => {
    expect(antigravityPostMessageToolCall('post-2', { text: '@all stop' })).toEqual({
      id: 'post-2',
      name: 'post_message',
      arguments: { text: '@all stop' },
    })
  })
})

describe('ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE', () => {
  it('reads the task id out of the native background-task result', () => {
    const result = 'Tool is running as a background task with task id: 496c12fa-15f5-4494-82de-c60c263c9587/task-2\nTask logs are available at: file:///tmp/task-2.log'
    expect(new RegExp(ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE).exec(result)?.[1]).toBe('496c12fa-15f5-4494-82de-c60c263c9587/task-2')
  })

  it('reads nothing from a result that states no background task', () => {
    expect(new RegExp(ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE).exec('The workflow finished.')).toBeNull()
  })
})

describe('antigravityFinishToolCall', () => {
  it('returns the result in the native finish argument', () => {
    expect(antigravityFinishToolCall('finish-1', 'No defect found.')).toEqual({
      id: 'finish-1',
      name: 'finish',
      arguments: { result: 'No defect found.' },
    })
  })
})

describe('writeAntigravityPlan', () => {
  it('writes a user-facing native plan artifact', () => {
    expect(writeAntigravityPlan('/p/plan.md', '# Plan')).toEqual({
      id: 'antigravity-plan-write',
      name: 'write_file',
      arguments: {
        Path: '/p/plan.md',
        Content: '# Plan',
        Overwrite: true,
        ArtifactMetadata: { Summary: 'Implementation plan', UserFacing: true, RequestFeedback: true },
      },
    })
  })
})

describe('OpenCode native tool builders', () => {
  it('uses native shell and file argument names', () => {
    expect(bashToolCall(AgentProvider.OPENCODE, 'shell', 'pwd')).toMatchObject({
      name: 'shell',
      arguments: { command: 'pwd' },
    })
    expect(writeToolCall(AgentProvider.OPENCODE, 'write', { path: '/file', content: 'text' })).toMatchObject({
      name: 'write',
      arguments: { path: '/file', content: 'text' },
    })
    expect(readToolCall(AgentProvider.OPENCODE, 'read', '/file')).toMatchObject({
      name: 'read',
      arguments: { path: '/file' },
    })
    expect(updateTodosToolCall(AgentProvider.OPENCODE, 'todos', [])).toMatchObject({
      name: 'todowrite',
      arguments: { todos: [] },
    })
  })

  it('calls native MCP tools through the default Code Mode namespace', () => {
    expect(mcpToolCall(AgentProvider.OPENCODE, 'mcp', {
      server: 'test-server',
      tool: 'echo',
      input: { value: 'hello' },
    })).toMatchObject({
      name: 'execute',
      arguments: { code: 'return await tools["test-server"]["echo"]({"value":"hello"})' },
    })
  })
})

describe('ohMyPiAskFormToolCall', () => {
  it('preserves native HTML and the instruction', () => {
    const html = '<form><input type="checkbox" name="x" checked></form>'
    expect(ohMyPiAskFormToolCall('form-call', html, 'Choose settings')).toEqual({
      id: 'form-call',
      name: 'ask',
      arguments: { i: 'Choose settings', html },
    })
    expect(ohMyPiAskFormToolCall('form-call', html).arguments).toEqual({ i: 'Complete the form', html })
  })
  it.each([
    [' ', '<form></form>', 'Choose'],
    ['form-call', ' ', 'Choose'],
    ['form-call', '<form></form>', ' '],
  ])('rejects an absent component before producing a call: %s', (id, html, instruction) => {
    expect(() => ohMyPiAskFormToolCall(id!, html!, instruction!)).toThrow('requires a call ID, HTML, and an instruction')
  })
})

describe('the native calls of Hermes', () => {
  it('gives each child its description and its prompt as one goal', () => {
    expect(hermesDelegateToolCall('batch', [
      { description: 'First work', prompt: 'Find the bug.' },
      { description: 'Second work', prompt: 'Fix the bug.', background: true },
    ])).toEqual({
      id: 'batch',
      name: 'delegate_task',
      arguments: {
        tasks: [
          { goal: 'First work: Find the bug.' },
          { goal: 'Second work: Fix the bug.' },
        ],
      },
    })
  })

  it('refuses a child in the foreground, which Hermes does not have', () => {
    expect(() => hermesDelegateToolCall('child', [
      { description: 'Work', prompt: 'Find the bug.', background: false },
    ])).toThrow('in the background')
  })

  it('starts a background command through the same tool as a foreground one', () => {
    expect(bashToolCall(AgentProvider.HERMES, 'run', 'ls')).toEqual({
      id: 'run',
      name: 'terminal',
      arguments: { command: 'ls' },
    })
    expect(backgroundBashToolCall(AgentProvider.HERMES, 'run', 'ls').arguments).toEqual({ command: 'ls', background: true })
  })
})
