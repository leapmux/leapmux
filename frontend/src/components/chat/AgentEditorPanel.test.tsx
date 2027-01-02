import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ParentComponent } from 'solid-js'
import type { AgentEditorPanelProps } from './AgentEditorPanel'
import type { ControlAnswer, ControlAnswerGroupHandler, ControlAnswerHandler, ControlAnswerResult } from './controls/types'
import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ControlRequest } from '~/stores/control.store'
import type { SideChatsStore } from '~/stores/sideChats.store'
import type { DecisionKind, DecisionValue } from '~/test-support/controlDecisions'
import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, ErrorBoundary, Show } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import * as platformBridge from '~/api/platformBridge'
import { compactControl } from '~/components/common/CompactControl.css'
import * as toast from '~/components/common/Toast'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { CLAUDE_MODE } from '~/generated/contracts/claude-protocol'
import {
  AgentActivityState,
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentInfoSchema,
  AgentInputKind,
  AgentInputProcessRecoverySchema,
  AgentInputQueuePauseReason,
  AgentInputQueueSnapshotSchema,
  AgentInputState,
  AgentProvider,
  AvailableOptionGroupSchema,
  ListAgentCommandsResponseSchema,
  PermissionPresetKind,
  PermissionPresetSchema,
  QueuedInputDispatch,
  SideChatSourceKind,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { AttachmentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import { AvailableProvidersContext } from '~/hooks/useAvailableProviders'
import { accountStorageKey, flushStorageWrites, localStorageGet, localStorageSet, localStorageStore, PREFIX_COMPOSER_SCHEDULE_DRAFT, PREFIX_CONTROL_STATE, setStorageAccountForTests } from '~/lib/browserStorage'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import * as documentMarkdown from '~/lib/editor/documentMarkdown'
import { clearDraft, loadDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { formatResetTimestamp } from '~/lib/rateLimitUtils'
import { controlDraftKey, createControlStore } from '~/stores/control.store'
import { getEditorRef, insertIntoAgentEditor } from '~/stores/editorRef.store'
import { getActiveChatPanel } from '~/stores/focusedChatPanel.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { deferred, settle } from '~/test-support/async'
import { testAttachment } from '~/test-support/attachments'
import { stubBranchMenuActions } from '~/test-support/branchMenu'
import { hoverForTooltip } from '~/test-support/clipStub'
import { decisionValue } from '~/test-support/controlDecisions'
import { ALLOW_DENY_OPTIONS, testControlRequest } from '~/test-support/controlRequests'
import { holdFileReads } from '~/test-support/fileReads'
import { pasteEvent } from '~/test-support/pasteEvent'
import { useTestStorage } from '~/test-support/persistentStorage'
import { acceptQuestion, sideChatProviders, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import { reasonOf } from '~/test-support/tooltipReason'
import { createAgentComposerActionStateStore } from './agentComposerActionState'
import { AgentEditorPanel } from './AgentEditorPanel'
import { ATTACHMENT_COUNT_WARNING, ATTACHMENT_READ_PENDING_WARNING, ATTACHMENT_SIZE_WARNING } from './attachmentIngestion'
import { clearAttachments, forgetAgentAttachments, getAttachments, MAX_ATTACHMENTS_PER_ITEM, MAX_TOTAL_ATTACHMENT_SIZE, setAttachments } from './attachments'
import { queueEditDraftKey } from './composer/draftIdentity'
import { forgetAgentScheduleDrafts } from './composer/scheduleDrafts'
import * as scheduleDrafts from './composer/scheduleDrafts'
import { localFieldValueOf } from './composer/scheduleSend'
import '~/components/chat/providers'

// The asynchronous storage tier has no in-memory mirror, so these round-trips
// need a database to round-trip through.
useTestStorage()

const HOME = '/home/dev'
const WORKTREE_DIR = '/home/dev/Workspaces/r-worktrees/feature'

vi.mock('~/api/clients', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/clients')>()
  return {
    ...actual,
    userClient: {
      ...actual.userClient,
      listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
      updateUserSetting: vi.fn(async ({ key, partialJson }: { key: string, partialJson: string }) => ({
        value: {
          key,
          effectiveJson: partialJson,
          valueJson: partialJson,
          customized: true,
          secretSet: {},
        },
      })),
      resetUserSetting: vi.fn().mockResolvedValue({}),
    },
  }
})

// The panel reads the home directory and the worker name from the WORKER
// STORE, because AgentInfo carries neither.
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo: vi.fn().mockResolvedValue(undefined),
    workerInfo: () => null,
    getName: (workerId: string) => (workerId === 'w1'
      ? 'build-box-1'
      : ''),
    getHomeDir: (workerId: string) => (workerId === 'w1'
      ? HOME
      : ''),
    getOs: () => 'linux',
    getAppearance: () => null,
  },
}))

beforeAll(() => {
  HTMLElement.prototype.showPopover = vi.fn()
  HTMLElement.prototype.hidePopover = vi.fn()
  HTMLElement.prototype.togglePopover = vi.fn()
})

beforeEach(() => {
  // `setImmediate` stays REAL. fake-indexeddb schedules its request callbacks on
  // it, and the saved-answer record these cases exercise lives in IndexedDB, so
  // freezing it would leave every read pending for the length of the test.
  // Everything the component itself schedules is still under the fake clock.
  vi.useFakeTimers({
    toFake: [
      'setTimeout',
      'clearTimeout',
      'setInterval',
      'clearInterval',
      'Date',
    ],
  })
})

afterEach(async () => {
  vi.useRealTimers()
  for (const id of [
    'a1',
    'a2',
    'a1-queue-owned-a1',
    'a2-queue-owned-a2',
  ]) {
    clearDraft(id)
    clearAttachments(id)
  }
  forgetAgentAttachments('a1')
  forgetAgentAttachments('a2')
  // The schedule drafts outlive a panel on purpose, so each case drops them.
  await Promise.all([
    forgetAgentScheduleDrafts('a1'),
    forgetAgentScheduleDrafts('a2'),
  ])
})

/**
 * The permission presets that the Worker publishes with each agent of a provider
 * (`agent.Registration.PermissionPresets`), for the providers that these tests open.
 */
const WORKER_PERMISSION_PRESETS: Partial<Record<AgentProvider, AgentInfo['permissionPresets']>> = {
  [AgentProvider.CLAUDE_CODE]: [
    create(PermissionPresetSchema, {
      kind: PermissionPresetKind.SMART,
      options: { permissionMode: CLAUDE_MODE.Auto },
    }),
    create(PermissionPresetSchema, {
      kind: PermissionPresetKind.BYPASS,
      options: { permissionMode: CLAUDE_MODE.BypassPermissions },
    }),
  ],
  [AgentProvider.CODEX]: [
    create(PermissionPresetSchema, {
      kind: PermissionPresetKind.SMART,
      options: { permissionMode: 'auto-review', permission_profile: ':workspace' },
    }),
    create(PermissionPresetSchema, {
      kind: PermissionPresetKind.BYPASS,
      options: { permissionMode: 'never', permission_profile: ':danger-full-access' },
    }),
  ],
  [AgentProvider.OH_MY_PI]: [
    create(PermissionPresetSchema, {
      kind: PermissionPresetKind.BYPASS,
      options: { permissionMode: 'yolo' },
    }),
  ],
}

function agent(overrides: MessageInitShape<typeof AgentInfoSchema> = {}): AgentInfo {
  return create(AgentInfoSchema, {
    agentProvider: AgentProvider.CLAUDE_CODE,
    workerId: 'w1',
    optionGroups: [],
    ...overrides,
  })
}

interface RenderPanelOptions {
  supportsSideQuestion?: boolean
  agentSessionInfo?: AgentEditorPanelProps['agentSessionInfo']
  workerId?: string
  agentProvider?: AgentProvider
  /** The presets that the agent publishes; the Worker's presets for its provider by default. */
  permissionPresets?: AgentInfo['permissionPresets']
  /** The parent of a subagent; a main agent by default. */
  parentAgentId?: string
  controlStore?: ReturnType<typeof createControlStore>
  onControlAnswer?: AgentEditorPanelProps['onControlAnswer']
  onControlAnswerGroup?: AgentEditorPanelProps['onControlAnswerGroup']
  onSettingChange?: AgentEditorPanelProps['onSettingChange']
  restartAction?: AgentEditorPanelProps['restartAction']
  disabledReason?: string | undefined
  onInterrupt?: AgentEditorPanelProps['onInterrupt']
  agentActivity?: AgentActivityState
  optionGroups?: AgentInfo['optionGroups']
  inputQueue?: AgentEditorPanelProps['inputQueue']
  onRecoverInputProcess?: AgentEditorPanelProps['onRecoverInputProcess']
  onSetQueuePaused?: AgentEditorPanelProps['onSetQueuePaused']
  turnRetryOffer?: AgentEditorPanelProps['turnRetryOffer']
  promptSuggestion?: AgentEditorPanelProps['promptSuggestion']
  onDismissPromptSuggestion?: AgentEditorPanelProps['onDismissPromptSuggestion']
  onSendMessage?: AgentEditorPanelProps['onSendMessage']
  onSendMessageNow?: AgentEditorPanelProps['onSendMessageNow']
  /** How a queued input reaches the agent's running turn; none by default. */
  queuedInputDispatch?: QueuedInputDispatch
  onRetryPendingSend?: AgentEditorPanelProps['onRetryPendingSend']
  onRetryTurn?: AgentEditorPanelProps['onRetryTurn']
  dropFilesRef?: AgentEditorPanelProps['dropFilesRef']
}

function renderPanel(options: RenderPanelOptions = {}, wrapper?: ParentComponent) {
  const workerId = options.workerId ?? 'w1'
  const repoGitStore = createRepoGitStore()
  const gitTab = { workerId, gitToplevel: WORKTREE_DIR }
  repoGitStore.upsert(repoKey(workerId, WORKTREE_DIR), {
    branch: 'feature',
    toplevel: WORKTREE_DIR,
    isWorktree: true,
    originUrl: 'https://github.com/o/r.git',
  })
  // The app wires the questions state from the control store, so the harness
  // wires the same pair: a store-backed flag and its setter.
  const panelControlStore = options.controlStore
  return render(() => (
    <PreferencesProvider>
      <AgentEditorPanel
        agentId="a1"
        restartAction={options.restartAction}
        {...(options.disabledReason !== undefined
          ? { disabledReason: options.disabledReason }
          : {})}
        agent={agent({
          workerId,
          supportsSideQuestion: options.supportsSideQuestion ?? false,
          agentProvider: options.agentProvider ?? AgentProvider.CLAUDE_CODE,
          permissionPresets: options.permissionPresets ?? WORKER_PERMISSION_PRESETS[options.agentProvider ?? AgentProvider.CLAUDE_CODE] ?? [],
          ...(options.parentAgentId !== undefined
            ? { parentAgentId: options.parentAgentId }
            : {}),
          ...(options.optionGroups !== undefined
            ? { optionGroups: options.optionGroups }
            : {}),
          ...(options.queuedInputDispatch !== undefined
            ? { queuedInputDispatch: options.queuedInputDispatch }
            : {}),
        })}
        repoGitStore={repoGitStore}
        gitTab={gitTab}
        onSendMessage={options.onSendMessage ?? (() => {})}
        {...(options.onSendMessageNow !== undefined
          ? { onSendMessageNow: options.onSendMessageNow }
          : {})}
        {...(options.agentSessionInfo !== undefined
          ? { agentSessionInfo: options.agentSessionInfo }
          : {})}
        {...(panelControlStore !== undefined
          ? {
              controlRequests: panelControlStore.getRequests('a1'),
              questionsOpen: panelControlStore.questionsOpen('a1'),
              onQuestionsOpenChange: (open: boolean) => panelControlStore.setQuestionsOpen('a1', open),
            }
          : {})}
        {...(options.onControlAnswer !== undefined
          ? { onControlAnswer: options.onControlAnswer }
          : {})}
        {...(options.onControlAnswerGroup !== undefined
          ? { onControlAnswerGroup: options.onControlAnswerGroup }
          : {})}
        {...(options.onSettingChange !== undefined
          ? { onSettingChange: options.onSettingChange }
          : {})}
        {...(options.onInterrupt !== undefined
          ? { onInterrupt: options.onInterrupt }
          : {})}
        {...(options.agentActivity !== undefined
          ? { agentActivity: options.agentActivity }
          : {})}
        {...(options.inputQueue !== undefined
          ? { inputQueue: options.inputQueue }
          : {})}
        {...(options.onRecoverInputProcess !== undefined
          ? { onRecoverInputProcess: options.onRecoverInputProcess }
          : {})}
        {...(options.onSetQueuePaused !== undefined
          ? { onSetQueuePaused: options.onSetQueuePaused }
          : {})}
        {...(options.onRetryPendingSend !== undefined
          ? { onRetryPendingSend: options.onRetryPendingSend }
          : {})}
        {...(options.turnRetryOffer !== undefined
          ? { turnRetryOffer: options.turnRetryOffer }
          : {})}
        {...(options.promptSuggestion !== undefined
          ? { promptSuggestion: options.promptSuggestion }
          : {})}
        {...(options.onDismissPromptSuggestion !== undefined
          ? { onDismissPromptSuggestion: options.onDismissPromptSuggestion }
          : {})}
        {...(options.onRetryTurn !== undefined
          ? { onRetryTurn: options.onRetryTurn }
          : {})}
        {...(options.dropFilesRef !== undefined
          ? { dropFilesRef: options.dropFilesRef }
          : {})}
        branchActions={stubBranchMenuActions()}
        branchWorkerId={workerId}
      />
    </PreferencesProvider>
  ), wrapper
    ? { wrapper }
    : undefined)
}

/** The fields of a control request: its native payload, and the prompt that the Worker reads from it. */
type RequestFields = Pick<ControlRequest, 'payload' | 'prompt'>

/** A permission request for one tool, which the Worker reads with LeapMux's own Allow and Deny. */
function permissionRequest(toolName = 'Bash'): RequestFields {
  return {
    payload: {
      request: { tool_name: toolName, input: {} },
    },
    prompt: {
      kind: 'permission',
      permission: {
        title: toolName,
        options: [...ALLOW_DENY_OPTIONS],
      },
    },
  }
}

/** A plan approval with no plan text, as the Worker reads Claude Code's ExitPlanMode. */
function planRequest(): RequestFields {
  return {
    payload: {
      request: { tool_name: 'ExitPlanMode', input: {} },
    },
    prompt: { kind: 'plan' },
  }
}

/**
 * A two-question request, so the paging and the per-page draft keys the editor
 * really writes are live. `permissionRequest` cannot stand in: `activeDraftKey`
 * adds the `-q-<page>` suffix only for a question request.
 */
function questionRequest(): RequestFields {
  const questions = [
    {
      question: 'Which database?',
      options: [
        { label: 'Postgres' },
        { label: 'MySQL' },
      ],
    },
    {
      question: 'Which runtime?',
      options: [
        { label: 'Bun' },
        { label: 'Node' },
      ],
    },
  ]
  return {
    payload: {
      request: {
        tool_name: 'AskUserQuestion',
        input: { questions },
      },
    },
    prompt: { kind: 'question', questions },
  }
}

describe('agent editor panel question selection notes', () => {
  const question = {
    question: 'Which database?',
    options: [
      { label: 'Postgres' },
      { label: 'SQLite' },
    ],
  }

  it.each([
    {
      label: 'Codex',
      provider: AgentProvider.CODEX,
    },
    {
      label: 'Grok Build',
      provider: AgentProvider.GROK_BUILD,
    },
    {
      label: 'Claude Code',
      provider: AgentProvider.CLAUDE_CODE,
    },
  ])('clears a single-select option and sends only custom text for $label', async ({ provider }) => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'ask-note',
      claimToken: 'claim-note',
      prompt: {
        kind: 'question',
        questions: [question],
      },
    })
    const onControlAnswer = vi.fn<ControlAnswerHandler>(async () => 'answered')
    renderPanel({
      agentProvider: provider,
      controlStore,
      onControlAnswer,
    })
    await vi.waitFor(() => expect(screen.getByTestId('question-option-Postgres')).toBeVisible())
    fireEvent.click(screen.getByTestId('question-option-Postgres'))
    const option = screen.getByTestId('question-option-Postgres').querySelector('input')
    expect(option).toBeChecked()
    await vi.waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    const editor = getEditorRef('a1')
    if (!editor)
      throw new Error('The mounted editor registered no handle.')
    editor.set('Use version 16')
    // Advance the editor listener and draft timers before checking the selected option.
    await vi.advanceTimersByTimeAsync(1_000)
    expect(editor.get()).toBe('Use version 16')
    expect(option).not.toBeChecked()
    expect(option).toBeDisabled()
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await vi.waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    const [, answer] = onControlAnswer.mock.calls[0] ?? []
    expect(answer).toMatchObject({
      kind: 'decision',
      decision: {
        kind: {
          case: 'question',
          value: {
            answers: [
              { selected: [], customText: 'Use version 16' },
            ],
          },
        },
      },
    })
  })

  // The user's own requirement: on a multiple choice, the typed text joins the chosen
  // options, so typing leaves the selection in place.
  it('keeps the chosen options of a multiple choice while the editor holds text', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'ask-many',
      claimToken: 'claim-many',
      prompt: {
        kind: 'question',
        questions: [
          { ...question, multiSelect: true },
        ],
      },
    })
    renderPanel({
      controlStore,
      onControlAnswer: async () => 'answered',
    })
    await vi.waitFor(() => expect(screen.getByTestId('question-option-Postgres')).toBeVisible())
    fireEvent.click(screen.getByTestId('question-option-Postgres'))
    await vi.waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    const editor = getEditorRef('a1')
    if (!editor)
      throw new Error('The mounted editor registered no handle.')
    editor.set('MariaDB')
    await vi.advanceTimersByTimeAsync(1_000)
    const option = screen.getByTestId('question-option-Postgres').querySelector('input')
    expect(option).toBeChecked()
    expect(option).not.toBeDisabled()
    expect(editor.get()).toBe('MariaDB')
  })
})

/** The mutable permission-mode catalog that Claude reports. */
function claudePermissionModeGroup(currentValue: string = CLAUDE_MODE.Default): AgentInfo['optionGroups'][number] {
  return create(AvailableOptionGroupSchema, {
    id: 'permissionMode',
    label: 'Approval',
    order: 30,
    mutable: true,
    defaultValue: CLAUDE_MODE.Default,
    currentValue,
    options: Object.values(CLAUDE_MODE).map(mode => ({ id: mode, name: mode })),
  })
}

async function submitBtw(text: string) {
  await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
  getEditorRef('a1')?.set(`/btw ${text}`.trim())
  const send = screen.getByTestId('send-button')
  await waitFor(() => expect(send).toBeEnabled())
  fireEvent.click(send)
}

describe('AgentEditorPanel /btw', () => {
  let f: SideChatsFixture
  beforeEach(() => {
    vi.useRealTimers()
    f = sideChatsFixture()
  })
  afterEach(() => {
    cleanup()
    f.dispose()
  })
  const withStore: ParentComponent = props => <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}><SideChatsContext.Provider value={f.store}>{props.children}</SideChatsContext.Provider></AvailableProvidersContext.Provider>
  const deliver = (id: string, answer: string) =>
    f.openWatches().find(watch => watch.chatId === id)!.handlers.onEvent(sideChatSnapshot(id, f.store.get(id)!.source!, { id: f.store.get(id)!.sent!.request.turnId, answer }))

  it('asks the question at once and sends nothing to the agent', async () => {
    const send = vi.fn()
    renderPanel({ supportsSideQuestion: true, onSendMessage: send }, withStore)
    await submitBtw('First question')
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe(''))
    expect(f.ask).toHaveBeenCalledExactlyOnceWith('worker', expect.objectContaining({ question: 'First question' }))
    const chat = f.store.get(f.store.forComposer('a1')!.id)!
    expect(chat.source?.subject).toMatchObject({ case: 'unanchored', value: { kind: SideChatSourceKind.BTW, label: '/btw in Claude Code' } })
    // The protocol leaves the Worker of a `/btw` source empty. The origin limits the automatic choice of the agent.
    expect(chat.source?.workerId).toBe('')
    expect(chat.origin).toMatchObject({ workerId: 'w1', agentId: 'a1' })
    expect(screen.getByTestId('side-chat-card')).toHaveAttribute('data-side-chat-id', chat.id)
    expect(send).not.toHaveBeenCalled()
  })

  it('opens an empty card without a question, from the command and from the button', async () => {
    renderPanel({ supportsSideQuestion: true }, withStore)
    await submitBtw('')
    await waitFor(() => expect(screen.getByTestId('side-chat-card')).toBeInTheDocument())
    expect(f.ask).not.toHaveBeenCalled()
    const first = f.store.forComposer('a1')!.id
    fireEvent.click(screen.getByTestId('composer-btw'))
    await waitFor(() => expect(f.store.forComposer('a1')?.id).not.toBe(first))
    expect(screen.getAllByTestId('side-chat-card')).toHaveLength(1)
  })

  it('keeps the command in the composer until the user discards the unsent text of the chat before', async () => {
    renderPanel({ supportsSideQuestion: true }, withStore)
    await submitBtw('')
    const first = await waitFor(() => f.store.forComposer('a1')!.id)
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe(''))
    f.store.setQuestion(first, 'Not sent')
    await submitBtw('Second question')
    fireEvent.click(await screen.findByTestId('side-chat-keep-text'))
    expect(f.store.get(first)?.question).toBe('Not sent')
    expect(getEditorRef('a1')?.get()).toBe('/btw Second question')
    fireEvent.click(screen.getByTestId('send-button'))
    fireEvent.click(await screen.findByTestId('side-chat-discard'))
    await waitFor(() => expect(f.ask).toHaveBeenCalledExactlyOnceWith('worker', expect.objectContaining({ question: 'Second question' })))
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe(''))
  })

  it('keeps the card when the panel shows another agent and comes back', async () => {
    const [agentId, setAgentId] = createSignal('a1')
    render(() => (
      <PreferencesProvider>
        <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}>
          <SideChatsContext.Provider value={f.store}>
            <AgentEditorPanel agentId={agentId()} agent={agent({ id: agentId(), supportsSideQuestion: true })} repoGitStore={createRepoGitStore()} onSendMessage={() => {}} />
          </SideChatsContext.Provider>
        </AvailableProvidersContext.Provider>
      </PreferencesProvider>
    ))
    await submitBtw('Why?')
    await waitFor(() => expect(screen.getByTestId('side-chat-card')).toBeInTheDocument())
    await acceptQuestion(f)
    const { id } = f.store.forComposer('a1')!
    setAgentId('a2')
    expect(screen.queryByTestId('side-chat-card')).not.toBeInTheDocument()
    deliver(id, 'The answer.')
    setAgentId('a1')
    await waitFor(() => expect(screen.getByTestId('side-chat-answer')).toHaveTextContent('The answer.'))
  })

  it('refuses an attachment and an agent without side chats, and keeps the text', async () => {
    setAttachments('a1', [testAttachment({ filename: 'a.txt' })])
    renderPanel({ supportsSideQuestion: true }, withStore)
    await submitBtw('With a file')
    await settle()
    expect(f.store.forComposer('a1')).toBeUndefined()
    expect(getEditorRef('a1')?.get()).toBe('/btw With a file')
    cleanup()
    setAttachments('a1', [])
    renderPanel({ supportsSideQuestion: false }, withStore)
    await submitBtw('No support')
    await settle()
    expect(f.store.forComposer('a1')).toBeUndefined()
    expect(getEditorRef('a1')?.get()).toBe('/btw No support')
  })

  it('closes the card after an answer, with the editor of the follow-up on screen', async () => {
    renderPanel({ supportsSideQuestion: true }, withStore)
    await submitBtw('Why?')
    await waitFor(() => expect(f.replies).toHaveLength(1))
    await acceptQuestion(f)
    deliver(f.store.forComposer('a1')!.id, 'Because.')
    await waitFor(() => expect(screen.getByTestId('side-chat-editor').querySelector('[contenteditable="true"]')).toBeTruthy())
    fireEvent.click(screen.getByTestId('side-chat-close'))
    expect(screen.queryByTestId('side-chat-card')).not.toBeInTheDocument()
    expect(f.store.forComposer('a1')).toBeUndefined()
  })

  it('keeps an answer out of the answer to a control request', async () => {
    const controlStore = createControlStore()
    renderPanel({ supportsSideQuestion: true, controlStore, onControlAnswer: async () => 'answered' }, withStore)
    await submitBtw('A question')
    await waitFor(() => expect(f.replies).toHaveLength(1))
    await acceptQuestion(f)
    deliver(f.store.forComposer('a1')!.id, 'Side answer')
    const paste = await screen.findByTestId('side-chat-paste')
    expect(paste).toBeEnabled()
    addControlRequest(controlStore, {
      requestId: 'side-chat-control',
      prompt: { kind: 'question', questions: [{ question: 'Choose a value', allowCustomText: true, options: [{ label: 'Alpha' }] }] },
    })
    await screen.findByTestId('question-option-Alpha')
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    expect(paste).toBeDisabled()
    expect(screen.queryByTestId('composer-btw')).not.toBeInTheDocument()
    getEditorRef('a1')?.set('Control draft')
    fireEvent.click(paste)
    expect(getEditorRef('a1')?.get()).toBe('Control draft')
  })

  it('sends /btw as the answer to a control request, and opens no side chat', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'btw-answer',
      prompt: { kind: 'question', questions: [{ question: 'Choose a value', allowCustomText: true, options: [{ label: 'Alpha' }] }] },
    })
    const answer = vi.fn<ControlAnswerHandler>(async () => 'answered')
    renderPanel({ supportsSideQuestion: true, controlStore, onControlAnswer: answer }, withStore)
    await screen.findByTestId('question-option-Alpha')
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    expect(screen.queryByTestId('composer-btw')).not.toBeInTheDocument()
    getEditorRef('a1')?.set('/btw Is Alpha right?')
    pressSend()
    await waitFor(() => expect(answer).toHaveBeenCalledOnce())
    expect(answer.mock.calls[0]?.[1]).toMatchObject({
      kind: 'decision',
      decision: { kind: { case: 'question', value: { answers: [{ customText: '/btw Is Alpha right?' }] } } },
    })
    expect(f.store.forComposer('a1')).toBeUndefined()
  })
})

