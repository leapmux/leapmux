import type { ANTIGRAVITY_SWARM_ACTION } from '../../../src/generated/contracts/antigravity-protocol'
import type { MockModelToolCall } from './mockModelScript'
import { createHash } from 'node:crypto'
import { MUSE_TOOL, MUSE_TOOL_NAMESPACE } from '../../../src/components/chat/providers/muse/toolNames'
import { ANTIGRAVITY_TOOL } from '../../../src/generated/contracts/antigravity-protocol'
import { COMMAND_CODE_TOOL } from '../../../src/generated/contracts/commandcode-protocol'
import { COPILOT_TOOL } from '../../../src/generated/contracts/copilot-protocol'
import { DEEPSEEK_HARNESS_TOOL } from '../../../src/generated/contracts/deepseek-harness-protocol'
import { DEVIN_TOOL } from '../../../src/generated/contracts/devin-protocol'
import { HERMES_TOOL } from '../../../src/generated/contracts/hermes-protocol'
import { MUSE_PARENT_INPUT } from '../../../src/generated/contracts/muse-protocol'
import { OH_MY_PI_TOOL } from '../../../src/generated/contracts/ohmypi-protocol'
import { PI_TOOL } from '../../../src/generated/contracts/pi-protocol'
import { ZCODE_TOOL } from '../../../src/generated/contracts/zcode-protocol'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { quotePosixShellArgument } from './shellArguments'

/** End a Muse workflow child's result contract through its native tool. */
export function museSubmitResultToolCall(id: string, text: string): MockModelToolCall {
  return {
    id,
    name: MUSE_TOOL.SubmitResult,
    namespace: MUSE_TOOL_NAMESPACE,
    arguments: { text, notes: null },
  }
}

/** Start a Muse native child without a generated workflow. */
export function museSpawnChildToolCall(id: string, commandId: string, objective: string): MockModelToolCall {
  return {
    id,
    name: MUSE_TOOL.SubagentSpawn,
    namespace: MUSE_TOOL_NAMESPACE,
    arguments: {
      command_id: commandId,
      role: 'reviewer',
      task_name: 'parent-input-proof',
      objective,
    },
  }
}

/** Deliver a model instruction through Muse's native parent tool. */
export function museSendChildMessageToolCall(id: string, commandId: string, subagentId: string, message: string, mode: 'queue' | 'followup'): MockModelToolCall {
  return {
    id,
    name: MUSE_PARENT_INPUT.Tool,
    namespace: MUSE_TOOL_NAMESPACE,
    arguments: {
      command_id: commandId,
      subagent_id: subagentId,
      message,
      mode,
      interrupt: false,
    },
  }
}

/** Deliver a Copilot model instruction to the sender's native children. */
export function copilotWriteChildMessageToolCall(id: string, message: string): MockModelToolCall {
  return {
    id,
    name: COPILOT_TOOL.WriteAgent,
    arguments: { scope: 'children', message },
  }
}

/**
 * The mock returns the tool calls that each test scripts.
 * Each builder uses its provider's native name and arguments.
 * Native source and captured requests define these builders.
 * A provider that rejects a call fails its native spec because the intended tool result does not arrive.
 * This table supplies one builder vocabulary for the end-to-end (E2E) helpers.
 * The satisfies clause requires an entry for each provider.
 */

export interface EditRequest {
  path: string
  before: string
  after: string
}

export interface WriteRequest {
  path: string
  content: string
}

/** The installed Claude child tool that delivers its completed report to its caller. */
export const CLAUDE_SUBAGENT_HANDBACK_TOOL = 'SubagentHandback'

/** Build the native Claude report call without changing any report text. */
export function claudeSubagentHandbackToolCall(id: string, message: string): MockModelToolCall {
  return {
    id,
    name: CLAUDE_SUBAGENT_HANDBACK_TOOL,
    arguments: { message },
  }
}

/** The required native catalog shape from Claude Code 2.1.284. */
export function claudeSubagentHandbackToolDefinition() {
  return {
    name: CLAUDE_SUBAGENT_HANDBACK_TOOL,
    input_schema: {
      type: 'object',
      properties: {
        message: { type: 'string' },
      },
      required: ['message'],
      additionalProperties: false,
    },
  }
}

/** A subagent to spawn. */
export interface SubagentRequest {
  /** A short label, 3 to 5 words, which the registry row shows. */
  description: string
  /** The task the child performs. Mark it so the child's turns reach the script. */
  prompt: string
  /** Command Code uses the general agent when the caller omits this value. */
  agentType?: string
  /**
   * Run the child in the background: the spawn call returns before the child ends, and a later notice reports it.
   *
   * A builder whose native spawn call carries a background choice states it on every call, so a changed native
   * default cannot change the test. An absent value takes the default of that builder, which its comment states:
   * the foreground for most of them, and the background where the existing specs of the provider rely on it.
   * A builder refuses a value that its native spawn cannot honor: ZCode always starts a child
   * asynchronously, and Oh My Pi lets its profile decide. Other provider builders ignore this field.
   */
  background?: boolean
}

/**
 * A to-do status that the sidebar draws as a state of its own. Each native tool accepts its own subset, and each
 * builder refuses a status that its tool does not accept, so a test cannot send a word that the native tool refuses.
 */
export type TodoStatus = 'pending' | 'in_progress' | 'completed' | 'cancelled' | 'deleted' | 'abandoned' | 'blocked' | 'failed' | 'skipped'

/** The three statuses that every native to-do tool of this table accepts. */
const BASE_TODO_STATUSES = ['pending', 'in_progress', 'completed'] as const satisfies readonly TodoStatus[]

/** The statuses that Antigravity's native `update_steps` tool accepts. */
const ANTIGRAVITY_TODO_STATUSES = [...BASE_TODO_STATUSES, 'skipped', 'failed'] as const satisfies readonly TodoStatus[]

function antigravityStepStatus(status: (typeof ANTIGRAVITY_TODO_STATUSES)[number]): string {
  return status === 'completed'
    ? 'done'
    : status
}

/** One step of a to-do list, in the shape every provider that keeps one shares. */
export interface TodoStep {
  step: string
  status: TodoStatus
}

/**
 * The status, when `tool` accepts it. A tool that does not accept the status refuses the whole call, and the
 * test then fails at the call rather than at a sidebar that the native tool never fed.
 */
function acceptedTodoStatus<const Accepted extends readonly TodoStatus[]>(tool: string, accepted: Accepted, status: TodoStatus): Accepted[number] {
  if (!(accepted as readonly TodoStatus[]).includes(status))
    throw new Error(`The native ${tool} to-do tool accepts no status ${status}; it accepts ${accepted.join(', ')}.`)
  return status as Accepted[number]
}

/** The reason of a blocked goal or task, for a native tool that refuses a blocked status with no reason. */
function requireReason(tool: string, reason: string): string {
  if (reason.trim() === '')
    throw new Error(`The native ${tool} call requires a nonempty reason for its blocked status.`)
  return reason
}

/** The status of a task in the Task family of Claude Code and Command Code. */
export type TaskFamilyStatus = 'pending' | 'in_progress' | 'completed' | 'deleted'

/** Pi's todo extension changes one task per call and returns the whole list. */
export type PiTodoRequest
  = | { action: 'create', subject: string, description?: string, activeForm?: string }
    | { action: 'update', id: number, status: 'pending' | 'in_progress' | 'completed' | 'deleted' }
    | { action: 'clear' }

/** One choice offered by a question. */
export interface QuestionOption {
  label: string
  description: string
  /**
   * The control surface renders this Markdown in the option's own region.
   * A code block receives syntax highlighting.
   * Other content keeps its whitespace, including diagram alignment.
   * Only native question paths with preview support use this field.
   * The builders preserve the full option.
   */
  preview?: string
}

/** One question, in the shape every provider that asks one shares. */
export interface QuestionRequest {
  question: string
  /**
   * A short header label. Claude limits it to 12 characters. Pi limits it to 16.
   */
  header: string
  options: QuestionOption[]
  multiSelect?: boolean
  /**
   * Explicit selection counts for a multiple-selection question, in a neutral
   * form each builder maps to its own native domain. Muse Code's model tool
   * carries them as `min_selections`/`max_selections`; a builder whose native
   * tool states no counts refuses them.
   */
  minimumSelections?: number
  /** Upper counterpart of {@link minimumSelections}; the two are independent. */
  maximumSelections?: number
}

/**
 * One provider's native question builder, with the selection-count support its
 * native model tool states. A builder that carries no native counts refuses
 * them, because a shape the installed tool never reads is a script that answers
 * a question the tool did not ask.
 */
export interface QuestionToolBuilder {
  build: (id: string, questions: QuestionRequest[]) => MockModelToolCall
  /**
   * Whether the native model tool accepts explicit selection counts. Absent
   * support does not prove the native provider lacks the feature -- only that
   * this table has no proved native form for it.
   */
  supportsSelectionLimits: boolean
}

/**
 * State one provider's question builder as the table's descriptor, defaulting
 * to no native selection-count support.
 */
function questionBuilder(build: QuestionToolBuilder['build'], supportsSelectionLimits = false): QuestionToolBuilder {
  return { build, supportsSelectionLimits }
}

/**
 * A null member means this table supplies no builder for that operation.
 * A provider can expose the operation through another native path.
 * requireBuilder rejects an unavailable builder before the request starts.
 */
