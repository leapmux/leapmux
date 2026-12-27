import type { MessageCategory } from '~/components/chat/messageClassifier'
import type { ChatRow } from '~/components/chat/model/row'
import type { ChatRowExtraction } from '~/components/chat/rowExtraction'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { MESSAGE_METADATA_FIELD } from '~/generated/contracts/worker-vocab'
import { MessageSource, AgentProvider as Provider } from '~/generated/proto/leapmux/v1/agent_pb'
import { copilotToolStart } from '~/test-support/copilotFixtures'

/**
 * One provider frame, with the row kind BOTH layers must answer for it.
 *
 * Layer 1 classifies a frame (`Provider.classify`) and layer 1 also extracts it
 * (`Provider.extractRow`). Two readers then take different answers from them: the
 * virtual list premeasures a row from the CATEGORY, and the transcript draws it from
 * the row model. A frame the two disagree about is measured as one kind of row and
 * drawn as another, which is a height the list reserved for the wrong thing.
 *
 * Each entry states the category explicitly rather than only comparing the two
 * answers. A frame whose shape is wrong classifies as `unknown` and extracts as
 * `unrecognized`, which AGREE -- so a test that compared the two alone would pass on
 * a corpus of nonsense.
 */
export interface RowKindCase {
  source?: MessageSource
  provider: AgentProvider
  /** A name for the case, used as the test title. */
  name: string
  payload: Record<string, unknown>
  /** What `classify` must answer. */
  category: MessageCategory['kind']
  /** The `span_type` column, which several providers read to identify a tool. */
  spanType?: string
  spanId?: string
  /**
   * The worker's own metadata column for this row.
   *
   * One category is decided from it alone: `classifyMessage` reads a saved control
   * answer out of `control_request_id` before it asks any plugin, because the row is
   * LeapMux's own record rather than a provider frame.
   */
  messageMetadata?: Record<string, unknown>
}

/**
 * The row kind that each classification must produce.
 *
 * The two vocabularies differ on purpose: a category says what KIND OF MESSAGE this
 * is, and a row kind says what the transcript DRAWS. Both halves of a tool span draw
 * one tool row, and both ways a reader's own text arrives draw one user row, so the
 * map is many-to-one in exactly two places.
 *
 * ONE category answers `hidden` for a reason of its own: a provider LeapMux does not
 * know has no plugin to ask, so nothing can read its frame. `MessageBubble` draws
 * that category itself -- the loud misconfiguration notice -- rather than the
 * unrecognized card the extraction answers for it. See {@link drawnRowKind}.
 *
 * `unknown` answers `unrecognized`, which no extractor RETURNS. An extractor that
 * cannot read a frame answers the `unsupported` OUTCOME, and `renderExtractedRow`
 * draws the shared unrecognized card for it.
 *
 * Every other category now draws from the row model. The turn end, the notification
 * thread and the control response each used to take a path around it -- a hook that
 * predated the model, or a branch in `MessageBubble` -- and each is extracted here now,
 * so one switch draws every row.
 */
export type DrawnRowKind = ChatRow['kind'] | 'unrecognized'

export const ROW_KIND_FOR_CATEGORY: Record<MessageCategory['kind'], DrawnRowKind> = {
  artifact_publication: 'artifactPublication',
  artifact_group_publication: 'artifactGroupPublication',
  hidden: 'hidden',
  notification: 'notification',
  tool_use: 'tool',
  tool_result: 'tool',
  assistant_text: 'assistant-text',
  assistant_thinking: 'assistant-thinking',
  assistant_plan: 'assistant-plan',
  user_content: 'user',
  plan_execution: 'plan-execution',
  result_divider: 'divider',
  control_response: 'control-response',
  unknown: 'unrecognized',
  unsupported_provider: 'hidden',
}