/** The decision of kind `kind` in one answer, or a failure for an answer of another kind. */
function submittedDecision<K extends DecisionKind>(answer: ControlAnswer | undefined, kind: K): DecisionValue<K> {
  if (answer?.kind !== 'decision')
    throw new Error(`the panel sent ${answer?.kind ?? 'no answer'}, not a decision`)
  return decisionValue(answer.decision, kind)
}

/** Chooses `files` in the file input of the panel, as its file dialog does. */
async function attachFiles(...files: File[]) {
  await fireEvent.change(screen.getByTestId('file-input'), { target: { files } })
}

function addControlRequest(
  controlStore: ReturnType<typeof createControlStore>,
  request: Pick<ControlRequest, 'requestId'> & Partial<ControlRequest>,
) {
  controlStore.addRequest('a1', testControlRequest({ agentId: 'a1', ...request }))
}

/** Waits until the saved answer for the active request is ready. */
async function waitForControlActionsReady() {
  await waitFor(() => expect(screen.getByTestId('control-actions')).not.toBeDisabled())
}

// The crash this suite's sibling reproduces (`ControlRequestBanner.test.tsx`)
// cannot occur through the panel, so these are lifecycle tests rather than
// regression tests. Both slots hand their control component ONE request
// instance as a plain value, so no memo in the component's body observes the
// active request and none can re-run with that request removed.
//
// The footer slot also has a second guard, which the banner slot does not.
// `insert()` builds a RENDER effect that OWNS the footer row, and that effect
// reads the active request through the `actions` getter. Solid queues a render
// effect in `Effects`, not in `Updates`, so it does not run in the memo phase.
// `runTop` still runs it first: it walks the owner chain of each stale memo and
// updates the outermost stale ancestor before the memo itself. The banner slot
// has no such ancestor, because `createComponent` untracks the element that its
// prop getter builds.
describe('AgentEditorPanel', () => {
  it('shows the reset-date tooltip for an epoch-zero quota reset', () => {
    renderPanel({
      agentSessionInfo: {
        rateLimits: {
          primary: { status: 'allowed_warning', utilization: 0.9, resetsAt: 0 },
        },
      },
    })
    const warning = within(screen.getByTestId('agent-info-trigger')).getByText('Warning', { exact: true })
    const tooltip = hoverForTooltip(warning)
    expect(tooltip?.textContent).toContain(formatResetTimestamp(0))
  })

  it('shows a calendar reset tooltip for an exceeded account quota', () => {
    const rateLimits = {
      credit: { status: 'exceeded', resetsOn: '2026-11-25' },
    }
    renderPanel({
      agentSessionInfo: { rateLimits },
    })
    const exceeded = within(screen.getByTestId('agent-info-trigger')).getByText('Exceeded', { exact: true })
    expect(hoverForTooltip(exceeded)?.textContent).toContain('Resets on 2026-11-25')
  })

  it('identifies the focused editor before and after the agent changes', () => {
    const repoGitStore = createRepoGitStore()
    let selectAgent: ((id: string) => void) | undefined
    render(() => {
      const [agentId, setAgentId] = createSignal('a1')
      selectAgent = id => setAgentId(id)
      return (
        <PreferencesProvider>
          <AgentEditorPanel agentId={agentId()} agent={agent()} repoGitStore={repoGitStore} onSendMessage={() => {}} />
        </PreferencesProvider>
      )
    })
    const panel = screen.getByTestId('agent-editor-panel')
    expect(panel).toHaveAttribute('data-agent-id', 'a1')
    if (!selectAgent)
      throw new Error('The editor identity fixture did not initialize its agent selector.')
    selectAgent('a2')
    expect(panel).toHaveAttribute('data-agent-id', 'a2')
  })

  it('reports an unavailable response handler without accepting the request', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'permission',
      ...permissionRequest(),
      claimToken: 'claim',
    })
    renderPanel({ controlStore })
    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('control-allow-btn'))
    await vi.waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('response handler is unavailable'))
    expect(controlStore.getRequests('a1')).toHaveLength(1)
  })

  it.each([
    {
      label: 'a permission',
      fields: permissionRequest(),
      approve: 'control-allow-btn',
      word: 'Allow',
    },
    {
      label: 'a plan',
      fields: {
        prompt: { kind: 'plan', text: 'Keep the response.' },
      } as const,
      approve: 'plan-approve-btn',
      word: 'Approve',
    },
    {
      label: 'a confirm dialog',
      fields: {
        prompt: {
          kind: 'dialog',
          dialog: { title: 'Confirm the request.', variant: 'confirm' },
        },
      } as const,
      approve: 'control-allow-btn',
      word: 'Approve',
    },
  ])('disables pending decisions and retains the request after failed delivery for $label', async ({ fields, approve, word }) => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, { requestId: 'permission', ...fields, claimToken: 'claim' })
    let resolveDelivery!: () => void
    let rejectDelivery!: (error: Error) => void
    const delivery = new Promise<ControlAnswerResult>((resolve, reject) => {
      resolveDelivery = () => resolve('answered')
      rejectDelivery = reject
    })
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockReturnValueOnce(delivery).mockResolvedValue('answered')
    renderPanel({ controlStore, onControlAnswer })
    try {
      await waitForControlActionsReady()
      fireEvent.click(screen.getByTestId(approve))
      expect(screen.getByTestId('control-actions')).toBeDisabled()
      expect(onControlAnswer).toHaveBeenCalledOnce()
      rejectDelivery(new Error('offline'))
      await vi.waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('offline'))
      expect(screen.getByTestId('control-actions')).not.toBeDisabled()
      expect(controlStore.getRequests('a1')).toHaveLength(1)
      fireEvent.click(screen.getByTestId(approve))
      await vi.waitFor(() => expect(onControlAnswer).toHaveBeenCalledTimes(2))
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
      expect(screen.getByTestId(approve)).toHaveTextContent(word)
    }
    finally {
      resolveDelivery()
    }
  })

  it('shows a retry offer only when the panel can send the retry', () => {
    const offer = { turnId: 'turn-1', model: 'gpt-5.5' }
    const withoutHandler = renderPanel({ turnRetryOffer: offer })
    expect(screen.queryByTestId('turn-retry-offer-banner')).not.toBeInTheDocument()
    expect(screen.queryByTestId('turn-retry-offer-retry')).not.toBeInTheDocument()
    withoutHandler.unmount()

    renderPanel({
      turnRetryOffer: offer,
      onRetryTurn: vi.fn().mockResolvedValue(true),
    })
    expect(screen.getByTestId('turn-retry-offer-banner')).toBeInTheDocument()
    expect(screen.getByTestId('turn-retry-offer-retry')).toBeInTheDocument()
  })

  it('inserts a suggested next message into the idle composer without sending it', async () => {
    const send = vi.fn()
    const dismiss = vi.fn()
    renderPanel({
      promptSuggestion: { text: 'run the tests' },
      agentActivity: AgentActivityState.IDLE,
      onDismissPromptSuggestion: dismiss,
      onSendMessage: send,
    })
    await vi.waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    await fireEvent.click(screen.getByRole('button', { name: 'Use' }))
    expect(getEditorRef('a1')?.get()).toBe('run the tests')
    expect(send).not.toHaveBeenCalled()
    expect(dismiss).toHaveBeenCalledOnce()
  })

  it('keeps text typed before the suggestion visibility updates', async () => {
    const dismiss = vi.fn()
    renderPanel({
      promptSuggestion: { text: 'run the tests' },
      agentActivity: AgentActivityState.IDLE,
      onDismissPromptSuggestion: dismiss,
    })
    await vi.waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(screen.getByTestId('prompt-suggestion-chip')).toBeVisible()
    getEditorRef('a1')?.insert('h')
    await fireEvent.click(screen.getByRole('button', { name: 'Use' }))
    expect(getEditorRef('a1')?.get()).toBe('h')
    expect(dismiss).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1_000)
    expect(screen.queryByTestId('prompt-suggestion-chip')).not.toBeInTheDocument()
  })

  it.each([false, true])('hides the queue toggle during a control request and restores its state (paused=%s)', (paused) => {
    const controlStore = createControlStore()
    renderPanel({
      controlStore,
      inputQueue: create(AgentInputQueueSnapshotSchema, {
        pauseReason: paused
          ? AgentInputQueuePauseReason.MANUAL
          : AgentInputQueuePauseReason.UNSPECIFIED,
      }),
    })
    const label = paused ? 'Resume Queue' : 'Pause Queue'
    expect(screen.getByTestId('queue-pause-button')).toHaveAttribute('aria-label', label)
    addControlRequest(controlStore, {
      requestId: 'permission',
      ...permissionRequest(),
    })
    expect(screen.queryByTestId('queue-pause-button')).not.toBeInTheDocument()
    controlStore.removeRequest('a1', 'permission')
    expect(screen.getByTestId('queue-pause-button')).toHaveAttribute('aria-label', label)
  })

  it('removes the active control request without reading a null request', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
    })
    renderPanel({ controlStore })

    expect(screen.getByTestId('control-banner')).toBeInTheDocument()
    expect(screen.getByTestId('plan-approve-btn')).toBeInTheDocument()
    expect(screen.getByTestId('composer-footer-slot')).toHaveAttribute('data-full-width')

    expect(() => controlStore.removeRequest('a1', 'plan-1')).not.toThrow()

    expect(screen.queryByTestId('control-banner')).not.toBeInTheDocument()
    expect(screen.queryByTestId('plan-approve-btn')).not.toBeInTheDocument()
    expect(screen.getByTestId('composer-footer-slot')).not.toHaveAttribute('data-full-width')
  })

  it('renders the next queued control request after removing the active request', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
    })
    addControlRequest(controlStore, {
      requestId: 'bash-1',
      ...permissionRequest(),
    })
    renderPanel({ controlStore })

    expect(screen.getByTestId('plan-approve-btn')).toBeInTheDocument()

    controlStore.removeRequest('a1', 'plan-1')

    expect(screen.getByTestId('control-banner')).toHaveTextContent(/Permission required\s*Bash/)
    expect(screen.queryByTestId('plan-approve-btn')).not.toBeInTheDocument()
    expect(screen.getByTestId('control-allow-btn')).toHaveTextContent('Allow')
  })

  // The switches live in local state inside the actions component, so a remount
  // silently unchecks them. The slot compares the request by IDENTITY, and a
  // queued sibling does not change the answered request's identity. A plain
  // read of the store list would instead rebuild the footer on every write.
  it('keeps the active plan switches checked when a request queues behind it', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
    })
    renderPanel({ controlStore })

    const clearContext = () => screen.getByTestId('plan-clear-context-checkbox').querySelector('input[type="checkbox"]')!
    await waitForControlActionsReady()
    fireEvent.click(clearContext())
    expect(clearContext()).toBeChecked()

    addControlRequest(controlStore, {
      requestId: 'bash-1',
      ...permissionRequest(),
    })

    expect(screen.getByTestId('control-banner')).toHaveTextContent('Plan ready for review')
    expect(clearContext()).toBeChecked()
  })

  // A cancel and re-ask of the SAME request id is a new INSTANCE with a fresh
  // claim token, and the store admits it as one. The footer has to come back
  // empty and answer with the new token. Carrying the switches over would
  // approve a plan the user never saw, with a setting they chose for the
  // instance that went away. (The identity semantics that decide this live in
  // `controlResponseHandling.test.ts`. Here the queue empties between the two
  // writes, so the panel rebuilds the footer whatever the slot keys on.)
  it('empties the plan switches for a re-ask of the same request id', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    const plan = (claimToken: string) => ({
      requestId: 'plan-1',
      ...planRequest(),
      claimToken,
    })
    addControlRequest(controlStore, plan('claim-1'))
    renderPanel({ controlStore, onControlAnswer })

    const clearContext = () => screen.getByTestId('plan-clear-context-checkbox').querySelector('input[type="checkbox"]')!
    await waitForControlActionsReady()
    fireEvent.click(clearContext())
    expect(clearContext()).toBeChecked()

    controlStore.removeRequest('a1', 'plan-1', 'claim-1')
    addControlRequest(controlStore, plan('claim-2'))

    expect(clearContext()).not.toBeChecked()

    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('plan-approve-btn'))

    // The click above produced the call; `?? []` is the type-level guard alone.
    const [request, answer] = onControlAnswer.mock.calls[0] ?? []
    expect(request?.claimToken).toBe('claim-2')
    // An unchecked switch is what proves the cancelled instance's choice did not carry.
    expect(submittedDecision(answer, 'plan')).toMatchObject({ approve: true, clearContext: false })
  })

  // The footer answers with the request instance it RENDERED, so the worker's
  // idempotency claim keys on the answered instance. Reading the store again at
  // click time would lose both values as soon as the store changed.
  it('answers with the rendered request id and its per-instance claim token', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    renderPanel({ controlStore, onControlAnswer })

    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('plan-approve-btn'))

    expect(onControlAnswer).toHaveBeenCalledOnce()
    // Called once above; `?? []` is the type-level guard alone.
    const [request, answer] = onControlAnswer.mock.calls[0] ?? []
    expect(request?.agentId).toBe('a1')
    expect(request?.requestId).toBe('plan-1')
    expect(request?.claimToken).toBe('claim-1')
    expect(submittedDecision(answer, 'plan')).toMatchObject({ approve: true })
  })

  // A request that predates the worker's per-instance token carries none. The
  // store then keys its responded mark on the payload instead, so the footer
  // must pass the absent token through rather than substitute a placeholder.
  it('answers with no claim token when the rendered request carries none', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
    })
    renderPanel({ controlStore, onControlAnswer })

    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('plan-approve-btn'))

    expect(onControlAnswer).toHaveBeenCalledOnce()
    // Called once above; `?? []` is the type-level guard alone.
    const [request] = onControlAnswer.mock.calls[0] ?? []
    expect(request?.requestId).toBe('plan-1')
    expect(request?.claimToken).toBeUndefined()
  })

  // An unavailable handler must not discard a response that the user cannot deliver.
  it('retains the draft when the response handler is unavailable', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
    })
    saveDraft('a1-ctrl-plan-1', 'no handler', 0)
    renderPanel({ controlStore })

    await waitForControlActionsReady()
    const feedback = await waitFor(() => {
      const button = screen.getByTestId('plan-reject-btn')
      expect(button).toHaveTextContent('Send Feedback')
      return button
    })
    expect(() => fireEvent.click(feedback)).not.toThrow()

    await vi.waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('response handler is unavailable'))
    expect((await loadDraft('a1-ctrl-plan-1')).content).toBe('no handler')
  })

  // Answering discards the drafts of the ANSWERED request only: its editor text
  // and its saved selection state. A draft belonging to a queued sibling must
  // survive. That pins the cleanup to the rendered request's id and not to a
  // wider key.
  it('clears only the answered request drafts and ask state', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
    })
    addControlRequest(controlStore, {
      requestId: 'bash-1',
      ...permissionRequest(),
    })
    saveDraft('a1-ctrl-plan-1', 'rejection reason', 0)
    saveDraft('a1-ctrl-bash-1', 'queued sibling reason', 0)
    // A plan request has no questions, so the editor can never write a page key
    // for it. The cleanup derives the page count from the request, so it must
    // leave this key alone rather than sweep a guessed range of page indices.
    saveDraft('a1-ctrl-plan-1-q-3', 'not a key this request can write', 0)
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:plan-1`, {
      selections: {
        0: ['Postgres'],
      },
    })
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:bash-1`, {
      selections: {
        0: ['MySQL'],
      },
    })
    renderPanel({ controlStore, onControlAnswer })

    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('plan-approve-btn'))

    await vi.waitFor(async () => expect((await loadDraft('a1-ctrl-plan-1')).content).toBe(''))
    expect((await loadDraft('a1-ctrl-plan-1-q-3')).content).toBe('not a key this request can write')
    expect(localStorageGet(`${PREFIX_CONTROL_STATE}a1:plan-1`)).toBeUndefined()
    expect((await loadDraft('a1-ctrl-bash-1')).content).toBe('queued sibling reason')
    expect(localStorageGet(`${PREFIX_CONTROL_STATE}a1:bash-1`)).toEqual({
      selections: {
        0: ['MySQL'],
      },
    })
  })

  // The per-page keys are derived from the question set, not from a fixed range,
  // so the cleanup clears exactly the pages the editor could have written. A
  // plan request has no questions and therefore no page keys at all -- a draft
  // under a page key it could never write must not be swept away with it.
  it('clears every per-page draft of the answered question set', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    addControlRequest(controlStore, {
      requestId: 'ask-1',
      ...questionRequest(),
    })
    addControlRequest(controlStore, {
      requestId: 'bash-1',
      ...permissionRequest(),
    })
    saveDraft('a1-ctrl-ask-1-q-0', 'note for the first question', 0)
    saveDraft('a1-ctrl-ask-1-q-1', 'note for the second question', 0)
    saveDraft('a1-ctrl-bash-1', 'queued sibling reason', 0)
    await flushStorageWrites()
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:ask-1`, {
      selections: {
        0: ['Postgres'],
        1: ['Bun'],
      },
      currentPage: 1,
    })
    renderPanel({ controlStore, onControlAnswer })

    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('control-submit-btn'))

    expect(onControlAnswer).toHaveBeenCalledOnce()
    expect((await loadDraft('a1-ctrl-ask-1-q-0')).content).toBe('')
    expect((await loadDraft('a1-ctrl-ask-1-q-1')).content).toBe('')
    expect((await loadDraft('a1-ctrl-bash-1')).content).toBe('queued sibling reason')
  })

  // A remount is routine: the composer is rebuilt whenever the focused agent
  // changes, because `AppShell` renders it through a getter on `focusedAgentId`.
  // The switch belongs to the request INSTANCE, not to the component that drew
  // it, so it must come back checked -- otherwise Approve silently omits the
  // choice the user made.
  // The panel's preset memo follows the composer menu's rule: a preset is
  // offered only when the live catalog carries every axis it sets. Claude's
  // presets both switch permissionMode, so the pill group appears exactly when
  // the catalog carries that group.
  it('draws the permission pills only while the catalog carries the preset axes', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(),
      ],
    })
    await waitFor(() => expect(screen.getByRole('radiogroup', { name: 'Permissions' })).toBeInTheDocument())

    // The catalog drops the permissionMode group: no preset the banner could
    // offer is applicable, so the group must disappear rather than draw pills
    // that would silently do nothing.
    cleanup()
    renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [],
    })
    await waitFor(() => expect(screen.queryByTestId('control-permissions-pill-group')).not.toBeInTheDocument())
  })

  // The Worker states which presets a provider offers. An agent that publishes none
  // draws no pill group, although its catalog carries the permission-mode axis.
  it('draws no permission pills for an agent that publishes no preset', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(),
      ],
      permissionPresets: [],
    })
    await waitFor(() => expect(screen.getByTestId('plan-approve-btn')).toBeInTheDocument())
    expect(screen.queryByRole('radiogroup', { name: 'Permissions' })).not.toBeInTheDocument()
  })

  it('draws plan permission choices without a settings change handler', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })

    renderPanel({
      controlStore,
      optionGroups: [
        claudePermissionModeGroup(),
      ],
    })

    await waitFor(() => expect(screen.getByRole('radiogroup', { name: 'Permissions' })).toBeInTheDocument())
    expect(within(screen.getByRole('radiogroup', { name: 'Permissions' })).getByRole('radio', { name: 'Smart' })).toBeChecked()
  })

  // The Worker refuses a settings change of a subagent. The answer to a plan carries its mode
  // itself, and the Worker applies that mode, so only the plan offers the choice.
  it('offers the permission choice of a subagent for its plan, and not for an ordinary request', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    const onSettingChange = vi.fn()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    renderPanel({
      controlStore,
      onControlAnswer,
      onSettingChange,
      optionGroups: [
        claudePermissionModeGroup(),
      ],
      parentAgentId: 'root-1',
    })

    await waitForControlActionsReady()
    const choices = within(screen.getByRole('radiogroup', { name: 'Permissions' }))
    expect(choices.getAllByRole('radio')).toHaveLength(3)
    expect(choices.getByRole('radio', { name: 'Smart' })).toBeChecked()
    fireEvent.click(choices.getByRole('radio', { name: 'Bypass' }))
    fireEvent.click(screen.getByTestId('plan-approve-btn'))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    const [, answer] = onControlAnswer.mock.calls[0] ?? []
    expect(submittedDecision(answer, 'plan')).toMatchObject({ approve: true, permissionMode: CLAUDE_MODE.BypassPermissions })
    expect(onSettingChange).not.toHaveBeenCalled()

    controlStore.removeRequest('a1', 'plan-1', 'claim-1')
    addControlRequest(controlStore, {
      requestId: 'bash-1',
      ...permissionRequest(),
      claimToken: 'claim-2',
    })
    await waitFor(() => expect(screen.getByTestId('control-allow-btn')).toBeInTheDocument())
    expect(screen.queryByRole('radiogroup', { name: 'Permissions' })).not.toBeInTheDocument()
  })

  // The panel is the only scope that holds BOTH halves the opening choice needs
  // -- the live catalog and the confirmed values -- so it is the only place the
  // wiring from `activePermissionPreset` to the drawn pill can be checked.
  it('opens an ordinary request on the preset the session already has on', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'bash-1',
      ...permissionRequest(),
      claimToken: 'claim-1',
    })
    const pill = () => within(screen.getByRole('radiogroup', { name: 'Permissions' }))

    // The session runs on Claude's bypass mode, so the group opens there and an
    // Allow keeps it there instead of dropping the session back to asking.
    const running = renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(CLAUDE_MODE.BypassPermissions),
      ],
    })
    await waitFor(() => expect(pill().getByRole('radio', { name: 'Bypass' })).toBeChecked())

    // Nothing on: the group opens on the option that changes nothing. Bypass
    // must never arrive without the user choosing it.
    running.unmount()
    cleanup()
    renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(),
      ],
    })
    await waitFor(() => expect(pill().getByRole('radio', { name: 'Unchanged' })).toBeChecked())
    expect(pill().getByRole('radio', { name: 'Bypass' })).not.toBeChecked()
  })

  // The pill choice belongs to the request INSTANCE like a switch: a rebuild of
  // the control component must not reset it to Unchanged.
  it('restores the permission pill choice of the rendered request instance after a remount', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    const bypassRadio = () => within(screen.getByRole('radiogroup', { name: 'Permissions' })).getByRole('radio', { name: 'Bypass' })
    const first = renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(),
      ],
    })

    await waitForControlActionsReady()
    fireEvent.click(bypassRadio())
    expect(bypassRadio()).toBeChecked()

    first.unmount()
    renderPanel({
      controlStore,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(),
      ],
    })

    // Polled: the saved record is read after the remount, not during it.
    await waitFor(() => expect(bypassRadio()).toBeChecked())
  })

  it('restores the saved permission choice synchronously so plan approval uses it immediately', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    const key = `${PREFIX_CONTROL_STATE}a1:plan-1:claim-1` as const
    localStorageSet(key, {
      choices: { 'control-permissions-pill': 'bypass' },
    })

    renderPanel({
      controlStore,
      onControlAnswer,
      onSettingChange: vi.fn(),
      optionGroups: [
        claudePermissionModeGroup(),
      ],
    })

    const approve = screen.getByTestId('plan-approve-btn')
    expect(within(screen.getByRole('radiogroup', { name: 'Permissions' })).getByRole('radio', { name: 'Bypass' })).toBeChecked()
    expect(approve).not.toBeDisabled()
    fireEvent.click(approve)

    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    // Called once above; `?? []` is the type-level guard alone.
    const [, answer] = onControlAnswer.mock.calls[0] ?? []
    expect(submittedDecision(answer, 'plan')).toMatchObject({ approve: true, permissionMode: CLAUDE_MODE.BypassPermissions })
  })

  it('restores the plan switches of the rendered request instance after a remount', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    const clearContext = () => screen.getByTestId('plan-clear-context-checkbox').querySelector('input[type="checkbox"]')!
    const first = renderPanel({ controlStore })

    await waitForControlActionsReady()
    fireEvent.click(clearContext())
    expect(clearContext()).toBeChecked()

    first.unmount()
    renderPanel({ controlStore })

    // Polled: the saved record is read after the remount, not during it.
    await waitFor(() => expect(clearContext()).toBeChecked())
  })

  // The same record covers the pill groups that a control request draws. A
  // permission prompt with a session grant, as the Worker reads Codex's, stores
  // its scope selection in that record.
  it('restores the allow scope of a permission prompt after a remount', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'perm-1',
      claimToken: 'claim-1',
      prompt: {
        kind: 'permission',
        permission: {
          options: [
            { optionId: 'turn', kind: 'allow_once', name: 'Allow' },
            {
              optionId: 'session',
              kind: 'allow_always',
              name: 'Allow for Session',
              scope: 'session',
            },
            { optionId: 'deny', kind: 'reject_once', name: 'Deny' },
          ],
        },
      },
    })
    const first = renderPanel({ controlStore, agentProvider: AgentProvider.CODEX })

    await waitForControlActionsReady()
    const sessionChoice = screen.getByRole('radio', { name: 'Session' })
    fireEvent.click(sessionChoice)
    expect(sessionChoice).toBeChecked()

    first.unmount()
    renderPanel({ controlStore, agentProvider: AgentProvider.CODEX })

    // Polled: the saved record is read after the remount, not during it.
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Session' })).toBeChecked())
  })

  // The record is written for EVERY control request now, not only a question,
  // because permission prompts and plan approvals carry saved choices. Answering
  // must therefore discard it: a record that outlived its request would be
  // storage that nothing can ever read again.
  it('discards the persisted switches of the answered request', async () => {
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    addControlRequest(controlStore, {
      requestId: 'plan-1',
      ...planRequest(),
      claimToken: 'claim-1',
    })
    renderPanel({ controlStore, onControlAnswer })
    const key = `${PREFIX_CONTROL_STATE}a1:plan-1:claim-1` as const

    await waitForControlActionsReady()
    fireEvent.click(screen.getByTestId('plan-clear-context-checkbox').querySelector('input[type="checkbox"]')!)
    await waitFor(() => {
      expect((localStorageGet<{ switches?: Record<string, boolean> }>(key))?.switches)
        .toEqual({ 'plan-clear-context-checkbox': true })
    })

    fireEvent.click(screen.getByTestId('plan-approve-btn'))

    await vi.waitFor(() => expect(localStorageGet(key)).toBeUndefined())
    // The choice still reached the decision; only the saved copy is gone.
    const [, answer] = onControlAnswer.mock.calls[0] ?? []
    expect(submittedDecision(answer, 'plan')).toMatchObject({ approve: true, clearContext: true })
  })

  // A cancel and re-ask reuses the request id with a FRESH claim token, so the
  // queue holds two instances of one id. Answering the head makes the second one
  // active without changing that id. Two things have to key on the instance for
  // this to come back empty: the effect that resets the answers, and the key
  // those answers are saved under. An id alone leaves the new question already
  // answered, and one Submit click then sends what the user chose for the
  // instance that went away.
  it('empties the answers for a question that reuses the request id', async () => {
    const controlStore = createControlStore()
    const original = questionRequest()
    // The re-ask asks a different first question.
    const revisedQuestions = original.prompt.kind === 'question'
      ? original.prompt.questions.map((question, index) => index === 0
          ? { ...question, question: 'Which cache?' }
          : question)
      : []
    addControlRequest(controlStore, {
      requestId: 'ask-1',
      ...original,
      claimToken: 'claim-1',
    })
    addControlRequest(controlStore, {
      requestId: 'ask-1',
      payload: {
        request: {
          tool_name: 'AskUserQuestion',
          input: { questions: revisedQuestions },
        },
      },
      prompt: { kind: 'question', questions: revisedQuestions },
      claimToken: 'claim-2',
    })
    renderPanel({ controlStore })

    fireEvent.click(screen.getByTestId('question-option-Postgres'))
    expect(screen.getByTestId('control-question-group')).toHaveTextContent('Which runtime?')

    controlStore.removeRequest('a1', 'ask-1', 'claim-1')

    expect(screen.getByTestId('control-question-group')).toHaveTextContent('Which cache?')
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
  })

  // The saved answers follow the instance too, not only the reset. A remount
  // must restore the instance's OWN page and selections -- that is what the
  // saved copy is for -- and must not restore a sibling instance's.
  it('restores the saved answers of the rendered request instance only', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'ask-1',
      ...questionRequest(),
      claimToken: 'claim-1',
    })
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:ask-1:claim-1`, {
      selections: {
        0: ['MySQL'],
      },
      currentPage: 1,
    })
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:ask-1:claim-2`, {
      selections: {
        0: ['Postgres'],
      },
      currentPage: 0,
    })
    renderPanel({ controlStore })

    await waitFor(() =>
      expect(screen.getByTestId('control-question-group')).toHaveTextContent('Which runtime?'))
  })
})

// What the keyboard layer asks the panel before it claims $mod+Enter. Getting
// this wrong loses messages, so each case pins one input that must count as
// "something to submit".
// A non-blocking question waits for the reader instead of taking the composer
// over. One banner line says it waits; the normal composer stays usable; the
// reader opens the question from the banner and closes it again with "Answer
// later".
describe('agent editor panel pending questions', () => {
  it('keeps native defaults when the sent prompt raises a question before acknowledgement', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    saveDraft('a1', 'Ask the optional languages form.', -1)
    const send = vi.fn(async () => {
      addControlRequest(controlStore, {
        requestId: 'native-languages',
        claimToken: 'native-languages-token',
        payload: {
          type: 'extension_ui_request',
          id: 'native-languages',
          method: 'form',
          html: '<form><fieldset><legend>Languages</legend><label><input type=checkbox name=langs value=go checked>Go</label><label><input type=checkbox name=langs value=rust>Rust</label><label><input type=checkbox name=langs value=old checked disabled>Old</label></fieldset></form>',
        },
        // The prompt that the Worker reads from the native form. It drops the
        // disabled default, which the reader cannot choose.
        prompt: {
          kind: 'question',
          questions: [
            {
              id: 'langs',
              question: 'Languages',
              multiSelect: true,
              allowEmpty: true,
              allowCustomText: true,
              initialSelections: ['0'],
              options: [
                { value: '0', label: 'Go' },
                { value: '1', label: 'Rust' },
              ],
            },
          ],
        },
      })
    })
    renderPanel({ controlStore, agentProvider: AgentProvider.OH_MY_PI, onSendMessage: send })
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe('Ask the optional languages form.'))
    await waitFor(() => expect(screen.getByTestId('send-button')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(send).toHaveBeenCalledOnce())
    await waitFor(() => expect(screen.getByTestId('question-option-Go').querySelector('input')).toBeChecked())
    expect(screen.getByTestId('question-option-Rust').querySelector('input')).not.toBeChecked()
  })

  it('rejects a file selection after an ineligible blocking request takes the composer', async () => {
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    const input = screen.getByTestId('file-input')
    expect(input).not.toBeDisabled()
    const read = vi.spyOn(FileReader.prototype, 'readAsArrayBuffer').mockImplementation(() => undefined)
    try {
      addControlRequest(controlStore, {
        requestId: 'late-select-only',
        prompt: {
          kind: 'question',
          questions: [
            {
              question: 'Pick one',
              allowCustomText: false,
              options: [{ label: 'Alpha' }],
            },
          ],
        },
      })
      await fireEvent.change(input, {
        target: {
          files: [
            new File(['late'], 'late.txt', { type: 'text/plain' }),
          ],
        },
      })
      expect(read).not.toHaveBeenCalled()
      expect(input).toBeDisabled()
      expect(getAttachments('a1')).toEqual([])
    }
    finally {
      read.mockRestore()
    }
  })

  it('stores a file selection under the control-request draft key while keeping normal draft empty', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    addControlRequest(controlStore, {
      requestId: 'open-question',
      claimToken: 'tok-open',
      ...questionRequest(),
    })
    await waitForControlActionsReady()
    const input = screen.getByTestId('file-input')
    expect(input).not.toBeDisabled()

    await fireEvent.change(input, {
      target: {
        files: [
          new File(['note'], 'note.txt', { type: 'text/plain' }),
        ],
      },
    })

    const page0Key = 'a1-ctrl-open-question:tok-open-q-0'
    await waitFor(() => expect(getAttachments(page0Key)).toHaveLength(1))
    expect(getAttachments(page0Key)[0]?.filename).toBe('note.txt')
    expect(getAttachments('a1')).toEqual([])
  })

  it('accepts a file selection while a non-blocking question stays closed', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'waiting-question',
      ...questionRequest(),
      nonBlocking: true,
    })
    renderPanel({ controlStore })
    const input = screen.getByTestId('file-input')
    expect(input).not.toBeDisabled()
    await fireEvent.change(input, {
      target: {
        files: [
          new File(['late'], 'late.txt', { type: 'text/plain' }),
        ],
      },
    })
    await waitFor(() => expect(getAttachments('a1')).toHaveLength(1))
    expect(getAttachments('a1')[0]?.filename).toBe('late.txt')
  })

  it('shows the banner and the normal composer while a non-blocking question stays closed', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q1',
      claimToken: 'tok-q1',
      ...questionRequest(),
      nonBlocking: true,
    })
    renderPanel({ controlStore })

    expect(screen.getByTestId('pending-questions-banner')).toHaveTextContent('The agent asked a question.')
    expect(screen.getByTestId('send-button')).toBeInTheDocument()
    expect(screen.queryByTestId('control-banner')).not.toBeInTheDocument()

    // The one attachment predicate answers through the plus menu: a closed
    // question keeps the composer free, so it accepts files.
    await fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    expect(screen.getByTestId('composer-attach-file')).not.toBeDisabled()
  })

  it('opens the question from the banner and closes it again with Answer Later', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q1',
      claimToken: 'tok-q1',
      ...questionRequest(),
      nonBlocking: true,
    })
    renderPanel({
      controlStore,
      onControlAnswer: async () => 'answered',
    })

    fireEvent.click(screen.getByTestId('pending-questions-answer'))

    await waitFor(() => expect(screen.getByTestId('control-banner')).toBeInTheDocument())
    expect(screen.getByTestId('control-answer-later')).toBeInTheDocument()
    expect(screen.queryByTestId('pending-questions-banner')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('control-answer-later'))

    await waitFor(() => expect(screen.getByTestId('pending-questions-banner')).toBeInTheDocument())
    expect(screen.queryByTestId('control-banner')).not.toBeInTheDocument()
  })

  it('groups multiple non-blocking questions into one paginated form and submits them together', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q1',
      claimToken: 'tok-q1',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which color?',
            options: [
              { label: 'Red' },
              { label: 'Blue' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    addControlRequest(controlStore, {
      requestId: 'q2',
      claimToken: 'tok-q2',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which shape?',
            options: [
              { label: 'Round' },
              { label: 'Square' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    const onControlAnswerGroup = vi.fn<ControlAnswerGroupHandler>(async () => 'answered')
    renderPanel({
      agentProvider: AgentProvider.CODEX,
      controlStore,
      onControlAnswer: async () => 'answered',
      onControlAnswerGroup,
    })

    expect(screen.getByTestId('pending-questions-banner')).toHaveTextContent('The agent asked 2 questions.')
    fireEvent.click(screen.getByTestId('pending-questions-answer'))
    await waitFor(() => expect(screen.getByText('Question 1 of 2')).toBeInTheDocument())
    await waitFor(() => expect(screen.getByTestId('control-actions')).not.toBeDisabled())
    expect(screen.getByText('Which color?')).toBeInTheDocument()
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()

    fireEvent.click(screen.getByTestId('question-option-Red'))
    await waitFor(() => expect(screen.getByText('Question 2 of 2')).toBeInTheDocument())
    expect(screen.getByText('Which shape?')).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('question-option-Round'))
    await waitFor(() => expect(screen.getByTestId('control-submit-btn')).toBeEnabled())
    fireEvent.click(screen.getByTestId('control-submit-btn'))

    await waitFor(() => expect(onControlAnswerGroup).toHaveBeenCalledOnce())
    const [entries] = onControlAnswerGroup.mock.calls[0] ?? []
    expect(entries).toHaveLength(2)
    expect(entries?.[0]?.request.requestId).toBe('q1')
    expect(entries?.[0]?.decision).toMatchObject({
      kind: {
        case: 'question',
        value: {
          answers: [
            {
              selected: ['Red'],
              customText: '',
            },
          ],
        },
      },
    })
    expect(entries?.[1]?.request.requestId).toBe('q2')
    expect(entries?.[1]?.decision).toMatchObject({
      kind: {
        case: 'question',
        value: {
          answers: [
            {
              selected: ['Round'],
              customText: '',
            },
          ],
        },
      },
    })
  })

  it('skips only the active page in a non-blocking question group and preserves sibling answers', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q1',
      claimToken: 'tok-q1',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which color?',
            options: [
              { label: 'Red' },
              { label: 'Blue' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    addControlRequest(controlStore, {
      requestId: 'q2',
      claimToken: 'tok-q2',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which shade?',
            options: [
              { label: 'Light' },
              { label: 'Dark' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    addControlRequest(controlStore, {
      requestId: 'q3',
      claimToken: 'tok-q3',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which shape?',
            options: [
              { label: 'Round' },
              { label: 'Square' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    const onControlAnswer = vi.fn<ControlAnswerHandler>(async (request) => {
      controlStore.removeRequest(request.agentId, request.requestId, request.claimToken)
      return 'answered'
    })
    const onControlAnswerGroup = vi.fn<ControlAnswerGroupHandler>(async () => 'answered')
    renderPanel({
      agentProvider: AgentProvider.CODEX,
      controlStore,
      onControlAnswer,
      onControlAnswerGroup,
    })

    fireEvent.click(screen.getByTestId('pending-questions-answer'))
    await waitFor(() => expect(screen.getByText('Question 1 of 3')).toBeInTheDocument())
    await waitFor(() => expect(screen.getByTestId('control-actions')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('question-option-Red'))
    await waitFor(() => expect(screen.getByText('Question 2 of 3')).toBeInTheDocument())
    expect(screen.getByText('Which shade?')).toBeInTheDocument()

    // Skip Q2: only Q2 is dismissed, Q1 keeps its answer, and Q3 becomes page 2 of 2.
    fireEvent.click(screen.getByTestId('control-skip-btn'))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    expect(onControlAnswer.mock.calls[0]?.[0].requestId).toBe('q2')
    await waitFor(() => expect(screen.getByText('Question 2 of 2')).toBeInTheDocument())
    expect(screen.getByText('Which shape?')).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('question-option-Round'))
    await waitFor(() => expect(screen.getByTestId('control-submit-btn')).toBeEnabled())
    fireEvent.click(screen.getByTestId('control-submit-btn'))

    await waitFor(() => expect(onControlAnswerGroup).toHaveBeenCalledOnce())
    const [entries] = onControlAnswerGroup.mock.calls[0] ?? []
    expect(entries?.map((e: { request: { requestId: string } }) => e.request.requestId)).toEqual(['q1', 'q3'])
    expect(entries?.[0]?.decision).toMatchObject({
      kind: {
        case: 'question',
        value: {
          answers: [
            {
              selected: ['Red'],
              customText: '',
            },
          ],
        },
      },
    })
    expect(entries?.[1]?.decision).toMatchObject({
      kind: {
        case: 'question',
        value: {
          answers: [
            {
              selected: ['Round'],
              customText: '',
            },
          ],
        },
      },
    })
  })

  it('appends a newly arriving non-blocking question without clearing existing answers', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q1',
      claimToken: 'tok-q1',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which color?',
            options: [
              { label: 'Red' },
              { label: 'Blue' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    const onControlAnswerGroup = vi.fn<ControlAnswerGroupHandler>(async () => 'answered')
    renderPanel({
      agentProvider: AgentProvider.CODEX,
      controlStore,
      onControlAnswer: async () => 'answered',
      onControlAnswerGroup,
    })

    fireEvent.click(screen.getByTestId('pending-questions-answer'))
    await waitFor(() => expect(screen.getByText('Which color?')).toBeInTheDocument())
    await waitFor(() => expect(screen.getByTestId('control-actions')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('question-option-Red'))
    expect(screen.getByTestId('question-option-Red').querySelector('input')).toBeChecked()

    // A second async question arrives while Q1 is open and answered.
    addControlRequest(controlStore, {
      requestId: 'q2',
      claimToken: 'tok-q2',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Which shape?',
            options: [
              { label: 'Round' },
              { label: 'Square' },
            ],
          },
        ],
      },
      nonBlocking: true,
    })
    await waitFor(() => expect(screen.getByText('Question 1 of 2')).toBeInTheDocument())
    expect(screen.getByTestId('question-option-Red').querySelector('input')).toBeChecked()
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
  })

  it('shows no Answer Later button for a blocking request', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'b1',
      claimToken: 'tok-b1',
      ...questionRequest(),
    })
    renderPanel({ controlStore })

    await waitFor(() => expect(screen.getByTestId('control-banner')).toBeInTheDocument())
    expect(screen.queryByTestId('control-answer-later')).not.toBeInTheDocument()
  })
})

describe('agent editor panel composer emptiness', () => {
  /**
   * The handle the panel registered, once the editor has installed its live
   * document ref (`getEditorRef`). Uses `vi.waitFor` because `beforeEach`
   * enables Vitest fake timers, which freeze `@testing-library/dom`'s `waitFor`.
   */
  async function registeredHandle() {
    await vi.waitFor(() => {
      expect(getActiveChatPanel()).toBeDefined()
      expect(getEditorRef('a1')).toBeDefined()
    })
    return getActiveChatPanel()!
  }

  it('reports nothing to submit for an untouched composer', async () => {
    renderPanel()
    expect((await registeredHandle()).hasPendingInput()).toBe(false)
  })

  it('reports something to submit once the composer holds text', async () => {
    renderPanel()
    const handle = await registeredHandle()
    getEditorRef('a1')?.set('hello')
    expect(handle.hasPendingInput()).toBe(true)
  })

  /**
   * The regression guard for the whole design.
   *
   * `hasContent` is fed by a listener debounced 200 ms, and the fake timers here
   * are never advanced -- so a `hasPendingInput` built on that signal would
   * still read empty and the steer shortcut would swallow the keypress that was
   * meant to send this text. `insert` dispatches a real ProseMirror transaction
   * WITHOUT calling `onContentChange`, which is exactly the window the user
   * types into.
   *
   * The Send button assertion is what stops the case passing by accident: it
   * proves the two sources genuinely disagree at this instant.
   */
  it('counts a character typed inside the debounce window, because the send path reads the same live document', async () => {
    const { getByRole } = renderPanel()
    const handle = await registeredHandle()
    getEditorRef('a1')?.insert('h')

    expect(handle.hasPendingInput()).toBe(true)
    expect(
      (getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled,
      'the debounced signal has not caught up yet, which is the point',
    ).toBe(true)
  })

  it('reports something to submit while a control request waits for approval', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'r1',
      ...permissionRequest(),
    })
    renderPanel({ controlStore })
    expect((await registeredHandle()).hasPendingInput()).toBe(true)
  })

  // An empty submit ANSWERS a permission prompt, but it answers an ask-user
  // question with nothing -- so that one is not something to submit.
  it('reports nothing to submit while an ask-user question waits', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'r1',
      ...questionRequest(),
    })
    renderPanel({ controlStore })
    expect((await registeredHandle()).hasPendingInput()).toBe(false)
  })

  // Such a request draws its own field in place of the composer. `$mod+Enter` in that
  // field must reach the field, so the shortcut for the input queue must not claim it.
  it.each<{ kind: string, prompt: ControlRequest['prompt'] }>([
    { kind: 'dialog', prompt: { kind: 'dialog', dialog: { title: 'Branch name', variant: 'input' } } },
    { kind: 'elicitation', prompt: { kind: 'elicitation', elicitation: { message: 'Which region?', mode: 'form' } } },
  ])('reports something to submit while a request of the kind $kind hides the composer', async ({ prompt }) => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, { requestId: 'r1', editorRole: 'none', prompt })
    renderPanel({ controlStore })
    expect((await registeredHandle()).hasPendingInput()).toBe(true)
  })
})

describe('agent editor panel', () => {
  it('offers the Hermes action while input is disabled and preserves the draft and cursor', async () => {
    const run = vi.fn()
    const onSendMessage = vi.fn()
    const draft = { content: 'Keep drafting after restart.', cursor: 6 }
    saveDraft('a1', draft.content, draft.cursor)
    const [disabledReason, setDisabledReason] = createSignal<string>()
    const { unmount } = renderPanel({
      get disabledReason() { return disabledReason() },
      agentProvider: AgentProvider.HERMES,
      restartAction: {
        agentId: 'a1',
        kind: 'gateway',
        label: 'Restart Hermes Gateway…',
        disabled: false,
        run,
      },
      onSendMessage,
    })
    await vi.waitFor(() => expect(getEditorRef('a1')?.get()).toBe(draft.content))
    setDisabledReason('Input is unavailable.')
    expect(getEditorRef('a1')?.writable()).toBe(false)
    expect(screen.getByTestId('send-button')).toBeDisabled()

    await fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    await fireEvent.click(screen.getByText('Restart Hermes Gateway…'))
    expect(run).toHaveBeenCalledOnce()
    expect(onSendMessage).not.toHaveBeenCalled()
    expect(getEditorRef('a1')?.get()).toBe(draft.content)

    unmount()
    await flushStorageWrites()
    expect(await loadDraft('a1')).toEqual(draft)
  })

  it('marks the registered editor non-writable when the control request hides the input or is submitting', async () => {
    const controlStore = createControlStore()
    const hiddenReq = testControlRequest({
      agentId: 'a1',
      requestId: 'hidden-1',
      claimToken: 'tok-hidden',
      editorRole: 'none',
      prompt: { kind: 'dialog', dialog: { title: 'Confirm', variant: 'confirm' } },
    })
    controlStore.addRequest('a1', hiddenReq)

    const sendGate = deferred<ControlAnswerResult>()
    renderPanel({
      controlStore,
      onControlAnswer: () => sendGate.promise,
    })

    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(getEditorRef('a1')?.writable()).toBe(false)
    expect(insertIntoAgentEditor('a1', '> Hidden quote')).toBe('refused')
    expect(getEditorRef('a1')?.get()).toBe('')

    // Switch to a writable feedback request, then hold submission in flight.
    const feedbackReq = testControlRequest({
      agentId: 'a1',
      requestId: 'plan-1',
      claimToken: 'tok-plan',
      editorRole: 'feedback',
      prompt: { kind: 'plan', text: 'Plan body' },
    })
    controlStore.removeRequest('a1', 'hidden-1', 'tok-hidden')
    controlStore.addRequest('a1', feedbackReq)
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))

    expect(insertIntoAgentEditor('a1', '> Plan feedback')).toBe('inserted')
    expect(getEditorRef('a1')?.get()).toBe('> Plan feedback')

    fireEvent.click(await screen.findByRole('button', { name: 'Send Feedback' }))
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(false))
    expect(insertIntoAgentEditor('a1', '> While sending')).toBe('refused')
    sendGate.resolve('failed')
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
  })

  it('flushes a queued quote into the restored question page instead of page 0', async () => {
    const controlStore = createControlStore()
    const request = testControlRequest({
      agentId: 'a1',
      requestId: 'q-pages',
      claimToken: 'tok-pages',
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [
          { question: 'Page 1?', options: [{ label: 'One' }] },
          { question: 'Page 2?', options: [{ label: 'Two' }] },
        ],
      },
    })
    controlStore.addRequest('a1', request)
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:q-pages:tok-pages`, {
      selections: {},
      customTexts: {},
      currentPage: 1,
    })
    await saveDraft(controlDraftKey('a1', request, 0), 'Page 0 draft', 12)
    await saveDraft(controlDraftKey('a1', request, 1), 'Page 1 draft', 12)

    const onDropped = vi.fn()
    expect(insertIntoAgentEditor('a1', '> Quoted for page 2', 'block', { onDropped })).toBe('queued')

    renderPanel({ controlStore })

    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe('Page 1 draft\n\n> Quoted for page 2'))
    expect(onDropped).not.toHaveBeenCalled()
    expect(await loadDraft(controlDraftKey('a1', request, 0))).toMatchObject({ content: 'Page 0 draft' })
  })

  it('drops a queued quote when the restored question page forbids custom text', async () => {
    const controlStore = createControlStore()
    const request = testControlRequest({
      agentId: 'a1',
      requestId: 'q-mixed',
      claimToken: 'tok-mixed',
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [
          { question: 'Page 1?', options: [{ label: 'One' }] },
          { question: 'Page 2?', options: [{ label: 'Two' }], allowCustomText: false },
        ],
      },
    })
    controlStore.addRequest('a1', request)
    localStorageSet(`${PREFIX_CONTROL_STATE}a1:q-mixed:tok-mixed`, {
      selections: {},
      customTexts: {},
      currentPage: 1,
    })

    const onDropped = vi.fn()
    expect(insertIntoAgentEditor('a1', '> Should drop', 'block', { onDropped })).toBe('queued')

    renderPanel({ controlStore })

    await waitFor(() => expect(onDropped).toHaveBeenCalledWith('read-only'))
    expect(getEditorRef('a1')?.writable()).toBe(false)
    expect(getEditorRef('a1')?.get()).toBe('')
  })

  it.each([false, true])('requests recovery for an empty unpaused queue without answering a control (blocking control=%s)', async (blockingControl) => {
    const recovery = create(AgentInputProcessRecoverySchema, {
      outputGeneration: 4n,
      agentSessionId: 'session-4',
      agentProvider: AgentProvider.CODEX,
      processInstanceId: 'process-4',
    })
    const onRecoverInputProcess = vi.fn()
    const onSetQueuePaused = vi.fn(async () => {})
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>(async () => 'answered')
    if (blockingControl) {
      addControlRequest(controlStore, {
        requestId: 'pending-permission',
        ...permissionRequest(),
      })
    }
    renderPanel({
      controlStore,
      onControlAnswer,
      agentProvider: AgentProvider.CODEX,
      inputQueue: create(AgentInputQueueSnapshotSchema, { processRecovery: recovery }),
      onRecoverInputProcess,
      onSetQueuePaused,
    })
    expect(screen.queryByTestId('queue-pause-button')).toBeNull()
    const banner = screen.getByTestId('queue-pause-banner')
    expect(banner).not.toHaveTextContent(/paused/i)
    await fireEvent.click(within(banner).getByRole('button', { name: 'Recover Login' }))
    expect(onRecoverInputProcess).toHaveBeenCalledExactlyOnceWith(recovery)
    expect(onSetQueuePaused).not.toHaveBeenCalled()
    expect(onControlAnswer).not.toHaveBeenCalled()
    expect(controlStore.getRequests('a1')).toHaveLength(blockingControl ? 1 : 0)
  })

  it('shows the queue pause control without a control request', () => {
    renderPanel()
    expect(screen.getByTestId('queue-pause-button')).toHaveTextContent('Pause Queue')
  })

  it('gives the composer actions a name although a phone hides their labels', () => {
    renderPanel()
    // Each label is a `display: none` span below `sm`, and that reaches
    // neither a screen reader nor a by-name lookup. The aria-label does.
    expect(screen.getByTestId('queue-pause-button')).toHaveAttribute('aria-label', 'Pause Queue')
    expect(screen.getByTestId('send-button')).toHaveAttribute('aria-label', 'Send')
  })

  it('shows an icon beside the queue pause label', () => {
    renderPanel()
    expect(screen.getByTestId('queue-pause-button').querySelector('svg')).not.toBeNull()
  })

  it('sizes every composer action with the shared compact style', () => {
    // The footer slot's own rule states no size, so a button that omits this
    // style falls back to the full-size metrics and breaks the row it shares
    // with the `[+]` button, whose height uses the same compact metrics.
    renderPanel({
      agentActivity: AgentActivityState.WORKING,
      onInterrupt: vi.fn(),
    })

    expect(screen.getByTestId('queue-pause-button')).toHaveClass('outline', compactControl)
    expect(screen.getByTestId('interrupt-button')).toHaveClass('outline', compactControl)
    expect(screen.getByTestId('send-button')).toHaveClass(compactControl)
    expect(screen.getByTestId('send-button')).not.toHaveClass('outline')
  })

  it('stops interrupt loading when the request settles and background work keeps the button visible', async () => {
    let finishInterrupt: () => void = () => {}
    const onInterrupt = vi.fn(() => new Promise<void>((resolve) => {
      finishInterrupt = resolve
    }))
    renderPanel({ agentActivity: AgentActivityState.WORKING, onInterrupt })

    const interrupt = screen.getByTestId('interrupt-button')
    fireEvent.click(interrupt)
    expect(interrupt).toBeDisabled()
    expect(interrupt).toHaveTextContent('Interrupting…')

    finishInterrupt()
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(1_000)

    expect(interrupt).not.toBeDisabled()
    expect(interrupt).toHaveTextContent('Interrupt')
    expect(onInterrupt).toHaveBeenCalledOnce()
  })

  it('stops interrupt loading when the request reports a failure', async () => {
    const onInterrupt = vi.fn().mockRejectedValue(new Error('interrupt failed'))
    renderPanel({ agentActivity: AgentActivityState.WORKING, onInterrupt })

    const interrupt = screen.getByTestId('interrupt-button')
    fireEvent.click(interrupt)
    expect(interrupt).toBeDisabled()

    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(1_000)

    expect(interrupt).not.toBeDisabled()
    expect(interrupt).toHaveTextContent('Interrupt')
  })

  it('keeps interrupt loading on the tab that sent the request', async () => {
    const [agentId, setAgentId] = createSignal('a1')
    let finishInterrupt: () => void = () => {}
    const request = new Promise<void>((resolve) => {
      finishInterrupt = resolve
    })
    const onInterrupt = vi.fn(() => request)
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          onInterrupt={onInterrupt}
          agentActivity={AgentActivityState.WORKING}
        />
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getByTestId('interrupt-button'))
    expect(screen.getByTestId('interrupt-button')).toBeDisabled()

    setAgentId('a2')
    expect(screen.getByTestId('interrupt-button')).not.toBeDisabled()
    expect(screen.getByTestId('interrupt-button')).toHaveTextContent('Interrupt')

    setAgentId('a1')
    expect(screen.getByTestId('interrupt-button')).toBeDisabled()
    expect(screen.getByTestId('interrupt-button')).toHaveTextContent('Interrupting…')

    finishInterrupt()
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(1_000)
    expect(screen.getByTestId('interrupt-button')).not.toBeDisabled()
  })

  it('keeps queue-pause loading on the tab that sent the request', async () => {
    const [agentId, setAgentId] = createSignal('a1')
    let finishPause: () => void = () => {}
    const request = new Promise<void>((resolve) => {
      finishPause = resolve
    })
    const onSetQueuePaused = vi.fn(() => request)
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={create(AgentInputQueueSnapshotSchema, {
          })}
          onSetQueuePaused={onSetQueuePaused}
        />
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getByTestId('queue-pause-button'))
    expect(screen.getByTestId('queue-pause-button')).toBeDisabled()

    setAgentId('a2')
    expect(screen.getByTestId('queue-pause-button')).not.toBeDisabled()

    setAgentId('a1')
    expect(screen.getByTestId('queue-pause-button')).toBeDisabled()

    finishPause()
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByTestId('queue-pause-button')).not.toBeDisabled()
  })

  it('shows no pause banner while the queue runs', () => {
    renderPanel()
    expect(screen.queryByTestId('queue-pause-banner')).not.toBeInTheDocument()
  })

  it('turns the pause toggle into Resume Queue, in the label and in the name', () => {
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.MANUAL,
    })
    const { unmount } = render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId: 'w1' })}
          repoGitStore={createRepoGitStore()}
          gitTab={{ workerId: 'w1', gitToplevel: WORKTREE_DIR }}
          onSendMessage={() => {}}
          branchActions={stubBranchMenuActions()}
          branchWorkerId="w1"
          inputQueue={snapshot}
        />
      </PreferencesProvider>
    ))

    const toggle = screen.getByTestId('queue-pause-button')
    // Both halves, because below `sm` the label is `display: none` and the
    // aria-label is the button's only name. The visible word must also stay
    // INSIDE that name, or a voice-control user cannot address it.
    expect(toggle).toHaveTextContent('Resume Queue')
    expect(toggle).toHaveAttribute('aria-label', 'Resume Queue')
    // A `Play` icon, not the `Pause` one it shows at rest. `lucide-solid` puts
    // the icon's own name in the class list, which is the only handle on which
    // glyph rendered.
    expect(toggle.querySelector('svg')?.getAttribute('class')).toContain('play')
    unmount()
  })

  // A read-only subagent tab takes no message, so its queue can hold none. An
  // interrupt still pauses that queue, and a banner or toggle there would offer
  // an action that the tab cannot take.
  it('draws no queue controls on a read-only subagent tab whose queue paused', () => {
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.INTERRUPTED,
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="c1"
          agent={agent({ workerId: 'w1' })}
          repoGitStore={createRepoGitStore()}
          gitTab={{ workerId: 'w1', gitToplevel: WORKTREE_DIR }}
          onSendMessage={() => {}}
          branchActions={stubBranchMenuActions()}
          branchWorkerId="w1"
          inputQueue={snapshot}
          disabledReason="This subagent takes no messages."
        />
      </PreferencesProvider>
    ))

    expect(screen.queryByTestId('queue-pause-banner')).not.toBeInTheDocument()
    expect(screen.queryByTestId('queue-pause-banner-resume')).not.toBeInTheDocument()
    expect(screen.queryByTestId('queue-pause-button')).not.toBeInTheDocument()
  })

  it('says Send will queue while the queue is paused', () => {
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.INTERRUPTED,
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId: 'w1' })}
          repoGitStore={createRepoGitStore()}
          gitTab={{ workerId: 'w1', gitToplevel: WORKTREE_DIR }}
          onSendMessage={() => {}}
          branchActions={stubBranchMenuActions()}
          branchWorkerId="w1"
          inputQueue={snapshot}
        />
      </PreferencesProvider>
    ))

    // The banner explains the pause even though the queue holds no items --
    // the case where nothing else on screen says anything.
    expect(screen.getByTestId('queue-pause-banner')).toHaveTextContent(
      'Queue paused because the agent was interrupted.',
    )
    // And the press itself says what it will do. The visible word stays inside
    // the accessible name, so a by-name lookup and voice control still match.
    const send = screen.getByTestId('send-button')
    expect(send).toHaveAttribute('aria-label', 'Add to Queue')
    expect(send).toHaveTextContent('Queue')
  })

  it('resumes the queue from the banner button', async () => {
    const onSetQueuePaused = vi.fn().mockResolvedValue(undefined)
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.AGENT_STOPPED,
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId: 'w1' })}
          repoGitStore={createRepoGitStore()}
          gitTab={{ workerId: 'w1', gitToplevel: WORKTREE_DIR }}
          onSendMessage={() => {}}
          branchActions={stubBranchMenuActions()}
          branchWorkerId="w1"
          inputQueue={snapshot}
          onSetQueuePaused={onSetQueuePaused}
        />
      </PreferencesProvider>
    ))

    await fireEvent.click(screen.getByTestId('queue-pause-banner-resume'))
    expect(onSetQueuePaused).toHaveBeenCalledExactlyOnceWith('a1', false)
  })

  it('sends one pause RPC for two fast presses of Resume', async () => {
    let settle: () => void = () => {}
    const onSetQueuePaused = vi.fn(() => new Promise<void>((resolve) => {
      settle = resolve
    }))
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.AGENT_STOPPED,
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId: 'w1' })}
          repoGitStore={createRepoGitStore()}
          gitTab={{ workerId: 'w1', gitToplevel: WORKTREE_DIR }}
          onSendMessage={() => {}}
          branchActions={stubBranchMenuActions()}
          branchWorkerId="w1"
          inputQueue={snapshot}
          onSetQueuePaused={onSetQueuePaused}
        />
      </PreferencesProvider>
    ))

    // Nothing updates optimistically: `paused` moves only when the Worker's
    // snapshot lands, so the button still reads Resume for the whole round trip
    // and invites a second press. The state converges either way, because the
    // RPC carries an absolute boolean -- but a failure raises one warn toast per
    // call, so two presses of one intent raise two toasts.
    const resume = screen.getByTestId('queue-pause-banner-resume')
    await fireEvent.click(resume)
    await fireEvent.click(resume)
    expect(onSetQueuePaused).toHaveBeenCalledTimes(1)
    expect(resume).toBeDisabled()
    // The composer's own toggle is the SAME intent, so it is refused too.
    expect(screen.getByTestId('queue-pause-button')).toBeDisabled()

    settle()
    await Promise.resolve()
    await Promise.resolve()
    expect(resume).not.toBeDisabled()
  })

  it('blocks new attachments while an enqueue remains in flight', async () => {
    vi.useRealTimers()
    const attachment = testAttachment({ id: 'pending-1', filename: 'pending.txt' })
    setAttachments('a1', [attachment])
    let finishEnqueue: (() => void) | undefined
    const cleared = vi.fn()
    const onSendMessage = vi.fn(() => new Promise<void>((resolve) => {
      finishEnqueue = resolve
    }))
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={onSendMessage}
          onLayoutChange={cleared}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByTestId('send-button')).toBeEnabled())
    cleared.mockClear()
    fireEvent.click(screen.getByTestId('send-button'))

    await waitFor(() => expect(onSendMessage).toHaveBeenCalledWith('', [attachment], ''))
    expect(screen.getByTestId('file-input')).toBeDisabled()
    finishEnqueue?.()
    expect(cleared).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.getByTestId('file-input')).not.toBeDisabled())
  })

  // The spinner holds for a debounce window after the enqueue resolves, so it
  // never flashes away. That window must not hold the attachment paths: the
  // enqueue takes milliseconds, and a composer that refuses a paste, a drop and
  // the file picker for the rest of the second is the bug this pins.
  it('accepts an attachment while the send spinner still holds its debounce', async () => {
    vi.useRealTimers()
    let finishEnqueue: (() => void) | undefined
    const onSendMessage = vi.fn(() => new Promise<void>((resolve) => {
      finishEnqueue = resolve
    }))
    saveDraft('a1', 'queued text', -1)
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={onSendMessage}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())

    // Fake `setTimeout` alone, so the 1000 ms debounce cannot fire on its own
    // while every assertion below runs. A full fake clock also stops the
    // FileReader that `addFiles` awaits, and the read never completes.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalledWith('queued text', undefined, ''))
    expect(screen.getByTestId('file-input')).toBeDisabled()
    expect(screen.getByTestId('send-spinner')).toBeInTheDocument()

    finishEnqueue?.()
    await waitFor(() => expect(screen.getByTestId('file-input')).not.toBeDisabled())

    // The enqueue settled, so every attachment path opens again -- while the
    // spinner still shows, which is what proves the two are separate.
    expect(screen.getByTestId('send-spinner')).toBeInTheDocument()
    await attachFiles(new File(['hello'], 'hello.txt', { type: 'text/plain' }))
    await waitFor(() => expect(getAttachments('a1').map(file => file.filename)).toEqual(['hello.txt']))

    await fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    expect(screen.getByTestId('composer-attach-file')).not.toBeDisabled()

    // The spinner clears only when its own debounce ends.
    vi.advanceTimersByTime(1000)
    expect(screen.queryByTestId('send-spinner')).not.toBeInTheDocument()
  })

  it('clears only the submitted draft after an agent switch', async () => {
    const onLayoutChange = vi.fn()
    vi.useRealTimers()
    const [agentId, setAgentId] = createSignal('a1')
    const attachmentA = testAttachment({ filename: 'attachment-a.txt' })
    const attachmentB = testAttachment({ filename: 'attachment-b.txt' })
    setAttachments('a1', [attachmentA])
    setAttachments('a2', [attachmentB])
    saveDraft('a1', 'draft a', -1)
    saveDraft('a2', 'draft b', -1)
    let finishEnqueue: (() => void) | undefined
    const onSendMessage = vi.fn(() => new Promise<void>((resolve) => {
      finishEnqueue = resolve
    }))
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={onSendMessage}
          onLayoutChange={onLayoutChange}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('send-button'))
    expect(onSendMessage).toHaveBeenCalledWith('draft a', [attachmentA], '')

    setAgentId('a2')
    await waitFor(() => expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('draft b'))
    expect(screen.getByTestId('file-input')).not.toBeDisabled()
    await waitFor(() => expect(screen.getByTestId('send-button')).not.toBeDisabled())
    expect(screen.queryByTestId('send-spinner')).not.toBeInTheDocument()

    setAgentId('a1')
    await waitFor(() => expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('draft a'))
    expect(screen.getByTestId('file-input')).toBeDisabled()
    expect(screen.getByTestId('send-button')).toBeDisabled()
    expect(screen.getByTestId('send-spinner')).toBeInTheDocument()

    setAgentId('a2')
    await waitFor(() => expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('draft b'))
    onLayoutChange.mockClear()
    finishEnqueue?.()
    // Wait on the draft that the send clears, not on the composer re-opening:
    // the attachment paths open one microtask before the editor clears its
    // submitted draft.
    await waitFor(async () => expect((await loadDraft('a1')).content).toBe(''))

    expect(screen.getByTestId('file-input')).not.toBeDisabled()
    expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('draft b')
    expect((await loadDraft('a2')).content).toBe('draft b')
    expect(getAttachments('a1')).toEqual([])
    expect(onLayoutChange).not.toHaveBeenCalled()
    expect(getAttachments('a2')).toEqual([attachmentB])
  })

  // The focus of a terminal or file tab unmounts the composer.
  it('clears the sent files when the panel unmounts before the enqueue settles', async () => {
    vi.useRealTimers()
    setAttachments('a1', [testAttachment({ filename: 'sent.txt' })])
    saveDraft('a1', 'draft a', -1)
    const enqueued = deferred<void>()
    const [shown, setShown] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <Show when={shown()}>
          <AgentEditorPanel
            agentId="a1"
            agent={agent()}
            repoGitStore={createRepoGitStore()}
            onSendMessage={() => enqueued.promise}
          />
        </Show>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe('draft a'))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('send-button'))
    setShown(false)
    enqueued.resolve()
    await waitFor(async () => expect((await loadDraft('a1')).content).toBe(''))

    expect(getAttachments('a1')).toEqual([])
    setShown(true)
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
  })

  it('keeps an insertion queued until the destination draft loads', async () => {
    vi.useRealTimers()
    const [agentId, setAgentId] = createSignal('a1')
    const releaseDraft = deferred<void>()
    const hydrate = scheduleDrafts.hydrateScheduleDraft
    const draftRead = vi.spyOn(scheduleDrafts, 'hydrateScheduleDraft').mockImplementation(async (key) => {
      if (key === 'a2')
        await releaseDraft.promise
      return hydrate(key)
    })
    try {
      saveDraft('a1', 'First agent draft', -1)
      saveDraft('a2', 'Second agent draft', -1)
      render(() => (
        <PreferencesProvider>
          <AgentEditorPanel
            agentId={agentId()}
            agent={agent()}
            repoGitStore={createRepoGitStore()}
            onSendMessage={() => {}}
          />
        </PreferencesProvider>
      ))
      await waitFor(() => expect(getEditorRef('a1')?.get()).toBe('First agent draft'))
      setAgentId('a2')
      expect(insertIntoAgentEditor('a2', '> Selected excerpt')).toBe('queued')
      releaseDraft.resolve()

      await waitFor(() => expect(getEditorRef('a2')?.get()).toContain('> Selected excerpt'))
      expect(getEditorRef('a2')?.get()).toContain('Second agent draft')
      expect((await loadDraft('a1')).content).toBe('First agent draft')
      expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveFocus()
    }
    finally {
      releaseDraft.resolve()
      draftRead.mockRestore()
    }
  })

  it('does not clear a new agent queue edit when the old save finishes', async () => {
    vi.useRealTimers()
    const [agentId, setAgentId] = createSignal('a1')
    const queue = (id: string) => create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: `owned-${id}`,
          text: `preview ${id}`,
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
          editOwnerClientId: 'client-a',
        },
      ],
    })
    const onBeginQueueEdit = vi.fn((agentId: string) => Promise.resolve({
      snapshot: queue(agentId),
      attachments: [],
      text: `full ${agentId}`,
    }))
    let finishSave: (() => void) | undefined
    const onUpdateQueueItem = vi.fn(() => new Promise<void>((resolve) => {
      finishSave = resolve
    }))
    saveDraft('a1-queue-owned-a1', 'saved a1 edit', -1)
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={queue(agentId())}
          queueClientId="client-a"
          onBeginQueueEdit={onBeginQueueEdit}
          onUpdateQueueItem={onUpdateQueueItem}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('saved a1 edit'))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('send-button'))
    // The item holds no schedule and the save keeps it so, so the save omits it.
    expect(onUpdateQueueItem).toHaveBeenCalledWith('a1', expect.objectContaining({ id: 'owned-a1' }), 'saved a1 edit', [], undefined)

    setAgentId('a2')
    await waitFor(() => expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('full a2'))
    finishSave?.()
    await waitFor(() => expect(screen.getByTestId('file-input')).not.toBeDisabled())

    expect(onBeginQueueEdit.mock.calls.filter(([agentId]) => agentId === 'a2')).toHaveLength(1)
    expect(document.querySelector('[data-testid="composer-editor"] .ProseMirror')).toHaveTextContent('full a2')
    expect(screen.getByRole('button', { name: 'Cancel Edit' })).toBeInTheDocument()
  })

  it('preserves normal attachments when a queue edit is canceled', async () => {
    const normalAttachment = testAttachment({ id: 'normal-1', filename: 'normal.txt' })
    setAttachments('a1', [normalAttachment])
    const queueSnapshot = (owner: string) => create(AgentInputQueueSnapshotSchema, {
      revision: owner ? 2n : 1n,
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: 'queued-1',
          text: 'queued preview',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
          editOwnerClientId: owner,
        },
      ],
    })
    const [snapshot, setSnapshot] = createSignal(queueSnapshot(''))
    const edited = queueSnapshot('client-a')
    const onCancelQueueEdit = vi.fn(() => {
      setSnapshot(queueSnapshot(''))
      return Promise.resolve()
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={snapshot()}
          queueClientId="client-a"
          onBeginQueueEdit={() => {
            setSnapshot(edited)
            return Promise.resolve({ snapshot: edited, attachments: [], text: 'full queued text' })
          }}
          onCancelQueueEdit={onCancelQueueEdit}
        />
      </PreferencesProvider>
    ))

    await fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await Promise.resolve()
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel Edit' }))
    await Promise.resolve()
    // The cancel carries the panel agent beside the item, which states none.
    expect(onCancelQueueEdit).toHaveBeenCalledExactlyOnceWith('a1', expect.objectContaining({ id: 'queued-1' }))
    expect(getAttachments('a1')).toEqual([normalAttachment])
  })

  it('keeps a pending normal attachment out of a queued input being edited', async () => {
    vi.useRealTimers()
    const reads = holdFileReads()
    const queuedAttachment = create(AttachmentSchema, {
      filename: 'queued.txt',
      mimeType: 'text/plain',
      data: new TextEncoder().encode('queued'),
    })
    const snapshot = (owner: string) => create(AgentInputQueueSnapshotSchema, {
      revision: owner ? 2n : 1n,
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: 'queued-1',
          text: 'queued preview',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
          editOwnerClientId: owner,
        },
      ],
    })
    const [queue, setQueue] = createSignal(snapshot(''))
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={queue()}
          queueClientId="client-a"
          onBeginQueueEdit={() => {
            const edited = snapshot('client-a')
            setQueue(edited)
            return Promise.resolve({
              snapshot: edited,
              attachments: [queuedAttachment],
              text: 'queued text',
            })
          }}
        />
      </PreferencesProvider>
    ))
    try {
      await attachFiles(new File(['pending'], 'pending.txt'))
      await fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
      await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('queued.txt'))
      reads.finish(0)
      // The file joins the draft that it was attached to, behind the open edit.
      await waitFor(() => expect(getAttachments('a1').map(file => file.filename)).toEqual(['pending.txt']))
      expect(screen.getAllByTestId('attachment-pill')).toHaveLength(1)
      expect(screen.getByTestId('attachment-pill')).toHaveTextContent('queued.txt')
      expect(getAttachments(queueEditDraftKey('a1', 'queued-1'))).toMatchObject([
        {
          filename: 'queued.txt',
          mimeType: 'text/plain',
          data: queuedAttachment.data,
        },
      ])
    }
    finally {
      vi.restoreAllMocks()
      clearAttachments(queueEditDraftKey('a1', 'queued-1'))
    }
  })

  // The delete path and the cancel path share one cleanup helper. This pins the
  // delete call site: no edit is loaded here, so only the helper can drop the
  // draft that the deleted input left behind.
  it('forgets the draft of a deleted queued input', async () => {
    const draftKey = queueEditDraftKey('a1', 'queued-1')
    saveDraft(draftKey, 'stale edit', -1)
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: 'queued-1',
          text: 'queued preview',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
        },
      ],
    })
    const onDeleteQueueItem = vi.fn().mockResolvedValue(undefined)
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={snapshot}
          queueClientId="client-a"
          onDeleteQueueItem={onDeleteQueueItem}
        />
      </PreferencesProvider>
    ))

    // Delete arms on the first click and deletes on the second.
    await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await fireEvent.click(screen.getByRole('button', { name: 'Confirm Delete?' }))
    await Promise.resolve()

    expect(onDeleteQueueItem).toHaveBeenCalledWith('a1', expect.objectContaining({ id: 'queued-1' }))
    expect((await loadDraft(draftKey)).content).toBe('')
  })

  it('requires confirmation before it retries uncertain delivery', async () => {
    const onRetryQueueItem = vi.fn().mockResolvedValue(undefined)
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: 'uncertain-1',
          text: 'possibly delivered',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.DELIVERY_UNCERTAIN,
        },
      ],
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={snapshot}
          queueClientId="client-a"
          onRetryQueueItem={onRetryQueueItem}
        />
      </PreferencesProvider>
    ))

    await fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const dialog = screen.getByTestId('retry-uncertain-input-dialog')
    expect(dialog).toHaveTextContent('The agent may already have this message.')
    expect(onRetryQueueItem).not.toHaveBeenCalled()
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(onRetryQueueItem).toHaveBeenCalledWith('a1', expect.objectContaining({ id: 'uncertain-1' }), true)
  })

  it('reloads an edit that the same browser client owns', () => {
    const onBeginQueueEdit = vi.fn(() => new Promise<never>(() => {}))
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: 'owned-1',
          text: 'preview',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
          editOwnerClientId: 'client-a',
        },
      ],
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={snapshot}
          queueClientId="client-a"
          onBeginQueueEdit={onBeginQueueEdit}
        />
      </PreferencesProvider>
    ))

    expect(onBeginQueueEdit).toHaveBeenCalledWith('a1', expect.objectContaining({ id: 'owned-1' }), false)
    expect(screen.getByRole('button', { name: 'Resume Edit' })).toBeInTheDocument()
  })

  it('loads the current agent edit while another agent edit request waits', async () => {
    const [agentId, setAgentId] = createSignal('a1')
    const queue = (id: string) => create(AgentInputQueueSnapshotSchema, {
      items: [
        {
          id: `owned-${id}`,
          text: id,
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
          editOwnerClientId: 'client-a',
        },
      ],
    })
    const onBeginQueueEdit = vi.fn(() => new Promise<never>(() => {}))
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={queue(agentId())}
          queueClientId="client-a"
          onBeginQueueEdit={onBeginQueueEdit}
        />
      </PreferencesProvider>
    ))
    expect(onBeginQueueEdit).toHaveBeenCalledWith('a1', expect.objectContaining({ id: 'owned-a1' }), false)

    setAgentId('a2')
    await Promise.resolve()

    expect(onBeginQueueEdit).toHaveBeenCalledWith('a2', expect.objectContaining({ id: 'owned-a2' }), false)
  })

  // The defect this pins: the chip printed an absolute path while the sidebar
  // row for the SAME checkout printed a tilde one, because the panel read the
  // home dir off a field nothing populates.
  it('shortens the chip tooltip directory against the worker home dir', async () => {
    renderPanel()

    const tooltip = hoverForTooltip(screen.getByTestId('composer-branch-trigger'))
    expect(tooltip).not.toBeNull()
    expect(tooltip!.querySelector('[data-testid="working-tree-directory"]')!.textContent)
      .toBe('~/Workspaces/r-worktrees/feature')
  })

  it('shows the checkout kind on the chip', async () => {
    renderPanel()

    expect(screen.getByTestId('composer-branch-trigger').querySelector('[data-testid="worktree-icon"]'))
      .not
      .toBeNull()
  })

  // A worker the store knows nothing about reports no home dir. The absolute
  // path is correct there; a guessed short one would not be.
  it('leaves the directory absolute for a worker with no system info', async () => {
    renderPanel({ workerId: 'w-unknown' })

    const tooltip = hoverForTooltip(screen.getByTestId('composer-branch-trigger'))
    expect(tooltip!.querySelector('[data-testid="working-tree-directory"]')!.textContent)
      .toBe(WORKTREE_DIR)
  })
})