interface ProviderToolVocabulary {
  bash: ((id: string, command: string) => MockModelToolCall) | null
  edit: ((id: string, request: EditRequest) => MockModelToolCall) | null
  write: ((id: string, request: WriteRequest) => MockModelToolCall) | null
  read: ((id: string, path: string) => MockModelToolCall) | null
  /** Enter plan mode. The provider auto-approves this one. */
  enterPlanMode: ((id: string) => MockModelToolCall) | null
  /** Leave plan mode, which raises the plan for approval. */
  exitPlanMode: ((id: string, plan: string) => MockModelToolCall) | null
  /**
   * Leave plan mode through a provider that reads its plan file.
   * The model writes the plan before the exit call.
   * Qoder CLI accepts no exit arguments.
   * Each provider identifies its plan file in the native request.
   */
  exitPlanModeFromFile: ((id: string) => MockModelToolCall) | null
  /** Ask the user to choose, which raises a control request. */
  askUserQuestion: QuestionToolBuilder | null
  /** Spawn a subagent, which opens a registry row and a child transcript. */
  spawnSubagent: ((id: string, request: SubagentRequest) => MockModelToolCall) | null
  /**
   * Spawn several subagents in ONE native call, which runs them at the same time.
   * A null value means the native spawn tool starts one child for each call; a test then sends one spawn call for each
   * child in one model step.
   */
  spawnSubagentBatch: ((id: string, requests: readonly SubagentRequest[]) => MockModelToolCall) | null
  /**
   * Run a native background command and open its shell row.
   * The shell row has no child agent.
   * The row preserves the native task status.
   * A null value means this table supplies no background command builder.
   */
  backgroundBash: ((id: string, command: string) => MockModelToolCall) | null
  /**
   * Write a native bulk to-do list for the sidebar.
   * A null value means the provider has no bulk list builder here or the tests use another task
   * path.
   * Providers with incremental task operations use their specific task builders.
   */
  updateTodos: ((id: string, steps: TodoStep[]) => MockModelToolCall) | null
  /**
   * Start a native session goal through a model tool.
   * The provider can request approval.
   * A null value means the table supplies no goal-start tool builder.
   */
  createGoal: ((id: string, objective: string) => MockModelToolCall) | null
  /**
   * Mark a native goal completed and stop its goal loop.
   * A null value means the table supplies no completion tool builder.
   */
  completeGoal: ((id: string) => MockModelToolCall) | null
  /**
   * Mark a native goal blocked and stop its goal loop.
   * A null value means the table supplies no blocked-goal tool builder.
   */
  blockGoal: ((id: string, reason: string) => MockModelToolCall) | null
  /**
   * Call a native Model Context Protocol (MCP) tool with the provider's exact shape.
   * A null value means this table supplies no MCP builder.
   */
  mcpTool: ((id: string, request: McpToolRequest) => MockModelToolCall) | null
  /**
   * Run a script through the native code executor of the provider.
   * A null value means the provider has no code executor that the suite audited.
   */
  codeExecution: ((id: string, source: string) => MockModelToolCall) | null
  /**
   * The names of the native tools that run a workflow of several subagents, as the model catalog of the provider
   * lists them. A null value means the suite
   * knows no workflow tool of the provider. {@link WORKFLOW_TOOL_NAMES} is the union of these names.
   */
  workflowTools: readonly string[] | null
}

/**
 * One native Model Context Protocol tool call.
 * The fields identify these parts:
 *
 * - The server.
 * - The tool.
 * - The input.
 */
export interface McpToolRequest {
  server: string
  tool: string
  input: Record<string, unknown>
}

/**
 * Convert a description to an identifier that the provider accepts.
 * These native fields require an identifier beside the prompt:
 *
 * - Codex task_name.
 * - Copilot name.
 * - Oh My Pi task name, which becomes the subagent ID.
 *
 * Remove spaces and punctuation from the description.
 */
function identifierFrom(description: string): string {
  const identifier = description.toLowerCase().replaceAll(/[^a-z0-9]+/g, '_').replaceAll(/^_+|_+$/g, '')
  // Codex and Copilot require a nonempty name.
  // An empty description or punctuation alone produces no identifier, which causes the native spawn to fail.
  // The stable fallback keeps the call valid and makes a failed test easy to find.
  return identifier === ''
    ? 'scripted_subagent'
    : identifier
}

const COPILOT_SQL_TODO_STATUSES = [...BASE_TODO_STATUSES, 'blocked'] as const satisfies readonly TodoStatus[]

/** Replace Copilot's native SQL list through its model-visible tool. */
function copilotSqlTodosToolCall(id: string, steps: readonly TodoStep[]): MockModelToolCall {
  const rows = steps.map((step, index) => {
    const status = acceptedTodoStatus('Copilot sql', COPILOT_SQL_TODO_STATUSES, step.status)
    if (!step.step.trim() || step.step.includes('\0'))
      throw new Error('The Copilot to-do title must be nonblank and contain no null byte.')
    const title = step.step.replaceAll('\'', '\'\'')
    return `('todo-${index + 1}', '${title}', '', '${status === 'completed'
      ? 'done'
      : status}')`
  })
  const statements = ['DELETE FROM todo_deps', 'DELETE FROM todos']
  if (rows.length > 0)
    statements.push(`INSERT INTO todos (id, title, description, status) VALUES ${rows.join(', ')}`)
  return {
    id,
    name: COPILOT_TOOL.Sql,
    arguments: { description: 'Replace session to-dos', query: `${statements.join('; ')};` },
  }
}

const OPENCODE_TODO_STATUSES = [...BASE_TODO_STATUSES, 'cancelled'] as const satisfies readonly TodoStatus[]

const CANCELLED_AND_BLOCKED_TODO_STATUSES = [...BASE_TODO_STATUSES, 'cancelled', 'blocked'] as const satisfies readonly TodoStatus[]
const MUSE_TODO_STATUSES = [...BASE_TODO_STATUSES, 'cancelled'] as const satisfies readonly TodoStatus[]
/** The statuses of the `TodoWrite` schema that Grok Build 2.0.15 offers the model. */
const GROK_TODO_STATUSES = [...BASE_TODO_STATUSES, 'cancelled'] as const satisfies readonly TodoStatus[]

/** The one phase that `updateTodosToolCall` gives a whole Oh My Pi list. */
const OH_MY_PI_TODO_PHASE = 'Plan'

/**
 * Spawn Oh My Pi children through one `task` call (omp 18.6.0).
 *
 * - Each task runs through the bundled task agent, and its name becomes the subagent ID, so it requires an
 *   identifier. omp refuses two names that differ only in case.
 * - `context` is the one background text of the batch, which omp requires nonempty: the descriptions, one for each
 *   line.
 * - The schema also lists `solutionSpace` for each task. The tool validates leniently and its runtime treats the field
 *   as optional, so the builder keeps each child's prompt to its scripted task.
 * - The call carries no background choice. The bundled task agent is not blocking, so omp runs each child of the
 *   call as a background job: the call returns at once, and the child's completion wakes the parent (omp 19.6.0).
 */
function ohMyPiTaskToolCall(id: string, requests: readonly SubagentRequest[]): MockModelToolCall {
  if (requests.length === 0)
    throw new Error('The native Oh My Pi task call requires at least one task.')
  if (requests.some(request => request.background !== undefined))
    throw new Error('The native Oh My Pi task call carries no background choice; omp runs each child of the bundled task agent in the background.')
  const names = requests.map(request => identifierFrom(request.description))
  if (new Set(names.map(name => name.toLowerCase())).size !== names.length)
    throw new Error(`The native Oh My Pi task names must differ: ${names.join(', ')}.`)
  return {
    id,
    name: 'task',
    arguments: {
      context: requests.map(request => request.description).join('\n'),
      // With task.structured enabled, only a task with a result schema offers the child the yield tool.
      tasks: requests.map((request, index) => ({
        name: names[index],
        agent: 'task',
        task: request.prompt,
        outputSchema: { type: 'string' },
      })),
    },
  }
}

function openCodeQuestionCall(id: string, questions: QuestionRequest[]): MockModelToolCall {
  return {
    id,
    name: 'question',
    arguments: {
      questions: questions.map(({ question, header, options, multiSelect }) => ({
        question,
        header,
        options: options.map(({ label, description }) => ({ label, description })),
        multiple: multiSelect ?? false,
      })),
    },
  }
}

/**
 * The Codex router requires this namespace for collaboration tools.
 * codex-rs/core/src/tools/router.rs checks the exact string for these calls:
 *
 * - spawn_agent.
 * - send_message.
 * - followup_task.
 *
 * The default functions namespace carries exec without a namespace field.
 */
const CODEX_COLLABORATION_NAMESPACE = 'collaboration'

/** Codex clamps low integer timeouts in its native wait-agent handler. */
export function codexWaitAgentToolCall(id: string, timeoutMs?: number): MockModelToolCall {
  if (timeoutMs !== undefined && !Number.isSafeInteger(timeoutMs))
    throw new Error('The native Codex wait timeout must be a safe integer.')
  return {
    id,
    name: 'wait_agent',
    namespace: CODEX_COLLABORATION_NAMESPACE,
    arguments: timeoutMs === undefined
      ? {}
      : { timeout_ms: timeoutMs },
  }
}

/**
 * Codex calls shell tools through exec, an OpenAI custom tool.
 * Its input is JavaScript source.
 * The tools global supplies the nested calls.
 * The text function adds output items to the transcript.
 */
export function codexExecToolCall(id: string, source: string): MockModelToolCall {
  return { id, name: 'exec', input: source }
}

/** Await the actual cell ID that Codex returned when its execution yielded. */
export function codexWaitCellToolCall(id: string, cellId: string): MockModelToolCall {
  if (!id.trim() || !cellId.trim())
    throw new Error('A native Codex cell wait requires a call ID and cell ID.')
  return {
    id,
    name: 'wait',
    arguments: { cell_id: cellId },
  }
}

/**
 * One Codex async question call: the questions Codex asks WITHOUT waiting, on
 * models whose catalog offers `request_user_input_async`. The call id
 * identifies the questions, and the answers come back later as an ordinary
 * user message in Codex's own reply format.
 */
export function codexAsyncQuestionToolCall(id: string, questions: { title: string, options?: string[] }[]): MockModelToolCall {
  return {
    id,
    name: 'request_user_input_async',
    arguments: { questions },
  }
}

/**
 * Prefix each text line with its apply_patch hunk marker.
 */
function patchLines(mark: '+' | '-', text: string): string {
  return text.split('\n').map(line => `${mark}${line}`).join('\n')
}

/**
 * An apply_patch text that replaces `before` with `after` in one hunk.
 *
 * Codex and Copilot read the same patch format. Each line of a side carries its
 * mark, because an unmarked line is not part of the hunk.
 */
function updateFilePatch({ path, before, after }: EditRequest): string {
  return `*** Begin Patch\n*** Update File: ${path}\n@@\n${patchLines('-', before)}\n${patchLines('+', after)}\n*** End Patch`
}

/** An apply_patch text that creates the file at `path` with `content`. */
function addFilePatch({ path, content }: WriteRequest): string {
  const lines = content === ''
    ? []
    : content.split('\n')
  if (content.endsWith('\n'))
    lines.pop()
  const added = lines.map(line => `+${line}`).join('\n')
  return `*** Begin Patch\n*** Add File: ${path}\n${added
    ? `${added}\n`
    : ''}*** End Patch`
}

function codexCommandCall(id: string, request: { cmd: string, sandbox_permissions?: string, justification?: string }): MockModelToolCall {
  return codexExecToolCall(id, `const result = await tools.exec_command(${JSON.stringify(request)})\ntext(JSON.stringify(result))`)
}

export function codexApplyPatch(id: string, patch: string): MockModelToolCall {
  // Report the result through text.
  // Without text, the exec cell returns empty output for both successful and refused patches.
  return codexExecToolCall(
    id,
    `const result = await tools.apply_patch(${JSON.stringify(patch)})\ntext(typeof result === 'string' ? result : JSON.stringify(result))`,
  )
}

/**
 * Mark the Codex goal through update_goal, which takes one status word and no other field (codex-rs `ext/goal`,
 * 0.160.0). The E2E model `gpt-5.6-luna` runs in `code_mode_only`, which offers update_goal only inside exec, as it
 * offers update_plan. The result reports through text, so a refused status shows in the output of the cell.
 */
