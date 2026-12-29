import type { Mock } from 'vitest'
import type { FileAttachment } from '../attachments'
import type { ControlQuestion } from '../model/question'
import type { ControlAnswerState, ControlDecisionSender } from './types'
import type { ControlRequest } from '~/stores/control.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { _resetLocalMarkdownImageCacheForTest } from '~/lib/localMarkdownImages'
import { testAttachment } from '~/test-support/attachments'
import { decisionValue } from '~/test-support/controlDecisions'
import { ControlRequestActions } from '~/test-support/controlRequestBanner'
import { testControlRequest } from '~/test-support/controlRequests'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { pngBase64 } from '~/test-support/pngFixture'
import { AskUserQuestionActions, AskUserQuestionContent, submitBlockedReason, trySubmitAskUserQuestion } from './AskUserQuestionControl'
import { createControlAnswerState } from './types'

/** A question request with these questions, as the Worker sends it. */
function questionRequest(requestId: string, questions: ControlQuestion[], fields: Partial<ControlRequest> = {}): ControlRequest {
  return testControlRequest({
    requestId,
    agentId: 'a1',
    prompt: { kind: 'question', questions },
    ...fields,
  })
}

describe('AskUserQuestionContent', () => {
  it('shows form context separately from the question label', async () => {
    const questions = [
      {
        context: 'Policy applies everywhere.',
        question: 'Choose target',
        options: [
          { label: 'Alpha' },
        ],
      },
    ]
    render(() => (
      <AskUserQuestionContent
        request={questionRequest('context-question', questions)}
        answerState={createControlAnswerState()}
        questions={questions}
      />
    ))
    await waitFor(() => expect(screen.getByTestId('control-question-context')).toHaveTextContent('Policy applies everywhere.'))
    expect(screen.getByText('Choose target')).toHaveTextContent('Choose target')
    expect(screen.queryByTestId('control-question-message')).toBeNull()
  })

  // The context of a question is Markdown, as the Worker writes the context of an Oh My Pi form: escaped text with
  // hard line breaks, a code block, a list, a table, and a Mermaid diagram, which the chat's own renderer draws.
  it('shows the context of a question as Markdown', async () => {
    const context = 'Sessions \\*live\\* in memory \\& are lost.\\\n\\- not a list'
      + '\n\n```\nraw\n  code\n```'
      + '\n\n- One\n- Two\\_b'
      + '\n\n| Store | Cost |\n| --- | --- |\n| SQLite | 0 \\| free |'
      + '\n\n```mermaid\nflowchart LR\n  Gateway --> Billing\n```'
    const questions = [
      {
        context,
        question: 'Choose the store',
        options: [
          { label: 'SQLite' },
        ],
      },
    ]
    render(() => (
      <AskUserQuestionContent
        request={questionRequest('markdown-context', questions)}
        answerState={createControlAnswerState()}
        questions={questions}
      />
    ))
    await settleWorkerReplies()
    const shown = screen.getByTestId('control-question-context')
    await waitFor(() => expect(shown.querySelector('[data-mermaid-card]')).not.toBeNull())
    const paragraph = shown.querySelector('p')!
    expect(paragraph.textContent).toBe('Sessions *live* in memory & are lost.\n- not a list')
    expect(paragraph.querySelector('br')).not.toBeNull()
    expect(paragraph.querySelector('em')).toBeNull()
    expect(shown.querySelector('pre')).toHaveTextContent('raw code')
    expect(shown.querySelector('pre')!.textContent).toContain('raw\n  code')
    expect([
      ...shown.querySelectorAll('li'),
    ].map(item => item.textContent)).toEqual(['One', 'Two_b'])
    expect([
      ...shown.querySelectorAll('th'),
    ].map(cell => cell.textContent)).toEqual(['Store', 'Cost'])
    expect([
      ...shown.querySelectorAll('td'),
    ].map(cell => cell.textContent)).toEqual(['SQLite', '0 | free'])
  })

  // The Worker writes the styles of an Oh My Pi form as Markdown: bold, italic and code spans, nested, with white space
  // outside the markers, a longer fence around a backtick, and escaped text inside a style. The renderer reads each.
  it('shows the styles that the Worker writes in a context', async () => {
    const context = [
      'Use **bold**, *italic* and `code`. A **spaced** word.',
      '*a**b***',
      '***x**y*',
      'Run ``a`b`` and `` `x` ``',
      '**a\\_b \\*c\\***',
      '| A |\n| --- |\n| `a\\|b` *c* |',
    ].join('\n\n')
    const questions = [
      {
        context,
        question: 'Choose',
        options: [
          { label: 'A' },
        ],
      },
    ]
    render(() => (
      <AskUserQuestionContent
        request={questionRequest('styled-context', questions)}
        answerState={createControlAnswerState()}
        questions={questions}
      />
    ))
    const shown = screen.getByTestId('control-question-context')
    await waitFor(() => expect(shown.querySelector('table')).not.toBeNull())
    const paragraphs = [
      ...shown.querySelectorAll('p'),
    ]
    expect(paragraphs.map(paragraph => paragraph.innerHTML)).toEqual([
      'Use <strong>bold</strong>, <em>italic</em> and <code>code</code>. A <strong>spaced</strong> word.',
      '<em>a<strong>b</strong></em>',
      '<em><strong>x</strong>y</em>',
      'Run <code>a`b</code> and <code>`x`</code>',
      '<strong>a_b *c*</strong>',
    ])
    expect(shown.querySelector('td')!.innerHTML).toBe('<code>a|b</code> <em>c</em>')
    expect(shown.textContent).not.toContain('\\')
  })

  // The message that the request states for all of its questions shows above every page of them.
  it('shows the message of the request above its questions', async () => {
    const questions = [
      {
        question: 'Choose target',
        options: [
          { label: 'Alpha' },
        ],
      },
      {
        question: 'Choose size',
        options: [
          { label: 'Small' },
        ],
      },
    ]
    const state = createControlAnswerState()
    render(() => (
      <AskUserQuestionContent
        request={questionRequest('message-question', questions)}
        answerState={state}
        questions={questions}
        message="Set up the **service**."
      />
    ))
    await waitFor(() => expect(screen.getByTestId('control-question-message')).toHaveTextContent('Set up the service.'))
    state.setCurrentPage(1)
    await waitFor(() => expect(screen.getByText('Choose size')).toBeInTheDocument())
    expect(screen.getByTestId('control-question-message')).toHaveTextContent('Set up the service.')
  })
})

