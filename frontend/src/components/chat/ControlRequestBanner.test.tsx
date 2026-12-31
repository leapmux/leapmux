import type { ControlDecisionSender } from './controls/types'
import type { ControlPayloadFault } from './model/controlPrompt'
import type { ControlQuestion } from './model/question'
import type { QuestionDecision } from '~/generated/proto/leapmux/v1/agent_control_pb'
import type { ControlRequest } from '~/stores/control.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { stubElementBox, stubElementBoxAndResize } from '~/components/chat/markdownToc/markdownToc.test-support'
import { compactControl } from '~/components/common/CompactControl.css'
import { ALL_PROVIDERS } from '~/generated/contracts/providers'
import { DialogAction } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { AgentControlRequestSchema, AgentProvider, ControlResponseState, ListControlRequestsResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import * as clipboard from '~/lib/clipboard'
import { endFocusRequest, requestPromptFocus, wantsPromptFocus } from '~/stores/focusRequest.store'
import { ControlRequestActions, ControlRequestContent } from '~/test-support/controlRequestBanner'
import { ALLOW_DENY_OPTIONS, CONTROL_PAYLOAD_FAULTS, testControlRequest, testFaultedControlRequest } from '~/test-support/controlRequests'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { useTestStorage } from '~/test-support/persistentStorage'
import { renderWithPreferences } from '~/test-support/preferencesProvider'
import { installControllableResizeObserver } from '~/test-support/resizeObserverStub'
import * as banner from './ControlRequestBanner'
import { useControlResponseHandling } from './controlResponseHandling'
import { questionDecision } from './controls/controlDecision'
import { ControlResponseDeliveryError } from './controls/controlResponseError'
import { createControlAnswerState } from './controls/types'

useTestStorage()

/** A question request with these questions, as the Worker sends it. */
function askRequest(questions: ControlQuestion[], fields: Partial<ControlRequest> = {}): ControlRequest {
  return testControlRequest({
    agentId: 'a1',
    requestId: 'ask-1',
    prompt: { kind: 'question', questions },
    ...fields,
  })
}

/** One question per mode, each with the options One and Two. */
function questionsFor(modes: string[] = ['single']): ControlQuestion[] {
  return modes.map(mode => ({
    question: 'Choose the answer',
    multiSelect: mode === 'multiple',
    options: [
      { label: 'One' },
      { label: 'Two' },
    ],
  }))
}

/** A multiple choice that takes exactly two of three options. */
const LIMITED: ControlQuestion[] = [
  {
    question: 'Choose the answer',
    multiSelect: true,
    minimumSelections: 2,
    maximumSelections: 2,
    options: [
      { label: 'One' },
      { label: 'Two' },
      { label: 'Three' },
    ],
  },
]

/** The question decision of one call of a sender, or a failure for another kind. */
function questionDecided(onDecide: ReturnType<typeof vi.fn<ControlDecisionSender>>, call = 0): QuestionDecision {
  const decision = onDecide.mock.calls[call]?.[0]
  if (decision?.kind.case !== 'question')
    throw new Error(`call ${call} sent no question decision`)
  return decision.kind.value
}

/** The answers of a question decision, as plain values. */
function answersOf(decision: QuestionDecision): Array<{ selected: string[], customText: string }> {
  return decision.answers.map(({ selected, customText }) => ({ selected, customText }))
}

describe('the question selection limits', () => {
  it.each([
    {
      label: 'partial selection',
      selections: ['One'],
      allowed: false,
    },
    {
      label: 'complete selection',
      selections: ['One', 'Two'],
      allowed: true,
    },
    {
      label: 'excessive restored selection',
      selections: ['One', 'Two', 'Three'],
      allowed: false,
    },
  ])('checks the $label through the shared actions', async ({ selections, allowed }) => {
    const request = askRequest(LIMITED)
    const original = structuredClone(request)
    const state = createControlAnswerState({
      selections: { 0: selections },
    })
    const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    renderWithPreferences(() => (
      <>
        <ControlRequestContent request={request} answerState={state} />
        <ControlRequestActions request={request} answerState={state} onDecide={respond} hasEditorContent={false} onTriggerSend={vi.fn()} />
      </>
    ))
    expect(screen.getByText('Select 2 options if you use options.')).toBeInTheDocument()
    const submit = screen.getByTestId('control-submit-btn')
    if (allowed) {
      expect(submit).not.toBeDisabled()
      fireEvent.click(submit)
      await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
      expect(answersOf(questionDecided(respond))).toEqual([
        { selected: selections, customText: '' },
      ])
    }
    else {
      expect(submit).toBeDisabled()
      fireEvent.click(submit)
      expect(respond).not.toHaveBeenCalled()
    }
    expect(state.selections()[0]).toEqual(selections)
    expect(request).toEqual(original)
  })

  it('keeps valid selections and the pending request after the Worker refuses the answer', async () => {
    const request = askRequest(LIMITED)
    const original = structuredClone(request)
    const state = createControlAnswerState({
      selections: {
        0: ['One', 'Two'],
      },
    })
    const resetEditor = vi.fn()
    const respond = vi.fn().mockRejectedValue(new ControlResponseDeliveryError(ControlResponseState.READY, 'The question refuses these selections'))
    renderWithPreferences(() => {
      const handling = useControlResponseHandling({
        agentId: request.agentId,
        agent: { agentProvider: AgentProvider.MUSE_CODE },
        controlRequests: [request],
        onControlAnswer: respond,
        onSendMessage: vi.fn(),
      }, state, () => undefined, resetEditor)
      return (
        <>
          <ControlRequestContent request={handling.activeControlRequest()} answerState={state} />
          <ControlRequestActions request={handling.activeControlRequest()} answerState={state} onDecide={handling.decideFor(request)} hasEditorContent={false} onTriggerSend={vi.fn()} />
        </>
      )
    })
    await vi.waitFor(() => expect(state.ready()).toBe(true))
    expect(screen.getByText('Select 2 options if you use options.')).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Three' })).toBeDisabled()
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await vi.waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('The question refuses these selections'))
    expect(state.selections()[0]).toEqual(['One', 'Two'])
    expect(state.responsePending()).toBe(false)
    expect(resetEditor).not.toHaveBeenCalled()
    expect(screen.getByTestId('control-banner')).toBeInTheDocument()
    expect(request).toEqual(original)
  })
})