function codexUpdateGoalToolCall(id: string, status: 'complete' | 'blocked'): MockModelToolCall {
  return codexExecToolCall(id, `const result = await tools.update_goal(${JSON.stringify({ status })})\ntext(JSON.stringify(result))`)
}

const TOOL_VOCABULARY = {
  [AgentProvider.CLAUDE_CODE]: {
    bash: (id, command) => ({
      id,
      name: 'Bash',
      arguments: { command, description: 'Run the scripted command' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'Edit',
      arguments: { file_path: path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'Write',
      arguments: { file_path: path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'Read',
      arguments: { file_path: path },
    }),
    enterPlanMode: id => ({ id, name: 'EnterPlanMode', arguments: {} }),
    exitPlanMode: (id, plan) => ({
      id,
      name: 'ExitPlanMode',
      arguments: { plan },
    }),
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: 'AskUserQuestion',
      arguments: {
        questions: questions.map(withMultiSelect),
      },
    })),
    // Claude Code 2.1.289 in stream-JSON mode offers `run_in_background`, and a child runs in the background when the
    // call omits it ("Agents run in the background by default"). The E2E children report through a completion
    // notification ("Async agent launched successfully."), so the default here is that native default.
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: 'Agent',
      arguments: {
        description,
        prompt,
        subagent_type: 'general-purpose',
        run_in_background: background ?? true,
      },
    }),
    spawnSubagentBatch: null,
    // The native Bash tool uses run_in_background to detach the command.
    // The CLI description states: "You can use the `run_in_background` parameter to run the command in the background."
    backgroundBash: (id, command) => ({
      id,
      name: 'Bash',
      arguments: { command, description: 'Run the scripted command in the background', run_in_background: true },
    }),
    // TodoWrite replaces the whole list on every call, and it accepts pending, in_progress and completed.
    //
    // Claude Code 2.1.289 offers no to-do tool for the E2E model (`sonnet` resolves to claude-sonnet-5-5, outside the
    // list of models that get one). With `CLAUDE_CODE_ENABLE_TODO_TOOLS=1` it offers the Task family
    // (`claudeTaskCreateToolCall`), and with `CLAUDE_CODE_ENABLE_TASKS=false` also it offers TodoWrite instead. A
    // native probe of the model request of each setting showed this.
    updateTodos: (id, steps) => ({
      id,
      name: 'TodoWrite',
      arguments: {
        todos: steps.map(step => ({
          content: step.step,
          status: acceptedTodoStatus('Claude Code TodoWrite', BASE_TODO_STATUSES, step.status),
          activeForm: step.status === 'in_progress'
            ? `Working on: ${step.step}`
            : step.step,
        })),
      },
    }),
    createGoal: null,
    // No model tool ends a Claude Code goal. A separate evaluator request decides it after each turn: it asks whether
    // the stopping condition holds and reads `{"ok": boolean, "reason": string, "impossible"?: boolean}` (2.1.289).
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: 'Workflow',
      arguments: { script: source },
    }),
    workflowTools: ['Workflow'],
  },
  [AgentProvider.CODEX]: {
    bash: (id, command) => codexCommandCall(id, { cmd: command }),
    edit: (id, request) => codexApplyPatch(id, updateFilePatch(request)),
    write: (id, request) => codexApplyPatch(id, addFilePatch(request)),
    read: (id, path) => codexCommandCall(id, { cmd: `cat ${quotePosixShellArgument(path)}` }),
    // Codex drives plan mode through a session mode, not a tool.
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => {
      if (questions.some(question => question.multiSelect))
        throw new Error('Codex request_user_input accepts single-choice questions.')
      return {
        id,
        name: 'request_user_input',
        arguments: {
          questions: questions.map((question, index) => ({
            id: `question_${index + 1}`,
            header: question.header,
            question: question.question,
            options: question.options.map(({ label, description }) => ({ label, description })),
          })),
        },
      }
    }),
    // Send a function call with JSON arguments and the collaboration namespace.
    // An exec call to tools.spawn_agent creates no child and reports no result.
    // A bare spawn_agent function call returns "unsupported call: spawn_agent" in the tool output.
    // Both paths let the model continue without a child registry row.
    // The native task_name schema accepts lowercase letters, digits, and underscores.
    spawnSubagent: (id, { description, prompt }) => ({
      id,
      name: 'spawn_agent',
      namespace: CODEX_COLLABORATION_NAMESPACE,
      arguments: {
        task_name: identifierFrom(description),
        message: prompt,
      },
    }),
    spawnSubagentBatch: null,
    // Codex calls update_plan through exec to update the to-do list.
    // The native argument type lives in codex-rs/protocol/src/plan_tool.rs.
    // The session mode controls plan mode.
    backgroundBash: null,
    updateTodos: (id, steps) => codexExecToolCall(
      id,
      `await tools.update_plan({ plan: ${JSON.stringify(steps.map(step => ({
        step: step.step,
        status: acceptedTodoStatus('Codex update_plan', BASE_TODO_STATUSES, step.status),
      })))} })`,
    ),
    // LeapMux sets a Codex goal through the side band (`thread/goal/set`), not through the model's create_goal.
    createGoal: null,
    completeGoal: id => codexUpdateGoalToolCall(id, 'complete'),
    // update_goal states no reason, so the builder drops the one that its caller holds.
    blockGoal: id => codexUpdateGoalToolCall(id, 'blocked'),
    mcpTool: (id, { server, tool, input }) => ({
      id,
      name: tool,
      namespace: `mcp__${server}`,
      arguments: input,
    }),
    codeExecution: (id, source) => codexExecToolCall(id, source),
    workflowTools: null,
  },
  [AgentProvider.GITHUB_COPILOT]: {
    bash: (id, command) => ({
      id,
      name: 'bash',
      arguments: { command, description: 'Run the scripted command' },
    }),
    // Copilot changes files through its freeform apply_patch tool, which reads the patch grammar of Codex.
    edit: (id, request) => copilotApplyPatchToolCall(id, updateFilePatch(request)),
    write: (id, request) => copilotApplyPatchToolCall(id, addFilePatch(request)),
    read: (id, path) => ({
      id,
      name: 'view',
      arguments: { path },
    }),
    // Copilot drives plan mode through its session-mode option group.
    enterPlanMode: null,
    exitPlanMode: (id, plan) => ({
      id,
      name: 'exit_plan_mode',
      arguments: {
        summary: plan,
        actions: ['autopilot', 'interactive', 'exit_only'],
        recommendedAction: 'interactive',
      },
    }),
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => {
      const question = questions[0]
      if (questions.length !== 1 || !question || question.multiSelect)
        throw new Error('Copilot ask_user accepts exactly one single-choice question')
      return {
        id,
        name: 'ask_user',
        arguments: {
          question: question.question,
          choices: question.options.map(option => option.label),
        },
      }
    }),
    // The native task tool requires four fields:
    //
    // - agent_type.
    // - name.
    // - description.
    // - prompt.
    //
    // The native agent_type enum includes explore.
    // The name field becomes the child ID and requires an identifier.
    // The CLI reports "Invalid input: \"description\": Required" when description is absent.
    // The mode is `sync` (the parent waits) or `background`, and the default here is the foreground.
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: 'task',
      arguments: {
        agent_type: 'explore',
        name: identifierFrom(description),
        description,
        prompt,
        mode: background ? 'background' : 'sync',
      },
    }),
    spawnSubagentBatch: null,
    backgroundBash: null,
    updateTodos: copilotSqlTodosToolCall,
    createGoal: null,
    // The session goal is the autopilot objective, and the model ends its task through task_complete, whose one field
    // is a summary (Copilot CLI 1.0.87). An independent reviewer then decides the outcome: completed, continue, or
    // blocked. The model can state no blocked goal.
    completeGoal: id => ({
      id,
      name: COPILOT_TOOL.TaskComplete,
      arguments: { summary: 'The scripted goal is complete.' },
    }),
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `${server}-${tool}`, arguments: input }),
    codeExecution: null,
    workflowTools: null,
  },
  [AgentProvider.OPENCODE]: {
    bash: (id, command) => ({
      id,
      name: 'shell',
      arguments: { command },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'edit',
      arguments: { path, oldString: before, newString: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'write',
      arguments: { path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'read',
      arguments: { path },
    }),
    // No plan-mode tool in its declaration.
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder(openCodeQuestionCall),
    // Native subagents run asynchronously and identify their agent explicitly.
    spawnSubagent: (id, { description, prompt }) => ({
      id,
      name: 'subagent',
      arguments: { description, prompt, agent: 'general' },
    }),
    spawnSubagentBatch: null,
    backgroundBash: (id, command) => ({
      id,
      name: 'shell',
      arguments: { command, background: true },
    }),
    updateTodos: (id, steps) => ({
      id,
      name: 'todowrite',
      arguments: {
        todos: steps.map(({ step, status }) => ({
          content: step,
          status: acceptedTodoStatus('OpenCode native todowrite', OPENCODE_TODO_STATUSES, status),
        })),
      },
    }),
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({
      id,
      name: 'execute',
      arguments: {
        code: `return await tools[${JSON.stringify(server.replace(/[^\w-]/g, '_'))}][${JSON.stringify(tool.replace(/[^\w-]/g, '_'))}](${JSON.stringify(input)})`,
      },
    }),
    codeExecution: (id, source) => ({
      id,
      name: 'execute',
      arguments: { code: source },
    }),
    workflowTools: null,
  },
  [AgentProvider.PI]: {
    bash: (id, command) => ({
      id,
      name: 'bash',
      arguments: { command },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'edit',
      arguments: {
        path,
        edits: [
          { oldText: before, newText: after },
        ],
      },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'write',
      arguments: { path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'read',
      arguments: { path },
    }),
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: 'ask_user_question',
      arguments: {
        questions: questions.map(withMultiSelect),
      },
    })),
    // The session mode selects plan mode.
    // No model tool enters it.
    // The plan_mode_complete tool leaves plan mode and carries the plan text.
    // The native implementation is pi-plan-mode/src/plan-mode.ts; pi-plan-mode/test/saved-plan.test.ts checks saved plans.
    // The extension refuses the call outside plan mode.
    // Open the agent in plan mode before that scripted call.
    enterPlanMode: null,
    exitPlanMode: (id, plan) => ({
      id,
      name: 'plan_mode_complete',
      arguments: { plan },
    }),
    exitPlanModeFromFile: null,
    // The `Agent` tool of @tintinweb/pi-subagents 0.19.0 runs a child in the background when the call omits
    // `run_in_background` (`backgroundByDefault`), and with `false` the call blocks and returns the child's output.
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: 'Agent',
      arguments: {
        description,
        prompt,
        subagent_type: 'general-purpose',
        run_in_background: background ?? true,
      },
    }),
    spawnSubagentBatch: null,
    backgroundBash: null,
    updateTodos: null,
    // pi-goal-x 0.31.9 ends a goal through update_goal. It offers the tool only while a goal is active, paused or
    // budget-limited. `complete` runs its completion audit first, and `blocked` requires the reason at run time.
    createGoal: (id, objective) => ({
      id,
      name: 'create_goal',
      arguments: { objective },
    }),
    completeGoal: id => ({
      id,
      name: 'update_goal',
      arguments: { status: 'complete' },
    }),
    blockGoal: (id, reason) => ({
      id,
      name: 'update_goal',
      arguments: {
        status: 'blocked',
        reason: requireReason('Pi update_goal', reason),
      },
    }),
    mcpTool: (id, { server, tool, input }) => ({
      id,
      name: piNativeMcpToolName(server, tool),
      arguments: input,
    }),
    codeExecution: (id, source) => piCodemodeToolCall(id, source),
    workflowTools: [PI_TOOL.SubagentWorkflow],
  },
  [AgentProvider.GROK_BUILD]: {
    // Read off the tool schemas in Grok Build 2.0.15's own model request. Grok
    // Build 2.0 runs `grok agent stdio` sessions on its daemon route, which offers
    // the model the Cursor tool set below. Its agent host still reports each call
    // to the client under the shell route's ACP tool name: `Shell` arrives as
    // `run_terminal_command`, `StrReplace` as `search_replace`, and so on.
    //
    // `Shell` runs a command in the foreground for up to 30 seconds, then moves
    // it to the background. No scripted command runs that long.
    bash: (id, command) => ({
      id,
      name: 'Shell',
      arguments: { command, description: 'Run the scripted command' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'StrReplace',
      arguments: { path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'Write',
      arguments: { path, contents: content },
    }),
    read: (id, path) => ({
      id,
      name: 'Read',
      arguments: { path },
    }),
    // `SwitchMode` to `plan` enters plan mode with no approval.
    enterPlanMode: id => ({
      id,
      name: 'SwitchMode',
      arguments: { target_mode_id: 'plan', explanation: 'Plan the scripted change' },
    }),
    // Plan mode offers `CreatePlan`, which raises the plan approval with the plan
    // that the call carries. Grok saves the plan under `~/.cursor/plans`, and it
    // refuses an empty plan without asking.
    exitPlanMode: (id, plan) => {
      if (!plan.trim())
        throw new Error('The native Grok Build CreatePlan call requires a nonempty plan.')
      return {
        id,
        name: 'CreatePlan',
        arguments: { plan },
      }
    },
    exitPlanModeFromFile: null,
    // `AskQuestion` takes an id for each question and option, and no
    // description, preview or header. The tool result names the chosen option
    // by its id, so each id repeats the text that the reader sees.
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: 'AskQuestion',
      arguments: {
        questions: questions.map(({ question, options, multiSelect }) => ({
          id: question,
          prompt: question,
          options: options.map(({ label }) => ({ id: label, label })),
          allow_multiple: multiSelect ?? false,
        })),
      },
    })),
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: 'Task',
      arguments: {
        description,
        prompt,
        subagent_type: 'generalPurpose',
        run_in_background: background ?? false,
      },
    }),
    spawnSubagentBatch: null,
    // `block_until_ms: 0` starts the command in the background at once.
    backgroundBash: (id, command) => ({
      id,
      name: 'Shell',
      arguments: { command, description: 'Run the scripted command in the background', block_until_ms: 0 },
    }),
    // `merge: false` replaces the list, so the scripted steps are the whole list.
    updateTodos: (id, steps) => ({
      id,
      name: 'TodoWrite',
      arguments: {
        merge: false,
        todos: steps.map((step, index) => ({
          id: String(index + 1),
          content: step.step,
          status: acceptedTodoStatus('Grok Build TodoWrite', GROK_TODO_STATUSES, step.status),
        })),
      },
    }),
    createGoal: (id, objective) => ({
      id,
      name: 'CreateGoal',
      arguments: { objective },
    }),
    completeGoal: id => ({
      id,
      name: 'UpdateGoal',
      arguments: { status: 'complete' },
    }),
    blockGoal: null,
    // Grok Build 2.0 reaches every MCP server through `CallMcpTool`, which names the server and the tool apart.
    mcpTool: (id, { server, tool, input }) => ({
      id,
      name: 'CallMcpTool',
      arguments: { server, toolName: tool, arguments: input },
    }),
    // `Execute` runs one JavaScript cell in the session's sandboxed realm and
    // returns its console output and final value, or its error.
    codeExecution: (id, source) => ({
      id,
      name: 'Execute',
      arguments: { code: source },
    }),
    // On the daemon route a workflow is a JavaScript module that a background
    // `Execute` cell starts.
    workflowTools: ['Execute'],
  },
  // Oh My Pi supplies these tool schemas in tools/*.ts.
  // Native probes use omp 18.20.0.
  // The isolated E2E profile selects edit.mode=replace.
  // That edit mode accepts the old text and replacement text.
  // The default hashline mode requires a hash from a prior native file read.
  // The fixed scripted edit cannot compute that hash.
  [AgentProvider.OH_MY_PI]: {
    bash: (id, command) => ({
      id,
      name: 'bash',
      arguments: { command },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'edit',
      arguments: { path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'write',
      arguments: { path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'read',
      arguments: { path },
    }),
    // omp's plan mode is a terminal feature; RPC reaches no plan-mode tool.
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    // The native ask tool takes one HTML form, which omp asks whole in one RPC `form` dialog (omp 19.6.0).
    askUserQuestion: questionBuilder((id, questions) => ohMyPiAskFormToolCall(id, ohMyPiQuestionForm(questions), questions.length === 1
      ? questions[0]?.question ?? 'Complete the form'
      : 'Complete the project settings form')),

    // The task tool accepts a task list, and one call with several tasks runs them at the same time.
    spawnSubagent: (id, request) => ohMyPiTaskToolCall(id, [request]),
    spawnSubagentBatch: ohMyPiTaskToolCall,
    // omp 19.4.10 removed the `async` flag of bash, so no argument starts a command in the background. omp moves a
    // running command to the background when a message for the agent arrives, or when the command outlives its
    // 60-second foreground window. A `cmd &` job keeps no run open over RPC.
    backgroundBash: null,
    // The todo init command creates a list with phases.
    // Oh My Pi sets the first task to in_progress.
    // The init schema accepts no status field, so the builder cannot select the initial statuses.
    // `ohMyPiTodoToolCall` states each later change of status.
    updateTodos: (id, steps) => ({
      id,
      name: 'todo',
      arguments: {
        op: 'init',
        list: [
          {
            phase: OH_MY_PI_TODO_PHASE,
            items: steps.map(step => step.step),
          },
        ],
      },
    }),
    // omp starts goal mode from its terminal UI only; RPC offers no goal tool.
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}_${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: 'eval',
      arguments: { language: 'js', code: source },
    }),
    workflowTools: null,
  },
  [AgentProvider.ZCODE]: {
    bash: (id, command) => ({
      id,
      name: 'Bash',
      arguments: { command, description: 'Run the scripted command' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'Edit',
      arguments: { file_path: path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'Write',
      arguments: { file_path: path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'Read',
      arguments: { file_path: path },
    }),
    enterPlanMode: id => ({ id, name: 'EnterPlanMode', arguments: {} }),
    exitPlanMode: (id, plan) => ({
      id,
      name: 'ExitPlanMode',
      arguments: { plan },
    }),
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: 'AskUserQuestion',
      arguments: {
        questions: questions.map(withMultiSelect),
      },
    })),
    // ZCode 4.2.0 runs each child in the background: with its default `agentAlwaysBackgroundEnabled`, which LeapMux
    // keeps, the schema of the Agent tool has no `run_in_background`, and ZCode drops the field from a call. The
    // builder refuses a foreground request.
    spawnSubagent: (id, { description, prompt, background }) => {
      if (background === false)
        throw new Error('ZCode 4.2.0 always runs a child in the background; its Agent tool takes no foreground choice.')
      return {
        id,
        name: 'Agent',
        arguments: {
          description,
          prompt,
          subagent_type: 'general-purpose',
        },
      }
    },
    spawnSubagentBatch: null,
    // The SAME Bash tool, with the `run_in_background` flag of its runtime schema. ZCode refuses the flag in an
    // off-peak turn ("Idle-time tasks do not support background commands").
    backgroundBash: (id, command) => ({
      id,
      name: 'Bash',
      arguments: { command, description: 'Run the scripted command in the background', run_in_background: true },
    }),
    // ZCode 3.14.4's `TodoWrite` states the whole list as `todos`. Each item REQUIRES `priority` beside `content` and
    // `status`, and the tool parses the call with that schema before it stores the list. The schema has no
    // `activeForm`, so the tool would drop one.
    updateTodos: (id, steps) => ({
      id,
      name: 'TodoWrite',
      arguments: {
        todos: steps.map(({ step, status }) => ({
          content: step,
          status: acceptedTodoStatus('ZCode TodoWrite', BASE_TODO_STATUSES, status),
          priority: 'medium',
        })),
      },
    }),
    // No model tool ends a ZCode goal. After each goal turn a separate verification request decides it, and it reads
    // `{"passed": boolean, "reason": string, "nextAction": string}` (3.14.4).
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: 'mcp__node_repl__js',
      arguments: { code: source, title: 'Run the native script' },
    }),
    workflowTools: [ZCODE_TOOL.CreateWorkflow],
  },
  [AgentProvider.QODER]: {
    // Qoder's stream-json layer emits Anthropic-shaped messages. Its plan exit
    // reads the plan file and accepts no plan argument.
    bash: (id, command) => ({
      id,
      name: 'Bash',
      arguments: { command, description: 'Run the scripted command' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'Edit',
      arguments: { file_path: path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'Write',
      arguments: { file_path: path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'Read',
      arguments: { file_path: path },
    }),
    enterPlanMode: id => ({ id, name: 'EnterPlanMode', arguments: {} }),
    exitPlanMode: null,
    exitPlanModeFromFile: id => ({ id, name: 'ExitPlanMode', arguments: {} }),
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: 'AskUserQuestion',
      arguments: {
        questions: questions.map(withMultiSelect),
      },
    })),
    // Qoder 1.1.111 runs an Agent call that omits `run_in_background` in the background: the call returns "Async agent
    // launched successfully", and a task notification reports the end of the child to the parent in a turn of its own.
    // The existing Qoder specs rely on a parent that waits for its child, so the default here is the foreground.
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: 'Agent',
      arguments: {
        description,
        prompt,
        subagent_type: 'general-purpose',
        run_in_background: background ?? false,
      },
    }),
    spawnSubagentBatch: null,
    backgroundBash: (id, command) => ({
      id,
      name: 'Bash',
      arguments: { command, description: 'Run the scripted command in the background', run_in_background: true },
    }),
    // `WriteTodos` replaces the whole list. Its items take `description` and
    // `status` only -- the schema refuses every other key. Qoder CLI 1.1.65's
    // status enum also holds `cancelled` and `blocked`.
    updateTodos: (id, steps) => ({
      id,
      name: 'WriteTodos',
      arguments: {
        todos: steps.map(({ step, status }) => ({
          description: step,
          status: acceptedTodoStatus('Qoder CLI WriteTodos', CANCELLED_AND_BLOCKED_TODO_STATUSES, status),
        })),
      },
    }),
    createGoal: (id, objective) => ({
      id,
      name: 'CreateGoal',
      arguments: { objective },
    }),
    // `UpdateGoal` takes one status word: `complete` or `blocked`. Its schema
    // states no reason field, so the builder drops the one its caller holds.
    completeGoal: id => ({
      id,
      name: 'UpdateGoal',
      arguments: { status: 'complete' },
    }),
    blockGoal: id => ({
      id,
      name: 'UpdateGoal',
      arguments: { status: 'blocked' },
    }),
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: 'Workflow',
      arguments: { script: source },
    }),
    workflowTools: ['Workflow'],
  },
  [AgentProvider.COMMAND_CODE]: {
    bash: (id, command) => ({
      id,
      name: COMMAND_CODE_TOOL.ShellCommand,
      arguments: { command, description: 'Run the scripted command.' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'edit_file',
      arguments: { file_path: path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'write_file',
      arguments: { file_path: path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'read_file',
      arguments: { file_path: path },
    }),
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    askUserQuestion: null,
    spawnSubagent: (id, { description, prompt, agentType, background }) => ({
      id,
      name: COMMAND_CODE_TOOL.Agent,
      arguments: {
        description,
        prompt,
        subagent_type: agentType ?? 'general',
        run_in_background: background ?? false,
      },
    }),
    spawnSubagentBatch: null,
    backgroundBash: (id, command) => ({
      id,
      name: COMMAND_CODE_TOOL.ShellCommand,
      arguments: { command, description: 'Run the scripted background command.', run_in_background: true },
    }),
    updateTodos: null,
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: 'codemode',
      arguments: { code: source },
    }),
    workflowTools: null,
  },
  [AgentProvider.ANTIGRAVITY_CLI]: {
    bash: (id, command) => ({
      id,
      name: ANTIGRAVITY_TOOL.RunCommand,
      arguments: { CommandLine: command, WaitMsBeforeAsync: 1000, toolSummary: command },
    }),
    backgroundBash: (id, command) => ({
      id,
      name: ANTIGRAVITY_TOOL.RunCommand,
      arguments: { CommandLine: command, WaitMsBeforeAsync: 0, toolSummary: command },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: ANTIGRAVITY_TOOL.EditFile,
      arguments: { Path: path, Target: before, Replacement: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: ANTIGRAVITY_TOOL.WriteFile,
      arguments: { Path: path, Content: content, Overwrite: true },
    }),
    read: (id, path) => ({
      id,
      name: ANTIGRAVITY_TOOL.ReadFile,
      arguments: { Path: path },
    }),
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: ANTIGRAVITY_TOOL.AskQuestion,
      arguments: {
        questions: questions.map(question => ({
          question: question.question,
          options: question.options.map(option => option.label),
          is_multi_select: question.multiSelect,
        })),
      },
    })),
    spawnSubagent: (id, { description, prompt }) => ({
      id,
      name: ANTIGRAVITY_TOOL.InvokeSubagent,
      arguments: {
        TypeName: 'research',
        Role: description,
        Prompt: prompt,
        Model: 'inherit',
      },
    }),
    spawnSubagentBatch: null,
    updateTodos: (id, steps) => ({
      id,
      name: ANTIGRAVITY_TOOL.UpdateSteps,
      arguments: {
        steps: steps.map(item => ({
          title: item.step,
          status: antigravityStepStatus(acceptedTodoStatus(ANTIGRAVITY_TOOL.UpdateSteps, ANTIGRAVITY_TODO_STATUSES, item.status)),
        })),
      },
    }),
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({
      id,
      name: ANTIGRAVITY_TOOL.CallMcpTool,
      arguments: { ServerName: server, ToolName: tool, Arguments: input },
    }),
    // run_workflow runs a Python script. It returns the script's output in the same turn when the script ends within
    // WaitMsBeforeAsync, which agy caps at 10000 ms; a longer script runs in the background.
    codeExecution: (id, source) => ({
      id,
      name: ANTIGRAVITY_TOOL.RunWorkflow,
      arguments: { Description: 'Run one script', Script: source, WaitMsBeforeAsync: 10000 },
    }),
    workflowTools: [ANTIGRAVITY_TOOL.RunWorkflow],
  },
  [AgentProvider.MUSE_CODE]: {
    bash: (id, command) => ({
      id,
      name: MUSE_TOOL.Bash,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { command, description: 'Run the scripted command.' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: MUSE_TOOL.EditFile,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { path, find: before, replace: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: MUSE_TOOL.WriteFile,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { path, content },
    }),
    read: (id, path) => ({
      id,
      name: MUSE_TOOL.ReadFile,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { path },
    }),
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    // The model tool's own snake-case count domain differs from the MSP
    // selection record the control request carries. Explicit counts replace
    // the defaults of the omitted form, and every count must name a number of
    // options the tool can actually select.
    askUserQuestion: questionBuilder((id, questions) => {
      if (questions.length < 1 || questions.length > 3)
        throw new Error('The native Muse question tool takes one to three questions.')
      return {
        id,
        name: MUSE_TOOL.RequestUserInput,
        namespace: MUSE_TOOL_NAMESPACE,
        arguments: {
          questions: questions.map((question, index) => {
            if (question.options.length < 2 || question.options.length > 3)
              throw new Error('The native Muse question tool takes two to three options per question.')
            if (!question.multiSelect) {
              if (question.minimumSelections !== undefined || question.maximumSelections !== undefined)
                throw new Error('The native Muse single-selection question states no counts.')
              return {
                id: `question-${index + 1}`,
                header: question.header,
                question: question.question,
                options: question.options.map(option => ({
                  label: option.label,
                  description: option.description,
                  ...(option.preview
                    ? {
                        preview: { format: 'markdown', content: option.preview },
                      }
                    : {}),
                })),
              }
            }
            const minimum = question.minimumSelections ?? 1
            const maximum = question.maximumSelections ?? question.options.length
            for (const [word, count] of [
              ['minimum', minimum],
              ['maximum', maximum],
            ] as const) {
              if (!Number.isSafeInteger(count) || count < 1 || count > question.options.length)
                throw new Error(`The native Muse selection ${word} must be a whole number of the options: ${String(count)}`)
            }
            if (maximum < minimum)
              throw new Error('The native Muse selection maximum cannot fall below its minimum.')
            return {
              id: `question-${index + 1}`,
              header: question.header,
              question: question.question,
              // The multiple-selection form carries no option preview.
              options: question.options.map(option => ({ label: option.label, description: option.description })),
              selection: { mode: 'multiple', min_selections: minimum, max_selections: maximum },
            }
          }),
        },
      }
    }, true),
    // Muse 1.4.4 offers no model tool that spawns an addressable child session: children run
    // only inside `workflow` scripts through host.agent(), whose fold carries no child session.
    spawnSubagent: null,
    spawnSubagentBatch: null,
    backgroundBash: (id, command) => ({
      id,
      name: MUSE_TOOL.Bash,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { command, description: 'Run the scripted background command.', yield_time_ms: 0 },
    }),
    updateTodos: (id, steps) => ({
      id,
      name: MUSE_TOOL.WriteTodos,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: {
        todos: steps.map(step => ({
          text: step.step,
          status: acceptedTodoStatus('Muse Code write_todos', MUSE_TODO_STATUSES, step.status),
        })),
      },
    }),
    createGoal: (id, objective) => ({
      id,
      name: MUSE_TOOL.CreateGoal,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { objective },
    }),
    completeGoal: id => ({
      id,
      name: MUSE_TOOL.UpdateGoal,
      namespace: MUSE_TOOL_NAMESPACE,
      arguments: { status: 'complete' },
    }),
    blockGoal: (id, reason) => {
      requireReason('Muse Code update_goal', reason)
      return {
        id,
        name: MUSE_TOOL.UpdateGoal,
        namespace: MUSE_TOOL_NAMESPACE,
        arguments: { status: 'blocked' },
      }
    },
    // Muse ignores the response namespace. Its full registered MCP ID selects the server and tool.
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    // The proved native workflow source executor. The script reaches the tool
    // byte-exact; only the display name is ours.
    codeExecution: (id, source) => {
      if (!id.trim() || !source.trim())
        throw new Error('The native Muse workflow call requires a call ID and source.')
      return {
        id,
        name: MUSE_TOOL.Workflow,
        namespace: MUSE_TOOL_NAMESPACE,
        arguments: { name: 'Native code', script: source },
      }
    },
    workflowTools: [MUSE_TOOL.Workflow],
  },
  [AgentProvider.DEVIN]: {
    // Read off the tool schemas in the model request of Devin 3000.17.20.
    bash: (id, command) => ({
      id,
      name: 'exec',
      arguments: { command },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: 'edit',
      arguments: { file_path: path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: 'write',
      arguments: { file_path: path, content },
    }),
    read: (id, path) => ({
      id,
      name: 'read',
      arguments: { file_path: path },
    }),
    // Only the user selects the Plan mode. Devin offers the model no tool that enters it.
    enterPlanMode: null,
    exitPlanMode: null,
    // Devin reads the plan from the file whose path it states in the system text of the Plan mode.
    exitPlanModeFromFile: id => ({ id, name: 'exit_plan_mode', arguments: {} }),
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: 'ask_user_question',
      arguments: {
        questions: questions.map(({ question, header, options, multiSelect }) => ({
          question,
          header,
          options: options.map(({ label, description }) => ({ label, description })),
          multi_select: multiSelect ?? false,
        })),
      },
    })),
    // The foreground is the native default.
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: DEVIN_TOOL.RunSubagent,
      arguments: {
        title: description,
        task: prompt,
        profile: 'subagent_general',
        is_background: background ?? false,
      },
    }),
    spawnSubagentBatch: null,
    // A timeout of zero moves the command to the background at once.
    backgroundBash: (id, command) => ({
      id,
      name: 'exec',
      arguments: { command, timeout: 0 },
    }),
    updateTodos: (id, steps) => ({
      id,
      name: 'todo_write',
      arguments: {
        todos: steps.map(step => ({
          content: step.step,
          status: acceptedTodoStatus('Devin todo_write', BASE_TODO_STATUSES, step.status),
        })),
      },
    }),
    // Only the user starts a goal.
    createGoal: null,
    completeGoal: id => ({
      id,
      name: 'update_goal',
      arguments: { status: 'complete', summary: 'The scripted goal is complete.' },
    }),
    blockGoal: (id, reason) => ({
      id,
      name: 'update_goal',
      arguments: {
        status: 'blocked',
        summary: requireReason('Devin update_goal', reason),
      },
    }),
    mcpTool: (id, { server, tool, input }) => ({
      id,
      name: 'mcp_call_tool',
      arguments: { server_name: server, tool_name: tool, arguments: input },
    }),
    codeExecution: (id, source) => ({
      id,
      name: 'scripted_tools',
      arguments: { script: source },
    }),
    // The script tool runs several subagents in one script.
    workflowTools: ['scripted_tools'],
  },
  // The private Hermes profile turns its tool search off, so the model calls every tool by its own name.
  [AgentProvider.DEEPSEEK_HARNESS]: {
    bash: (id, command) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Bash,
      arguments: { command, description: 'Run the scripted command.' },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Edit,
      arguments: { file_path: path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Write,
      arguments: { file_path: path, content },
    }),
    read: (id, path) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Read,
      arguments: { file_path: path },
    }),
    enterPlanMode: null,
    exitPlanMode: (id, plan) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.ExitPlanMode,
      arguments: { plan },
    }),
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.AskUserQuestion,
      arguments: {
        questions: questions.map(({ multiSelect, ...question }, index) => ({ id: `question-${index + 1}`, ...question, multi_select: multiSelect ?? false })),
      },
    })),
    spawnSubagent: (id, { description, prompt, background }) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Subagent,
      arguments: { description, prompt, run_in_background: background ?? true },
    }),
    spawnSubagentBatch: null,
    backgroundBash: (id, command) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Bash,
      arguments: { command, description: 'Run the scripted background command.', run_in_background: true },
    }),
    updateTodos: (id, steps) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.TodoWrite,
      arguments: {
        todos: steps.map(step => ({
          content: step.step,
          status: acceptedTodoStatus('DeepSeek Harness TodoWrite', BASE_TODO_STATUSES, step.status),
        })),
      },
    }),
    // update_goal requires the goal ID and the revision that get_goal returns, which the operations here cannot carry:
    // `deepseekHarnessUpdateGoalToolCall` states that call.
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: DEEPSEEK_HARNESS_TOOL.Workflow,
      arguments: {
        script: source,
        meta: { name: 'native-code', description: 'Run the scripted native source.' },
      },
    }),
    workflowTools: [DEEPSEEK_HARNESS_TOOL.Workflow],
  },
  [AgentProvider.HERMES]: {
    bash: (id, command) => ({
      id,
      name: HERMES_TOOL.Terminal,
      arguments: { command },
    }),
    edit: (id, { path, before, after }) => ({
      id,
      name: HERMES_TOOL.Patch,
      arguments: { path, old_string: before, new_string: after },
    }),
    write: (id, { path, content }) => ({
      id,
      name: HERMES_TOOL.WriteFile,
      arguments: { path, content },
    }),
    read: (id, path) => ({
      id,
      name: HERMES_TOOL.ReadFile,
      arguments: { path },
    }),
    // Hermes plans through its `/plan` command, which gives the model an instruction and no tool.
    enterPlanMode: null,
    exitPlanMode: null,
    exitPlanModeFromFile: null,
    askUserQuestion: questionBuilder((id, questions) => ({
      id,
      name: HERMES_TOOL.Clarify,
      arguments: {
        questions: questions.map(question => ({
          question: question.question,
          choices: question.options.map(option => option.label),
          multi_select: question.multiSelect ?? false,
        })),
      },
    })),
    spawnSubagent: (id, request) => hermesDelegateToolCall(id, [request]),
    spawnSubagentBatch: hermesDelegateToolCall,
    backgroundBash: (id, command) => ({
      id,
      name: HERMES_TOOL.Terminal,
      arguments: { command, background: true },
    }),
    updateTodos: (id, steps) => ({
      id,
      name: HERMES_TOOL.TodoList,
      arguments: {
        todos: steps.map((step, index) => ({
          id: String(index + 1),
          content: step.step,
          status: acceptedTodoStatus('Hermes todo_list', BASE_TODO_STATUSES, step.status),
        })),
      },
    }),
    // A goal of Hermes starts from its `/goal` command, and a judge model ends it.
    createGoal: null,
    completeGoal: null,
    blockGoal: null,
    mcpTool: (id, { server, tool, input }) => ({ id, name: `mcp__${server}__${tool}`, arguments: input }),
    codeExecution: (id, source) => ({
      id,
      name: HERMES_TOOL.ExecuteCode,
      arguments: { code: source },
    }),
    workflowTools: [HERMES_TOOL.DelegateTask],
  },
} as const satisfies Record<Exclude<AgentProvider, AgentProvider.UNSPECIFIED>, ProviderToolVocabulary>