describe('trySubmitAskUserQuestion', () => {
  it('keeps selected-only answers intact when an indirect caller supplies custom text', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['first'],
      },
    })
    const send = vi.fn()
    const questions = [
      {
        question: 'Choose',
        options: [
          { value: 'first', label: 'First' },
        ],
        allowCustomText: false,
      },
    ]
    expect(trySubmitAskUserQuestion(state, questions, 'Do not discard this.', send)).toBe(false)
    expect(send).not.toHaveBeenCalled()
    expect(state.selections()[0]).toEqual(['first'])
    expect(trySubmitAskUserQuestion(state, questions, '', send)).toBe(true)
    expect(send).toHaveBeenCalledOnce()
  })
  it('saves the current page draft and navigates to the next unanswered page', () => {
    const state = createControlAnswerState({
      currentPage: 0,
    })
    const editorContentRef = {
      set: vi.fn(),
      get: vi.fn(),
    }
    const submitted = trySubmitAskUserQuestion(
      state,
      [
        {
          header: 'Task',
          question: 'Pick a task',
          options: [
            { label: 'Build' },
          ],
        },
        {
          header: 'Env',
          question: 'Pick an env',
          options: [
            { label: 'Dev' },
          ],
        },
      ],
      'typed first answer',
      vi.fn(),
      editorContentRef,
    )

    expect(submitted).toBe(false)
    expect(state.customTexts()[0]).toBe('typed first answer')
    expect(state.currentPage()).toBe(1)
    expect(editorContentRef.set).toHaveBeenCalledWith('')
  })

  it('clears a single-select option when submitting custom text', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Build'],
      },
    })
    const onSubmit = vi.fn()
    const submitted = trySubmitAskUserQuestion(
      state,
      [
        {
          header: 'Task',
          question: 'Pick a task',
          options: [
            { label: 'Build' },
          ],
        },
      ],
      'custom answer',
      onSubmit,
    )

    expect(submitted).toBe(true)
    expect(onSubmit).toHaveBeenCalledOnce()
    expect(state.customTexts()[0]).toBe('custom answer')
    expect(state.selections()[0]).toEqual([])
  })

  it('preserves selected options beside custom text on multi-select questions', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Build'],
      },
    })
    const onSubmit = vi.fn()
    const submitted = trySubmitAskUserQuestion(
      state,
      [
        {
          header: 'Task',
          question: 'Pick tasks',
          multiSelect: true,
          options: [
            { label: 'Build' },
          ],
        },
      ],
      'extra task',
      onSubmit,
    )

    expect(submitted).toBe(true)
    expect(onSubmit).toHaveBeenCalledOnce()
    expect(state.customTexts()[0]).toBe('extra task')
    expect(state.selections()[0]).toEqual(['Build'])
  })
})