describe('the question actions', () => {
  it.each([
    {
      label: 'empty text',
      modes: ['single'],
      text: '',
      canSubmit: false,
    },
    {
      label: 'whitespace-only text',
      modes: ['multiple'],
      text: ' \t\n',
      canSubmit: false,
    },
    {
      label: 'typed text',
      modes: ['single'],
      text: '  Native text 界\n',
      canSubmit: true,
    },
    {
      label: 'multiple empty pages',
      modes: ['single', 'multiple'],
      text: '',
      canSubmit: false,
    },
  ])('checks $label through the shared actions', async ({ modes, text, canSubmit }) => {
    const request = askRequest(questionsFor(modes))
    const original = structuredClone(request)
    const state = createControlAnswerState({
      customTexts: { 0: text },
    })
    const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    const triggerSend = vi.fn()
    renderWithPreferences(() => <ControlRequestActions request={request} answerState={state} onDecide={respond} hasEditorContent={false} onTriggerSend={triggerSend} />)
    const submit = screen.getByTestId('control-submit-btn')
    if (!canSubmit) {
      expect(submit).toBeDisabled()
      fireEvent.click(submit)
      expect(respond).not.toHaveBeenCalled()
      expect(triggerSend).not.toHaveBeenCalled()
      expect(state.customTexts()).toEqual({ 0: text })
      expect(state.selections()).toEqual({})
      expect(request).toEqual(original)
      return
    }
    expect(submit).not.toBeDisabled()
    fireEvent.click(submit)
    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    // The browser sends the text as typed; the Worker trims it as it checks the answer.
    expect(answersOf(questionDecided(respond))).toEqual(modes.map((_, index) => ({
      selected: [],
      customText: index === 0
        ? text
        : '',
    })))
    expect(request).toEqual(original)
  })

  it.each([
    {
      mode: 'single',
      selections: ['One'],
    },
    {
      mode: 'multiple',
      selections: ['One', 'Two'],
    },
  ])('sends the $mode selection', async ({ mode, selections }) => {
    const request = askRequest(questionsFor([mode]))
    const state = createControlAnswerState({
      selections: { 0: selections },
    })
    const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    renderWithPreferences(() => <ControlRequestActions request={request} answerState={state} onDecide={respond} hasEditorContent={false} onTriggerSend={vi.fn()} />)
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(answersOf(questionDecided(respond))).toEqual([
      { selected: selections, customText: '' },
    ])
  })

  it('sends the chosen options and the typed text of a multiple choice together', async () => {
    const request = askRequest(questionsFor(['multiple']))
    const state = createControlAnswerState({
      selections: {
        0: ['One'],
      },
      customTexts: { 0: 'Three' },
    })
    const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    renderWithPreferences(() => <ControlRequestActions request={request} answerState={state} onDecide={respond} hasEditorContent={false} onTriggerSend={vi.fn()} />)
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(answersOf(questionDecided(respond))).toEqual([
      {
        selected: ['One'],
        customText: 'Three',
      },
    ])
  })

  it('keeps explicit cancellation separate from empty text', async () => {
    const request = askRequest(questionsFor())
    const state = createControlAnswerState()
    const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    renderWithPreferences(() => <ControlRequestActions request={request} answerState={state} onDecide={respond} hasEditorContent={false} onTriggerSend={vi.fn()} />)
    fireEvent.click(screen.getByTestId('control-stop-btn'))
    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(questionDecided(respond)).toMatchObject({ cancelled: true, feedback: 'User stopped', answers: [] })
  })

  it('preserves the empty answer and pending request after delivery refusal', async () => {
    const request = askRequest(questionsFor())
    const original = structuredClone(request)
    const state = createControlAnswerState()
    const resetEditor = vi.fn()
    const respond = vi.fn().mockRejectedValue(new ControlResponseDeliveryError(ControlResponseState.READY, 'The question rejects this answer'))
    let sendAnswer: (() => Promise<unknown>) | undefined
    renderWithPreferences(() => {
      const handling = useControlResponseHandling({
        agentId: request.agentId,
        agent: { agentProvider: AgentProvider.MUSE_CODE },
        controlRequests: [request],
        onControlAnswer: respond,
        onSendMessage: vi.fn(),
      }, state, () => undefined, resetEditor)
      // The shared actions refuse an empty answer, so the test sends one directly.
      sendAnswer = () => handling.decideFor(request)(questionDecision(state, {
        questions: questionsFor(),
      }))
      return (
        <>
          <ControlRequestContent request={handling.activeControlRequest()} answerState={state} />
          <ControlRequestActions request={handling.activeControlRequest()} answerState={state} onDecide={handling.decideFor(request)} hasEditorContent={false} onTriggerSend={vi.fn()} />
        </>
      )
    })
    await vi.waitFor(() => expect(state.ready()).toBe(true))
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    expect(respond).not.toHaveBeenCalled()
    expect(sendAnswer).toBeTypeOf('function')
    await expect(sendAnswer!()).rejects.toThrow('The question rejects this answer')
    expect(screen.getByRole('alert')).toHaveTextContent('The question rejects this answer')
    expect(respond).toHaveBeenCalledOnce()
    expect(state.responsePending()).toBe(false)
    expect(state.customTexts()[0] ?? '').toBe('')
    expect(state.selections()).toEqual({})
    expect(resetEditor).not.toHaveBeenCalled()
    expect(screen.getByTestId('control-banner')).toBeInTheDocument()
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    expect(request).toEqual(original)
  })

  it('preserves typed text after delivery refusal and disables a cleared answer', async () => {
    const request = askRequest(questionsFor())
    const state = createControlAnswerState()
    const resetEditor = vi.fn()
    const respond = vi.fn().mockRejectedValue(new ControlResponseDeliveryError(ControlResponseState.READY, 'The question rejects this answer'))
    renderWithPreferences(() => {
      const handling = useControlResponseHandling({
        agentId: request.agentId,
        agent: { agentProvider: AgentProvider.MUSE_CODE },
        controlRequests: [request],
        onControlAnswer: respond,
        onSendMessage: vi.fn(),
      }, state, () => undefined, resetEditor)
      return (
        <>
          <ControlRequestContent request={handling.activeControlRequest()} answerState={state} />
          <ControlRequestActions request={handling.activeControlRequest()} answerState={state} onDecide={handling.decideFor(request)} hasEditorContent={false} onTriggerSend={vi.fn()} />
        </>
      )
    })
    await vi.waitFor(() => expect(state.ready()).toBe(true))
    state.setCustomTexts({ 0: '  Native typed answer 界\n' })
    expect(screen.getByTestId('control-submit-btn')).not.toBeDisabled()
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    try {
      fireEvent.click(screen.getByTestId('control-submit-btn'))
      await vi.waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('The question rejects this answer'))
      expect(respond).toHaveBeenCalledOnce()
      expect(state.responsePending()).toBe(false)
      expect(state.customTexts()[0]).toBe('  Native typed answer 界\n')
      expect(resetEditor).not.toHaveBeenCalled()
      expect(screen.getByTestId('control-banner')).toBeInTheDocument()
      // Complete the actual loading debounce before checking the retry control.
      await vi.runOnlyPendingTimersAsync()
      expect(screen.getByTestId('control-submit-btn')).not.toBeDisabled()
      state.setCustomTexts({ 0: '' })
      expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
      fireEvent.click(screen.getByTestId('control-submit-btn'))
      expect(respond).toHaveBeenCalledOnce()
    }
    finally {
      vi.useRealTimers()
    }
  })
})