function vocabulary(provider: AgentProvider): ProviderToolVocabulary {
  const entry = (TOOL_VOCABULARY as Record<number, ProviderToolVocabulary | undefined>)[provider]
  if (!entry)
    throw new Error(`No tool vocabulary for AgentProvider ${provider}`)
  return entry
}

function requireBuilder<T>(builder: T | null, provider: AgentProvider, operation: string): T {
  if (!builder)
    throw new Error(`AgentProvider ${provider} has no ${operation} builder in this table`)
  return builder
}

/** A shell command, in the provider's own shell tool. */
export function bashToolCall(provider: AgentProvider, id: string, command: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).bash, provider, 'shell')(id, command)
}

/** A single-hunk file edit, in the provider's own edit tool. */
export function editToolCall(provider: AgentProvider, id: string, request: EditRequest): MockModelToolCall {
  return requireBuilder(vocabulary(provider).edit, provider, 'edit')(id, request)
}

/** Run a command in the background, which opens a SHELL row in the registry. */
export function backgroundBashToolCall(provider: AgentProvider, id: string, command: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).backgroundBash, provider, 'background shell')(id, command)
}

/** Copilot reports this asynchronous shell through a completion notice, with no shell registry row. */
export function copilotAsyncBashToolCall(id: string, command: string): MockModelToolCall {
  const call = bashToolCall(AgentProvider.GITHUB_COPILOT, id, command)
  return {
    ...call,
    arguments: { ...call.arguments, description: 'Run the scripted background command', mode: 'async' },
  }
}