describe('questions that accept selected options only', () => {
  const NO_MARK = 'This question has no recommended option. Choose one yourself.'
  const TOO_MANY = 'This question has more recommended options than it accepts. Choose yourself.'

  /** A question without typed text. The value of each option is `id-` and its place. */
  function optionQuestion(labels: string[], fields: Partial<ControlQuestion> = {}): ControlQuestion {
    return {
      question: 'Choose',
      allowCustomText: false,
      options: labels.map((label, index) => ({ value: `id-${index}`, label })),
      ...fields,
    }
  }

  function renderQuestions(questions: ControlQuestion[], state = createControlAnswerState({ customTexts: { 0: 'A stale custom answer' } })) {
    const send = vi.fn().mockResolvedValue(undefined)
    render(() => (
      <AskUserQuestionActions
        request={questionRequest('select-only', questions)}
        questions={questions}
        answerState={state}
        hasEditorContent={true}
        onTriggerSend={() => {}}
        onDecide={vi.fn()}
        onSubmitAnswers={send}
        onReject={vi.fn()}
        editorContentRef={() => ({
          get: () => 'Unsaved custom text',
          set: vi.fn(),
        })}
      />
    ))
    return { state, send }
  }

  const button = () => screen.getByTestId('control-use-recommended-btn')
  /** What the tooltip of the button says, which describes it for a screen reader. */
  const description = () => document.getElementById(button().getAttribute('aria-describedby')!)?.textContent

  it('ignores saved and unsaved custom text and selects the marked option', async () => {
    const { state, send } = renderQuestions([optionQuestion(['MySQL', 'Postgres (Recommended)', 'SQLite'])])
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    fireEvent.click(button())
    await vi.waitFor(() => expect(send).toHaveBeenCalledOnce())
    expect(state.selections()[0]).toEqual(['id-1'])
    expect(state.customTexts()[0]).toBe('')
  })

  it.each([
    'Postgres (recommended)',
    'Postgres (RECOMMENDED) ',
    '(Recommended) Postgres',
    '[Recommended] Postgres',
    'Postgres（Recommended）',
    'Postgres ( recommended )',
  ])('takes "%s" as marked', (label) => {
    renderQuestions([optionQuestion(['MySQL', label])])
    expect(button()).toBeEnabled()
  })

  it.each([
    'Postgres',
    'Recommended Postgres',
    'Postgres, recommended',
    'Postgres (not recommended)',
    'Postgres (Recommended) for writes',
  ])('takes "%s" as not marked, and says so', (label) => {
    const { send } = renderQuestions([optionQuestion(['MySQL', label])])
    expect(button()).toBeDisabled()
    expect(description()).toBe(NO_MARK)
    fireEvent.click(button())
    expect(send).not.toHaveBeenCalled()
  })

  // A description often compares the options, so the word there says nothing about this one.
  it('does not count a marked description', () => {
    renderQuestions([{ ...optionQuestion([]), options: [{ label: 'MySQL' }, { label: 'Postgres', description: 'Fast (Recommended)' }] }])
    expect(button()).toBeDisabled()
    expect(description()).toBe(NO_MARK)
  })

  it('is off without any option', () => {
    renderQuestions([optionQuestion([])])
    expect(button()).toBeDisabled()
    expect(description()).toBe(NO_MARK)
  })

  it('takes every marked option of a multiple choice', async () => {
    const { state, send } = renderQuestions([optionQuestion(['A (Recommended)', 'B', 'C (Recommended)'], { multiSelect: true, minimumSelections: 2, maximumSelections: 2 })])
    fireEvent.click(button())
    await vi.waitFor(() => expect(send).toHaveBeenCalledOnce())
    expect(state.selections()[0]).toEqual(['id-0', 'id-2'])
  })

  it.each<[string, Partial<ControlQuestion>, string]>([
    ['one option may be chosen', {}, TOO_MANY],
    ['fewer options may be chosen', { multiSelect: true, maximumSelections: 1 }, TOO_MANY],
    ['more options must be chosen', { multiSelect: true, minimumSelections: 3 }, 'This question needs more options than the recommended ones. Choose yourself.'],
  ])('is off when two options are marked and %s', (_label, fields, reason) => {
    renderQuestions([optionQuestion(['A (Recommended)', 'B', 'C (Recommended)'], fields)])
    expect(button()).toBeDisabled()
    expect(description()).toBe(reason)
  })

  it('is off for one open question without a mark among several, and says which one', () => {
    const questions = [optionQuestion(['A (Recommended)', 'B']), optionQuestion(['C', 'D'])]
    const { state } = renderQuestions(questions)
    expect(button()).toBeDisabled()
    expect(description()).toBe('Question 2 has no recommended option. Choose one yourself.')
    // The user answers that question, so only the marked one is open.
    state.setSelections({ 1: ['id-0'] })
    expect(button()).toBeEnabled()
  })

  it('replaces a selection that is not complete with the marked options', async () => {
    const state = createControlAnswerState({ selections: { 0: ['id-1'] } })
    const { send } = renderQuestions([optionQuestion(['A (Recommended)', 'B', 'C (Recommended)'], { multiSelect: true, minimumSelections: 2 })], state)
    fireEvent.click(button())
    await vi.waitFor(() => expect(send).toHaveBeenCalledOnce())
    expect(state.selections()[0]).toEqual(['id-0', 'id-2'])
  })

  // The agent reads the sentence and decides, so it needs no mark.
  it('needs no mark for a question that also takes text', async () => {
    const questions: ControlQuestion[] = [{ question: 'Choose', options: [{ label: 'A' }, { label: 'B' }] }, optionQuestion(['C', 'D (Recommended)'])]
    const { state, send } = renderQuestions(questions, createControlAnswerState({ currentPage: 1 }))
    fireEvent.click(button())
    await vi.waitFor(() => expect(send).toHaveBeenCalledOnce())
    expect(state.customTexts()[0]).toBe('Go with the recommended option.')
    expect(state.selections()[1]).toEqual(['id-1'])
  })
})