// The Worker refuses an answer that the agent's request cannot take, such as one whose
// native choices it cannot read. The request stays pending, so the reader keeps every
// way to deal with it: the typed text, the raw bytes, and the stop.
describe('a pending request whose answer the Worker refuses', () => {
  it('keeps the request usable', async () => {
    const original = '{"method":"approval/requested","params":{"availableChoices":0},"futureNumber":9007199254740993}'
    const request = testControlRequest({
      agentId: 'muse-agent',
      requestId: 'native-pending',
      payload: JSON.parse(original),
      originalPayload: new TextEncoder().encode(original),
    })
    const state = createControlAnswerState()
    const interrupt = vi.fn()
    const resetEditor = vi.fn()
    const respond = vi.fn().mockRejectedValue(new ControlResponseDeliveryError(ControlResponseState.READY, 'LeapMux cannot read this answer'))
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    try {
      renderWithPreferences(() => {
        const handling = useControlResponseHandling({
          agentId: request.agentId,
          agent: { agentProvider: AgentProvider.MUSE_CODE },
          controlRequests: [request],
          onControlAnswer: respond,
          onSendMessage: vi.fn(),
        }, state, () => undefined, resetEditor)
        return (
          <>
            <ControlRequestContent request={handling.activeControlRequest()} answerState={state} onInterrupt={interrupt} />
            <ControlRequestActions request={handling.activeControlRequest()} answerState={state} onDecide={handling.decideFor(request)} hasEditorContent={false} onTriggerSend={vi.fn()} />
          </>
        )
      })
      await vi.waitFor(() => expect(screen.getByTestId('control-deny-btn')).not.toBeDisabled())
      state.setCustomTexts({ 0: 'Keep the pending answer' })
      fireEvent.click(screen.getByTestId('control-deny-btn'))
      await vi.waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('LeapMux cannot read this answer'))
      expect(respond).toHaveBeenCalledOnce()
      expect(state.responsePending()).toBe(false)
      expect(state.customTexts()).toEqual({ 0: 'Keep the pending answer' })
      expect(resetEditor).not.toHaveBeenCalled()
      expect(screen.getByTestId('control-banner')).toBeInTheDocument()
      fireEvent.click(screen.getByTestId('control-copy-json'))
      await vi.waitFor(() => expect(copy).toHaveBeenCalledOnce())
      expect(copy.mock.calls[0]?.[0]).toContain('9007199254740993')
      expect(copy.mock.calls[0]?.[0]).toContain('approval/requested')
      expect(request.originalPayload).toEqual(new TextEncoder().encode(original))
      fireEvent.click(screen.getByTestId('control-interrupt'))
      expect(interrupt).toHaveBeenCalledOnce()
    }
    finally {
      copy.mockRestore()
    }
  })
})

it.each([
  { state: ControlResponseState.DELIVERED, action: 'Save Answer', notice: 'The agent has your answer, but this chat does not show it yet. Click Save Answer to add it to the chat. LeapMux does not send the answer again.' },
  { state: ControlResponseState.UNCERTAIN, action: 'Check Status', notice: 'LeapMux cannot confirm that the agent got your answer. It will not send another answer.' },
  { state: ControlResponseState.PENDING, action: 'Check Status', notice: 'LeapMux saved your answer, but the agent has not confirmed it yet.' },
  { state: ControlResponseState.UNSPECIFIED, action: 'Check Status', notice: 'Check the status before you send an answer.' },
])('uses a recording-only action for response state $state', async ({ state, action, notice }) => {
  const request: ControlRequest = {
    ...questionRequest(),
    responseState: state,
  }
  const answerState = createControlAnswerState()
  const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
  const record = vi.fn().mockResolvedValue(undefined)
  renderWithPreferences(() => (
    <>
      <ControlRequestContent request={request} answerState={answerState} />
      <ControlRequestActions request={request} answerState={answerState} onDecide={respond} onRecordResponse={record} hasEditorContent={false} onTriggerSend={() => {}} />
    </>
  ))
  expect(screen.getByRole('status')).toHaveTextContent(notice)
  expect(screen.queryByTestId('control-allow-btn')).not.toBeInTheDocument()
  expect(screen.queryByTestId('control-deny-btn')).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: action }))
  await vi.waitFor(() => expect(record).toHaveBeenCalledOnce())
  expect(respond).not.toHaveBeenCalled()
  const button = screen.getByRole('button', { name: action })
  answerState.setResponsePending(true)
  expect(button).toBeDisabled()
  expect(button).toHaveAccessibleName(action === 'Save Answer'
    ? 'Saving…'
    : 'Checking…')
})

it('copies native control JSON without rounding numeric literals or losing repeated keys', async () => {
  const original = '{"id":9007199254740993,"request":{"tool_name":"Bash","input":{"value":1,"value":2,"large":9007199254740993}}}'
  const request = testControlRequest({
    requestId: 'request-1',
    agentId: 'agent-1',
    payload: JSON.parse(original),
    originalPayload: new TextEncoder().encode(original),
  })
  const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
  try {
    const { getByTestId } = renderWithPreferences(() => <ControlRequestContent request={request} answerState={createControlAnswerState()} />)
    fireEvent.click(getByTestId('control-copy-json'))
    await vi.waitFor(() => expect(copy).toHaveBeenCalledOnce())
    // The wait above guarantees the call; `?.` is the type-level guard alone.
    expect(copy.mock.calls[0]?.[0]).toContain('9007199254740993')
    expect(copy.mock.calls[0]?.[0]).toMatch(/"value"\s*:\s*1/)
    expect(copy.mock.calls[0]?.[0]).toMatch(/"value"\s*:\s*2/)
  }
  finally {
    copy.mockRestore()
  }
})

it.each([
  {
    original: new TextEncoder().encode('{unfinished'),
    expected: '{unfinished',
  },
  {
    original: new Uint8Array([0xFF, 0xFE]),
    expected: '//4=',
  },
])('preserves unavailable JSON in the copy action: $expected', async ({ original, expected }) => {
  const request = testControlRequest({
    requestId: 'request-1',
    agentId: 'agent-1',
    payload: {
      request: { tool_name: 'Bash' },
    },
    originalPayload: original,
  })
  const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
  try {
    const { getByTestId } = renderWithPreferences(() => <ControlRequestContent request={request} answerState={createControlAnswerState()} />)
    fireEvent.click(getByTestId('control-copy-json'))
    await vi.waitFor(() => expect(copy).toHaveBeenCalledOnce())
    // The wait above guarantees the call; `?.` is the type-level guard alone.
    expect(copy.mock.calls[0]?.[0]).toContain(expected)
  }
  finally {
    copy.mockRestore()
  }
})