/** Spawn a subagent, in the provider's own tool. */
export function spawnSubagentToolCall(provider: AgentProvider, id: string, request: SubagentRequest): MockModelToolCall {
  return requireBuilder(vocabulary(provider).spawnSubagent, provider, 'subagent spawn')(id, request)
}

/** Spawn several subagents in one native call, which runs them at the same time. */
export function spawnSubagentBatchToolCall(provider: AgentProvider, id: string, requests: readonly SubagentRequest[]): MockModelToolCall {
  return requireBuilder(vocabulary(provider).spawnSubagentBatch, provider, 'subagent batch spawn')(id, requests)
}

export function updateTodosToolCall(provider: AgentProvider, id: string, steps: TodoStep[]): MockModelToolCall {
  return requireBuilder(vocabulary(provider).updateTodos, provider, 'to-do list update')(id, steps)
}

/** One incremental call of Pi's native todo extension. */
export function piTodoToolCall(callId: string, request: PiTodoRequest): MockModelToolCall {
  return {
    id: callId,
    name: PI_TOOL.Todo,
    arguments: { ...request },
  }
}

/** Run the installed Pi subagents extension with its native workflow script field. */
export function piWorkflowToolCall(id: string, script: string): MockModelToolCall {
  return {
    id,
    name: 'SubagentWorkflow',
    arguments: { script },
  }
}