describe('submitBlockedReason', () => {
  const options = [
    { label: 'Build' },
  ]
  const answered = () => true
  const unanswered = () => false

  it('states nothing when every question is answered', () => {
    expect(submitBlockedReason([
      { question: 'Pick a task', options },
    ], answered)).toBe('')
  })

  // The census that measured this control read a disabled submit beside preset
  // options as "these options are the only answer", and reported the typed
  // answer as unreachable. Both routes are named here for that reason.
  it('names both routes when the waiting question offers options', () => {
    expect(submitBlockedReason([
      { question: 'Pick a task', options },
    ], unanswered))
      .toBe('Choose an option, or type a custom answer below.')
  })

  it('names only the typed route when the waiting question offers no option', () => {
    expect(submitBlockedReason([
      { question: 'Name it', options: [] },
    ], unanswered))
      .toBe('Type a custom answer below.')
  })

  it('adds the every-question sentence when the control carries more than one', () => {
    expect(submitBlockedReason([
      { question: 'Pick a task', options },
      { question: 'Pick an env', options },
    ], unanswered)).toBe('Every question needs an answer. Choose an option, or type a custom answer below.')
  })

  // The reason describes the question the submit WAITS for, which is the first
  // unanswered one -- not whichever page the reader happens to be reading.
  it('describes the first unanswered question, not the current page', () => {
    expect(submitBlockedReason([
      { question: 'Name it', options: [] },
      { question: 'Pick an env', options },
    ], index => index === 1)).toBe('Every question needs an answer. Type a custom answer below.')
  })

  it('states the empty case for a request that carries no question', () => {
    expect(submitBlockedReason([], unanswered)).toBe('This request carries no question to answer.')
  })

  it('states the explicit selection count for the unanswered question', () => {
    const questions = [
      {
        question: 'Choose the tools',
        options: [
          { label: 'One' },
          { label: 'Two' },
          { label: 'Three' },
        ],
        multiSelect: true,
        minimumSelections: 2,
        maximumSelections: 3,
      },
    ]
    expect(submitBlockedReason(questions, unanswered)).toBe('Select 2 to 3 options, or type a custom answer below.')
  })

  it('states the one-sided count a native question that states one end', () => {
    const options = [
      { label: 'One' },
      { label: 'Two' },
      { label: 'Three' },
    ]
    expect(submitBlockedReason([
      {
        question: 'Choose the tools',
        options,
        multiSelect: true,
        minimumSelections: 2,
      },
    ], unanswered))
      .toBe('Select at least 2 options, or type a custom answer below.')
    expect(submitBlockedReason([
      {
        question: 'Choose the tools',
        options,
        multiSelect: true,
        maximumSelections: 2,
      },
    ], unanswered))
      .toBe('Select up to 2 options, or type a custom answer below.')
  })
})