function planRequest(): ControlRequest {
  return testControlRequest({
    requestId: 'plan-1',
    agentId: 'a1',
    prompt: { kind: 'plan' },
  })
}

function questionRequest(): ControlRequest {
  return askRequest([
    {
      question: 'Which database?',
      options: [
        { label: 'Postgres' },
        { label: 'MySQL' },
      ],
    },
  ])
}

// The banner classifies nothing. Its caller passes the prompt as the surface, so the
// SAME request draws a different control when the surface says so. These cases are
// what prove the component reads the prop rather than the request.
describe('ControlRequestBanner takes the surface from its caller', () => {
  it('offers no invented decision for an empty independent option list', () => {
    renderWithPreferences(() => (
      <banner.ControlRequestActions
        request={testControlRequest({ agentId: 'agent', requestId: 'choice' })}
        controlSurface={{
          kind: 'permission',
          permission: { options: [], independentOptions: true },
        }}
        answerState={createControlAnswerState()}
        hasEditorContent={false}
        onDecide={vi.fn()}
        onTriggerSend={vi.fn()}
      />
    ))
    expect(screen.queryAllByRole('button')).toHaveLength(0)
  })

  it('draws the question form when the surface says question', () => {
    const request = questionRequest()
    renderWithPreferences(() => (
      <banner.ControlRequestContent
        request={request}
        controlSurface={request.prompt}
        answerState={createControlAnswerState()}
      />
    ))
    expect(screen.getByText('Which database?')).toBeVisible()
  })

  // The SURFACE decides, not the request. The same request draws a question where the
  // surface says question and a permission where it says permission, which is what
  // keeps one prompt in charge of both halves of the banner.
  it('draws the permission content for the same request when the surface says permission', () => {
    renderWithPreferences(() => (
      <banner.ControlRequestContent
        request={questionRequest()}
        controlSurface={{
          kind: 'permission',
          permission: { options: [] },
        }}
        answerState={createControlAnswerState()}
      />
    ))
    expect(screen.getByTestId('control-banner')).toBeInTheDocument()
    expect(screen.queryByText('Which database?')).not.toBeInTheDocument()
  })

  it('draws the permission actions for the same request when the surface says permission', () => {
    renderWithPreferences(() => (
      <banner.ControlRequestActions
        request={questionRequest()}
        controlSurface={{
          kind: 'permission',
          permission: { options: [] },
        }}
        answerState={createControlAnswerState()}
        onDecide={vi.fn<ControlDecisionSender>().mockResolvedValue('answered')}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))
    expect(screen.queryByTestId('control-submit-btn')).not.toBeInTheDocument()
  })

  // The agent's turn blocks until an answer reaches it, so a confirm dialog draws its
  // own pair of answers whatever the provider.
  it('draws the pair of a confirm dialog', () => {
    renderWithPreferences(() => (
      <banner.ControlRequestActions
        request={questionRequest()}
        controlSurface={{
          kind: 'dialog',
          dialog: { title: 'Pick a branch', variant: 'confirm' },
        }}
        answerState={createControlAnswerState()}
        onDecide={vi.fn<ControlDecisionSender>().mockResolvedValue('answered')}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))
    expect(screen.getByTestId('control-deny-btn')).toBeInTheDocument()
    expect(screen.getByTestId('control-allow-btn')).toBeInTheDocument()
  })

  // The surface gives the dialog, and the Worker's provider turns the decision into
  // the runtime's own answer.
  it('sends the decision of an input dialog', async () => {
    const onRespond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    renderWithPreferences(() => (
      <banner.ControlRequestActions
        request={testControlRequest({
          requestId: 'dialog-1',
          agentId: 'a1',
          payload: {
            type: 'extension_ui_request',
            id: 'dialog-1',
            method: 'input',
            title: 'Pick a branch',
          },
        })}
        controlSurface={{
          kind: 'dialog',
          dialog: { title: 'Pick a branch', prefill: 'main', variant: 'input' },
        }}
        answerState={createControlAnswerState()}
        onDecide={onRespond}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))
    expect(screen.getByTestId('dialog-input')).toHaveValue('main')
    expect(screen.getByTestId('control-deny-btn')).toHaveTextContent('Cancel')
    fireEvent.click(screen.getByTestId('control-allow-btn'))
    await vi.waitFor(() => expect(onRespond).toHaveBeenCalledOnce())
    const decision = onRespond.mock.calls[0]?.[0]
    expect(decision?.kind.case === 'dialog'
      ? decision.kind.value
      : undefined).toMatchObject({ action: DialogAction.SUBMIT, value: 'main' })
  })

  // The plan surface states the extra answers, and the banner hands them to the plan
  // actions whatever the provider.
  it('offers the choices of a plan surface in the overflow menu', () => {
    renderWithPreferences(() => (
      <banner.ControlRequestActions
        request={planRequest()}
        controlSurface={{
          kind: 'plan',
          choices: [
            { id: 'Revise', label: 'Request revisions', effect: 'refuse' },
          ],
        }}
        answerState={createControlAnswerState()}
        onDecide={vi.fn<ControlDecisionSender>().mockResolvedValue('answered')}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))
    fireEvent.click(screen.getByTestId('control-more-actions'))
    expect(screen.getByTestId('plan-choice-0')).toHaveTextContent('Request revisions')
  })
})

/**
 * A caller CAN pass `request` as a REACTIVE prop, and a store removal then
 * turns it null under a mounted banner. These tests own that hazard because
 * they render one half as the ROOT.
 *
 * The harness reads the surface OUTSIDE the `<Show when={props.request}>` of
 * each half, which is what the composer does, so the removal reaches it with
 * no request rather than a disposed memo, and it reads no surface for that
 * request. `AgentEditorPanel` keys its owner on the request and never passes a
 * reactive one.
 *
 * `BannerContentProps` and `BannerActionsProps` are what let these tests pass
 * `null` at all. The shared `ContentProps` / `ActionsProps` that a provider
 * plugin takes keep the request non-null, because the banner renders a plugin
 * only inside a `<Show>` that already proved it.
 */