/**
 * The one category `MessageBubble` draws ITSELF, outside the row model.
 *
 * An unsupported provider draws the loud misconfiguration notice, because only the
 * transcript knows to blame the tab's own metadata rather than the provider. The
 * extraction answers `unsupported` for it, truthfully -- nobody can read the frame --
 * and `MessageBubble` never calls the renderer for the category at all.
 *
 * A `hidden` category needs no entry: the extraction answers a real
 * `{ kind: 'hidden' }` ROW for it now, so every reader of layer 1 gets "this row
 * draws nothing" without knowing the category.
 */
const DRAWN_OUTSIDE_THE_CHAT_ROW = new Set<MessageCategory['kind']>(['unsupported_provider'])

/**
 * The row kind a reader SEES for one category and the outcome layer 1 answered.
 *
 * Two outcomes carry no row -- a frame nobody could read, and an extraction that
 * threw -- and `renderExtractedRow` substitutes `{ kind: 'unrecognized' }` for both,
 * so the reader gets the frame in a collapsed card. The one category `MessageBubble`
 * owns draws its own surface instead.
 *
 * A test that folded every rowless outcome into `hidden` would pass on a frame the
 * list measured as a tool call and the transcript drew as the fallback card -- which
 * is the exact disagreement this corpus exists to catch.
 */
export function drawnRowKind(category: MessageCategory['kind'], extraction: ChatRowExtraction): DrawnRowKind {
  if (extraction.kind === 'row')
    return extraction.row.kind
  return DRAWN_OUTSIDE_THE_CHAT_ROW.has(category)
    ? 'hidden'
    : 'unrecognized'
}

/**
 * The frames the invariant runs over.
 *
 * Every entry is a shape captured from a runtime or transcribed from the plugin's
 * own classification tests or tool fixtures -- the Goose entries come from
 * sessions against the installed binary. A shape invented for the test would prove
 * only that two readers agree about a frame no provider sends.
 */