describe('AskUserQuestionActions', () => {
  const RECOMMENDED_ANSWER = 'Go with the recommended option.'

  const colorAndSize = (): ControlRequest => questionRequest('ask-recommended', [
    {
      question: 'Pick a color',
      header: 'Color',
      options: [
        { label: 'Red' },
        { label: 'Blue' },
      ],
    },
    {
      question: 'Pick a size',
      header: 'Size',
      options: [
        { label: 'Small' },
        { label: 'Large' },
      ],
    },
  ])

  /** Render the question actions with an editor that holds `editorText` on the current page. */
  function renderActions(state: ControlAnswerState, editorText: string): Mock<ControlDecisionSender> {
    const respond = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')
    const editor = {
      get: () => editorText,
      set: vi.fn(),
    }
    render(() => (
      <ControlRequestActions
        request={colorAndSize()}
        answerState={state}
        onDecide={respond}
        hasEditorContent={editorText !== ''}
        onTriggerSend={() => {}}
        editorContentRef={() => editor}
      />
    ))
    return respond
  }

  /** The answer to each question that the one decision `respond` received states. */
  function sentAnswers(respond: Mock<ControlDecisionSender>): Array<{ selected: string[], customText: string }> {
    const { answers, cancelled } = decisionValue(respond.mock.calls[0]?.[0], 'question')
    expect(cancelled).toBe(false)
    return answers.map(({ selected, customText }) => ({ selected, customText }))
  }

  // An option click on the first page advances to the second, so Use Recommended runs
  // with the unanswered page CURRENT and an empty editor. The submit saves the
  // editor into the current page, and that save must not erase the answer that
  // Use Recommended filled in.
  it('fills the current unanswered page when the editor is empty', async () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Red'],
      },
      currentPage: 1,
    })
    const respond = renderActions(state, '')

    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))

    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(sentAnswers(respond)).toEqual([
      {
        selected: ['Red'],
        customText: '',
      },
      { selected: [], customText: RECOMMENDED_ANSWER },
    ])
  })

  // The first page stays unanswered, so Use Recommended stays enabled. Unsaved editor text
  // answers the current page, and Use Recommended must keep it.
  it('keeps the unsaved editor text of the current page instead of the recommended option', async () => {
    const state = createControlAnswerState({ currentPage: 1 })
    const respond = renderActions(state, 'Medium, please')

    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))

    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(sentAnswers(respond)).toEqual([
      { selected: [], customText: RECOMMENDED_ANSWER },
      { selected: [], customText: 'Medium, please' },
    ])
  })

  it('stays disabled when unsaved editor text answers the only open page', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Red'],
      },
      currentPage: 1,
    })
    renderActions(state, 'Medium, please')

    expect(screen.getByTestId('control-use-recommended-btn')).toBeDisabled()
  })

  it('fills an unanswered page that is not current', async () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Red'],
      },
      currentPage: 0,
    })
    const respond = renderActions(state, '')

    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))

    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(sentAnswers(respond)).toEqual([
      {
        selected: ['Red'],
        customText: '',
      },
      { selected: [], customText: RECOMMENDED_ANSWER },
    ])
  })

  it('fills every page when no page has an answer', async () => {
    const state = createControlAnswerState({ currentPage: 0 })
    const respond = renderActions(state, '')

    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))

    await vi.waitFor(() => expect(respond).toHaveBeenCalledOnce())
    expect(sentAnswers(respond)).toEqual([
      { selected: [], customText: RECOMMENDED_ANSWER },
      { selected: [], customText: RECOMMENDED_ANSWER },
    ])
  })

  /** Render the question actions for one request and return the reject spy. */
  function renderStopActions(request: ControlRequest): Mock {
    const onReject = vi.fn().mockResolvedValue(undefined)
    render(() => (
      <AskUserQuestionActions
        request={request}
        answerState={createControlAnswerState()}
        questions={[
          {
            question: 'Choose',
            options: [
              { label: 'First' },
            ],
          },
        ]}
        onDecide={vi.fn()}
        hasEditorContent={false}
        onTriggerSend={vi.fn()}
        onSubmitAnswers={vi.fn().mockResolvedValue(undefined)}
        onReject={onReject}
      />
    ))
    return onReject
  }

  // A non-blocking question never stops the agent, so its secondary action is
  // a skip: a decision to answer none of it, sent with no reason. Codex keeps
  // no pending question state, and the empty reason sends nothing on.
  it('reads Skip for a non-blocking question and rejects with no reason', async () => {
    const onReject = renderStopActions(testControlRequest({
      requestId: 'q1',
      agentId: 'a1',
      nonBlocking: true,
    }))

    const skip = screen.getByTestId('control-skip-btn')
    expect(skip).toHaveTextContent('Skip')
    expect(screen.queryByTestId('control-stop-btn')).not.toBeInTheDocument()

    await fireEvent.click(skip)
    expect(onReject).toHaveBeenCalledOnce()
    expect(onReject).toHaveBeenCalledWith('')
  })

  it('reads Stop for a blocking request and rejects with the stop reason', async () => {
    const onReject = renderStopActions(testControlRequest({ requestId: 'b1', agentId: 'a1' }))

    const stop = screen.getByTestId('control-stop-btn')
    expect(stop).toHaveTextContent('Stop')
    expect(screen.queryByTestId('control-skip-btn')).not.toBeInTheDocument()

    await fireEvent.click(stop)
    expect(onReject).toHaveBeenCalledOnce()
    expect(onReject).toHaveBeenCalledWith('User stopped')
  })
})