describe('ControlRequestBanner reactive request removal', () => {
  it('removes the content after its reactive request becomes null', () => {
    const [request, setRequest] = createSignal<ControlRequest | null>(planRequest())
    renderWithPreferences(() => (
      <ControlRequestContent
        request={request()}
        answerState={createControlAnswerState()}
      />
    ))

    expect(screen.getByTestId('control-banner')).toBeInTheDocument()
    expect(() => setRequest(null)).not.toThrow()
    expect(screen.queryByTestId('control-banner')).not.toBeInTheDocument()
  })

  it('removes the actions after their reactive request becomes null', () => {
    const [request, setRequest] = createSignal<ControlRequest | null>(planRequest())
    renderWithPreferences(() => (
      <ControlRequestActions
        request={request()}
        answerState={createControlAnswerState()}
        onDecide={vi.fn<ControlDecisionSender>().mockResolvedValue('answered')}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))

    expect(screen.getByTestId('plan-approve-btn')).toBeInTheDocument()
    expect(() => setRequest(null)).not.toThrow()
    expect(screen.queryByTestId('plan-approve-btn')).not.toBeInTheDocument()
  })

  // The question match takes one prompt kind and not the other. A swap between
  // the two kinds therefore exercises both of its branches. The removal between
  // the two writes also makes the match run once with no request at all.
  it('switches the content between a question and a plan across a removal', () => {
    const [request, setRequest] = createSignal<ControlRequest | null>(questionRequest())
    renderWithPreferences(() => (
      <ControlRequestContent
        request={request()}
        answerState={createControlAnswerState()}
      />
    ))

    expect(screen.getByTestId('control-banner')).toHaveTextContent('Which database?')

    expect(() => {
      setRequest(null)
      setRequest(planRequest())
    }).not.toThrow()

    expect(screen.getByTestId('control-banner')).toHaveTextContent('Plan ready for review')
    expect(screen.queryByText('Which database?')).not.toBeInTheDocument()
  })

  it('switches the actions between a question and a plan across a removal', () => {
    const [request, setRequest] = createSignal<ControlRequest | null>(planRequest())
    renderWithPreferences(() => (
      <ControlRequestActions
        request={request()}
        answerState={createControlAnswerState()}
        onDecide={vi.fn<ControlDecisionSender>().mockResolvedValue('answered')}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))

    expect(screen.getByTestId('plan-approve-btn')).toBeInTheDocument()

    expect(() => {
      setRequest(null)
      setRequest(questionRequest())
    }).not.toThrow()

    expect(screen.queryByTestId('plan-approve-btn')).not.toBeInTheDocument()
    expect(screen.getByTestId('control-submit-btn')).toBeInTheDocument()
  })

  // Its own case, so a metrics regression names the metrics. Folded into the
  // removal test above, it failed under a name that sent the reader to the
  // request lifecycle instead.
  it('uses Oat small metrics for question actions', () => {
    renderWithPreferences(() => (
      <ControlRequestActions
        request={questionRequest()}
        answerState={createControlAnswerState()}
        onDecide={vi.fn<ControlDecisionSender>().mockResolvedValue('answered')}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))

    expect(screen.getByTestId('control-stop-btn')).toHaveClass('outline', compactControl)
    expect(screen.getByTestId('control-use-recommended-btn')).toHaveClass('outline', compactControl)
    expect(screen.getByTestId('control-submit-btn')).toHaveClass(compactControl)
    expect(screen.getByTestId('control-submit-btn')).not.toHaveClass('outline')
  })
})

// A turn blocked on a question is one the reader may want to abandon rather than
// answer. Denying is an answer: it reaches the agent, which carries on with something
// else. The stop lives with the QUESTION, away from the decisions, so it cannot be
// pressed for one.
describe('a request whose payload LeapMux cannot read', () => {
  const faulted = (fault: ControlPayloadFault): ControlRequest => testFaultedControlRequest(fault, {
    agentId: 'agent-1',
    requestId: 'request-1',
  })

  // A request with no fields reads as "Permission required", and that sentence states
  // what the agent asked for. Here nobody knows, so the banner says so instead.
  it.each([
    ['malformed', 'LeapMux cannot read this request. The agent sent bytes that are not JSON.'],
    ['not-an-object', 'LeapMux cannot read this request. The agent sent JSON that is not an object.'],
    ['unrecognized', 'LeapMux cannot read this request. The agent sent a kind of request that LeapMux does not recognize.'],
  ] as const)('states the %s fault rather than a question it cannot read', (fault, notice) => {
    renderWithPreferences(() => (
      <ControlRequestContent
        request={faulted(fault)}
        answerState={createControlAnswerState()}
      />
    ))
    expect(screen.getByRole('alert')).toHaveTextContent(notice)
    expect(screen.queryByText('Permission required')).not.toBeInTheDocument()
  })

  // Allow is the dangerous one: it grants something nobody can read. Deny is no better
  // here, because the Worker refuses every answer to a request it cannot read. The stop
  // releases the agent without an answer, and the worker cancels from its own copy of
  // the bytes. Every provider, because the rule is the banner's own and a new provider
  // must not reach a decision for bytes that nobody can read. Every fault, because an
  // unrecognized request still decodes to an object that a provider plugin could read.
  it.each(ALL_PROVIDERS.flatMap(provider => CONTROL_PAYLOAD_FAULTS.map(fault => [provider, fault] as const)))(
    'offers no decision for provider %s and the %s fault',
    (provider, fault) => {
      renderWithPreferences(() => (
        <ControlRequestActions
          request={faulted(fault)}
          answerState={createControlAnswerState()}
          onDecide={vi.fn()}
          hasEditorContent={false}
          onTriggerSend={vi.fn()}
        />
      ))
      expect(screen.queryByTestId('control-allow-btn')).not.toBeInTheDocument()
      expect(screen.queryByTestId('control-deny-btn')).not.toBeInTheDocument()
      expect(screen.queryAllByRole('button')).toHaveLength(0)
    },
  )

  it('keeps the stop, which is the only way left to release the agent', () => {
    const interrupt = vi.fn()
    renderWithPreferences(() => (
      <ControlRequestContent
        request={faulted('malformed')}
        answerState={createControlAnswerState()}
        onInterrupt={interrupt}
      />
    ))
    fireEvent.click(screen.getByTestId('control-interrupt'))
    expect(interrupt).toHaveBeenCalledOnce()
  })

  it('still copies the bytes that arrived, so the fault can be diagnosed', async () => {
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    renderWithPreferences(() => (
      <ControlRequestContent
        request={faulted('malformed')}
        answerState={createControlAnswerState()}
      />
    ))
    fireEvent.click(screen.getByTestId('control-copy-json'))
    await vi.waitFor(() => expect(copy).toHaveBeenCalledOnce())
    // The wait above guarantees the call; `?.` is the type-level guard alone.
    expect(copy.mock.calls[0]?.[0]).toContain('{not json')
    copy.mockRestore()
  })
})