// The composer's schedule control: a draft under the composer's draft key,
// validated again at send time, seeded from the edited item, and never part
// of a control answer.
describe('agent editor panel schedule send', () => {
  const DAY_MS = 24 * 60 * 60 * 1000
  const futureAt = (days = 1) => new Date(Date.now() + days * DAY_MS)
  const futureField = () => localFieldValueOf(futureAt())

  /** A paused queue whose one item this client already edits, as after a reload. */
  const ownedEditQueue = (agentId: string, scheduledAt: string) => create(AgentInputQueueSnapshotSchema, {
    pauseReason: AgentInputQueuePauseReason.MANUAL,
    items: [
      {
        id: `owned-${agentId}`,
        text: `preview ${agentId}`,
        kind: AgentInputKind.USER_MESSAGE,
        state: AgentInputState.QUEUED,
        editOwnerClientId: 'client-a',
        scheduledAt,
      },
    ],
  })
  const editorText = () => document.querySelector('[data-testid="composer-editor"] .ProseMirror')

  /** Open the popover and apply one field value; the panel draft keeps it. */
  const applySchedule = (field: string) => {
    fireEvent.click(screen.getByTestId('schedule-send-trigger'))
    const input = screen.getByTestId('schedule-send-field') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: field },
    })
    fireEvent.click(screen.getByTestId('schedule-send-apply'))
  }

  it('offers retry after a schedule draft read fails', async () => {
    vi.useRealTimers()
    using hydrate = vi.spyOn(scheduleDrafts, 'hydrateScheduleDraft')
      .mockRejectedValueOnce(new Error('Could not load the draft'))
    renderPanel({}, props => (
      <ErrorBoundary fallback={(error: Error, reset) => (
        <button type="button" onClick={reset}>{error.message}</button>
      )}
      >
        {props.children}
      </ErrorBoundary>
    ))

    const retry = await screen.findByRole('button', { name: 'Could not load the draft' })
    fireEvent.click(retry)
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled())
    expect(hydrate).toHaveBeenCalledTimes(2)
  })

  // An open edit saves the queued message: no chord steers it as a new one.
  it('saves an open queue edit with the chord that steers', async () => {
    vi.useRealTimers()
    const onSendMessageNow = vi.fn()
    const onUpdateQueueItem = vi.fn<NonNullable<AgentEditorPanelProps['onUpdateQueueItem']>>(() => Promise.resolve())
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ queuedInputDispatch: QueuedInputDispatch.STEER })}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          onSendMessageNow={onSendMessageNow}
          inputQueue={ownedEditQueue('a1', '')}
          queueClientId="client-a"
          onBeginQueueEdit={() => Promise.resolve({
            snapshot: ownedEditQueue('a1', ''),
            attachments: [],
            text: 'full a1',
          })}
          onUpdateQueueItem={onUpdateQueueItem}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(editorText()).toHaveTextContent('full a1'))

    fireEvent.click(screen.getByTestId('send-button'))

    await waitFor(() => expect(onUpdateQueueItem).toHaveBeenCalledOnce())
    expect(onSendMessageNow).not.toHaveBeenCalled()
  })

  it('renders an unmarked trigger by default and sends immediate input with no schedule', async () => {
    vi.useRealTimers()
    const onSendMessage = vi.fn()
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(screen.getByTestId('schedule-send-trigger')).not.toHaveAttribute('data-scheduled')
    getEditorRef('a1')?.set('hello now')
    const send = screen.getByTestId('send-button')
    expect(send).toBeEnabled()
    fireEvent.click(send)
    await waitFor(() => expect(onSendMessage).toHaveBeenCalled())
    expect(onSendMessage.mock.calls[0]?.[2]).toBe('')
  })

  it('sends the instant that the draft chose, and clears the draft after success', async () => {
    vi.useRealTimers()
    const onSendMessage = vi.fn()
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    getEditorRef('a1')?.set('hello later')
    const at = futureAt()
    applySchedule(localFieldValueOf(at))
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalled())
    expect(onSendMessage.mock.calls[0]?.[2]).toBe(at.toISOString())
    // A successful send clears the draft: the trigger is immediate again.
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toHaveAttribute('data-scheduled'))
  })

  it('refuses an expired draft without losing the text or the schedule', async () => {
    vi.useFakeTimers({
      toFake: [
        'setTimeout',
        'clearTimeout',
        'setInterval',
        'clearInterval',
        'Date',
      ],
    })
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const onSendMessage = vi.fn()
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    getEditorRef('a1')?.set('hello too late')
    applySchedule(futureField())
    // The deadline passes while the draft sits in the composer.
    vi.setSystemTime(new Date(Date.now() + 48 * 60 * 60 * 1000))
    fireEvent.click(screen.getByTestId('send-button'))
    expect(onSendMessage).not.toHaveBeenCalled()
    // `vi.waitFor`, because the fake timers stop the one of the testing library.
    await vi.waitFor(() => expect(warnToast).toHaveBeenCalledExactlyOnceWith('Could not schedule the message. Pick a time in the future.'))
    // Data loss guards: the editor text and the schedule draft both survive.
    expect(getEditorRef('a1')?.get()).toBe('hello too late')
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')
  })

  it('refuses to save an edit whose new schedule passed, and says why', async () => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const onUpdateQueueItem = vi.fn<NonNullable<AgentEditorPanelProps['onUpdateQueueItem']>>(() => Promise.resolve())
    renderQueuePanel({
      inputQueue: ownedEditQueue('a1', ''),
      onBeginQueueEdit: () => Promise.resolve({
        snapshot: ownedEditQueue('a1', ''),
        attachments: [],
        text: 'full a1',
      }),
      onUpdateQueueItem,
    })
    await waitFor(() => expect(editorText()).toHaveTextContent('full a1'))
    applySchedule(futureField())
    vi.useFakeTimers({ toFake: ['Date'], now: Date.now() + 2 * DAY_MS })
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(warnToast).toHaveBeenCalledExactlyOnceWith('Could not schedule the message. Pick a time in the future.'))
    expect(onUpdateQueueItem).not.toHaveBeenCalled()
  })

  it('re-sends an unanswered attempt after its schedule passed, with the schedule unchanged', async () => {
    vi.useFakeTimers({
      toFake: [
        'setTimeout',
        'clearTimeout',
        'setInterval',
        'clearInterval',
        'Date',
      ],
    })
    const onSendMessage = vi.fn()
    const at = futureAt()
    // The first send of this payload lost its answer, so the Worker may hold
    // it under the attempt's input ID.
    const onRetryPendingSend = vi.fn<NonNullable<AgentEditorPanelProps['onRetryPendingSend']>>(() => Promise.resolve(true))
    renderPanel({ onSendMessage, onRetryPendingSend })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    getEditorRef('a1')?.set('hello again')
    applySchedule(localFieldValueOf(at))
    vi.setSystemTime(new Date(at.getTime() + 2 * DAY_MS))
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onRetryPendingSend).toHaveBeenCalledWith('hello again', [], at.toISOString()))
    expect(onSendMessage).not.toHaveBeenCalled()
    await waitFor(() => expect(editorText()).toHaveTextContent(/^$/))
  })

  it('keeps the schedule draft when the send itself fails', async () => {
    vi.useRealTimers()
    const onSendMessage = vi.fn(() => Promise.reject(new Error('worker unreachable')))
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    getEditorRef('a1')?.set('try me')
    applySchedule(futureField())
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalled())
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true'))
  })

  it('keeps one agent schedule out of another agent composer', async () => {
    vi.useRealTimers()
    const [agentId, setAgentId] = createSignal('a1')
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    applySchedule(futureField())
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')

    setAgentId('a2')
    await waitFor(() => expect(getEditorRef('a2')).toBeDefined())
    expect(screen.getByTestId('schedule-send-trigger')).not.toHaveAttribute('data-scheduled')
  })

  it('keeps schedule readiness when reactive props repeat the same draft identity', async () => {
    vi.useRealTimers()
    const [view, setView] = createSignal({ agentId: 'a1' })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel agentId={view().agentId} agent={agent()} repoGitStore={createRepoGitStore()} onSendMessage={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    setView({ agentId: 'a1' })
    expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled()
  })

  it('closes an open schedule popover when the composer changes agents', async () => {
    vi.useRealTimers()
    const [agentId, setAgentId] = createSignal('a1')
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel agentId={agentId()} agent={agent()} repoGitStore={createRepoGitStore()} onSendMessage={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    fireEvent.click(screen.getByTestId('schedule-send-trigger'))
    const previousPopover = screen.getByTestId('schedule-send-popover')
    fireEvent.input(screen.getByTestId('schedule-send-field'), {
      target: {
        value: futureField(),
      },
    })
    setAgentId('a2')
    await waitFor(() => expect(getEditorRef('a2')).toBeDefined())
    expect(previousPopover).not.toBeInTheDocument()
    expect(screen.getByTestId('schedule-send-trigger')).not.toHaveAttribute('data-scheduled')
    fireEvent.click(screen.getByTestId('schedule-send-trigger'))
    expect(screen.getByTestId('schedule-send-field')).toHaveValue('')
  })

  it('keeps an unchanged edit schedule by omitting it from the save', async () => {
    vi.useRealTimers()
    // A save that re-sent a value derived from the field would move a schedule
    // in the repeated hour of a fall-back day (scheduleSend.test.ts), and would
    // overwrite a deadline that a provider moved during the edit. An omitted
    // schedule keeps whatever the Worker holds.
    const stored = '2099-06-01T12:00:00.000Z'
    const onUpdateQueueItem = vi.fn<NonNullable<AgentEditorPanelProps['onUpdateQueueItem']>>(() => Promise.resolve())
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={ownedEditQueue('a1', stored)}
          queueClientId="client-a"
          onBeginQueueEdit={() => Promise.resolve({
            snapshot: ownedEditQueue('a1', stored),
            attachments: [],
            text: 'full a1',
          })}
          onUpdateQueueItem={onUpdateQueueItem}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(editorText()).toHaveTextContent('full a1'))
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onUpdateQueueItem).toHaveBeenCalled())
    expect(onUpdateQueueItem).toHaveBeenCalledWith('a1', expect.objectContaining({ id: 'owned-a1' }), 'full a1', [], undefined)
  })

  it('clears an edit schedule by sending an empty one', async () => {
    vi.useRealTimers()
    const stored = '2099-06-01T12:00:00.000Z'
    const onUpdateQueueItem = vi.fn<NonNullable<AgentEditorPanelProps['onUpdateQueueItem']>>(() => Promise.resolve())
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={ownedEditQueue('a1', stored)}
          queueClientId="client-a"
          onBeginQueueEdit={() => Promise.resolve({
            snapshot: ownedEditQueue('a1', stored),
            attachments: [],
            text: 'full a1',
          })}
          onUpdateQueueItem={onUpdateQueueItem}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(editorText()).toHaveTextContent('full a1'))
    fireEvent.click(screen.getByTestId('schedule-send-trigger'))
    fireEvent.click(screen.getByTestId('schedule-send-clear'))
    expect(screen.getByTestId('schedule-send-trigger')).not.toHaveAttribute('data-scheduled')

    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onUpdateQueueItem).toHaveBeenCalled())
    expect(onUpdateQueueItem.mock.calls[0]?.[4]).toBe('')
  })

  it('keeps an applied edit schedule across a switch to another agent and back', async () => {
    vi.useRealTimers()
    const [agentId, setAgentId] = createSignal('a1')
    const stored = futureAt(1).toISOString()
    const queueA1 = ownedEditQueue('a1', stored)
    const queueA2 = create(AgentInputQueueSnapshotSchema, { pauseReason: AgentInputQueuePauseReason.MANUAL, items: [] })
    const onUpdateQueueItem = vi.fn<NonNullable<AgentEditorPanelProps['onUpdateQueueItem']>>(() => Promise.resolve())
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          inputQueue={agentId() === 'a1'
            ? queueA1
            : queueA2}
          queueClientId="client-a"
          onBeginQueueEdit={() => Promise.resolve({ snapshot: queueA1, attachments: [], text: 'full a1' })}
          onUpdateQueueItem={onUpdateQueueItem}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(editorText()).toHaveTextContent('full a1'))
    const applied = futureAt(2)
    applySchedule(localFieldValueOf(applied))

    setAgentId('a2')
    await waitFor(() => expect(getEditorRef('a2')).toBeDefined())
    expect(screen.getByTestId('schedule-send-trigger')).not.toHaveAttribute('data-scheduled')
    setAgentId('a1')
    await waitFor(() => expect(editorText()).toHaveTextContent('full a1'))

    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onUpdateQueueItem).toHaveBeenCalled())
    expect(onUpdateQueueItem.mock.calls[0]?.[4]).toBe(applied.toISOString())
  })

  it('keeps schedule lifetime aligned with text edited days after the schedule was applied', async () => {
    vi.useRealTimers()
    renderPanel()
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    vi.useFakeTimers({
      toFake: ['Date', 'setTimeout', 'clearTimeout'],
    })
    const started = Date.now()
    applySchedule(localFieldValueOf(new Date(started + 30 * DAY_MS)))
    getEditorRef('a1')?.set('original draft')
    await vi.runAllTimersAsync()
    await flushStorageWrites()
    vi.setSystemTime(started + 6 * DAY_MS)
    getEditorRef('a1')?.set('edited on day six')
    await vi.runAllTimersAsync()
    await flushStorageWrites()
    vi.setSystemTime(started + 8 * DAY_MS)
    setStorageAccountForTests('temporary-draft-account')
    setStorageAccountForTests(TEST_USER_ID)
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    expect((await loadDraft('a1')).content).toBe('edited on day six')
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')
  })

  it('keeps text lifetime aligned when only the schedule changes days later', async () => {
    vi.useRealTimers()
    renderPanel()
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    vi.useFakeTimers({
      toFake: ['Date', 'setTimeout', 'clearTimeout'],
    })
    const started = Date.now()
    getEditorRef('a1')?.set('text before the schedule change')
    await vi.runAllTimersAsync()
    await flushStorageWrites()
    vi.setSystemTime(started + 6 * DAY_MS)
    applySchedule(localFieldValueOf(new Date(started + 30 * DAY_MS)))
    await flushStorageWrites()
    vi.setSystemTime(started + 8 * DAY_MS)
    setStorageAccountForTests('temporary-draft-account')
    setStorageAccountForTests(TEST_USER_ID)
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    expect((await loadDraft('a1')).content).toBe('text before the schedule change')
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')
  })

  it('keeps the ordinary schedule draft while the panel is unmounted', async () => {
    vi.useRealTimers()
    // The shell unmounts the panel whenever a non-agent tab has focus.
    const [shown, setShown] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <Show when={shown()}>
          <AgentEditorPanel agentId="a1" agent={agent()} repoGitStore={createRepoGitStore()} onSendMessage={() => {}} />
        </Show>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    applySchedule(futureField())

    setShown(false)
    expect(screen.queryByTestId('schedule-send-trigger')).not.toBeInTheDocument()
    setShown(true)
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true'))
  })

  it('offers no schedule control while a control request owns the composer', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'perm-1',
      claimToken: 'claim-1',
      ...permissionRequest(),
    })
    renderPanel({
      controlStore,
      onControlAnswer: async () => 'answered',
    })
    await vi.waitFor(() => expect(screen.getByTestId('control-banner')).toBeInTheDocument())
    // The control-response action cluster carries no schedule trigger: a reply
    // the user owes NOW inherits no ordinary schedule.
    expect(screen.queryByTestId('schedule-send-trigger')).not.toBeInTheDocument()
  })

  it('keeps send and schedule enabled synchronously on warm switch and supersedes an in-flight cold fetch', async () => {
    vi.useRealTimers()
    // Pre-warm agent-0 and agent-b text drafts and schedule drafts.
    saveDraft('agent-0', 'warm draft 0', -1)
    saveDraft('agent-b', 'warm draft b', -1)
    scheduleDrafts.setScheduleDraft('agent-0', '')
    scheduleDrafts.setScheduleDraft('agent-b', futureField())
    await flushStorageWrites()

    const coldReadA = deferred<void>()
    using hydrateSpy = vi.spyOn(scheduleDrafts, 'hydrateScheduleDraft').mockImplementation((key) => {
      if (key === 'agent-a')
        return coldReadA.promise
      return Promise.resolve()
    })

    const [agentId, setAgentId] = createSignal('agent-0')
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId={agentId()}
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
        />
      </PreferencesProvider>
    ))
    // Wait for the editor to finish mounting on warm agent-0.
    await waitFor(() => expect(getEditorRef('agent-0')).toBeDefined())

    // Switch to cold agent-a: schedule fetch starts and disables schedule trigger.
    setAgentId('agent-a')
    await waitFor(() => expect(hydrateSpy).toHaveBeenCalledWith('agent-a'))
    expect(screen.getByTestId('schedule-send-trigger')).toBeDisabled()

    // Switch to warm agent-b: draft and schedule apply synchronously, superseding agent-a's fetch.
    const serializeSpy = vi.spyOn(documentMarkdown, 'serializeEditorDocument')
    try {
      setAgentId('agent-b')
      expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled()
      expect(screen.getByTestId('send-button')).toBeEnabled()
      // Switching back to warm agent-0 (already aligned) must not re-serialize the untouched cached draft.
      serializeSpy.mockClear()
      setAgentId('agent-0')
      expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled()
      expect(serializeSpy).not.toHaveBeenCalled()
      setAgentId('agent-b')
    }
    finally {
      serializeSpy.mockRestore()
    }

    // Settling the superseded cold fetch for agent-a must not disrupt agent-b.
    coldReadA.resolve()
    await settle()
    expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled()
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')
  })

  it('hides with inert, unregisters refs, refuses drops, and reloads invalidated schedule on reactivation', async () => {
    vi.useRealTimers()
    const [active, setActive] = createSignal(true)
    const dropModes: string[] = []
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          active={active()}
          agentId="a1"
          agent={agent()}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          onFileDropModeChange={mode => dropModes.push(mode)}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    const panel = screen.getByTestId('agent-editor-panel')
    expect(getActiveChatPanel()).toBeDefined()
    expect(dropModes.at(-1)).toBe('attachOrSend')

    // Hide the panel: sets hidden & inert, unregisters refs, and emits refuse.
    setActive(false)
    expect(panel).toHaveAttribute('hidden')
    expect(panel).toHaveAttribute('inert')
    expect(getEditorRef('a1')).toBeUndefined()
    expect(getActiveChatPanel()).toBeUndefined()
    expect(dropModes.at(-1)).toBe('refuse')

    // Another tab updates a1's schedule while hidden and broadcasts invalidation.
    const nextSchedule = futureField()
    localStorageStore(`${PREFIX_COMPOSER_SCHEDULE_DRAFT}a1`, nextSchedule)
    await flushStorageWrites()
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'peer-tab-panel-hidden-schedule',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_COMPOSER_SCHEDULE_DRAFT}a1`), invalidate: true }],
      })
      await waitFor(() => expect(scheduleDrafts.isScheduleDraftReady('a1')).toBe(false))
    }
    finally {
      sender.close()
    }

    // Reactivate: reloads the invalidated schedule draft and re-registers refs.
    setActive(true)
    expect(panel).not.toHaveAttribute('hidden')
    expect(panel).not.toHaveAttribute('inert')
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true'))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(getActiveChatPanel()).toBeDefined()
    expect(dropModes.at(-1)).toBe('attachOrSend')
  })
})

// The info card reads the worker name from the worker store, because
// AgentInfo carries none. The store mock above holds a name for worker w1 only.
describe('agent editor panel info card worker row', () => {
  /** The panel for an agent with a session, so the status bar shows the info card. */
  function renderWithInfoCard(workerId: string) {
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId, agentSessionId: 'session-1' })}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
        />
      </PreferencesProvider>
    ))
    return screen.getByTestId('agent-info-popover')
  }

  it('shows the worker name that the worker store holds', () => {
    const popover = renderWithInfoCard('w1')

    expect(within(popover).getByTestId('info-row-worker')).toHaveTextContent('build-box-1')
  })

  it('hides the Worker row for a worker the store holds no name for', () => {
    const popover = renderWithInfoCard('w-unknown')

    // The card itself renders, so the missing row is the name's absence.
    expect(within(popover).getByTestId('session-id-value')).toHaveTextContent('session-1')
    expect(within(popover).queryByTestId('info-row-worker')).toBeNull()
  })
})

/**
 * Render `AgentEditorPanel` with a signal-backed `agentId` so tests can move
 * the panel to another agent while a confirmation or request is open.
 */
function renderQueuePanel(
  options: Partial<Omit<AgentEditorPanelProps, 'agentId' | 'agent'>> & {
    queuedInputDispatch?: QueuedInputDispatch
  } = {},
) {
  const { queuedInputDispatch, inputQueue, ...rest } = options
  const [queue, setQueue] = createSignal(inputQueue)
  const [agentId, setAgentId] = createSignal('a1')
  const view = render(() => (
    <PreferencesProvider>
      <AgentEditorPanel
        agentId={agentId()}
        agent={agent(queuedInputDispatch !== undefined
          ? { queuedInputDispatch }
          : {})}
        repoGitStore={createRepoGitStore()}
        onSendMessage={() => {}}
        queueClientId="client-a"
        {...(queue()
          ? {
              inputQueue: queue()!,
            }
          : {})}
        {...rest}
      />
    </PreferencesProvider>
  ))
  return { ...view, setAgentId, setQueue }
}

// Each queue command carries the agent beside the item, because a queued
// item states no agent. These pin the agent each handler receives.
describe('agent editor panel queue commands', () => {
  /** A queue whose head the Worker marks steerable and preemptable. */
  const headQueue = (state = AgentInputState.QUEUED) => create(AgentInputQueueSnapshotSchema, {
    pauseReason: AgentInputQueuePauseReason.MANUAL,
    items: [
      {
        id: 'head-1',
        text: 'next turn',
        kind: AgentInputKind.USER_MESSAGE,
        state,
        canSteer: true,
        canPreempt: true,
      },
    ],
  })

  it('offers Steer for an agent that steers, and sends the panel agent with the item', async () => {
    const onSteerQueueItem = vi.fn().mockResolvedValue(undefined)
    const onPreemptQueueItem = vi.fn().mockResolvedValue(undefined)
    renderQueuePanel({
      inputQueue: headQueue(),
      queuedInputDispatch: QueuedInputDispatch.STEER,
      onSteerQueueItem,
      onPreemptQueueItem,
    })

    const row = screen.getByTestId('queued-input-head-1')
    expect(within(row).queryByRole('button', { name: 'Preempt' })).toBeNull()
    await fireEvent.click(within(row).getByRole('button', { name: 'Steer' }))

    expect(onSteerQueueItem).toHaveBeenCalledExactlyOnceWith('a1', expect.objectContaining({ id: 'head-1' }))
    expect(onPreemptQueueItem).not.toHaveBeenCalled()
  })

  it('offers Preempt for an agent that preempts, and sends the panel agent with the item', async () => {
    const onSteerQueueItem = vi.fn().mockResolvedValue(undefined)
    const onPreemptQueueItem = vi.fn().mockResolvedValue(undefined)
    renderQueuePanel({
      inputQueue: headQueue(),
      queuedInputDispatch: QueuedInputDispatch.PREEMPT,
      onSteerQueueItem,
      onPreemptQueueItem,
    })

    const row = screen.getByTestId('queued-input-head-1')
    expect(within(row).queryByRole('button', { name: 'Steer' })).toBeNull()
    await fireEvent.click(within(row).getByRole('button', { name: 'Preempt' }))

    expect(onPreemptQueueItem).toHaveBeenCalledExactlyOnceWith('a1', expect.objectContaining({ id: 'head-1' }))
    expect(onSteerQueueItem).not.toHaveBeenCalled()
  })

  // The panel hands its title lookup to the queue, which states the sender of a
  // message from another agent by the title of the sender's tab.
  it('states the sender of a queued agent message by the title that the panel resolves', () => {
    renderQueuePanel({
      inputQueue: create(AgentInputQueueSnapshotSchema, {
        items: [
          {
            id: 'from-agent',
            text: 'Run the tests',
            kind: AgentInputKind.AGENT_MESSAGE,
            state: AgentInputState.QUEUED,
            sender: { tabId: 'sender-tab', provider: AgentProvider.CLAUDE_CODE },
            editRefusal: 'an agent wrote this message, so it cannot be edited; delete it and send your own',
          },
        ],
      }),
      tabTitle: tabId => (tabId === 'sender-tab'
        ? 'Fix flaky spec'
        : undefined),
    })

    expect(screen.getByTestId('queue-sender-from-agent')).toHaveTextContent('Message from Fix flaky spec (Claude Code)')
  })

  // An agent that states no dispatch reads as NONE, so neither action shows
  // even for a head the Worker marks steerable and preemptable.
  it('offers neither action for an agent that states no head dispatch', () => {
    renderQueuePanel({
      inputQueue: headQueue(),
    })

    const row = screen.getByTestId('queued-input-head-1')
    expect(within(row).queryByRole('button', { name: 'Steer' })).toBeNull()
    expect(within(row).queryByRole('button', { name: 'Preempt' })).toBeNull()
  })

  it('retries a failed input without asking, for the panel agent', async () => {
    const onRetryQueueItem = vi.fn().mockResolvedValue(undefined)
    renderQueuePanel({
      inputQueue: headQueue(AgentInputState.FAILED),
      onRetryQueueItem,
    })

    await fireEvent.click(within(screen.getByTestId('queued-input-head-1')).getByRole('button', { name: 'Retry' }))

    expect(screen.queryByTestId('retry-uncertain-input-dialog')).toBeNull()
    expect(onRetryQueueItem).toHaveBeenCalledExactlyOnceWith('a1', expect.objectContaining({ id: 'head-1' }), false)
  })

  it.each([
    'agent',
    'proposal',
    'pause',
    'head',
    'version',
    'edit',
    'state',
  ])('invalidates uncertain retry when the %s changes', async (change) => {
    const onRetryQueueItem = vi.fn().mockResolvedValue(undefined)
    const original = headQueue(AgentInputState.DELIVERY_UNCERTAIN)
    const { setAgentId, setQueue } = renderQueuePanel({ inputQueue: original, onRetryQueueItem })
    const open = () => fireEvent.click(within(screen.getByTestId('queued-input-head-1')).getByRole('button', { name: 'Retry' }))
    await open()
    const retry = within(screen.getByTestId('retry-uncertain-input-dialog')).getByRole('button', { name: 'Retry' })
    const next = headQueue(AgentInputState.DELIVERY_UNCERTAIN)
    const head = next.items[0]!
    switch (change) {
      case 'agent': setAgentId('a2')
        break
      case 'proposal': next.processRecovery = create(AgentInputProcessRecoverySchema, {
        outputGeneration: 1n,
        agentProvider: AgentProvider.CODEX,
        processInstanceId: 'p',
        agentSessionId: 's',
      })
        break
      case 'pause': next.pauseReason = AgentInputQueuePauseReason.PROCESS_RECOVERY
        break
      case 'head': head.id = 'replacement'
        break
      case 'version': head.version++
        break
      case 'edit': head.editOwnerClientId = 'remote'
        break
      case 'state': head.state = AgentInputState.FAILED
        break
    }
    setQueue(next)
    await fireEvent.click(retry)
    expect(onRetryQueueItem).not.toHaveBeenCalled()
    expect(original.items[0]?.state).toBe(AgentInputState.DELIVERY_UNCERTAIN)
    setAgentId('a1')
    setQueue(original)
    expect(screen.queryByTestId('retry-uncertain-input-dialog')).toBeNull()
    await open()
    await fireEvent.click(within(screen.getByTestId('retry-uncertain-input-dialog')).getByRole('button', { name: 'Retry' }))
    expect(onRetryQueueItem).toHaveBeenCalledExactlyOnceWith('a1', original.items[0], true)
  })

  it('catches synchronous throws from onSetQueuePaused and marks pause in flight before calling it', async () => {
    const onSetQueuePaused = vi.fn()
    renderQueuePanel({
      inputQueue: headQueue(),
      onSetQueuePaused,
    })
    onSetQueuePaused.mockImplementationOnce(() => {
      fireEvent.click(screen.getByTestId('queue-pause-button'))
      throw new Error('sync pause throw')
    })
    onSetQueuePaused.mockResolvedValueOnce(undefined)

    await fireEvent.click(screen.getByTestId('queue-pause-banner-resume'))
    expect(onSetQueuePaused).toHaveBeenCalledExactlyOnceWith('a1', false)

    await fireEvent.click(screen.getByTestId('queue-pause-banner-resume'))
    expect(onSetQueuePaused).toHaveBeenCalledTimes(2)
    expect(onSetQueuePaused).toHaveBeenNthCalledWith(2, 'a1', false)
  })

  it('disables pause controls while an advance request is in flight for the panel agent', () => {
    const actionStateStore = createAgentComposerActionStateStore()
    const onSetQueuePaused = vi.fn().mockResolvedValue(undefined)
    renderQueuePanel({
      inputQueue: headQueue(),
      actionStateStore,
      onSetQueuePaused,
    })

    actionStateStore.forAgent('a1').setAdvanceInFlight(true)
    expect(screen.getByTestId('queue-pause-button')).toBeDisabled()
    expect(screen.getByTestId('queue-pause-banner-resume')).toBeDisabled()

    actionStateStore.forAgent('a1').setAdvanceInFlight(false)
    expect(screen.getByTestId('queue-pause-button')).not.toBeDisabled()
    expect(screen.getByTestId('queue-pause-banner-resume')).not.toBeDisabled()
  })

  it('registers the panel handle at mount with pending input true until the editor builds', () => {
    renderQueuePanel({
      inputQueue: headQueue(),
    })

    const handle = getActiveChatPanel()
    expect(handle).toBeDefined()
    expect(handle!.hasPendingInput()).toBe(true)
    expect(handle!.send()).toBeUndefined()
  })
})

describe('agent editor panel send and steer', () => {
  /** Render a panel whose composer holds `text`, once it can send. */
  async function renderWithText(options: RenderPanelOptions, text = 'use library X instead') {
    vi.useRealTimers()
    renderPanel(options)
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled())
    getEditorRef('a1')?.set(text)
    await waitFor(() => expect(screen.getByTestId('send-button')).toBeEnabled())
  }

  /** Press the composer's alternate send chord: Alt (Option) added to Cmd/Ctrl+Enter. */
  function pressAlternateChord() {
    const editor = document.querySelector('[data-testid="composer-editor"] .ProseMirror')
    expect(editor).not.toBeNull()
    fireEvent.keyDown(editor!, {
      key: 'Enter',
      ctrlKey: true,
      metaKey: true,
      altKey: true,
    })
  }

  /** Flip "Send and Steer" through its `[+]` checkbox. */
  function toggleSteerOnSend() {
    fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: 'Send and Steer', hidden: true }))
  }

  it('steers a primary send by default', async () => {
    const onSendMessage = vi.fn()
    const onSendMessageNow = vi.fn()
    await renderWithText({ onSendMessage, onSendMessageNow, queuedInputDispatch: QueuedInputDispatch.STEER })

    fireEvent.click(screen.getByTestId('send-button'))

    await waitFor(() => expect(onSendMessageNow).toHaveBeenCalledExactlyOnceWith('use library X instead', undefined, 'default'))
    expect(onSendMessage).not.toHaveBeenCalled()
  })

  it('sends the alternate chord plainly while Send and Steer is on', async () => {
    const onSendMessage = vi.fn()
    const onSendMessageNow = vi.fn()
    await renderWithText({ onSendMessage, onSendMessageNow, queuedInputDispatch: QueuedInputDispatch.STEER })

    pressAlternateChord()

    await waitFor(() => expect(onSendMessage).toHaveBeenCalledExactlyOnceWith('use library X instead', undefined, ''))
    expect(onSendMessageNow).not.toHaveBeenCalled()
  })

  it('swaps the chords when Send and Steer is off', async () => {
    const onSendMessage = vi.fn()
    const onSendMessageNow = vi.fn()
    await renderWithText({ onSendMessage, onSendMessageNow, queuedInputDispatch: QueuedInputDispatch.STEER })
    toggleSteerOnSend()

    pressAlternateChord()
    await waitFor(() => expect(onSendMessageNow).toHaveBeenCalledExactlyOnceWith('use library X instead', undefined, 'requested'))
    expect(onSendMessage).not.toHaveBeenCalled()

    getEditorRef('a1')?.set('a plain follow-up')
    await waitFor(() => expect(screen.getByTestId('send-button')).toBeEnabled())
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalledExactlyOnceWith('a plain follow-up', undefined, ''))
    expect(onSendMessageNow).toHaveBeenCalledOnce()
  })

  // A scheduled message waits for its time, so no chord steers it.
  it('sends a scheduled message with its schedule, whichever chord steers', async () => {
    const onSendMessage = vi.fn()
    const onSendMessageNow = vi.fn()
    await renderWithText({ onSendMessage, onSendMessageNow, queuedInputDispatch: QueuedInputDispatch.STEER })
    fireEvent.click(screen.getByTestId('schedule-send-trigger'))
    fireEvent.input(screen.getByTestId('schedule-send-field'), {
      target: {
        value: localFieldValueOf(new Date(Date.now() + 24 * 60 * 60 * 1000)),
      },
    })
    fireEvent.click(screen.getByTestId('schedule-send-apply'))
    expect(screen.getByTestId('schedule-send-trigger')).toHaveAttribute('data-scheduled', 'true')

    fireEvent.click(screen.getByTestId('send-button'))

    await waitFor(() => expect(onSendMessage).toHaveBeenCalledOnce())
    expect(onSendMessage.mock.calls[0]?.[2]).not.toBe('')
    expect(onSendMessageNow).not.toHaveBeenCalled()
  })

  it('sends both chords plainly on a surface that offers no steering send', async () => {
    const onSendMessage = vi.fn()
    await renderWithText({ onSendMessage, queuedInputDispatch: QueuedInputDispatch.STEER })

    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalledOnce())
    getEditorRef('a1')?.set('another message')
    await waitFor(() => expect(screen.getByTestId('send-button')).toBeEnabled())
    pressAlternateChord()
    await waitFor(() => expect(onSendMessage).toHaveBeenCalledTimes(2))
    expect(onSendMessage.mock.calls[1]).toEqual(['another message', undefined, ''])
  })

  it('checks Send and Steer in the [+] menu by default', async () => {
    await renderWithText({
      onSendMessageNow: vi.fn(),
      queuedInputDispatch: QueuedInputDispatch.STEER,
    })

    fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    expect(screen.getByRole('menuitemcheckbox', { name: 'Send and Steer', hidden: true })).toHaveAttribute('aria-checked', 'true')
  })
})

/** Pastes one PNG image named `name` at `target`. */
function pasteImage(target: Element, name: string) {
  const event = pasteEvent({
    files: [new File([new Uint8Array([137, 80, 78, 71])], name, { type: 'image/png' })],
  })
  target.dispatchEvent(event)
  return event
}

/** The `DataTransfer` of a drop that holds `files`. */
function dropTransfer(...files: File[]) {
  return { files, items: [], types: ['Files'] } as unknown as DataTransfer
}

/** Drops `file` on the editor itself, with or without the Shift key. */
function dropOnEditor(file: File, shiftKey = false) {
  const event = new Event('drop', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'dataTransfer', { value: dropTransfer(file) })
  Object.defineProperty(event, 'shiftKey', { value: shiftKey })
  composerDocument().dispatchEvent(event)
}

/** The editable document of the mounted composer. */
function composerDocument(): HTMLElement {
  const document = screen.getByTestId('composer-editor').querySelector<HTMLElement>('.ProseMirror')
  if (!document)
    throw new Error('the composer holds no editor')
  return document
}

/** Presses the send chord in the composer. */
function pressSend() {
  fireEvent.keyDown(composerDocument(), { key: 'Enter', ctrlKey: true })
}

/** The names of the files in the bucket of one draft. */
const filenames = (draftKey: string) => getAttachments(draftKey).map(file => file.filename)

/** A question with one page and the two options "One" and "Two". */
const oneOrTwo: RequestFields['prompt'] = {
  kind: 'question',
  questions: [
    {
      question: 'Single choice',
      options: [{ label: 'One' }, { label: 'Two' }],
    },
  ],
}

describe('agent editor panel control request attachments', () => {
  // The provider is Codex, whose normal chat accepts neither a PDF nor a binary file.
  it('draws the strip in the composer box, accepts any file type for a question, and submits on Enter', async () => {
    vi.useRealTimers()
    const normalAtt = testAttachment({ filename: 'normal.txt' })
    setAttachments('a1', [normalAtt])
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    renderPanel({
      controlStore,
      agentProvider: AgentProvider.CODEX,
      onControlAnswer,
    })

    const normalPill = await screen.findByTestId('attachment-pill')
    expect(normalPill).toHaveTextContent('normal.txt')
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    const composerBox = screen.getByTestId('composer-box')
    expect(composerBox).toContainElement(normalPill)
    const partsWithTheStrip = composerBox.childElementCount
    expect(normalPill.compareDocumentPosition(composerDocument()) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)

    addControlRequest(controlStore, {
      requestId: 'q-any',
      claimToken: 'tok-any',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Share logs or artifacts',
            options: [{ label: 'Skip' }],
          },
        ],
      },
    })
    await waitForControlActionsReady()

    // The request has its own empty draft, so the file of the chat is out of sight. The
    // banner took the place of the strip, and the strip left no empty wrapper behind.
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    expect(composerBox.childElementCount).toBe(partsWithTheStrip)
    expect(screen.getByTestId('file-input')).not.toBeDisabled()
    await fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    expect(screen.getByTestId('composer-attach-file')).not.toBeDisabled()

    // A pasted image becomes a file between the banner and the editor, and no text.
    expect(pasteImage(composerDocument(), 'screenshot.png').defaultPrevented).toBe(true)
    const controlPill = await screen.findByTestId('attachment-pill')
    expect(screen.getByTestId('control-banner').compareDocumentPosition(controlPill) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(controlPill.compareDocumentPosition(composerDocument()) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(composerDocument().textContent).not.toContain('data:image')

    await attachFiles(
      new File([new Uint8Array([0, 255, 1])], 'dump.bin', { type: 'application/octet-stream' }),
      new File([new Uint8Array([37, 80, 68, 70])], 'spec.pdf', { type: 'application/pdf' }),
      new File([new Uint8Array([0, 1, 2])], 'clip.wav', { type: 'audio/wav' }),
    )
    await waitFor(() => expect(screen.getAllByTestId('attachment-pill')).toHaveLength(4))

    pressSend()
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    const { answers } = submittedDecision(onControlAnswer.mock.calls[0]?.[1], 'question')
    expect(answers[0]?.attachments.map(file => file.filename)).toEqual(['Pasted Image 1.png', 'dump.bin', 'spec.pdf', 'clip.wav'])

    controlStore.removeRequest('a1', 'q-any', 'tok-any')
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('normal.txt'))
    expect(getAttachments('a1')).toEqual([normalAtt])
  })

  it('keeps the files of each question page apart, and applies the limits of one answer to all of them', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    renderPanel({ controlStore, onControlAnswer })
    addControlRequest(controlStore, {
      requestId: 'q-multi',
      claimToken: 'tok-multi',
      ...questionRequest(),
    })
    await waitForControlActionsReady()
    const page0Key = 'a1-ctrl-q-multi:tok-multi-q-0'
    const page1Key = 'a1-ctrl-q-multi:tok-multi-q-1'

    fireEvent.click(screen.getByRole('button', { name: '2' }))
    fireEvent.click(await screen.findByRole('radio', { name: 'Bun' }))
    fireEvent.click(screen.getByRole('button', { name: '1' }))
    await screen.findByRole('radio', { name: 'Postgres' })
    await attachFiles(new File(['p0'], 'page0.txt', { type: 'text/plain' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('page0.txt'))

    // The other page shows no file, and keeps the option that the user chose there.
    fireEvent.click(screen.getByRole('button', { name: '2' }))
    expect(await screen.findByRole('radio', { name: 'Bun' })).toBeChecked()
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '1' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('page0.txt'))

    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    // This page and the other one together hold as many files as one answer accepts.
    setAttachments(page1Key, Array.from({ length: MAX_ATTACHMENTS_PER_ITEM - 1 }, (_, i) => testAttachment({ filename: `f-${i}.txt` })))
    await attachFiles(new File(['over'], 'overflow.txt', { type: 'text/plain' }))
    await waitFor(() => expect(warnToast).toHaveBeenCalledWith(ATTACHMENT_COUNT_WARNING))
    expect(filenames(page0Key)).toEqual(['page0.txt'])
    warnToast.mockClear()

    // The two pages together leave no room for five more bytes.
    setAttachments(page1Key, [testAttachment({ filename: 'huge.bin', size: MAX_TOTAL_ATTACHMENT_SIZE - 2 })])
    await attachFiles(new File(['12345'], 'too-big.txt', { type: 'text/plain' }))
    await waitFor(() => expect(warnToast).toHaveBeenCalledWith(ATTACHMENT_SIZE_WARNING))
    expect(filenames(page0Key)).toEqual(['page0.txt'])

    clearAttachments(page1Key)
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    const { answers } = submittedDecision(onControlAnswer.mock.calls[0]?.[1], 'question')
    expect(answers[0]?.attachments.map(file => file.filename)).toEqual(['page0.txt'])
    expect(answers[1]).toMatchObject({ selected: ['Bun'], attachments: [] })
  })

  it.each([
    { label: 'the current page', page: 0 },
    { label: 'another page', page: 1 },
  ])('counts the typed text of $label in the size limit of the answer', async ({ page }) => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    addControlRequest(controlStore, {
      requestId: 'q-text',
      claimToken: 'tok-text',
      ...questionRequest(),
    })
    await waitForControlActionsReady()
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    if (page === 1)
      fireEvent.click(screen.getByRole('button', { name: '2' }))
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    getEditorRef('a1')!.set('a reason of twenty b')
    if (page === 1) {
      fireEvent.click(screen.getByRole('button', { name: '1' }))
      await screen.findByRole('radio', { name: 'Postgres' })
    }
    const big = new File(['x'], 'big.txt', { type: 'text/plain' })
    Object.defineProperty(big, 'size', { value: MAX_TOTAL_ATTACHMENT_SIZE - 10 })
    await attachFiles(big)

    await waitFor(() => expect(warnToast).toHaveBeenCalledWith(ATTACHMENT_SIZE_WARNING))
    expect(getAttachments('a1-ctrl-q-text:tok-text-q-0')).toEqual([])
  })

  it('hides a single-select option while a file is attached, and keeps a multi-select option beside it', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    addControlRequest(controlStore, {
      requestId: 'q-modes',
      claimToken: 'tok-modes',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Single choice',
            options: [{ label: 'One' }, { label: 'Two' }],
          },
          {
            question: 'Multi choice',
            multiSelect: true,
            options: [{ label: 'Alpha' }, { label: 'Beta' }],
          },
        ],
      },
    })
    await waitForControlActionsReady()

    // A choice moves to the next page, so go back to the first one.
    fireEvent.click(screen.getByRole('radio', { name: 'One' }))
    fireEvent.click(screen.getByRole('button', { name: '1' }))
    await waitFor(() => expect(screen.getByRole('radio', { name: 'One' })).toBeChecked())
    await attachFiles(new File(['a'], 'single.txt', { type: 'text/plain' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('single.txt'))
    const one = () => screen.getByRole('radio', { name: 'One' })
    expect(one()).not.toBeChecked()
    expect(one()).toBeDisabled()
    // The option is disabled, so a click changes neither the choice nor the file.
    fireEvent.click(one())
    expect(one()).not.toBeChecked()
    expect(screen.getByTestId('attachment-pill')).toHaveTextContent('single.txt')

    // The file took the place of the option. Without the file, the choice is back.
    fireEvent.click(screen.getByTestId('attachment-remove'))
    await waitFor(() => expect(screen.queryByTestId('attachment-pill')).toBeNull())
    expect(one()).not.toBeDisabled()
    expect(one()).toBeChecked()

    fireEvent.click(screen.getByRole('button', { name: '2' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Alpha' }))
    await attachFiles(new File(['m'], 'multi.txt', { type: 'text/plain' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('multi.txt'))
    expect(screen.getByRole('checkbox', { name: 'Alpha' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Beta' })).not.toBeDisabled()
  })

  type DropFiles = Parameters<NonNullable<AgentEditorPanelProps['dropFilesRef']>>[0]

  it.each<{ label: string, attach: (dropFiles: DropFiles) => unknown }>([
    { label: 'a paste into the editor', attach: () => pasteImage(composerDocument(), 'clip.png') },
    {
      label: 'a drop on the editor',
      attach: () => dropOnEditor(new File([new Uint8Array([137, 80, 78, 71])], 'clip.png', { type: 'image/png' })),
    },
    { label: 'a drop beside the editor', attach: dropFiles => dropFiles(dropTransfer(new File(['x'], 'clip.txt', { type: 'text/plain' })), false) },
  ])('answers a single choice with the file that $label attached, and not with the option', async ({ attach }) => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    let dropFiles: DropFiles | undefined
    renderPanel({
      controlStore,
      onControlAnswer,
      dropFilesRef: (fn) => {
        dropFiles = fn
      },
    })
    addControlRequest(controlStore, {
      requestId: 'q-entry',
      claimToken: 'tok-entry',
      prompt: oneOrTwo,
    })
    await waitForControlActionsReady()
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    fireEvent.click(screen.getByRole('radio', { name: 'One' }))
    expect(screen.getByRole('radio', { name: 'One' })).toBeChecked()

    attach(dropFiles!)
    await waitFor(() => expect(screen.getAllByTestId('attachment-pill')).toHaveLength(1))
    expect(screen.getByRole('radio', { name: 'One' })).not.toBeChecked()
    // The read ends some microtasks after the pill appears, and a send during a read is refused.
    await settle()
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    const { answers } = submittedDecision(onControlAnswer.mock.calls[0]?.[1], 'question')
    expect(answers[0]?.selected).toEqual([])
    expect(answers[0]?.attachments).toHaveLength(1)
  })

  it('refuses a paste and draws no strip for a question that takes its options only', async () => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    addControlRequest(controlStore, {
      requestId: 'q-no-custom',
      claimToken: 'tok-no-custom',
      prompt: {
        kind: 'question',
        questions: [
          {
            question: 'Select only',
            allowCustomText: false,
            options: [{ label: 'Yes' }],
          },
        ],
      },
    })
    await waitForControlActionsReady()
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())

    expect(screen.getByTestId('file-input')).toBeDisabled()
    expect(pasteImage(composerDocument(), 'blocked.png').defaultPrevented).toBe(true)
    expect(warnToast).toHaveBeenCalledWith('Could not attach the file. Answer the agent before you attach a file.')
    expect(composerDocument().textContent).not.toContain('data:image')
    expect(screen.queryByTestId('attachment-strip')).toBeNull()
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
  })

  // The menu item and the toast must state one reason, and the true one: a request whose
  // saved answer still loads does accept a file, a moment later.
  it.each<{ reason: string, refuse: (setup: { controlStore: ReturnType<typeof createControlStore> }) => Promise<void> }>([
    {
      reason: 'Queueing input…',
      refuse: async () => {
        await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
        getEditorRef('a1')!.set('hello')
        await waitFor(() => expect(screen.getByTestId('send-button')).toBeEnabled())
        fireEvent.click(screen.getByTestId('send-button'))
        await waitFor(() => expect(screen.getByTestId('file-input')).toBeDisabled())
      },
    },
    {
      reason: 'Submitting answer…',
      refuse: async ({ controlStore }) => {
        addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', editorRole: 'feedback', ...permissionRequest() })
        await waitForControlActionsReady()
        fireEvent.click(screen.getByTestId('control-deny-btn'))
        await waitFor(() => expect(screen.getByTestId('file-input')).toBeDisabled())
      },
    },
  ])('states "$reason" in the menu and in the toast of a refused paste', async ({ reason, refuse }) => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const controlStore = createControlStore()
    renderPanel({
      controlStore,
      onSendMessage: () => new Promise(() => {}),
      onControlAnswer: () => new Promise(() => {}),
    })
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    await refuse({ controlStore })
    pasteImage(composerDocument(), 'refused.png')
    expect(warnToast).toHaveBeenCalledExactlyOnceWith(`Could not attach the file. ${reason}`)
    expect(reasonOf(screen.getByTestId('composer-attach-file'))).toBe(reason)
  })

  it.each<{ kind: 'permission' | 'plan', request: RequestFields, refusal: Record<string, unknown> }>([
    { kind: 'permission', request: permissionRequest('Bash'), refusal: { optionId: 'leapmux:deny', feedback: '' } },
    { kind: 'plan', request: planRequest(), refusal: { approve: false, feedback: '' } },
  ])('refuses a $kind with an attached file through Send Feedback', async ({ kind, request, refusal }) => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    renderPanel({ controlStore, onControlAnswer })
    addControlRequest(controlStore, {
      requestId: 'r1',
      claimToken: 'tok-r1',
      editorRole: 'feedback',
      ...request,
    })
    await waitForControlActionsReady()
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    expect(screen.queryByRole('button', { name: 'Send Feedback' })).toBeNull()

    await attachFiles(new File(['evidence'], 'evidence.png', { type: 'image/png' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('evidence.png'))
    fireEvent.click(await screen.findByRole('button', { name: 'Send Feedback' }))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    expect(submittedDecision(onControlAnswer.mock.calls[0]?.[1], kind)).toMatchObject({
      ...refusal,
      attachments: [{ filename: 'evidence.png' }],
    })
  })

  it('keeps the files of an answer that failed, and forgets them when the request ends', async () => {
    vi.useRealTimers()
    const normalAtt = testAttachment({ filename: 'normal.txt' })
    setAttachments('a1', [normalAtt])
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q-retry',
      claimToken: 'tok-retry',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Details?', options: [] }],
      },
    })
    // The app removes a completed request from the store before the handler returns.
    const onControlAnswer = vi.fn<ControlAnswerHandler>()
      .mockRejectedValueOnce(new Error('delivery failed'))
      .mockImplementationOnce(async () => {
        controlStore.removeRequest('a1', 'q-retry', 'tok-retry')
        return 'answered'
      })
    renderPanel({ controlStore, onControlAnswer })
    await waitForControlActionsReady()
    await attachFiles(new File(['retry'], 'retry.txt', { type: 'text/plain' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('retry.txt'))

    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('delivery failed'))
    await waitFor(() => expect(screen.getByTestId('control-submit-btn')).toBeEnabled())
    expect(screen.getByTestId('attachment-pill')).toHaveTextContent('retry.txt')

    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(getAttachments('a1-ctrl-q-retry:tok-retry-q-0')).toEqual([]))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(getAttachments('a1')).toEqual([normalAtt])
  })
})

describe('agent editor panel files still being read', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  /** Mounts the panel with real timers and an open request, and holds every file read. */
  async function renderWithRequest(request: Partial<ControlRequest>, options: RenderPanelOptions = {}) {
    vi.useRealTimers()
    const controlStore = createControlStore()
    addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', ...request })
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    renderPanel({ controlStore, onControlAnswer, ...options })
    await waitForControlActionsReady()
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    return { controlStore, onControlAnswer, reads: holdFileReads(), warnToast: vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {}) }
  }

  it('approves no permission while a file is being read, and refuses it with the file after the read', async () => {
    const { onControlAnswer, reads, warnToast } = await renderWithRequest({ editorRole: 'feedback', ...permissionRequest() })
    await attachFiles(new File(['error'], 'error.png', { type: 'image/png' }))
    expect(reads.count()).toBe(1)

    // The answer is a refusal as soon as the read starts, so no Allow button remains.
    expect(await screen.findByRole('button', { name: 'Send Feedback' })).toBeInTheDocument()
    expect(screen.queryByTestId('control-allow-btn')).toBeNull()
    pressSend()
    await settle()
    expect(onControlAnswer).not.toHaveBeenCalled()
    expect(warnToast).toHaveBeenCalledExactlyOnceWith(ATTACHMENT_READ_PENDING_WARNING)

    reads.finish(0)
    await screen.findByTestId('attachment-pill')
    pressSend()
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    expect(submittedDecision(onControlAnswer.mock.calls[0]?.[1], 'permission')).toMatchObject({
      optionId: 'leapmux:deny',
      attachments: [{ filename: 'error.png' }],
    })
  })

  it('offers the decisions again after the read failed', async () => {
    const { reads, warnToast } = await renderWithRequest({ editorRole: 'feedback', ...permissionRequest() })
    await attachFiles(new File(['error'], 'error.png', { type: 'image/png' }))
    await screen.findByRole('button', { name: 'Send Feedback' })

    reads.fail(0)
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Send Feedback' })).toBeNull())
    expect(warnToast).toHaveBeenCalledExactlyOnceWith('Could not read attachment "error.png"')
  })

  it('submits no question from its button while a file is being read', async () => {
    const { onControlAnswer, reads, warnToast } = await renderWithRequest({ prompt: oneOrTwo })
    getEditorRef('a1')!.set('see file')
    await attachFiles(new File(['log'], 'log.txt', { type: 'text/plain' }))
    await waitFor(() => expect(screen.getByTestId('control-submit-btn')).toBeEnabled())

    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await settle()
    expect(onControlAnswer).not.toHaveBeenCalled()
    expect(warnToast).toHaveBeenCalledExactlyOnceWith(ATTACHMENT_READ_PENDING_WARNING)

    reads.finish(0)
    await screen.findByTestId('attachment-pill')
    await waitFor(() => expect(screen.getByTestId('control-submit-btn')).toBeEnabled())
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await waitFor(() => expect(onControlAnswer).toHaveBeenCalledOnce())
    const { answers } = submittedDecision(onControlAnswer.mock.calls[0]?.[1], 'question')
    expect(answers).toMatchObject([{ customText: 'see file', attachments: [{ filename: 'log.txt' }] }])
  })

  it('fills no recommended answer over a page whose file is being read', async () => {
    const { onControlAnswer, reads, warnToast } = await renderWithRequest({ ...questionRequest() })
    await attachFiles(new File(['log'], 'log.txt', { type: 'text/plain' }))
    expect(reads.count()).toBe(1)

    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))
    await settle()
    expect(onControlAnswer).not.toHaveBeenCalled()
    expect(warnToast).toHaveBeenCalledExactlyOnceWith(ATTACHMENT_READ_PENDING_WARNING)
    reads.finish(0)
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('log.txt'))
  })

  it('keeps an option that the user chose after the file, and drops the late file', async () => {
    const { reads } = await renderWithRequest({ prompt: oneOrTwo })
    await attachFiles(new File(['late'], 'late.txt', { type: 'text/plain' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Two' }))
    reads.finish(0)
    await settle()

    expect(screen.getByRole('radio', { name: 'Two' })).toBeChecked()
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    expect(getAttachments('a1-ctrl-r1:tok-r1-q-0')).toEqual([])
  })

  it('adds a file to the question page that it was attached to, after the user turned the page', async () => {
    const { reads } = await renderWithRequest({ ...questionRequest() })
    fireEvent.click(screen.getByRole('radio', { name: 'Postgres' }))
    fireEvent.click(await screen.findByRole('radio', { name: 'Bun' }))
    fireEvent.click(screen.getByRole('button', { name: '1' }))
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Postgres' })).toBeChecked())
    await attachFiles(new File(['log'], 'log.txt', { type: 'text/plain' }))
    fireEvent.click(screen.getByRole('button', { name: '2' }))
    await screen.findByRole('radio', { name: 'Bun' })
    reads.finish(0)

    await waitFor(() => expect(filenames('a1-ctrl-r1:tok-r1-q-0')).toEqual(['log.txt']))
    expect(screen.getByRole('radio', { name: 'Bun' })).toBeChecked()
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '1' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('log.txt'))
    expect(screen.getByRole('radio', { name: 'Postgres' })).not.toBeChecked()
  })

  it('adds a file to the chat that it was attached to, after a request opened', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    const reads = holdFileReads()
    await attachFiles(new File(['chat'], 'chat.txt', { type: 'text/plain' }))
    addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', editorRole: 'feedback', ...permissionRequest() })
    await waitForControlActionsReady()
    reads.finish(0)

    await waitFor(() => expect(filenames('a1')).toEqual(['chat.txt']))
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    expect(getAttachments('a1-ctrl-r1:tok-r1')).toEqual([])
    controlStore.removeRequest('a1', 'r1', 'tok-r1')
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('chat.txt'))
  })

  // The composer shows another draft when the read ends. The file joins the chat, and a
  // send would answer the request that the user did not see.
  it('sends nothing when a request opened while a file dropped with Shift was being read', async () => {
    vi.useRealTimers()
    const controlStore = createControlStore()
    const onSendMessage = vi.fn()
    const onControlAnswer = vi.fn<ControlAnswerHandler>().mockResolvedValue('answered')
    renderPanel({ controlStore, onSendMessage, onControlAnswer })
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    const reads = holdFileReads()
    dropOnEditor(new File(['chat'], 'chat.txt', { type: 'text/plain' }), true)
    await reads.waitForCount(1)
    addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', editorRole: 'feedback', ...permissionRequest() })
    await waitForControlActionsReady()
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    reads.finish(0)

    await waitFor(() => expect(filenames('a1')).toEqual(['chat.txt']))
    await settle()
    expect(onSendMessage).not.toHaveBeenCalled()
    expect(onControlAnswer).not.toHaveBeenCalled()
  })

  it('sends no chat message while a file is being read, and sends the file after the read', async () => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const sent = testAttachment({ filename: 'sent.txt' })
    setAttachments('a1', [sent])
    const onSendMessage = vi.fn(async () => {})
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    getEditorRef('a1')!.set('hello')
    const reads = holdFileReads()
    await attachFiles(new File(['late'], 'late.txt', { type: 'text/plain' }))

    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(warnToast).toHaveBeenCalledExactlyOnceWith(ATTACHMENT_READ_PENDING_WARNING))
    expect(onSendMessage).not.toHaveBeenCalled()
    expect(getEditorRef('a1')!.get()).toBe('hello')

    reads.finish(0)
    await waitFor(() => expect(screen.getAllByTestId('attachment-pill')).toHaveLength(2))
    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalledOnce())
    expect(onSendMessage).toHaveBeenCalledWith('hello', [sent, expect.objectContaining({ filename: 'late.txt' })], '')
    await waitFor(() => expect(getAttachments('a1')).toEqual([]))
  })

  it('counts the typed text of a chat message in the size limit of its files', async () => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    renderPanel()
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    // Two bytes for each letter, so a count of characters would accept the file.
    getEditorRef('a1')!.set('é'.repeat(10))
    const big = (size: number) => {
      const file = new File(['x'], 'big.txt', { type: 'text/plain' })
      Object.defineProperty(file, 'size', { value: size })
      return file
    }
    await attachFiles(big(MAX_TOTAL_ATTACHMENT_SIZE - 19))
    await waitFor(() => expect(warnToast).toHaveBeenCalledExactlyOnceWith(ATTACHMENT_SIZE_WARNING))
    expect(getAttachments('a1')).toEqual([])
    await attachFiles(big(MAX_TOTAL_ATTACHMENT_SIZE - 20))
    await waitFor(() => expect(filenames('a1')).toEqual(['big.txt']))
  })

  // The user closes the tab of the agent while a large file is being read.
  it('drops a file whose agent closed during the read', async () => {
    vi.useRealTimers()
    renderPanel()
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    const reads = holdFileReads()
    await attachFiles(new File(['late'], 'late.txt', { type: 'text/plain' }))
    forgetAgentAttachments('a1')
    reads.finish(0)
    await settle()
    expect(getAttachments('a1')).toEqual([])
  })

  it('sends the chat message after a read that failed', async () => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const onSendMessage = vi.fn(async () => {})
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    getEditorRef('a1')!.set('hello')
    const reads = holdFileReads()
    await attachFiles(new File(['broken'], 'broken.txt', { type: 'text/plain' }))
    reads.fail(0)
    await waitFor(() => expect(warnToast).toHaveBeenCalledWith('Could not read attachment "broken.txt"'))

    fireEvent.click(screen.getByTestId('send-button'))
    await waitFor(() => expect(onSendMessage).toHaveBeenCalledExactlyOnceWith('hello', undefined, ''))
  })

  it.each<{ kind: string, prompt: Partial<ControlRequest> }>([
    { kind: 'permission', prompt: { editorRole: 'feedback', ...permissionRequest() } },
    { kind: 'question', prompt: { prompt: oneOrTwo } },
  ])('keeps a late image of the desktop clipboard out of a $kind that opened during the read', async ({ kind, prompt }) => {
    vi.useRealTimers()
    vi.spyOn(platformBridge, 'isTauriApp').mockReturnValue(true)
    const image = deferred<File | null>()
    vi.spyOn(platformBridge, 'readClipboardImage').mockReturnValue(image.promise)
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    composerDocument().dispatchEvent(pasteEvent())
    addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', ...prompt })
    await waitForControlActionsReady()
    if (kind === 'question')
      fireEvent.click(screen.getByRole('radio', { name: 'One' }))

    image.resolve(new File([new Uint8Array([137, 80, 78, 71])], 'clipboard.png', { type: 'image/png' }))
    await waitFor(() => expect(filenames('a1')).toEqual(['Pasted Image 1.png']))
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Send Feedback' })).toBeNull()
    if (kind === 'question')
      expect(screen.getByRole('radio', { name: 'One' })).toBeChecked()
  })
})

describe('agent editor panel drop on the editor', () => {
  // The overlay covers the editor too, and it says "Hold Shift to send immediately".
  it.each([
    { label: 'sends a chat message with a file that the user drops with Shift', shiftKey: true, sends: 1 },
    { label: 'only attaches a file that the user drops without Shift', shiftKey: false, sends: 0 },
  ])('$label', async ({ shiftKey, sends }) => {
    vi.useRealTimers()
    const onSendMessage = vi.fn(async () => {})
    renderPanel({ onSendMessage })
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    dropOnEditor(new File(['x'], 'clip.txt', { type: 'text/plain' }), shiftKey)
    if (sends > 0)
      await waitFor(() => expect(onSendMessage).toHaveBeenCalledExactlyOnceWith('', [expect.objectContaining({ filename: 'clip.txt' })], ''))
    else
      await screen.findByTestId('attachment-pill')
    await settle()
    expect(onSendMessage).toHaveBeenCalledTimes(sends)
  })
})

describe('agent editor panel file dialog', () => {
  /** Opens the file dialog from the `[+]` menu, as the user does. The dialog itself never appears. */
  async function openFileDialog() {
    const input = screen.getByTestId('file-input') as HTMLInputElement
    vi.spyOn(input, 'click').mockImplementation(() => {})
    await fireEvent.click(screen.getByTestId('composer-plus-trigger'))
    await fireEvent.click(screen.getByTestId('composer-attach-file'))
    expect(input.click).toHaveBeenCalledOnce()
  }

  it('attaches a file that the user picked for the shown draft, and resets the input', async () => {
    vi.useRealTimers()
    renderPanel()
    await openFileDialog()
    const input = screen.getByTestId('file-input')
    // A real input clears its selection with this write, so the same file can be picked again.
    Object.defineProperty(input, 'value', { writable: true, configurable: true, value: 'C:\\fakepath\\a.txt' })
    await attachFiles(new File(['a'], 'a.txt', { type: 'text/plain' }))
    await waitFor(() => expect(filenames('a1')).toEqual(['a.txt']))
    expect((input as HTMLInputElement).value).toBe('')
  })

  it('refuses a file that the user picked for the chat when a request opened meanwhile', async () => {
    vi.useRealTimers()
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const controlStore = createControlStore()
    renderPanel({ controlStore })
    await openFileDialog()
    addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', editorRole: 'feedback', ...permissionRequest() })
    await waitForControlActionsReady()
    await attachFiles(new File(['chat'], 'for-chat.txt', { type: 'text/plain' }))
    await settle()

    expect(getAttachments('a1')).toEqual([])
    expect(getAttachments('a1-ctrl-r1:tok-r1')).toEqual([])
    expect(screen.queryByRole('button', { name: 'Send Feedback' })).toBeNull()
    expect(warnToast).toHaveBeenCalledExactlyOnceWith('The composer changed while the file dialog was open. Attach the files again.')

    // The refusal ends with that selection. The next one belongs to the request.
    await attachFiles(new File(['error'], 'error.png', { type: 'image/png' }))
    await waitFor(() => expect(filenames('a1-ctrl-r1:tok-r1')).toEqual(['error.png']))
  })
})

describe('agent editor panel queue edit drafts', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  const EDIT_KEY = queueEditDraftKey('a1', 'queued-1')
  const editorText = () => composerDocument().textContent

  const queueOwnedBy = (owner: string) => create(AgentInputQueueSnapshotSchema, {
    revision: owner ? 2n : 1n,
    pauseReason: AgentInputQueuePauseReason.MANUAL,
    items: [
      {
        id: 'queued-1',
        text: 'queued preview',
        kind: AgentInputKind.USER_MESSAGE,
        state: AgentInputState.QUEUED,
        editOwnerClientId: owner,
      },
    ],
  })

  /** Mounts a panel whose queue holds one input, and which a test can unmount and mount again. */
  function renderEditablePanel(options: {
    owner?: string
    controlStore?: ReturnType<typeof createControlStore>
    onSendMessage?: AgentEditorPanelProps['onSendMessage']
    supportsSideQuestion?: boolean
    sideChats?: SideChatsStore
    onUpdateQueueItem?: AgentEditorPanelProps['onUpdateQueueItem']
  } = {}) {
    vi.useRealTimers()
    const [queue, setQueue] = createSignal(queueOwnedBy(options.owner ?? ''))
    const [shown, setShown] = createSignal(true)
    const onBeginQueueEdit = vi.fn<NonNullable<AgentEditorPanelProps['onBeginQueueEdit']>>(async () => {
      setQueue(queueOwnedBy('client-a'))
      return {
        snapshot: queueOwnedBy('client-a'),
        attachments: [
          create(AttachmentSchema, {
            filename: 'worker.txt',
            mimeType: 'text/plain',
            data: new TextEncoder().encode('worker'),
          }),
        ],
        text: 'full queued text',
      }
    })
    const onCancelQueueEdit = async () => {
      setQueue(queueOwnedBy(''))
    }
    const controlStore = options.controlStore ?? createControlStore()
    render(() => (
      <PreferencesProvider>
        <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}>
          <SideChatsContext.Provider value={options.sideChats}>
            <Show when={shown()}>
              <AgentEditorPanel
                agentId="a1"
                agent={agent({ supportsSideQuestion: options.supportsSideQuestion ?? false })}
                repoGitStore={createRepoGitStore()}
                onSendMessage={options.onSendMessage ?? (() => {})}
                controlRequests={controlStore.getRequests('a1')}
                inputQueue={queue()}
                queueClientId="client-a"
                onBeginQueueEdit={onBeginQueueEdit}
                onCancelQueueEdit={onCancelQueueEdit}
                {...(options.onUpdateQueueItem !== undefined
                  ? { onUpdateQueueItem: options.onUpdateQueueItem }
                  : {})}
              />
            </Show>
          </SideChatsContext.Provider>
        </AvailableProvidersContext.Provider>
      </PreferencesProvider>
    ))
    return { controlStore, onBeginQueueEdit, setQueue, setShown }
  }

  /** Unmounts the panel, as the focus of a terminal tab does, and mounts it again. */
  async function remount({ onBeginQueueEdit, setShown }: ReturnType<typeof renderEditablePanel>) {
    const loads = onBeginQueueEdit.mock.calls.length
    setShown(false)
    await waitFor(() => expect(screen.queryByTestId('composer-editor')).toBeNull())
    setShown(true)
    await waitFor(() => expect(onBeginQueueEdit).toHaveBeenCalledTimes(loads + 1))
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    await settle()
  }

  it('keeps the answer of a side chat out of a queued draft that opens while it answers', async () => {
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    onTestFinished(cleanup)
    renderEditablePanel({ supportsSideQuestion: true, sideChats: f.store })
    await submitBtw('Review the patch')
    await waitFor(() => expect(f.replies).toHaveLength(1))
    await acceptQuestion(f)
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe('full queued text'))
    const chat = f.store.get(f.store.forComposer('a1')!.id)!
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(chat.id, chat.source!, { id: chat.sent!.request.turnId, answer: 'Side answer' }))
    const paste = await screen.findByTestId('side-chat-paste')
    expect(paste).toBeDisabled()
    fireEvent.click(paste)
    expect(getEditorRef('a1')?.get()).toBe('full queued text')

    fireEvent.click(screen.getByRole('button', { name: 'Cancel Edit' }))
    await waitFor(() => expect(paste).toBeEnabled())
    fireEvent.click(paste)
    expect(getEditorRef('a1')?.get()).toBe('Side answer')
  })

  it('saves /btw as the text of a queued message, and opens no side chat during its edit', async () => {
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    onTestFinished(cleanup)
    const onUpdateQueueItem = vi.fn<NonNullable<AgentEditorPanelProps['onUpdateQueueItem']>>(async () => {})
    renderEditablePanel({ supportsSideQuestion: true, sideChats: f.store, onUpdateQueueItem })
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(screen.getByTestId('composer-btw')).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await waitFor(() => expect(getEditorRef('a1')?.get()).toBe('full queued text'))
    expect(screen.queryByTestId('composer-btw')).not.toBeInTheDocument()
    await submitBtw('Review the patch')
    await waitFor(() => expect(onUpdateQueueItem).toHaveBeenCalledOnce())
    expect(onUpdateQueueItem.mock.calls[0]?.slice(0, 3)).toEqual(['a1', expect.objectContaining({ id: 'queued-1' }), '/btw Review the patch'])
    expect(f.store.forComposer('a1')).toBeUndefined()
  })

  it('does not bring back the files of a message that was sent during a queue edit', async () => {
    const enqueued = deferred<void>()
    setAttachments('a1', [testAttachment({ filename: 'sent.txt' })])
    renderEditablePanel({ onSendMessage: () => enqueued.promise })
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).not.toBeDisabled())
    await waitFor(() => expect(screen.getByTestId('send-button')).toBeEnabled())
    fireEvent.click(screen.getByTestId('send-button'))
    await fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('worker.txt'))
    enqueued.resolve()
    await waitFor(() => expect(getAttachments('a1')).toEqual([]))

    await fireEvent.click(screen.getByRole('button', { name: 'Cancel Edit' }))
    await waitFor(() => expect(getAttachments(EDIT_KEY)).toEqual([]))
    expect(getAttachments('a1')).toEqual([])
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
  })

  it('leaves the files of the chat and of a request alone while an edit opens and closes', async () => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, {
      requestId: 'q1',
      claimToken: 'tok-q1',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Details?', options: [] }],
      },
    })
    const requestKey = 'a1-ctrl-q1:tok-q1-q-0'
    setAttachments('a1', [testAttachment({ filename: 'normal.txt' })])
    setAttachments(requestKey, [testAttachment({ filename: 'answer.txt' })])
    const { setQueue } = renderEditablePanel({ controlStore })
    await waitForControlActionsReady()
    setQueue(queueOwnedBy('client-a'))
    await waitFor(() => expect(filenames(EDIT_KEY)).toEqual(['worker.txt']))
    expect(screen.getByTestId('attachment-pill')).toHaveTextContent('answer.txt')

    // The chat draft can change while the edit is open. The end of the edit keeps the change.
    setAttachments('a1', [testAttachment({ filename: 'newer.txt' })])
    setQueue(queueOwnedBy(''))
    await waitFor(() => expect(getAttachments(EDIT_KEY)).toEqual([]))
    expect(filenames('a1')).toEqual(['newer.txt'])
    expect(filenames(requestKey)).toEqual(['answer.txt'])
    expect(screen.getByTestId('attachment-pill')).toHaveTextContent('answer.txt')
  })

  it('drops a file that is still being read when its edit is canceled', async () => {
    renderEditablePanel()
    await fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('worker.txt'))
    const reads = holdFileReads()
    await attachFiles(new File(['late'], 'late.txt', { type: 'text/plain' }))
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel Edit' }))
    await waitFor(() => expect(screen.queryByTestId('attachment-pill')).toBeNull())
    reads.finish(0)
    await settle()

    expect(getAttachments(EDIT_KEY)).toEqual([])
    expect(getAttachments('a1')).toEqual([])
  })

  it('keeps the files that the user added to an edit when the panel mounts again', async () => {
    const panel = renderEditablePanel({ owner: 'client-a' })
    await waitFor(() => expect(filenames(EDIT_KEY)).toEqual(['worker.txt']))
    await attachFiles(new File(['added'], 'added.txt', { type: 'text/plain' }))
    await waitFor(() => expect(filenames(EDIT_KEY)).toEqual(['worker.txt', 'added.txt']))
    await remount(panel)
    expect(filenames(EDIT_KEY)).toEqual(['worker.txt', 'added.txt'])
  })

  it('does not bring back a file that the user removed from an edit when the panel mounts again', async () => {
    const panel = renderEditablePanel({ owner: 'client-a' })
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('worker.txt'))
    fireEvent.click(screen.getByTestId('attachment-remove'))
    expect(getAttachments(EDIT_KEY)).toEqual([])
    await remount(panel)
    expect(getAttachments(EDIT_KEY)).toEqual([])
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
  })

  it('keeps the text of an edit empty when the user emptied it and the panel mounts again', async () => {
    const panel = renderEditablePanel({ owner: 'client-a' })
    await waitFor(() => expect(editorText()).toBe('full queued text'))
    getEditorRef('a1')!.set('')
    await waitFor(async () => expect((await loadDraft(EDIT_KEY)).content).toBe(''))
    await remount(panel)
    expect(editorText()).toBe('')
    expect(screen.getByTestId('attachment-pill')).toHaveTextContent('worker.txt')
  })

  it.each([
    { label: 'the first mount', remounts: false },
    { label: 'a second mount', remounts: true },
  ])('keeps the text of an owned edit out of the editor of an open permission on $label', async ({ remounts }) => {
    const controlStore = createControlStore()
    addControlRequest(controlStore, { requestId: 'r1', claimToken: 'tok-r1', editorRole: 'feedback', ...permissionRequest() })
    const panel = renderEditablePanel({ owner: 'client-a', controlStore })
    await waitFor(() => expect(panel.onBeginQueueEdit).toHaveBeenCalledOnce())
    await waitFor(() => expect(getEditorRef('a1')?.writable()).toBe(true))
    if (remounts)
      await remount(panel)
    expect(editorText()).toBe('')

    // The edit opens with its text when the request ends.
    controlStore.removeRequest('a1', 'r1', 'tok-r1')
    await waitFor(() => expect(editorText()).toBe('full queued text'))
  })

  it('drains pending queue-edit text on reactivation when beginEdit resolves while hidden', async () => {
    vi.useRealTimers()
    const [active, setActive] = createSignal(true)
    const [queue, setQueue] = createSignal(queueOwnedBy(''))
    const begin = deferred<{ snapshot: ReturnType<typeof queueOwnedBy>, attachments: [], text: string }>()
    const onBeginQueueEdit = vi.fn<NonNullable<AgentEditorPanelProps['onBeginQueueEdit']>>(() => begin.promise)
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          active={active()}
          agentId="a1"
          agent={agent()}
          queueClientId="client-a"
          repoGitStore={createRepoGitStore()}
          inputQueue={queue()}
          onBeginQueueEdit={onBeginQueueEdit}
          onSendMessage={() => {}}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await waitFor(() => expect(onBeginQueueEdit).toHaveBeenCalledOnce())

    // Hide the panel before beginEdit resolves, then resolve while hidden.
    setActive(false)
    const owned = queueOwnedBy('client-a')
    setQueue(owned)
    begin.resolve({ snapshot: owned, attachments: [], text: 'deferred queued text' })
    await settle()

    // Reactivating must drain the pending text into the composer.
    setActive(true)
    await waitFor(() => expect(editorText()).toBe('deferred queued text'))
  })
})

function pasteIntoComposer(text: string): HTMLElement {
  const pm = screen.getByTestId('composer-editor').querySelector<HTMLElement>('.ProseMirror')!
  expect(pm).toBeTruthy()
  pm.focus()
  const event = new Event('paste', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', {
    value: {
      getData: (mime: string) => (mime === 'text/plain' ? text : ''),
      items: [],
      files: [],
      types: ['text/plain'],
    },
  })
  pm.dispatchEvent(event)
  return pm
}

describe('AgentEditorPanel completion', () => {
  beforeEach(() => {
    vi.useRealTimers()
  })

  afterEach(() => {
    resetSkillSourceCacheForTests()
    setCompletionMentionsProviderForTests(undefined)
  })

  const makeCommandsRpc = () => vi.fn(async () => create(ListAgentCommandsResponseSchema, {
    commands: [
      create(AgentCommandSchema, {
        name: 'review',
        description: 'Review current diff',
        kind: AgentCommandKind.SKILL,
        source: AgentCommandSource.PROJECT,
        leadingText: '/review ',
        availability: AgentCommandAvailability.AVAILABLE,
        userInvocable: true,
      }),
    ],
    origin: AgentCommandOrigin.LIVE,
    triggerPrefixes: ['/'],
    revision: 1n,
  }))

  it('gates completion skill fetches on props.active()', async () => {
    const rpc = makeCommandsRpc()
    resetSkillSourceCacheForTests(rpc)
    const [active, setActive] = createSignal(false)

    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          active={active()}
          agentId="a1"
          agent={agent({ workerId: 'w1', supportsSideQuestion: true })}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
        />
      </PreferencesProvider>
    ))

    await settle()
    expect(rpc).not.toHaveBeenCalled()

    setActive(true)
    await waitFor(() => expect(rpc).toHaveBeenCalledWith('w1', expect.objectContaining({
      target: { case: 'agentId', value: 'a1' },
    })))
  })

  it('shows /btw in / completion only when supportsSideQuestion is true and composer is in normal message mode', async () => {
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    const rpc = makeCommandsRpc()
    resetSkillSourceCacheForTests(rpc)

    // 1. supportsSideQuestion: true in normal message mode -> /btw appears.
    const view1 = render(() => (
      <PreferencesProvider>
        <SideChatsContext.Provider value={f.store}>
          <AgentEditorPanel
            agentId="a1"
            agent={agent({ workerId: 'w1', supportsSideQuestion: true })}
            repoGitStore={createRepoGitStore()}
            onSendMessage={() => {}}
          />
        </SideChatsContext.Provider>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    pasteIntoComposer('/b')
    expect(await screen.findByRole('option', { name: /\/btw/, hidden: true })).toBeInTheDocument()
    expect(screen.getByTestId('completion-popover')).toHaveAttribute('data-open', 'true')
    view1.unmount()

    // 2. supportsSideQuestion: false -> /btw is hidden while backend /review still appears.
    const view2 = render(() => (
      <PreferencesProvider>
        <SideChatsContext.Provider value={f.store}>
          <AgentEditorPanel
            agentId="a1"
            agent={agent({ workerId: 'w1', supportsSideQuestion: false })}
            repoGitStore={createRepoGitStore()}
            onSendMessage={() => {}}
          />
        </SideChatsContext.Provider>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    pasteIntoComposer('/b')
    await settle()
    expect(screen.queryByRole('option', { name: /\/btw/, hidden: true })).toBeNull()
    getEditorRef('a1')!.set('')
    pasteIntoComposer('/rev')
    expect(await screen.findByRole('option', { name: /\/review/, hidden: true })).toBeInTheDocument()
    view2.unmount()

    // 3. During an active queue edit, /btw is hidden even when supportsSideQuestion is true, while /review stays available.
    const ownedQueue = create(AgentInputQueueSnapshotSchema, {
      revision: 2n,
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [
        {
          id: 'queued-1',
          text: '',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.QUEUED,
          editOwnerClientId: 'client-a',
        },
      ],
    })
    const onBeginQueueEdit = vi.fn<NonNullable<AgentEditorPanelProps['onBeginQueueEdit']>>(async () => ({
      snapshot: ownedQueue,
      attachments: [],
      text: '',
    }))
    render(() => (
      <PreferencesProvider>
        <SideChatsContext.Provider value={f.store}>
          <AgentEditorPanel
            agentId="a1"
            agent={agent({ workerId: 'w1', supportsSideQuestion: true })}
            repoGitStore={createRepoGitStore()}
            onSendMessage={() => {}}
            inputQueue={ownedQueue}
            queueClientId="client-a"
            onBeginQueueEdit={onBeginQueueEdit}
          />
        </SideChatsContext.Provider>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(onBeginQueueEdit).toHaveBeenCalledOnce())
    await waitFor(() => expect(getEditorRef('a1')?.composerMode?.()).toBe('queue-edit'))
    pasteIntoComposer('/b')
    await settle()
    expect(screen.queryByRole('option', { name: /\/btw/, hidden: true })).toBeNull()
    getEditorRef('a1')!.set('')
    pasteIntoComposer('/rev')
    expect(await screen.findByRole('option', { name: /\/review/, hidden: true })).toBeInTheDocument()
  })

  it('disables leading / completion (and hides /btw) in answer and feedback control-request modes while keeping @ mentions active', async () => {
    const rpc = makeCommandsRpc()
    resetSkillSourceCacheForTests(rpc)
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_ctrl', label: 'Release Policy' },
    ])
    const answerControl: ControlAnswerHandler = async () => 'answered'

    // 1. 'answer' mode (AskUserQuestion).
    const answerStore = createControlStore()
    addControlRequest(answerStore, {
      requestId: 'q-comp',
      claimToken: 'tok-q-comp',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Details?', allowCustomText: true, options: [{ label: 'Alpha' }] }],
      },
    })
    const answerView = render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId: 'w1', supportsSideQuestion: true })}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          controlRequests={answerStore.getRequests('a1')}
          onControlAnswer={answerControl}
        />
      </PreferencesProvider>
    ))
    await screen.findByTestId('question-option-Alpha')
    await waitFor(() => expect(getEditorRef('a1')?.composerMode?.()).toBe('control'))
    pasteIntoComposer('/rev')
    await settle()
    expect(screen.queryByRole('option', { hidden: true })).toBeNull()
    getEditorRef('a1')!.set('')
    pasteIntoComposer('/btw')
    await settle()
    expect(screen.queryByRole('option', { hidden: true })).toBeNull()
    getEditorRef('a1')!.set('')
    pasteIntoComposer('@Rel')
    expect(await screen.findByRole('option', { name: /Release Policy/, hidden: true })).toBeInTheDocument()
    answerView.unmount()

    // 2. 'feedback' mode (permission request with editorRole: 'feedback').
    const feedbackStore = createControlStore()
    addControlRequest(feedbackStore, {
      requestId: 'p-comp',
      claimToken: 'tok-p-comp',
      editorRole: 'feedback',
      ...permissionRequest(),
    })
    render(() => (
      <PreferencesProvider>
        <AgentEditorPanel
          agentId="a1"
          agent={agent({ workerId: 'w1', supportsSideQuestion: true })}
          repoGitStore={createRepoGitStore()}
          onSendMessage={() => {}}
          controlRequests={feedbackStore.getRequests('a1')}
          onControlAnswer={answerControl}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getEditorRef('a1')?.composerMode?.()).toBe('control'))
    pasteIntoComposer('/rev')
    await settle()
    expect(screen.queryByRole('option', { hidden: true })).toBeNull()
    getEditorRef('a1')!.set('')
    pasteIntoComposer('@Rel')
    expect(await screen.findByRole('option', { name: /Release Policy/, hidden: true })).toBeInTheDocument()
  })
})