describe('trySubmitAskUserQuestion selection limits', () => {
  const question = (minimumSelections?: number, maximumSelections?: number) => ({
    question: 'Choose the tools',
    options: [
      { label: 'One' },
      { label: 'Two' },
      { label: 'Three' },
    ],
    multiSelect: true,
    ...(minimumSelections === undefined
      ? {}
      : { minimumSelections }),
    ...(maximumSelections === undefined
      ? {}
      : { maximumSelections }),
  })

  it('refuses an empty question list through the production submit helper', () => {
    const state = createControlAnswerState()
    const submit = vi.fn()
    expect(trySubmitAskUserQuestion(state, [], 'Native answer', submit)).toBe(false)
    expect(submit).not.toHaveBeenCalled()
  })

  it.each([
    {
      label: 'below the minimum',
      selected: ['One'],
      minimum: 2,
      maximum: 3,
      allowed: false,
    },
    {
      label: 'at the minimum',
      selected: ['One', 'Two'],
      minimum: 2,
      maximum: 3,
      allowed: true,
    },
    {
      label: 'at the maximum',
      selected: ['One', 'Two', 'Three'],
      minimum: 2,
      maximum: 3,
      allowed: true,
    },
    {
      label: 'above the maximum',
      selected: ['One', 'Two', 'Three'],
      minimum: 1,
      maximum: 2,
      allowed: false,
    },
    {
      label: 'explicit zero minimum',
      selected: ['One'],
      minimum: 0,
      maximum: 1,
      allowed: true,
    },
    {
      label: 'explicit zero maximum',
      selected: ['One'],
      minimum: 0,
      maximum: 0,
      allowed: false,
    },
    {
      label: 'absent limits',
      selected: ['One'],
      minimum: undefined,
      maximum: undefined,
      allowed: true,
    },
  ])('checks $label before the production submit helper sends an answer', ({ selected, minimum, maximum, allowed }) => {
    const state = createControlAnswerState({
      selections: { 0: selected },
    })
    const submit = vi.fn()
    expect(trySubmitAskUserQuestion(state, [
      question(minimum, maximum),
    ], '', submit)).toBe(allowed)
    expect(submit).toHaveBeenCalledTimes(allowed ? 1 : 0)
    expect(state.selections()[0]).toEqual(selected)
  })

  it.each([
    {
      label: 'typed answer',
      text: '  Native answer 界\n',
      allowEmpty: false,
      allowed: true,
    },
    {
      label: 'empty answer',
      text: '',
      allowEmpty: false,
      allowed: false,
    },
    {
      label: 'whitespace answer',
      text: ' \t\n',
      allowEmpty: false,
      allowed: false,
    },
    {
      label: 'explicit empty allowance',
      text: '',
      allowEmpty: true,
      allowed: true,
    },
  ])('keeps $label separate from option counts', ({ text, allowEmpty, allowed }) => {
    const state = createControlAnswerState()
    const submit = vi.fn()
    expect(trySubmitAskUserQuestion(state, [
      {
        ...question(2, 3),
        allowEmpty,
      },
    ], text, submit)).toBe(allowed)
    expect(submit).toHaveBeenCalledTimes(allowed ? 1 : 0)
    expect(state.customTexts()[0]).toBe(text)
    expect(state.selections()[0] ?? []).toEqual([])
  })

  it('keeps a selected note from bypassing the option minimum', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['One'],
      },
    })
    const submit = vi.fn()
    expect(trySubmitAskUserQuestion(state, [
      question(2, 3),
    ], 'Native note', submit)).toBe(false)
    expect(submit).not.toHaveBeenCalled()
    expect(state.selections()[0]).toEqual(['One'])
    expect(state.customTexts()[0]).toBe('Native note')
  })

  it('keeps an empty-answer allowance from bypassing selection limits', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['One'],
      },
    })
    const submit = vi.fn()
    expect(trySubmitAskUserQuestion(state, [
      {
        ...question(2, 3),
        allowEmpty: true,
      },
    ], '', submit)).toBe(false)
    expect(submit).not.toHaveBeenCalled()
    expect(state.selections()[0]).toEqual(['One'])
  })

  it('moves to a page whose selection does not fit its own limits', () => {
    const state = createControlAnswerState({
      currentPage: 0,
      selections: {
        0: ['One'],
        1: ['One'],
      },
    })
    const submit = vi.fn()
    const editor = {
      get: vi.fn(),
      set: vi.fn(),
    }
    expect(trySubmitAskUserQuestion(state, [
      question(1, 1),
      question(2, 3),
    ], '', submit, editor)).toBe(false)
    expect(state.currentPage()).toBe(1)
    expect(editor.set).toHaveBeenCalledWith('')
    expect(state.selections()).toEqual({
      0: ['One'],
      1: ['One'],
    })
    expect(submit).not.toHaveBeenCalled()
  })
})