describe('interrupting a turn that is waiting on an answer', () => {
  it('offers the stop beside the request rather than among its decisions', () => {
    const interrupt = vi.fn()
    renderWithPreferences(() => (
      <ControlRequestContent
        request={questionRequest()}
        answerState={createControlAnswerState()}
        onInterrupt={interrupt}
      />
    ))
    const stop = screen.getByTestId('control-interrupt')
    expect(screen.getByTestId('control-banner-actions')).toContainElement(stop)
    fireEvent.click(stop)
    expect(interrupt).toHaveBeenCalledOnce()
  })

  // A subagent whose provider cannot interrupt one conversation passes none, and the
  // banner then offers no control that would fail.
  it('offers no stop when this agent cannot be interrupted', () => {
    renderWithPreferences(() => (
      <ControlRequestContent
        request={questionRequest()}
        answerState={createControlAnswerState()}
      />
    ))
    expect(screen.queryByTestId('control-interrupt')).not.toBeInTheDocument()
  })
})

describe('the focus on a prompt that the palette opened', () => {
  afterEach(() => {
    endFocusRequest()
    vi.restoreAllMocks()
  })
  const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
  const show = () => renderWithPreferences(() => <ControlRequestContent request={questionRequest()} answerState={createControlAnswerState()} />)

  it('goes to the prompt itself and not to an answer', async () => {
    requestPromptFocus('a1')
    show()
    await frame()
    expect(screen.getByTestId('control-banner')).toHaveFocus()
  })

  // A modal dialog makes the prompt inert, and it gives the focus back to the place of before.
  it('ends behind a dialog, so the prompt takes no focus later', async () => {
    vi.spyOn(HTMLElement.prototype, 'focus').mockImplementation(() => {})
    vi.spyOn(Element.prototype, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList)
    requestPromptFocus('a1')
    show()
    await frame()
    expect(wantsPromptFocus('a1')).toBe(false)
  })

  it('waits while the tab of the prompt is hidden', async () => {
    vi.spyOn(HTMLElement.prototype, 'focus').mockImplementation(() => {})
    vi.spyOn(Element.prototype, 'getClientRects').mockReturnValue([] as unknown as DOMRectList)
    requestPromptFocus('a1')
    show()
    await frame()
    expect(wantsPromptFocus('a1')).toBe(true)
  })
})

it('describes what the disabled submit waits for, and drops the description once answered', () => {
  const request = questionRequest()
  const answerState = createControlAnswerState()
  renderWithPreferences(() => (
    <ControlRequestActions request={request} answerState={answerState} onDecide={vi.fn()} hasEditorContent={false} onTriggerSend={() => {}} />
  ))
  const submit = screen.getByTestId('control-submit-btn')
  expect(submit).toBeDisabled()
  const described = submit.getAttribute('aria-describedby')
  expect(described).toBeTruthy()
  expect(document.getElementById(described!)).toHaveTextContent('Choose an option, or type a custom answer below.')

  answerState.setSelections({
    0: ['Postgres'],
  })
  expect(submit).toBeEnabled()
  expect(submit).not.toHaveAttribute('aria-describedby')
})

// Composer text answers the question, so the button and its reason must agree:
// a submit the reader can press states nothing about being blocked.
it('states no reason while unsaved composer text answers the question', () => {
  const request = questionRequest()
  renderWithPreferences(() => (
    <ControlRequestActions request={request} answerState={createControlAnswerState()} onDecide={vi.fn()} hasEditorContent={true} onTriggerSend={() => {}} />
  ))
  const submit = screen.getByTestId('control-submit-btn')
  expect(submit).toBeEnabled()
  expect(submit).not.toHaveAttribute('aria-describedby')
})