/** Match the installed Pi 0.99.1 direct tool catalog. */
function piNativeMcpToolName(server: string, tool: string): string {
  const name = `mcp__${server}__${tool}`.replace(/[^\w-]/g, '_')
  if (name.length <= 64)
    return name
  const hash = createHash('sha256').update(`${server}\0${tool}`).digest('hex').slice(0, 8)
  return `${name.slice(0, 55)}_${hash}`
}

/** Call one of Pi's built-in MCP resource tools. */
export function piMcpResourceToolCall(id: string, request: { operation: 'list' | 'templates' | 'read', server: string, uri?: string }): MockModelToolCall {
  if (!id || !request.server || (request.operation === 'read' && !request.uri))
    throw new Error('A native Pi resource call requires a call ID, server, and a URI for a read.')
  const names = { list: 'list_mcp_resources', templates: 'list_mcp_resource_templates', read: 'read_mcp_resource' }
  return {
    id,
    name: names[request.operation],
    arguments: {
      server: request.server,
      ...(request.operation === 'read'
        ? { uri: request.uri }
        : {}),
    },
  }
}

/** Run a script through Pi's built-in codemode tool. */
export function piCodemodeToolCall(id: string, code: string): MockModelToolCall {
  return {
    id,
    name: 'codemode',
    arguments: { code },
  }
}

/** Script the provider's native code executor without changing its source text. */
export function codeExecutionToolCall(provider: AgentProvider, id: string, source: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).codeExecution, provider, 'audited native code executor')(id, source)
}

/** The names of the native workflow tools of `provider`. A provider that the suite knows no workflow tool of has none. */
export function workflowToolNames(provider: AgentProvider): readonly string[] {
  return vocabulary(provider).workflowTools ?? []
}

/**
 * The name of each native workflow tool that a provider of the table offers.
 * A provider with no workflow support must offer none of them, so a check of its catalog reads the whole list, as
 * {@link catalogWorkflowToolNames} narrows it for that provider.
 */
export const WORKFLOW_TOOL_NAMES: readonly string[] = [
  ...new Set(Object.values(TOOL_VOCABULARY).flatMap(entry => entry.workflowTools ?? [])),
].sort()

/**
 * The names of the shell and file tools of `provider`, as the builders of the table call them.
 * A provider gives no workflow its shell or file tool, so such a name is never a workflow tool of that provider.
 */
function shellAndFileToolNames(provider: AgentProvider): ReadonlySet<string> {
  const entry = vocabulary(provider)
  const id = 'catalog-name-probe'
  const path = '/catalog-name-probe.txt'
  return new Set([
    entry.bash?.(id, 'true'),
    entry.backgroundBash?.(id, 'true'),
    entry.read?.(id, path),
    entry.write?.(id, { path, content: 'probe' }),
    entry.edit?.(id, { path, before: 'probe', after: 'probe2' }),
  ].flatMap(call => call
    ? [call.name]
    : []))
}

/**
 * The workflow tool names that a check of the model catalog of `provider` looks for: its own workflow tools, and
 * each workflow tool name of another provider that `provider` gives none of its shell and file tools.
 */
export function catalogWorkflowToolNames(provider: AgentProvider): readonly string[] {
  const own = workflowToolNames(provider)
  const shellAndFile = shellAndFileToolNames(provider)
  return WORKFLOW_TOOL_NAMES.filter(name => own.includes(name) || !shellAndFile.has(name))
}