describe('AskUserQuestionContent selection limits', () => {
  function renderLimitedQuestion(selected: string[] = [], hasEditorContent = false) {
    const state = createControlAnswerState({
      selections: { 0: selected },
    })
    const questions = [
      {
        question: 'Choose the tools',
        options: [
          { label: 'One' },
          { label: 'Two' },
          { label: 'Three' },
        ],
        multiSelect: true,
        minimumSelections: 2,
        maximumSelections: 2,
      },
    ]
    const request = questionRequest('limited-question', questions)
    const submit = vi.fn().mockResolvedValue(undefined)
    render(() => (
      <>
        <AskUserQuestionContent request={request} answerState={state} questions={questions} />
        <AskUserQuestionActions request={request} answerState={state} questions={questions} onDecide={vi.fn()} hasEditorContent={hasEditorContent} onTriggerSend={vi.fn()} onSubmitAnswers={submit} onReject={vi.fn()} />
      </>
    ))
    return { state, submit }
  }

  it('shows the count instruction and permits a complete selection', async () => {
    const { state, submit } = renderLimitedQuestion()
    expect(screen.getByText('Select 2 options if you use options.')).toBeInTheDocument()
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'One' }))
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Two' }))
    expect(screen.getByTestId('control-submit-btn')).not.toBeDisabled()
    fireEvent.click(screen.getByTestId('control-submit-btn'))
    await vi.waitFor(() => expect(submit).toHaveBeenCalledOnce())
    expect(state.selections()[0]).toEqual(['One', 'Two'])
  })

  it('disables only unchecked options at the maximum and permits removal', () => {
    const { state } = renderLimitedQuestion(['One', 'Two'])
    expect(screen.getByRole('checkbox', { name: 'Three' })).toBeDisabled()
    expect(screen.getByRole('checkbox', { name: 'One' })).not.toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'One' }))
    expect(state.selections()[0]).toEqual(['Two'])
    expect(screen.getByRole('checkbox', { name: 'Three' })).not.toBeDisabled()
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
  })

  it('keeps an excessive restored selection until the user corrects it', () => {
    const { state, submit } = renderLimitedQuestion(['One', 'Two', 'Three'])
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    expect(state.selections()[0]).toEqual(['One', 'Two', 'Three'])
    expect(submit).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Three' }))
    expect(state.selections()[0]).toEqual(['One', 'Two'])
    expect(screen.getByTestId('control-submit-btn')).not.toBeDisabled()
  })

  it('does not treat unsaved note text as a complete partial selection', () => {
    renderLimitedQuestion(['One'], true)
    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
  })

  it('replaces a partial selection with the automatic typed answer before submission', async () => {
    const { state, submit } = renderLimitedQuestion(['One'])
    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))
    await vi.waitFor(() => expect(submit).toHaveBeenCalledOnce())
    expect(state.selections()[0] ?? []).toEqual([])
    expect(state.customTexts()[0]?.trim()).not.toBe('')
  })
})