describe('ControlRequestActions', () => {
  /** Render the decision footer of `request` with `state`, as the composer does. */
  function renderActions(request: ControlRequest, state = createControlAnswerState()) {
    renderWithPreferences(() => (
      <ControlRequestActions request={request} answerState={state} onDecide={vi.fn()} hasEditorContent={false} onTriggerSend={vi.fn()} />
    ))
    return state
  }

  const circles = () => screen.getByTestId('control-actions').querySelectorAll('.lucide-loader-circle')

  it.each([
    ['control-allow-btn', 'Allow'],
    ['control-deny-btn', 'Deny'],
  ])('shows a circle in the pressed button %s while its decision waits for the Worker', (testId, label) => {
    const state = renderActions(testControlRequest({ agentId: 'a1', requestId: 'perm-1' }))
    expect(circles()).toHaveLength(0)
    const button = screen.getByTestId(testId)
    fireEvent.click(button)
    state.setResponsePending(true)
    expect(screen.getByTestId('control-actions')).toBeDisabled()
    expect(circles()).toHaveLength(1)
    expect(button).toContainElement(circles()[0] as unknown as HTMLElement)
    expect(button).toHaveAccessibleName('Sending your answer…')
    // Nothing joins the row, and no text gets longer, so no button moves.
    expect(button).toHaveTextContent(new RegExp(`^${label}$`))
    expect(screen.getByTestId('control-actions').children).toHaveLength(1)
    state.setResponsePending(false)
    expect(circles()).toHaveLength(0)
    expect(button).toHaveAccessibleName(label)
  })

  it.each<[string, ControlRequest['prompt'], string]>([
    ['a plan', { kind: 'plan', text: '1. Do it' }, 'plan-approve-btn'],
    ['a dialog', { kind: 'dialog', dialog: { title: 'Continue?', variant: 'confirm' } }, 'control-allow-btn'],
    ['a form', { kind: 'elicitation', elicitation: { mode: 'form', message: 'Continue?', schema: { type: 'object', properties: {} } } }, 'control-allow-btn'],
    ['separate decisions', { kind: 'permission', permission: { options: [...ALLOW_DENY_OPTIONS], independentOptions: true } }, `control-decision-${ALLOW_DENY_OPTIONS[0]!.optionId}`],
  ])('shows the circle in the pressed button of %s also', (_label, prompt, testId) => {
    const state = createControlAnswerState()
    renderWithPreferences(() => (
      <ControlRequestActions request={testControlRequest({ agentId: 'a1', requestId: 'r1', prompt })} answerState={state} onDecide={vi.fn<ControlDecisionSender>(() => new Promise(() => {}))} hasEditorContent={false} onTriggerSend={vi.fn()} />
    ))
    const button = screen.getByTestId(testId)
    const label = button.textContent
    fireEvent.click(button)
    state.setResponsePending(true)
    expect(button).toHaveAccessibleName('Sending your answer…')
    expect(button).toHaveTextContent(new RegExp(`^${label}$`))
    expect(circles()).toHaveLength(1)
  })

  // The Worker reports the request as pending while it still delivers the answer of this window.
  it('keeps its row until the answer arrived, and offers to check the status only after it', () => {
    const [request, setRequest] = createSignal(testControlRequest({ agentId: 'a1', requestId: 'perm-1' }))
    const state = createControlAnswerState()
    renderWithPreferences(() => (
      <ControlRequestActions request={request()} answerState={state} onDecide={vi.fn()} onRecordResponse={vi.fn()} hasEditorContent={false} onTriggerSend={vi.fn()} />
    ))
    const allow = screen.getByTestId('control-allow-btn')
    fireEvent.click(allow)
    state.setResponsePending(true)
    setRequest(current => ({ ...current, responseState: ControlResponseState.PENDING }))
    expect(screen.getByTestId('control-allow-btn')).toBe(allow)
    expect(allow).toHaveAccessibleName('Sending your answer…')
    expect(screen.queryByTestId('control-recover-response')).toBeNull()

    // The Worker did not confirm the answer.
    state.setResponsePending(false)
    expect(screen.queryByTestId('control-allow-btn')).toBeNull()
    const check = screen.getByTestId('control-recover-response')
    expect(check).toHaveTextContent('Check Status')
    // This row stays also while it works, when the request becomes answerable again.
    state.setResponsePending(true)
    setRequest(current => ({ ...current, responseState: ControlResponseState.READY }))
    expect(screen.getByTestId('control-recover-response')).toBe(check)
    state.setResponsePending(false)
    expect(screen.getByTestId('control-allow-btn')).toBeEnabled()
  })

  // Enter in the composer answers also, and the banner says "Sending your answer…" then.
  it('blames no button for an answer that no button sent', () => {
    const state = renderActions(testControlRequest({ agentId: 'a1', requestId: 'perm-1' }))
    fireEvent.click(screen.getByTestId('control-allow-btn'))
    state.setResponsePending(true)
    state.setResponsePending(false)
    state.setResponsePending(true)
    expect(circles()).toHaveLength(0)
    expect(screen.getByTestId('control-actions')).toBeDisabled()
  })

  it('shows no circle while the saved answers load', () => {
    const state = createControlAnswerState()
    state.setReady(false)
    renderActions(testControlRequest({ agentId: 'a1', requestId: 'perm-1' }), state)
    expect(screen.getByTestId('control-actions')).toBeDisabled()
    expect(circles()).toHaveLength(0)
  })

  it('shows the circle of a question in Submit', () => {
    const state = renderActions(askRequest(questionsFor()))
    state.setResponsePending(true)
    expect(circles()).toHaveLength(1)
    expect(screen.getByTestId('control-submit-btn')).toContainElement(circles()[0] as unknown as HTMLElement)
    expect(screen.getByTestId('control-submit-btn')).toHaveAccessibleName('Submitting…')
  })

  it.each([
    [false, 'control-stop-btn', 'Stop', 'Stopping…'],
    [true, 'control-skip-btn', 'Skip', 'Skipping…'],
  ])('shows the circle of a refused question in its own button (non-blocking: %s)', async (nonBlocking, testId, label, busyLabel) => {
    const state = createControlAnswerState()
    renderWithPreferences(() => (
      <ControlRequestActions
        request={askRequest(questionsFor(), { nonBlocking })}
        answerState={state}
        onDecide={vi.fn<ControlDecisionSender>(() => new Promise(() => {}))}
        hasEditorContent={false}
        onTriggerSend={vi.fn()}
      />
    ))
    const button = screen.getByTestId(testId)
    fireEvent.click(button)
    state.setResponsePending(true)
    await vi.waitFor(() => expect(button).toHaveAccessibleName(busyLabel))
    expect(button).toHaveTextContent(new RegExp(`^${label}$`))
    expect(circles()).toHaveLength(1)
  })
})