/** Invoke the disposable Pi extension that requests a native multiline editor. */
export function piEditorProbeToolCall(id: string): MockModelToolCall {
  return { id, name: 'editor_probe', arguments: {} }
}

/** Start a session goal from the model's side, in the provider's own tool. */
export function createGoalToolCall(provider: AgentProvider, id: string, objective: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).createGoal, provider, 'goal creation')(id, objective)
}

/** Mark the session goal complete, in the provider's own tool. */
export function completeGoalToolCall(provider: AgentProvider, id: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).completeGoal, provider, 'goal completion')(id)
}

/** One call of a Model Context Protocol tool, in the provider's own shape. */
export function mcpToolCall(provider: AgentProvider, id: string, request: McpToolRequest): MockModelToolCall {
  return requireBuilder(vocabulary(provider).mcpTool, provider, 'MCP tool')(id, request)
}

/**
 * Ask for an environment secret through OpenCode's experimental `request_secret` tool, which OpenCode offers only with
 * its `env_secrets` flag. `name` is an uppercase POSIX identifier, which the tool requires.
 */
export function opencodeRequestSecretToolCall(id: string, name: string, reason: string): MockModelToolCall {
  if (!/^[A-Z_][A-Z0-9_]*$/.test(name))
    throw new Error(`The OpenCode secret request needs an uppercase POSIX name, not ${JSON.stringify(name)}.`)
  return {
    id,
    name: 'request_secret',
    arguments: { name, reason },
  }
}

/**
 * One TaskCreate call of the Task family. Each provider of the family takes a subject and a description, and Claude
 * Code and Command Code also take the present-continuous text that a running task shows.
 */
function taskFamilyCreateCall(name: string, id: string, task: { subject: string, description: string, activeForm?: string | undefined }): MockModelToolCall {
  if (task.subject.trim() === '' || task.description.trim() === '')
    throw new Error(`The native ${name} call requires a nonempty subject and description.`)
  return {
    id,
    name,
    arguments: {
      subject: task.subject,
      description: task.description,
      ...(task.activeForm === undefined
        ? {}
        : { activeForm: task.activeForm }),
    },
  }
}

/** One TaskUpdate call of the Task family, which changes the status of one task by its native ID. */
function taskFamilyUpdateCall(name: string, id: string, taskId: string, status: TaskFamilyStatus): MockModelToolCall {
  if (taskId.trim() === '')
    throw new Error(`The native ${name} call requires the ID of its task.`)
  return {
    id,
    name,
    arguments: { taskId, status },
  }
}

/**
 * Create one Claude Code task (2.1.289); its result states the task ID. Claude Code offers the Task family, as
 * TaskCreate, TaskGet, TaskList and TaskUpdate, only under the conditions that the Claude `updateTodos` entry states.
 */
export function claudeTaskCreateToolCall(id: string, subject: string, description: string, activeForm?: string): MockModelToolCall {
  return taskFamilyCreateCall('TaskCreate', id, { subject, description, activeForm })
}

/** Change one Claude Code task by its native ID. The schema takes `deleted` beside the three list statuses. */
export function claudeTaskUpdateToolCall(id: string, taskId: string, status: TaskFamilyStatus): MockModelToolCall {
  return taskFamilyUpdateCall('TaskUpdate', id, taskId, status)
}

/** Mark the session goal blocked with reason, in the provider's own tool. */
export function blockGoalToolCall(provider: AgentProvider, id: string, reason: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).blockGoal, provider, 'goal block')(id, reason)
}

/** A whole-file write, in the provider's own write tool. */
export function writeToolCall(provider: AgentProvider, id: string, request: WriteRequest): MockModelToolCall {
  return requireBuilder(vocabulary(provider).write, provider, 'write')(id, request)
}

/** Copilot sends its apply-patch grammar as raw custom-tool input. */
export function copilotApplyPatchToolCall(id: string, patch: string): MockModelToolCall {
  return { id, name: COPILOT_TOOL.ApplyPatch, input: patch }
}

/** A file read, in the provider's own read tool. */
export function readToolCall(provider: AgentProvider, id: string, path: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).read, provider, 'read')(id, path)
}

export function zcodeReadRangeToolCall(id: string, path: string, range: { offset: number, limit: number }): MockModelToolCall {
  if (!Number.isSafeInteger(range.offset) || range.offset < 0 || !Number.isSafeInteger(range.limit) || range.limit < 1)
    throw new Error('The native ZCode Read range requires a nonnegative integer offset and a positive integer limit.')
  const call = readToolCall(AgentProvider.ZCODE, id, path)
  return {
    ...call,
    arguments: { ...call.arguments, offset: range.offset, limit: range.limit },
  }
}

/** Codex reads image bytes with view_image, not a shell command. */
export function codexViewImageToolCall(id: string, path: string): MockModelToolCall {
  return codexExecToolCall(
    id,
    `const result = await tools.view_image({ path: ${JSON.stringify(path)} })\nimage(result.image_url)`,
  )
}

/** Request Codex's native approval before a scripted shell command runs. */
export function codexEscalatedCommandToolCall(id: string, command: string): MockModelToolCall {
  return codexCommandCall(id, { cmd: command, sandbox_permissions: 'require_escalated', justification: 'Run the scripted approval test.' })
}

/**
 * Wait for ZCode MCP servers that still connect.
 *
 * ZCode 4.2.0 connects MCP servers in the background, so the first model request of a session can lack their tools.
 * Its `WaitForMcpServers` tool waits up to 5 seconds while a server in `servers` still connects, and the next request
 * of the same turn lists the tools of each server that connected. The tool needs no approval.
 */
export function zcodeWaitForMcpServersToolCall(id: string, servers: readonly string[]): MockModelToolCall {
  if (servers.length === 0 || servers.some(server => server.trim() === ''))
    throw new Error('A ZCode MCP wait needs the name of each server that it waits for.')
  return {
    id,
    name: 'WaitForMcpServers',
    arguments: {
      servers: [...servers],
    },
  }
}

/** ZCode's installed Node tool returns emitted PNG bytes as a native image result. */
export function zcodeNodeImageToolCall(id: string, base64: string, label: string): MockModelToolCall {
  return {
    id,
    name: 'mcp__node_repl__js',
    arguments: {
      code: `nodeRepl.write(${JSON.stringify(label)}); await nodeRepl.emitImage({ base64: ${JSON.stringify(base64)}, mimeType: 'image/png' })`,
      title: `Show ${label}`,
    },
  }
}

/** Load one Claude Code skill through its native tool. */
export function claudeSkillToolCall(id: string, skill: string): MockModelToolCall {
  return {
    id,
    name: 'Skill',
    arguments: { skill },
  }
}

/** Load the bundled skill that the installed ZCode CreateWorkflow tool requires. */
export function zcodeWorkflowSkillToolCall(id: string): MockModelToolCall {
  return {
    id,
    name: 'Skill',
    arguments: { skill: 'dynamic-workflows' },
  }
}

/** Start a named ZCode workflow with an inline TypeScript script. */
export function zcodeCreateWorkflowToolCall(id: string, name: string, script: string): MockModelToolCall {
  return {
    id,
    name: 'CreateWorkflow',
    arguments: { name, script },
  }
}

/** Read the exact native ZCode workflow result without another execution. */
export function zcodeGetWorkflowRunToolCall(id: string, runId: string): MockModelToolCall {
  if (typeof id !== 'string' || !id.trim() || id.includes('\0') || typeof runId !== 'string' || !runId.trim() || runId.includes('\0'))
    throw new Error('The native ZCode workflow query requires a call ID and run ID.')
  return {
    id,
    name: 'GetWorkflowRun',
    arguments: { run_id: runId },
  }
}

/**
 * The question in Claude's own fields. `multiSelect` is required by Claude's schema, so state it rather than omit it.
 */
function withMultiSelect(question: QuestionRequest): Record<string, unknown> {
  return { ...question, multiSelect: question.multiSelect ?? false }
}

/** Ask the user to choose, in the provider's own tool. */
function ohMyPiEscapeMarkup(value: string): string {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')
}

/** One native HTML ask call, including forms with defaults or optional fields. */
export function ohMyPiAskFormToolCall(id: string, html: string, instruction = 'Complete the form'): MockModelToolCall {
  if (!id.trim() || !html.trim() || !instruction.trim())
    throw new Error('An Oh My Pi form call requires a call ID, HTML, and an instruction.')
  return {
    id,
    name: OH_MY_PI_TOOL.Ask,
    arguments: { i: instruction, html },
  }
}

function ohMyPiQuestionForm(questions: QuestionRequest[]): string {
  return `<form>${questions.map((question, index) => {
    const name = `q${index + 1}`
    const title = question.header || question.question
    const caption = title === question.question
      ? ''
      : `<p>${ohMyPiEscapeMarkup(question.question)}</p>`
    const controls = question.options.length === 0
      ? `<input type="text" name="${name}" required>`
      : question.options.map((option, optionIndex) => {
          const type = question.multiSelect ? 'checkbox' : 'radio'
          const value = ohMyPiEscapeMarkup(option.label).replace(/\r/g, '&#13;').replace(/\n/g, '&#10;')
          return `<label><input type="${type}" name="${name}" value="${value}"${optionIndex === 0
            ? ' required'
            : ''}><strong>${ohMyPiEscapeMarkup(option.label)}</strong>${option.description
            ? ` <span>${ohMyPiEscapeMarkup(option.description)}</span>`
            : ''}${option.preview
            ? ` <pre>${ohMyPiEscapeMarkup(option.preview)}</pre>`
            : ''}</label>`
        }).join('')
    return `<fieldset><legend>${ohMyPiEscapeMarkup(title)}</legend>${caption}${controls}</fieldset>`
  }).join('')}</form>`
}

export function askUserQuestionToolCall(provider: AgentProvider, id: string, questions: QuestionRequest[]): MockModelToolCall {
  const builder = requireBuilder(vocabulary(provider).askUserQuestion, provider, 'ask user question')
  if (!builder.supportsSelectionLimits && questions.some(question => question.minimumSelections !== undefined || question.maximumSelections !== undefined))
    throw new Error(`AgentProvider ${provider} question builder accepts no explicit selection counts`)
  return builder.build(id, questions)
}

/** Enter plan mode, in the provider's own tool. */
export function enterPlanModeToolCall(provider: AgentProvider, id: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).enterPlanMode, provider, 'enter plan mode')(id)
}

/** Leave plan mode and raise the plan for approval. */
export function exitPlanModeToolCall(provider: AgentProvider, id: string, plan: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).exitPlanMode, provider, 'exit plan mode')(id, plan)
}