export const ROW_KIND_CASES: RowKindCase[] = [
  {
    provider: Provider.CODEX,
    source: MessageSource.LEAPMUX,
    name: 'saved artifact publication',
    payload: {
      artifactPublication: {
        artifactId: 'artifact-1',
        revisionId: 'revision-1',
        ordinal: 1,
        kind: 'binary',
        title: 'Results',
        summary: '',
        inline: false,
        mediaType: 'application/octet-stream',
        fileName: 'results.bin',
        sourceSize: 42,
      },
    },
    category: 'artifact_publication',
  },
  {
    provider: Provider.CODEX,
    source: MessageSource.LEAPMUX,
    name: 'saved artifact group publication',
    payload: {
      artifactGroupPublication: {
        groupId: 'group-1',
        title: 'Checkout steps',
        summary: '',
        itemCount: 1,
        subgroupCount: 0,
        totalSize: 42,
        kindCounts: [{ kind: 'markdown', count: 1 }],
        previewItems: [
          { relativePath: 'summary.md', title: 'Summary', kind: 'markdown', isGroup: false, artifactId: 'artifact-1', revisionId: 'revision-1', ordinal: 1 },
        ],
        mediaPreviews: [],
      },
    },
    category: 'artifact_group_publication',
  },
  {
    provider: Provider.COMMAND_CODE,
    name: 'native assistant text',
    payload: {
      type: 'event',
      seq: 1,
      event: {
        type: 'message_end',
        content: [
          { type: 'text', text: 'Native answer.' },
        ],
      },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.COMMAND_CODE,
    name: 'native reasoning',
    payload: {
      type: 'event',
      seq: 2,
      event: { type: 'thinking_end', text: 'Read the native source.' },
    },
    category: 'assistant_thinking',
  },
  {
    provider: Provider.COMMAND_CODE,
    name: 'native completion',
    payload: {
      jsonrpc: '2.0',
      method: 'turn/completed',
      params: { stopReason: 'completed' },
    },
    category: 'result_divider',
  },
  {
    provider: Provider.DEEPSEEK_HARNESS,
    name: 'native assistant text',
    payload: {
      type: 'assistant/message',
      seq: 1,
      time: 1000,
      blockIndex: 0,
      data: {
        message: {
          content: [
            { type: 'text', text: 'Native answer.' },
          ],
        },
      },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.DEEPSEEK_HARNESS,
    name: 'native reasoning',
    payload: {
      type: 'assistant/message',
      seq: 2,
      time: 1001,
      blockIndex: 0,
      data: {
        message: {
          content: [
            { type: 'reasoning', text: 'Read the native source.' },
          ],
        },
      },
    },
    category: 'assistant_thinking',
  },
  {
    provider: Provider.DEEPSEEK_HARNESS,
    name: 'native completion',
    payload: {
      type: 'turn/end',
      seq: 3,
      time: 1002,
      data: {
        reason: { kind: 'completed' },
      },
    },
    category: 'result_divider',
  },
  {
    provider: Provider.HERMES,
    name: 'live tool call',
    payload: {
      type: 'tool.start',
      session_id: 'local-1',
      payload: {
        tool_id: 'c1',
        name: 'terminal',
        args: { command: 'ls' },
      },
    },
    category: 'tool_use',
    spanType: 'terminal',
    spanId: 'c1',
  },
  {
    provider: Provider.HERMES,
    name: 'live tool result',
    payload: {
      type: 'tool.complete',
      session_id: 'local-1',
      payload: {
        tool_id: 'c1',
        name: 'terminal',
        args: { command: 'ls' },
        result: '{"output":"a.txt","exit_code":0,"error":null}',
        is_error: false,
      },
    },
    category: 'tool_result',
    spanType: 'terminal',
    spanId: 'c1',
  },
  {
    provider: Provider.HERMES,
    name: 'stored tool call of a subagent',
    payload: {
      row_id: 3,
      role: 'assistant',
      content: '',
      tool_calls: [
        {
          id: 'c1',
          function: { name: 'terminal', arguments: '{"command":"ls"}' },
        },
      ],
      toolCallIndex: 0,
    },
    category: 'tool_use',
    spanType: 'terminal',
    spanId: 'c1',
  },
  {
    provider: Provider.HERMES,
    name: 'turn end',
    payload: {
      type: 'message.complete',
      session_id: 'local-1',
      payload: { outcome: 'completed', text: 'Done.' },
    },
    category: 'result_divider',
  },
  {
    provider: Provider.HERMES,
    name: 'turn that a background command started',
    payload: {
      type: 'message.start',
      session_id: 'local-1',
      payload: { display_kind: 'process_complete', display_text: 'Background Process Finished: make' },
    },
    category: 'notification',
  },
  // --- Claude Code -------------------------------------------------------
  {
    provider: Provider.CLAUDE_CODE,
    name: 'assistant text',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          { type: 'text', text: 'Done.' },
        ],
      },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.CLAUDE_CODE,
    name: 'assistant thinking',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          { type: 'thinking', thinking: 'Let me consider...', signature: 'sig' },
        ],
      },
    },
    category: 'assistant_thinking',
  },
  {
    provider: Provider.CLAUDE_CODE,
    name: 'tool use',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          {
            type: 'tool_use',
            id: 'toolu_1',
            name: 'Read',
            input: { file_path: '/repo/a.ts' },
          },
        ],
      },
    },
    category: 'tool_use',
    spanType: 'Read',
  },
  {
    provider: Provider.CLAUDE_CODE,
    name: 'tool result',
    payload: {
      type: 'user',
      message: {
        role: 'user',
        content: [
          { type: 'tool_result', content: 'file contents', tool_use_id: 'toolu_1' },
        ],
      },
    },
    category: 'tool_result',
    spanType: 'Read',
  },
  {
    provider: Provider.CLAUDE_CODE,
    name: 'turn end',
    payload: {
      type: 'result',
      subtype: 'success',
      result: 'Done',
      duration_ms: 1234,
      num_turns: 1,
      stop_reason: 'end_turn',
    },
    category: 'result_divider',
  },
  {
    provider: Provider.CLAUDE_CODE,
    name: 'proposed plan',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          {
            type: 'tool_use',
            id: 'toolu_2',
            name: 'ExitPlanMode',
            input: { plan: '1. Read the parser.\n2. Correct the token check.' },
          },
        ],
      },
    },
    category: 'assistant_plan',
    spanType: 'ExitPlanMode',
  },
  {
    // An assistant envelope whose content array holds no block the classifier knows.
    // The extractor finds no words in it either, so the reader gets the frame itself.
    provider: Provider.CLAUDE_CODE,
    name: 'unreadable assistant envelope',
    payload: {
      type: 'assistant',
      message: { role: 'assistant', content: [] },
    },
    category: 'unknown',
  },

  // --- Codex -------------------------------------------------------------
  {
    provider: Provider.CODEX,
    name: 'command item',
    payload: {
      item: {
        id: 'i1',
        type: 'commandExecution',
        command: 'ls -1',
        status: 'completed',
        aggregatedOutput: 'a.ts',
        exitCode: 0,
      },
    },
    category: 'tool_use',
    spanType: 'commandExecution',
  },
  {
    provider: Provider.CODEX,
    name: 'agent message item',
    payload: {
      item: { id: 'i2', type: 'agentMessage', text: 'All set.' },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.CODEX,
    name: 'turn completed',
    payload: {
      turn: { id: 't1', status: 'completed' },
    },
    category: 'result_divider',
  },

  // --- Grok Build (captured from a live `grok agent stdio` session) -----
  {
    provider: Provider.GROK_BUILD,
    name: 'first tool call, named in _meta',
    payload: {
      sessionUpdate: 'tool_call',
      toolCallId: 'call_5_0',
      title: 'read_file',
      rawInput: { target_file: '/repo/probe.txt' },
      _meta: {
        'x.ai/tool': {
          version: 1,
          name: 'read_file',
          kind: 'read',
          namespace: 'grok_build',
          label: 'Read',
          read_only: true,
        },
      },
    },
    category: 'tool_use',
  },
  {
    provider: Provider.GROK_BUILD,
    name: 'end of a turn Grok started',
    payload: {
      jsonrpc: '2.0',
      method: '_x.ai/session_notification',
      params: {
        sessionId: 's',
        update: {
          sessionUpdate: 'turn_completed',
          prompt_id: 'p',
          stop_reason: 'end_turn',
          elapsed_ms: 264,
        },
      },
    },
    category: 'result_divider',
  },

  // --- OpenCode and Kilo -------------------------------------------------
  {
    provider: Provider.OPENCODE,
    name: 'tool call',
    payload: {
      type: 'tool',
      id: 'oc-1',
      name: 'read',
      time: { created: 0 },
      state: {
        status: 'running',
        input: { path: '/repo/a.ts' },
        metadata: {},
      },
    },
    spanId: 'stored-opencode-span',
    category: 'tool_use',
  },

  // --- Pi ----------------------------------------------------------------
  {
    provider: Provider.PI,
    name: 'tool execution start',
    payload: {
      type: 'tool_execution_start',
      toolCallId: 'pi-1',
      toolName: 'read',
      args: { path: '/repo/a.ts' },
    },
    category: 'tool_use',
  },
  {
    provider: Provider.PI,
    name: 'tool execution end',
    payload: {
      type: 'tool_execution_end',
      toolCallId: 'pi-1',
      toolName: 'read',
      result: { output: 'file contents' },
    },
    category: 'tool_result',
    spanType: 'read',
  },
  {
    provider: Provider.PI,
    name: 'session entry',
    payload: {
      type: 'entry_appended',
      entry: { type: 'model_change', provider: 'anthropic', modelId: 'claude-opus-5' },
    },
    category: 'unknown',
  },
  {
    provider: Provider.PI,
    name: 'summarization retry',
    payload: {
      type: 'summarization_retry_scheduled',
      attempt: 1,
      maxAttempts: 3,
      delayMs: 500,
    },
    category: 'notification',
  },
  {
    provider: Provider.PI,
    name: 'turn end',
    payload: { type: 'agent_end', messages: [] },
    category: 'result_divider',
  },

  // --- Oh My Pi -----------------------------------------------------------
  //
  // omp 18.2.11's own frames, from probes of the installed binary.
  {
    provider: Provider.OH_MY_PI,
    name: 'assistant text',
    payload: {
      type: 'message_end',
      message: {
        role: 'assistant',
        content: [
          { type: 'thinking', thinking: 'The user wants a greeting.' },
          { type: 'text', text: 'Hello from the mock model.' },
        ],
        stopReason: 'stop',
      },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.OH_MY_PI,
    name: 'tool execution start',
    payload: {
      type: 'tool_execution_start',
      toolCallId: 'call_1',
      toolName: 'bash',
      args: { command: 'echo probe-output' },
    },
    category: 'tool_use',
  },
  {
    provider: Provider.OH_MY_PI,
    name: 'tool execution end',
    payload: {
      type: 'tool_execution_end',
      toolCallId: 'call_1',
      toolName: 'bash',
      result: {
        content: [
          { type: 'text', text: 'probe-output\n\n\nWall time: 0.05 seconds' },
        ],
        details: { timeoutSeconds: 300, wallTimeMs: 49.99 },
      },
      isError: false,
    },
    category: 'tool_result',
    spanType: 'bash',
  },
  {
    provider: Provider.OH_MY_PI,
    name: 'automatic retry',
    payload: {
      type: 'auto_retry_start',
      attempt: 1,
      maxAttempts: 10,
      delayMs: 92.36,
      errorMessage: '400 bad request',
    },
    category: 'notification',
  },
  {
    provider: Provider.OH_MY_PI,
    name: 'background job delivered',
    payload: {
      type: 'message_end',
      message: {
        role: 'custom',
        customType: 'async-result',
        content: '<system-notice>Background job ScoutOne has completed.</system-notice>',
        display: true,
        details: {
          jobs: [
            { jobId: 'ScoutOne', type: 'task', label: 'ScoutOne' },
          ],
        },
      },
    },
    category: 'notification',
  },
  {
    provider: Provider.OH_MY_PI,
    name: 'turn end',
    payload: { type: 'agent_end', isTerminal: true, messages: [] },
    category: 'result_divider',
  },

  // --- Copilot -----------------------------------------------------------
  {
    provider: Provider.GITHUB_COPILOT,
    name: 'tool started',
    // Built by the same helper every Copilot test uses, so the corpus cannot drift
    // from the frame shape the rest of the suite exercises.
    payload: copilotToolStart('c1', 'view', { path: '/repo/a.ts' }),
    category: 'tool_use',
  },

  // --- ZCode -------------------------------------------------------------
  {
    provider: Provider.ZCODE,
    name: 'scheduled tool',
    payload: {
      type: 'tool.updated',
      payload: {
        kind: 'scheduled',
        toolCallId: 'z1',
        toolName: 'Read',
        input: { file_path: '/repo/a.ts' },
      },
    },
    category: 'tool_use',
  },

  // --- Muse Code ---------------------------------------------------------
  //
  // The MSP frames the plugin's own tests transcribe, as the worker persists them.
  {
    provider: Provider.MUSE_CODE,
    name: 'assistant text',
    payload: {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: {
          itemId: 'native-item',
          kind: 'agentMessage',
          status: 'completed',
          text: 'Native answer.',
        },
      },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.MUSE_CODE,
    name: 'reasoning',
    payload: {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: {
          itemId: 'native-item',
          kind: 'reasoning',
          status: 'completed',
          summary: ['First', 'Second'],
        },
      },
    },
    category: 'assistant_thinking',
  },
  {
    provider: Provider.MUSE_CODE,
    name: 'bash tool call',
    payload: {
      method: 'item/started',
      params: {
        sessionId: 'session',
        item: {
          itemId: 'tool',
          kind: 'toolCall',
          turnId: 'turn',
          callId: 'call',
          tool: 'bash',
          args: '{"command":"printf native"}',
          status: 'inProgress',
        },
      },
    },
    category: 'tool_use',
    spanType: 'bash',
  },
  {
    provider: Provider.MUSE_CODE,
    name: 'bash tool result',
    payload: {
      method: 'item/completed',
      params: {
        sessionId: 'session',
        item: {
          itemId: 'tool',
          kind: 'toolCall',
          turnId: 'turn',
          callId: 'call',
          tool: 'bash',
          args: '{"command":"printf native"}',
          status: 'completed',
          visibleOutput: 'native',
        },
      },
    },
    category: 'tool_result',
    spanType: 'bash',
  },
  {
    provider: Provider.MUSE_CODE,
    name: 'turn end',
    payload: {
      method: 'turn/completed',
      params: { sessionId: 'native-session' },
    },
    category: 'result_divider',
  },
  {
    provider: Provider.MUSE_CODE,
    name: 'recognized to-do update',
    payload: {
      method: 'session/todoListChanged',
      params: {
        sessionId: 'native-session',
        items: [
          { text: 'Native task', status: 'completed' },
        ],
      },
    },
    category: 'hidden',
  },
  {
    provider: Provider.MUSE_CODE,
    name: 'question settlement',
    payload: {
      method: 'userInput/settled',
      params: { sessionId: 'native-session', userInputId: 'native-input', outcome: 'answered' },
    },
    category: 'notification',
  },

  // --- Antigravity CLI ---------------------------------------------------
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'assistant text',
    payload: {
      type: 'CORTEX_STEP_TYPE_PLANNER_RESPONSE',
      status: 'CORTEX_STEP_STATUS_DONE',
      plannerResponse: { modifiedResponse: 'Native answer.' },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'reasoning',
    payload: {
      type: 'CORTEX_STEP_TYPE_PLANNER_RESPONSE',
      status: 'CORTEX_STEP_STATUS_DONE',
      plannerResponse: { thinking: 'Consider the source.' },
    },
    category: 'assistant_thinking',
  },
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'textless tool-call planner response',
    payload: {
      type: 'CORTEX_STEP_TYPE_PLANNER_RESPONSE',
      status: 'CORTEX_STEP_STATUS_DONE',
      plannerResponse: {
        toolCalls: [
          { id: 'call', name: 'run_command', argumentsJson: '{}' },
        ],
        stopReason: 'STOP_REASON_STOP_PATTERN',
      },
    },
    category: 'hidden',
  },
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'command tool call',
    payload: {
      type: 'CORTEX_STEP_TYPE_RUN_COMMAND',
      status: 'CORTEX_STEP_STATUS_RUNNING',
      metadata: {
        toolCall: { id: 'call', name: 'run_command', argumentsJson: '{"CommandLine":"printf native"}' },
      },
      runCommand: { commandLine: 'printf native', cwd: '/project' },
    },
    category: 'tool_use',
    spanType: 'antigravity_step',
  },
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'command tool result',
    payload: {
      type: 'CORTEX_STEP_TYPE_RUN_COMMAND',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'call', name: 'run_command', argumentsJson: '{"CommandLine":"printf native"}' },
      },
      runCommand: {
        commandLine: 'printf native',
        exitCode: 0,
        combinedOutput: { full: 'native\n' },
      },
    },
    category: 'tool_result',
    spanType: 'antigravity_step',
  },
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'turn end',
    payload: { name: 'antigravity_turn_end', num_tool_uses: 1 },
    category: 'result_divider',
  },
  {
    provider: Provider.ANTIGRAVITY_CLI,
    name: 'model error',
    payload: {
      type: 'CORTEX_STEP_TYPE_ERROR_MESSAGE',
      status: 'CORTEX_STEP_STATUS_DONE',
      errorMessage: {
        error: { userErrorMessage: 'Agent execution terminated due to error.', shortError: 'Native failure' },
      },
    },
    category: 'notification',
  },

  // --- The rows LeapMux writes itself ------------------------------------
  //
  // Each carries LeapMux's own envelope rather than a provider frame, so every
  // plugin reaches the same answer for it. One provider stands for all of them: a
  // case for each would repeat the shared branch and state nothing more.
  {
    provider: Provider.CLAUDE_CODE,
    name: 'user send',
    payload: {
      content: 'Correct the token check.',
      attachments: [
        { filename: 'parser.ts', mime_type: 'text/plain' },
      ],
    },
    category: 'user_content',
  },
  {
    provider: Provider.CLAUDE_CODE,
    name: 'plan sent into execution',
    payload: { content: 'Executing the approved plan.', planExecution: true },
    category: 'plan_execution',
  },
  {
    // The worker writes the answer as its own row and marks it with the id of the
    // request it answers. `classifyMessage` reads that column before it asks any
    // plugin, so the frame beside it can be anything the agent sent.
    provider: Provider.CLAUDE_CODE,
    name: 'saved control answer',
    payload: {
      response: {
        response: { behavior: 'allow' },
      },
    },
    messageMetadata: {
      [MESSAGE_METADATA_FIELD.ControlRequestID]: 'req-1',
      [MESSAGE_METADATA_FIELD.ControlRequestClaimToken]: 'claim-1',
    },
    category: 'control_response',
  },

  // --- Qoder CLI ----------------------------------------------------------
  {
    provider: Provider.QODER,
    name: 'assistant text',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          { type: 'text', text: 'Done.' },
        ],
      },
    },
    category: 'assistant_text',
  },
  {
    provider: Provider.QODER,
    name: 'assistant thinking',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          { type: 'thinking', thinking: 'Consider...', signature: 'sig' },
        ],
      },
    },
    category: 'assistant_thinking',
  },
  {
    provider: Provider.QODER,
    name: 'tool use',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          {
            type: 'tool_use',
            id: 'toolu_qd1',
            name: 'Read',
            input: { file_path: '/repo/a.ts' },
          },
        ],
      },
    },
    category: 'tool_use',
    spanType: 'Read',
  },
  {
    provider: Provider.QODER,
    name: 'tool result',
    payload: {
      type: 'user',
      message: {
        role: 'user',
        content: [
          { type: 'tool_result', content: 'file contents', tool_use_id: 'toolu_qd1' },
        ],
      },
    },
    category: 'tool_result',
    spanType: 'Read',
  },
  {
    provider: Provider.QODER,
    name: 'turn end',
    payload: {
      type: 'result',
      subtype: 'success',
      result: 'Done',
      num_turns: 1,
    },
    category: 'result_divider',
  },

  // --- A provider with no plugin -----------------------------------------
  {
    // UNSPECIFIED reaches the reader while a tab's worker metadata still loads, and
    // an unregistered provider would reach it the same way. Neither has a plugin to
    // read the frame, so the row model draws nothing and `MessageBubble` states the
    // misconfiguration itself.
    provider: Provider.UNSPECIFIED,
    name: 'frame of an unknown provider',
    payload: {
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          { type: 'text', text: 'Done.' },
        ],
      },
    },
    category: 'unsupported_provider',
  },

  // --- Devin (captured from `devin acp` 3000.17.20) ---------------------
  {
    provider: Provider.DEVIN,
    name: 'shell call, identified in _meta',
    payload: {
      sessionUpdate: 'tool_call',
      toolCallId: 'call_3',
      title: 'Ran touch',
      kind: 'execute',
      rawInput: { command: 'touch child.txt' },
      _meta: { 'cognition.ai/inferenceToolName': 'exec' },
    },
    category: 'tool_use',
  },
  {
    provider: Provider.DEVIN,
    name: 'end of a turn Devin started',
    payload: {
      jsonrpc: '2.0',
      method: '_cognition.ai/agent_stopped',
      params: {
        cause: 'complete',
        stats: { toolCalls: 2 },
        sessionId: 's',
      },
    },
    category: 'result_divider',
  },
  {
    provider: Provider.DEVIN,
    name: 'retry of a model request',
    payload: {
      jsonrpc: '2.0',
      method: '_cognition.ai/connection_retry',
      params: {
        attempt: 1,
        maxAttempts: 3,
        isStreamRetry: false,
        sessionId: 's',
      },
    },
    category: 'notification',
  },
  {
    provider: Provider.DEVIN,
    name: 'session info update',
    payload: { sessionUpdate: 'session_info_update', title: 'go' },
    category: 'hidden',
  },
]