describe('0 ms submitting, foreign PENDING, and lazy truncated-payload copy', () => {
  it('renders the sending notice at 0 ms and a disabled action bar on the originating client', async () => {
    let finish!: (completed: boolean) => void
    const inFlight = new Promise<boolean>((resolve) => {
      finish = resolve
    })
    const request = testControlRequest({
      agentId: 'a1',
      requestId: 'perm-1',
      claimToken: 'tok-1',
      responseState: ControlResponseState.READY,
    })
    const [requests, setRequests] = createSignal<ControlRequest[]>([request])
    const state = createControlAnswerState()
    const onControlAnswer = vi.fn().mockReturnValue(inFlight)

    renderWithPreferences(() => {
      const handling = useControlResponseHandling({
        agentId: 'a1',
        agent: { agentProvider: AgentProvider.CLAUDE_CODE },
        get controlRequests() { return requests() },
        onControlAnswer,
        onSendMessage: vi.fn(),
      }, state, () => undefined, vi.fn())
      return (
        <>
          <ControlRequestContent
            request={handling.activeControlRequest()}
            answerState={state}
            ownClientId="tab-origin"
          />
          <ControlRequestActions
            request={handling.activeControlRequest()}
            answerState={state}
            ownClientId="tab-origin"
            onDecide={handling.decideFor(request)}
            onRecordResponse={() => handling.recordResponse(request)}
            hasEditorContent={false}
            onTriggerSend={vi.fn()}
          />
        </>
      )
    })

    await vi.waitFor(() => expect(state.ready()).toBe(true))
    expect(screen.queryByTestId('control-submitting-notice')).toBeNull()

    // Click Allow -> 0 ms synchronous transition before RPC settles.
    fireEvent.click(screen.getByTestId('control-allow-btn'))
    const notice = screen.getByTestId('control-submitting-notice')
    expect(notice).toHaveAttribute('role', 'status')
    expect(notice).toHaveTextContent('Sending your answer…')
    expect(screen.queryByRole('alert')).toBeNull()

    const fieldset = screen.getByTestId('control-actions')
    expect(fieldset).toBeDisabled()
    expect(fieldset).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByTestId('control-allow-btn')).toHaveAccessibleName('Sending your answer…')

    finish(true)
    setRequests([])
    await vi.waitFor(() => expect(screen.queryByTestId('control-banner')).toBeNull())
  })

  it('renders foreign PENDING peer-answering notice and Waiting for the other window or device… beside Check status without an error alert', async () => {
    const request = testControlRequest({
      agentId: 'a1',
      requestId: 'perm-foreign',
      claimToken: 'tok-foreign',
      responseState: ControlResponseState.PENDING,
      originClientId: 'tab-other',
    })
    const state = createControlAnswerState()
    const record = vi.fn().mockResolvedValue(undefined)

    renderWithPreferences(() => (
      <>
        <ControlRequestContent
          request={request}
          answerState={state}
          ownClientId="tab-local"
        />
        <ControlRequestActions
          request={request}
          answerState={state}
          ownClientId="tab-local"
          onDecide={vi.fn()}
          onRecordResponse={record}
          hasEditorContent={false}
          onTriggerSend={vi.fn()}
        />
      </>
    ))

    const notice = screen.getByTestId('control-peer-answering-notice')
    expect(notice).toHaveAttribute('role', 'status')
    expect(notice).toHaveTextContent('Another window or device is answering this request…')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByTestId('control-submitting-notice')).toBeNull()

    expect(screen.getByTestId('control-peer-waiting')).toHaveTextContent('Waiting for the other window or device…')
    const checkStatus = screen.getByTestId('control-recover-response')
    expect(checkStatus).toHaveTextContent('Check Status')
    expect(checkStatus).toBeEnabled()
    expect(screen.queryByTestId('control-allow-btn')).toBeNull()

    fireEvent.click(checkStatus)
    await vi.waitFor(() => expect(record).toHaveBeenCalledOnce())
  })

  it.each([
    { label: 'empty originClientId', originClientId: '' },
    { label: 'absent originClientId', originClientId: undefined },
    { label: 'own originClientId when not locally submitting', originClientId: 'tab-local' },
  ])('renders ambiguous PENDING status for $label', ({ originClientId }) => {
    const request = testControlRequest({
      agentId: 'a1',
      requestId: 'perm-ambiguous',
      claimToken: 'tok-ambiguous',
      responseState: ControlResponseState.PENDING,
      ...(originClientId !== undefined
        ? { originClientId }
        : {}),
    })
    const state = createControlAnswerState()

    renderWithPreferences(() => (
      <>
        <ControlRequestContent request={request} answerState={state} ownClientId="tab-local" />
        <ControlRequestActions
          request={request}
          answerState={state}
          ownClientId="tab-local"
          onDecide={vi.fn()}
          onRecordResponse={vi.fn()}
          hasEditorContent={false}
          onTriggerSend={vi.fn()}
        />
      </>
    ))

    expect(screen.getByRole('status')).toHaveTextContent('LeapMux saved your answer, but the agent has not confirmed it yet.')
    expect(screen.queryByTestId('control-peer-answering-notice')).toBeNull()
    expect(screen.queryByTestId('control-peer-waiting')).toBeNull()
    expect(screen.getByTestId('control-recover-response')).toHaveTextContent('Check Status')
  })

  it('fetches full raw payload bytes lazily via ListControlRequests on copy-JSON when payloadTruncated is true', async () => {
    const fullJson = '{"id":9007199254740993,"large":"full-payload-body"}'
    const listSpy = vi.spyOn(workerAgent, 'listControlRequests').mockResolvedValueOnce(
      create(ListControlRequestsResponseSchema, {
        requests: [
          create(AgentControlRequestSchema, {
            requestId: 'big-req',
            claimToken: 'tok-other',
            payload: new TextEncoder().encode('{"wrong":"token"}'),
          }),
          create(AgentControlRequestSchema, {
            requestId: 'big-req',
            claimToken: 'tok-match',
            payload: new TextEncoder().encode(fullJson),
          }),
        ],
      }),
    )
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    try {
      const request = testControlRequest({
        agentId: 'agent-big',
        requestId: 'big-req',
        claimToken: 'tok-match',
        payload: {},
        payloadTruncated: true,
      })
      renderWithPreferences(() => (
        <ControlRequestContent
          request={request}
          workerId="worker-1"
          answerState={createControlAnswerState()}
        />
      ))

      fireEvent.click(screen.getByTestId('control-copy-json'))
      await vi.waitFor(() => expect(copySpy).toHaveBeenCalledOnce())
      expect(listSpy).toHaveBeenCalledExactlyOnceWith('worker-1', { agentId: 'agent-big' })
      expect(copySpy.mock.calls[0]?.[0]).toContain('9007199254740993')
      expect(copySpy.mock.calls[0]?.[0]).toContain('full-payload-body')
    }
    finally {
      listSpy.mockRestore()
      copySpy.mockRestore()
    }
  })

  it('falls back to inline payload when lazy ListControlRequests fails for a truncated payload', async () => {
    const listSpy = vi.spyOn(workerAgent, 'listControlRequests').mockRejectedValueOnce(new Error('offline'))
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    try {
      const request = testControlRequest({
        agentId: 'agent-big',
        requestId: 'big-req',
        claimToken: 'tok-match',
        payload: { fallback: 'inline-copy' },
        payloadTruncated: true,
      })
      renderWithPreferences(() => (
        <ControlRequestContent
          request={request}
          workerId="worker-1"
          answerState={createControlAnswerState()}
        />
      ))

      fireEvent.click(screen.getByTestId('control-copy-json'))
      await vi.waitFor(() => expect(copySpy).toHaveBeenCalledOnce())
      expect(listSpy).toHaveBeenCalledOnce()
      expect(copySpy.mock.calls[0]?.[0]).toContain('inline-copy')
    }
    finally {
      listSpy.mockRestore()
      copySpy.mockRestore()
    }
  })

  it('notifies embedded plan ToC via TocLayoutShiftProvider when a banner error alert shifts the plan downward', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const [responseError, setResponseError] = createSignal('')
    const answerState = createControlAnswerState()
    answerState.responseError = responseError
    const request = testControlRequest({
      agentId: 'a-plan',
      requestId: 'plan-shift-1',
      prompt: {
        kind: 'plan',
        text: '# Overview\n\nIntro\n\n## Details\n\nBody\n\n## Checks\n\nDone',
      },
    })
    try {
      const view = renderWithPreferences(() => (
        <ControlRequestContent
          request={request}
          workerId="worker-1"
          answerState={answerState}
        />
      ))
      await vi.waitFor(() => {
        expect(view.container.querySelector('[data-markdown-document]')).not.toBeNull()
      })
      await settleWorkerReplies()

      const bannerEl = view.getByTestId('control-banner')
      bannerEl.style.overflowY = 'auto'
      stubElementBox(bannerEl, { width: 700, height: 320, top: 0, scrollHeight: 1200 })

      const hostEl = view.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
        overflowY: el === bannerEl ? 'auto' : 'visible',
        fontSize: '16px',
      }) as CSSStyleDeclaration)
      await stubElementBoxAndResize(hostEl, { width: 660, height: 900, top: -200 })

      const toc = view.getByTestId('markdown-toc')
      expect(toc.style.transform).toBe('translate3d(0, 208px, 0)')

      // Mounting the alert paragraph shifts hostEl downward by 32px without firing a scroll event.
      stubElementBox(hostEl, { width: 660, height: 900, top: -168 })
      setResponseError('Submission failed')

      expect(view.getByRole('alert')).toHaveTextContent('Submission failed')
      expect(toc.style.transform).toBe('translate3d(0, 176px, 0)')
      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })
})