/** Leave plan mode and raise the plan file that the model wrote, offering choices. */
export function exitPlanModeFromFileToolCall(provider: AgentProvider, id: string): MockModelToolCall {
  return requireBuilder(vocabulary(provider).exitPlanModeFromFile, provider, 'exit plan mode from a plan file')(id)
}

/**
 * Start one JavaScript cell of Grok Build in the background. On the daemon route of Grok Build 2.0, such a cell is a
 * workflow run: each `host.agent` call of the cell starts one agent of the run.
 */
export function grokBackgroundExecuteToolCall(id: string, code: string): MockModelToolCall {
  return {
    id,
    name: 'Execute',
    arguments: { code, background: true },
  }
}

/**
 * One change of status in Oh My Pi's todo tool (omp 18.6.0). The tool addresses a task by its verbatim text, and it
 * refuses a task ID.
 *
 * - `start`: the task becomes in_progress, and omp moves any other in_progress task back to pending.
 * - `done`: the task becomes completed.
 * - `drop`: the task becomes abandoned.
 * - `block`: the task becomes blocked, and the reason becomes its blocker note.
 *
 * After each change, omp makes the first pending task in_progress when no task is.
 */
export type OhMyPiTodoOperation
  = | { op: 'start' | 'done' | 'drop', task: string }
    | { op: 'block', task: string, reason: string }

/** One call of Oh My Pi's todo tool that changes the status of one task. */
export function ohMyPiTodoToolCall(id: string, operation: OhMyPiTodoOperation): MockModelToolCall {
  if (operation.task.trim() === '')
    throw new Error('The native Oh My Pi todo operation requires the verbatim text of its task.')
  if (operation.op === 'block')
    requireReason('Oh My Pi todo block', operation.reason)
  return {
    id,
    name: 'todo',
    arguments: { ...operation },
  }
}

/**
 * The native yield tool sends the child's report to its parent through data.
 * It also ends the child run.
 * Oh My Pi offers it only to a subagent.
 */
export function ohMyPiYieldToolCall(id: string, report: string): MockModelToolCall {
  return {
    id,
    name: 'yield',
    arguments: { data: report },
  }
}

/**
 * Whether this table supplies a builder for one operation.
 */
export function hasToolFor(provider: AgentProvider, operation: keyof ProviderToolVocabulary): boolean {
  return vocabulary(provider)[operation] !== null
}

/** Create one native Command Code task. */
export function commandCodeTaskCreateToolCall(id: string, subject: string, description: string, activeForm?: string): MockModelToolCall {
  return taskFamilyCreateCall(COMMAND_CODE_TOOL.TaskCreate, id, { subject, description, activeForm })
}

/** Change one native Command Code task by its actual ID. */
export function commandCodeTaskUpdateToolCall(id: string, taskId: string, status: TaskFamilyStatus): MockModelToolCall {
  return taskFamilyUpdateCall(COMMAND_CODE_TOOL.TaskUpdate, id, taskId, status)
}

/** Ask the native Command Code runtime to load its deferred tool schemas. */
export function commandCodeLoadToolsToolCall(id: string, query: string, maxResults?: number): MockModelToolCall {
  return {
    id,
    name: 'search_tools',
    arguments: {
      query,
      ...(maxResults === undefined
        ? {}
        : { max_results: maxResults }),
    },
  }
}

/**
 * Start one Hermes subagent for each request, in one `delegate_task` call.
 *
 * The goal of a task is the whole first message of the child and the title of its registry row. So it starts with the
 * description and holds the prompt. Hermes refuses a goal below ten characters. Every child runs in the
 * background, so a request for the foreground is a script that the native tool cannot honor.
 */
export function hermesDelegateToolCall(id: string, requests: readonly SubagentRequest[]): MockModelToolCall {
  if (requests.some(request => request.background === false))
    throw new Error('Hermes starts every subagent in the background.')
  return {
    id,
    name: HERMES_TOOL.DelegateTask,
    arguments: {
      tasks: requests.map(({ description, prompt }) => ({ goal: `${description}: ${prompt}` })),
    },
  }
}

/**
 * The capture source that reads the goal ID from the result of DeepSeek Harness's get_goal, whose text is the compact
 * JSON `{"goal":{"id":...,"revision":...},...}` (dsh-tool-goal 0.2.0-rc.2). A later update_goal states the ID as the
 * `{{goalId}}` placeholder of a step with this capture.
 */
export const DEEPSEEK_HARNESS_GOAL_ID_CAPTURE = '"goal":\\{"id":"([^"]+)"'

/** Read the current DeepSeek Harness goal, with the ID and the revision that update_goal requires. */
export function deepseekHarnessGetGoalToolCall(id: string): MockModelToolCall {
  return { id, name: 'get_goal', arguments: {} }
}

/** How a DeepSeek Harness update_goal call ends a goal. A blocked goal states its blocking condition. */
export type DeepseekHarnessGoalEnd = { action: 'complete' } | { action: 'blocked', reason: string }

/**
 * End the DeepSeek Harness goal through update_goal (dsh-tool-goal 0.2.0-rc.2), which compares the goal ID and the
 * revision that get_goal returned before it changes the goal.
 *
 * - The revision must be a number, so a capture placeholder cannot state it. A goal that LeapMux set and did not edit
 *   is at revision 1.
 * - In an automatic goal round, the tool refuses `blocked` before the third consecutive round.
 */
export function deepseekHarnessUpdateGoalToolCall(id: string, goal: { goalId: string, revision: number }, end: DeepseekHarnessGoalEnd): MockModelToolCall {
  if (goal.goalId.trim() === '' || goal.goalId !== goal.goalId.trim() || !Number.isSafeInteger(goal.revision) || goal.revision < 1)
    throw new Error('The native DeepSeek Harness update_goal call requires a goal ID and a positive integer revision.')
  return {
    id,
    name: 'update_goal',
    arguments: {
      goal_id: goal.goalId,
      revision: goal.revision,
      action: end.action,
      ...(end.action === 'blocked'
        ? {
            blocked_reason: requireReason('DeepSeek Harness update_goal', end.reason),
          }
        : {}),
    },
  }
}

/** Read an image through the native Deepseek Harness image tool. */
export function deepseekHarnessReadImageToolCall(id: string, path: string): MockModelToolCall {
  return {
    id,
    name: DEEPSEEK_HARNESS_TOOL.ReadImage,
    arguments: { file_path: path },
  }
}

/** Request the exact wider native sandbox permission through Deepseek Harness. */
export function deepseekHarnessEscalatedBashToolCall(id: string, command: string, justification: string): MockModelToolCall {
  return {
    id,
    name: DEEPSEEK_HARNESS_TOOL.Bash,
    arguments: {
      command,
      description: 'Run the scripted command.',
      sandbox_permissions: 'danger-full-access',
      justification,
    },
  }
}

/** Run native code that can call the registered DeepSeek tools. */
export function deepseekHarnessRunCodeToolCall(id: string, source: string): MockModelToolCall {
  if (typeof id !== 'string' || !id.trim() || typeof source !== 'string' || !source.trim())
    throw new Error('The native DeepSeek code call requires a nonempty call ID and source.')
  return {
    id,
    name: DEEPSEEK_HARNESS_TOOL.RunCode,
    arguments: { description: 'Read the native MCP value.', code: source },
  }
}

/** Write the plan whose file Antigravity presents for approval. */
export function writeAntigravityPlan(path: string, text: string): MockModelToolCall {
  return {
    id: 'antigravity-plan-write',
    name: ANTIGRAVITY_TOOL.WriteFile,
    arguments: {
      Path: path,
      Content: text,
      Overwrite: true,
      ArtifactMetadata: { Summary: 'Implementation plan', UserFacing: true, RequestFeedback: true },
    },
  }
}

/**
 * Run an Antigravity workflow script. Each `agent()` of the script starts a workflow agent in a cascade of its own.
 * `cwd` sets the working directory of the script.
 */
export function antigravityRunWorkflowToolCall(id: string, { description, script, cwd }: { description: string, script: string, cwd: string }): MockModelToolCall {
  return {
    id,
    name: ANTIGRAVITY_TOOL.RunWorkflow,
    arguments: { Description: description, Script: script, Cwd: cwd },
  }
}

/**
 * Act on an Antigravity background task, such as a running workflow. `taskId` can be a `{{name}}` placeholder that a
 * step's `captures` fills from the result of the call that started the task.
 */
export function antigravityManageTaskToolCall(id: string, action: 'status' | 'list' | 'kill', taskId: string): MockModelToolCall {
  return {
    id,
    name: ANTIGRAVITY_TOOL.ManageTask,
    arguments: { Action: action, TaskId: taskId },
  }
}

/**
 * The capture that reads the id of the background task that an Antigravity call started, from the result that the
 * language server returns for it: `Tool is running as a background task with task id: <cascade>/task-<step>`.
 */
export const ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE = 'background task with task id: (\\S+/task-\\d+)'

/** End an Antigravity workflow agent with its result, which the workflow script receives from `await agent(...)`. */
export function antigravityFinishToolCall(id: string, result: string): MockModelToolCall {
  return {
    id,
    name: ANTIGRAVITY_TOOL.Finish,
    arguments: { result },
  }
}

/** Deliver a native Antigravity agent message to one conversation. */
export function antigravitySendMessageToolCall(id: string, recipient: string, message: string): MockModelToolCall {
  return {
    id,
    name: ANTIGRAVITY_TOOL.SendMessage,
    arguments: { Recipient: recipient, Message: message },
  }
}

/**
 * The arguments of one action of the Antigravity `swarm` tool, which the coordinator of a native swarm calls, and a
 * worker that adds a helper:
 *
 * - `title` titles the swarm.
 * - `add` starts a worker in a conversation of its own. The language server posts `brief` to the swarm's board and
 *   delivers it in the worker's first message, so a scenario marker in `brief` routes the worker's turns.
 * - `kill` ends the worker `name`.
 */
export type AntigravitySwarmArguments
  = | { action: typeof ANTIGRAVITY_SWARM_ACTION.Title, title: string }
    | { action: typeof ANTIGRAVITY_SWARM_ACTION.Add, name: string, brief: string }
    | { action: typeof ANTIGRAVITY_SWARM_ACTION.Kill, name: string }

/** Act on the native swarm of an Antigravity coordinator. */
export function antigravitySwarmToolCall(id: string, request: AntigravitySwarmArguments): MockModelToolCall {
  return {
    id,
    name: ANTIGRAVITY_TOOL.Swarm,
    arguments: { ...request },
  }
}

/** Post to the board of a native Antigravity swarm, to the whole board or to one channel. */
export function antigravityPostMessageToolCall(id: string, request: { text: string, channel?: string }): MockModelToolCall {
  return {
    id,
    name: ANTIGRAVITY_TOOL.PostMessage,
    arguments: {
      text: request.text,
      ...(request.channel === undefined
        ? {}
        : { channel: request.channel }),
    },
  }
}