describe('AskUserQuestionControl attachments', () => {
  const sampleAttachment = testAttachment({ filename: 'screen.png', mimeType: 'image/png' })

  const twoQuestions: ControlQuestion[] = [
    {
      question: 'Pick a color',
      options: [
        { label: 'Red' },
        { label: 'Blue' },
      ],
    },
    {
      question: 'Pick two tools',
      multiSelect: true,
      minimumSelections: 2,
      maximumSelections: 3,
      options: [
        { label: 'One' },
        { label: 'Two' },
        { label: 'Three' },
      ],
    },
  ]

  it('treats an attachment-only page as answered while keeping an out-of-range partial selection unanswered', async () => {
    const pageFiles: Record<number, FileAttachment[]> = {
      0: [sampleAttachment],
      1: [sampleAttachment],
    }
    const clearPageAttachments = vi.fn((page: number) => {
      delete pageFiles[page]
    })
    const state = createControlAnswerState({
      currentPage: 0,
      selections: {
        1: ['One'],
      },
      pageAttachments: page => pageFiles[page] ?? [],
      clearPageAttachments,
    })

    // Page 0 has only an attachment, so submitting advances to page 1 (which has only 1 of 2 required selections).
    const submit = vi.fn().mockResolvedValue(undefined)
    const editor = { get: () => '', set: vi.fn() }
    expect(trySubmitAskUserQuestion(state, twoQuestions, '', submit, editor)).toBe(false)
    expect(state.currentPage()).toBe(1)
    expect(submit).not.toHaveBeenCalled()

    // Render AskUserQuestionActions on page 1: Submit stays disabled, YOLO fills page 1 without overwriting page 0.
    const request = questionRequest('att-yolo', twoQuestions)
    render(() => (
      <AskUserQuestionActions
        request={request}
        questions={twoQuestions}
        answerState={state}
        hasEditorContent={false}
        onTriggerSend={vi.fn()}
        onDecide={vi.fn()}
        onSubmitAnswers={submit}
        onReject={vi.fn()}
        editorContentRef={() => editor}
      />
    ))

    expect(screen.getByTestId('control-submit-btn')).toBeDisabled()
    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))
    await vi.waitFor(() => expect(submit).toHaveBeenCalledOnce())

    // Page 0 kept its attachment and was NOT overwritten with YOLO text.
    expect(state.customTexts()[0] ?? '').toBe('')
    expect(pageFiles[0]).toEqual([sampleAttachment])
    // Page 1's partial selection and stale attachment were cleared and replaced with YOLO text.
    expect(clearPageAttachments).toHaveBeenCalledExactlyOnceWith(1)
    expect(state.selections()[1]).toEqual([])
    expect(state.customTexts()[1]).toBe('Go with the recommended option.')
  })

  it('clears page attachments when selecting a single-select option', () => {
    const clearPageAttachments = vi.fn()
    const state = createControlAnswerState({
      pageAttachments: page => (page === 0 ? [sampleAttachment] : []),
      clearPageAttachments,
    })
    const questions: ControlQuestion[] = [
      {
        question: 'Pick a color',
        options: [
          { label: 'Red' },
          { label: 'Blue' },
        ],
      },
    ]
    render(() => (
      <AskUserQuestionContent
        request={questionRequest('single-clear', questions)}
        answerState={state}
        questions={questions}
      />
    ))

    fireEvent.click(screen.getByRole('radio', { name: 'Red' }))
    expect(state.selections()[0]).toEqual(['Red'])
    expect(clearPageAttachments).toHaveBeenCalledExactlyOnceWith(0)
  })

  /** Draws the options and the actions of one question, as the banner and the footer do. */
  function renderQuestion(state: ControlAnswerState, question: ControlQuestion, submit = vi.fn(async () => {})) {
    const request = questionRequest('one', [question])
    render(() => (
      <>
        <AskUserQuestionContent request={request} answerState={state} questions={[question]} />
        <AskUserQuestionActions
          request={request}
          questions={[question]}
          answerState={state}
          hasEditorContent={false}
          onTriggerSend={vi.fn()}
          onDecide={vi.fn()}
          onSubmitAnswers={submit}
          onReject={vi.fn()}
          editorContentRef={() => ({ get: () => '', set: vi.fn() })}
        />
      </>
    ))
    return submit
  }

  it('shows no option as chosen beside the file that takes its place', () => {
    const [files, setFiles] = createSignal([sampleAttachment])
    const state = createControlAnswerState({ selections: { 0: ['Red'] }, pageAttachments: () => files() })
    renderQuestion(state, twoQuestions[0]!)
    expect(screen.getByRole('radio', { name: 'Red' })).not.toBeChecked()
    expect(screen.getByTestId('control-submit-btn')).toBeEnabled()

    setFiles([])
    expect(screen.getByRole('radio', { name: 'Red' })).toBeChecked()
  })

  it('counts the chosen options of a multiple choice beside a file', () => {
    const state = createControlAnswerState({
      selections: { 0: ['One', 'Two', 'Three'] },
      pageAttachments: () => [sampleAttachment],
    })
    renderQuestion(state, { ...twoQuestions[1]!, options: [...twoQuestions[1]!.options, { label: 'Four' }] })
    expect(screen.getByRole('checkbox', { name: 'One' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Four' })).toBeDisabled()
  })

  // The submit refuses while a file is being read, and tells the user. The fill must not
  // run first, because it clears the files of the page and ends the read.
  it('fills nothing while a file of a page is being read', async () => {
    const clearPageAttachments = vi.fn()
    const state = createControlAnswerState({ pageAttachmentsPending: page => page === 0, clearPageAttachments })
    const submit = renderQuestion(state, twoQuestions[0]!)
    fireEvent.click(screen.getByTestId('control-use-recommended-btn'))
    await vi.waitFor(() => expect(submit).toHaveBeenCalledOnce())
    expect(clearPageAttachments).not.toHaveBeenCalled()
    expect(state.customTexts()[0] ?? '').toBe('')
  })

  it('revalidates overwritten local Markdown images when a new control request replaces the previous one in place', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = Uint8Array.from(atob(pngBase64(16, 16)), ch => ch.charCodeAt(0))
    const bytesV2 = Uint8Array.from(atob(pngBase64(32, 24)), ch => ch.charCodeAt(0))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:question-img-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/mockup.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) =>
      create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'mockup.png',
          path: req.path ?? '/repo/mockup.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/mockup.png',
      }),
    )

    const questions: ControlQuestion[] = [
      {
        question: 'Pick a mockup',
        options: [
          { label: 'Option A', preview: '![Mockup](./mockup.png)' },
        ],
      },
    ]
    const [request, setRequest] = createSignal(questionRequest('req-1', questions))

    try {
      const { container } = render(() => (
        <MarkdownLocalLinkProvider
          value={{
            workerId: 'w-1',
            baseDir: '/repo',
            workingDir: '/repo',
            homeDir: '/home/alice',
            flavor: 'posix',
            onActivate: () => {},
          }}
        >
          <AskUserQuestionContent
            request={request()}
            answerState={createControlAnswerState()}
            questions={questions}
            message="![Mockup](./mockup.png)"
          />
        </MarkdownLocalLinkProvider>
      ))
      await settleWorkerReplies()

      await waitFor(() => {
        const imgs = [...container.querySelectorAll('img')]
        expect(imgs).toHaveLength(2)
        expect(imgs.every(img => img.getAttribute('src') === 'blob:question-img-1')).toBe(true)
      })
      expect(readFileSpy).toHaveBeenCalledTimes(1)
      expect(statFileSpy).toHaveBeenCalledTimes(0)

      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:01:00.000000000Z',
      }
      setRequest(questionRequest('req-2', questions))
      await settleWorkerReplies()

      await waitFor(() => {
        const imgs = [...container.querySelectorAll('img')]
        expect(imgs).toHaveLength(2)
        expect(imgs.every(img => img.getAttribute('src') === 'blob:question-img-2')).toBe(true)
      })
      expect(statFileSpy).toHaveBeenCalledTimes(1)
      expect(readFileSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
      vi.restoreAllMocks()
    }
  })
})
