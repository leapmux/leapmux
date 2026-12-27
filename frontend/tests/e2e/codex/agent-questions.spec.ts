import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { attachFile, attachmentPills, writeAttachmentFixture } from '../helpers/attachments'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { expectActionRowAtComposerEdge, inNarrowComposer } from '../helpers/composerLayout'
import { expectAnswerRowNamesFile, expectStagedUpload } from '../helpers/controlAttachments'
import { MCP_FORM_SERVER_NAME } from '../helpers/mcpFormServer'
import { CODEX_ASYNC_QUESTION_MODEL } from '../helpers/mockAgentEnvironment'
import { expectTurnEndedAfter } from '../helpers/modelScriptFixture'
import { chooseQuestionOption, exerciseQuestionAnswer, exerciseQuestionPages, exerciseTypedQuestionAnswer, pickQuestionOption } from '../helpers/nativeQuestion'
import { exerciseQuestionIsolation } from '../helpers/nativeQuestionIsolation'
import { currentNativeAgent, nativeModelLastUserText } from '../helpers/nativeScenario'
import { codexAsyncQuestionToolCall, mcpToolCall } from '../helpers/providerToolCalls'
import { clearRecordedToasts, expectToastRecorded } from '../helpers/toast'
import { answerControl, chooseSettingsOption, composerEditor, controlButton, expectNoControlBanner, fillComposer, openPendingQuestions, pendingQuestionsBanner, queuePauseButton, resumePausedQueue, sendMessage, userBubbles, visibleOnly, waitForAgentIdle, waitForControlBanner, waitForSettingsIdle } from '../helpers/ui'

codexTest.describe('agent questions for Codex', () => {
  codexTest('returns the selected answer to the native question tool', async ({ native }) => {
    await chooseSettingsOption(native.page, 'collaboration_mode-plan')
    await waitForSettingsIdle(native.page)
    const { result, request } = await exerciseQuestionAnswer(native, {
      questions: [
        {
          header: 'Color',
          question: 'Which color should I use?',
          options: [
            { label: 'Blue (Recommended)', description: 'Use blue.' },
            { label: 'Red', description: 'Use red.' },
          ],
        },
      ],
      callId: 'codex-color-question',
      prompt: 'Ask me which color to use.',
      answer: 'The answer was recorded.',
      reply: chooseQuestionOption('Red', native),
    })
    expect(request.protocol).toBe('openai-responses')
    expect(result).toContain('Red')
    expect(result).not.toContain('Blue (Recommended)')
  })

  codexTest('replaces a previously selected single-select option when typing a custom response', async ({ native }) => {
    await chooseSettingsOption(native.page, 'collaboration_mode-plan')
    await waitForSettingsIdle(native.page)
    const { result } = await exerciseQuestionAnswer(native, {
      questions: [
        {
          header: 'Color',
          question: 'Which color should I use?',
          options: [
            { label: 'Blue (Recommended)', description: 'Use blue.' },
            { label: 'Red', description: 'Use red.' },
          ],
        },
      ],
      callId: 'codex-color-custom-override',
      prompt: 'Ask me which color to use.',
      answer: 'The custom answer was recorded.',
      reply: async (banner) => {
        await pickQuestionOption(banner, 'Red')
        await expect(banner.getByTestId('question-option-Red').locator('input')).toBeChecked()
        await fillComposer(native.page, 'Forest green')
        await expect(banner.getByTestId('question-option-Red').locator('input')).not.toBeChecked()
        await controlButton(native.page, 'submit').click()
      },
    })
    expect(result).toContain('Forest green')
    expect(result).not.toContain('Red')
  })
})

codexTest('preserves answers across native question pages and reloads', async ({ native }) => {
  await chooseSettingsOption(native.page, 'collaboration_mode-plan')
  await waitForSettingsIdle(native.page)
  await exerciseQuestionPages(native, { multiple: false })
})

codexTest('returns a custom native answer after its draft survives reload', async ({ native }) => {
  await chooseSettingsOption(native.page, 'collaboration_mode-plan')
  await waitForSettingsIdle(native.page)
  await exerciseTypedQuestionAnswer(native)
})

codexTest('keeps a native question on its owner tab and workspace after reload', async ({ native }) => {
  await chooseSettingsOption(native.page, 'collaboration_mode-plan')
  await waitForSettingsIdle(native.page)
  await exerciseQuestionIsolation(native, { customAnswerDraft: true })
})

const ASYNC_QUESTION_TITLE = 'Which color should I use?'
const ASYNC_QUESTION_CALL_ID = 'codex-async-color'
const ASYNC_QUESTION_REPLY_TAG = 'send_user_message_question_reply'

/**
 * Async questions do not block the Codex turn. Each question becomes a control request.
 * The composer stays available. An answer uses the native Codex reply format.
 * Each test selects a model that offers `request_user_input_async`.
 */
codexTest.describe('async agent questions for Codex', () => {
  codexTest('preserves the full question beside its answer after reload', async ({ native }) => {
    const title = `${ASYNC_QUESTION_TITLE}\n${'Detailed color choice. '.repeat(40)}\nWhich shade should I use?`
    await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
    await waitForSettingsIdle(native.page)
    const start = await native.modelScript.queue(
      {
        toolCalls: [
          codexAsyncQuestionToolCall(ASYNC_QUESTION_CALL_ID, [
            {
              title,
              options: ['Blue', 'Red'],
            },
          ]),
        ],
      },
      { text: 'I asked about the color.' },
      { text: 'Recorded.' },
    )
    await sendMessage(native.page, native.modelScript.prompt('Ask me which color to use.'))
    await native.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(native.page)

    await expectNoControlBanner(native.page)
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')
    const opened = await openPendingQuestions(native.page)
    await expect(opened).toContainText(title)
    await chooseQuestionOption('Red')(opened)
    await expectNoControlBanner(native.page)

    await native.modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(native.page)
    const request = await native.modelScript.requestAt(start + 2)
    const userText = nativeModelLastUserText(request)
    expect(userText).toContain(`<${ASYNC_QUESTION_REPLY_TAG}>`)
    expect(userText).toContain('"answer":"Red"')
    expect(userText).toContain(`"questionItemId":"[\\"request_user_input_async\\",\\"${ASYNC_QUESTION_CALL_ID}\\",0]"`)
    await expect(userBubbles(native.page).filter({ hasText: ASYNC_QUESTION_TITLE }).first()).toBeVisible()
    const answer = () => userBubbles(native.page).filter({ hasText: 'Which shade should I use?' }).first()
    await expect(answer()).toContainText('Detailed color choice. '.repeat(40))
    await expect(answer()).toContainText('Red')
    await native.page.reload()
    await expect(answer()).toContainText('Detailed color choice. '.repeat(40))
    await expect(answer()).toContainText('Red')
  })

  codexTest('steers an answer into the running turn', async ({ native, leapmuxServer }) => {
    const { id } = await currentNativeAgent(native)
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
    await waitForSettingsIdle(native.page)
    const start = await native.modelScript.queue(
      {
        toolCalls: [
          codexAsyncQuestionToolCall(ASYNC_QUESTION_CALL_ID, [
            {
              title: ASYNC_QUESTION_TITLE,
              options: ['Blue', 'Red'],
            },
          ]),
        ],
      },
      { text: 'Still working on it.', gate: 'async-turn-holds' },
      { text: 'Recorded.' },
    )
    await sendMessage(native.page, native.modelScript.prompt('Ask me which color to use.'))
    await native.modelScript.waitForGate('async-turn-holds')

    // The question waits while the turn keeps working.
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')
    await expectNoControlBanner(native.page)
    await expect(native.page.locator('[data-testid="thinking-indicator"]:visible').first()).toBeVisible()

    const { requests } = await runCLI(cli, ['agent', 'requests', id]) as { requests: Array<{ id: string }> }
    expect(requests).toHaveLength(1)
    expect(await runCLI(cli, ['agent', 'wait', id, '--timeout', '5s'])).toEqual({
      agents: [
        {
          id,
          state: 'working',
          reached: true,
          reason: 'request',
          requests: [
            { id: requests[0]!.id, kind: 'question', blocking: false },
          ],
        },
      ],
    })

    const opened = await openPendingQuestions(native.page)
    await chooseQuestionOption('Red')(opened)

    // The answer steered into the running turn, so nothing waits in the strip.
    await expect(visibleOnly(native.page.getByTestId(/queued-input-/))).toHaveCount(0)
    await native.modelScript.releaseGate('async-turn-holds')
    await native.modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(native.page)
    expect(await runCLI(cli, ['agent', 'wait', id, '--timeout', '5s'])).toEqual({
      agents: [
        {
          id,
          state: 'idle',
          reached: true,
          reason: 'idle',
          requests: [],
        },
      ],
    })
    const request = await native.modelScript.requestAt(start + 2)
    expect(nativeModelLastUserText(request)).toContain(`<${ASYNC_QUESTION_REPLY_TAG}>`)
  })

  codexTest('skips a question without another model request', async ({ native }) => {
    await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
    await waitForSettingsIdle(native.page)
    const start = await native.modelScript.queue(
      {
        toolCalls: [
          codexAsyncQuestionToolCall(ASYNC_QUESTION_CALL_ID, [
            {
              title: ASYNC_QUESTION_TITLE,
              options: ['Blue', 'Red'],
            },
          ]),
        ],
      },
      { text: 'I asked about the color.' },
    )
    await sendMessage(native.page, native.modelScript.prompt('Ask me which color to use.'))
    await native.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(native.page)

    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')
    const opened = await openPendingQuestions(native.page)
    await expect(opened).toContainText(ASYNC_QUESTION_TITLE)
    await controlButton(native.page, 'skip').click()
    await expectNoControlBanner(native.page)
    await expect(pendingQuestionsBanner(native.page)).toHaveCount(0)
    await expectTurnEndedAfter(native.modelScript, start + 2)
    await expect(visibleOnly(native.page.getByText(`Dismissed: ${ASYNC_QUESTION_TITLE}`)).first()).toBeVisible()
  })

  codexTest('keeps an async question across a reload', async ({ native }) => {
    await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
    await waitForSettingsIdle(native.page)
    const start = await native.modelScript.queue(
      {
        toolCalls: [
          codexAsyncQuestionToolCall(ASYNC_QUESTION_CALL_ID, [
            {
              title: ASYNC_QUESTION_TITLE,
              options: ['Blue', 'Red'],
            },
          ]),
        ],
      },
      { text: 'I asked about the color.' },
    )
    await sendMessage(native.page, native.modelScript.prompt('Ask me which color to use.'))
    await native.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(native.page)
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')

    await native.page.reload()
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')
    const opened = await openPendingQuestions(native.page)
    await expect(opened).toContainText(ASYNC_QUESTION_TITLE)
    native.modelScript.allowUnconsumed('the question stays unanswered at the end of the test')
  })

  codexTest('answers a question later and keeps the saved draft', async ({ native }) => {
    await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
    await waitForSettingsIdle(native.page)
    const start = await native.modelScript.queue(
      {
        toolCalls: [
          codexAsyncQuestionToolCall(ASYNC_QUESTION_CALL_ID, [
            {
              title: ASYNC_QUESTION_TITLE,
              options: ['Blue', 'Red'],
            },
          ]),
        ],
      },
      { text: 'I asked about the color.' },
    )
    await sendMessage(native.page, native.modelScript.prompt('Ask me which color to use.'))
    await native.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(native.page)
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')

    await fillComposer(native.page, 'Answer the color question in a moment.')
    const opened = await openPendingQuestions(native.page)
    await opened.getByTestId('control-answer-later').click()
    await expectNoControlBanner(native.page)
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')
    await expect(composerEditor(native.page)).toHaveText('Answer the color question in a moment.')
    native.modelScript.allowUnconsumed('the question stays unanswered at the end of the test')
  })

  codexTest('keeps the composer free while a question waits', async ({ native }) => {
    await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
    await waitForSettingsIdle(native.page)
    const start = await native.modelScript.queue(
      {
        toolCalls: [
          codexAsyncQuestionToolCall(ASYNC_QUESTION_CALL_ID, [
            {
              title: ASYNC_QUESTION_TITLE,
              options: ['Blue', 'Red'],
            },
          ]),
        ],
      },
      { text: 'I asked about the color.' },
      { text: 'Reply noted.' },
    )
    await sendMessage(native.page, native.modelScript.prompt('Ask me which color to use.'))
    await native.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(native.page)
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')

    await sendMessage(native.page, native.modelScript.prompt('A plain message beside the question.'))
    await native.modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(native.page)
    await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked a question.')
    await expectNoControlBanner(native.page)
    native.modelScript.allowUnconsumed('the question stays unanswered at the end of the test')
  })
})

codexTest('groups multiple pending async questions and submits them as one response', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
  await waitForSettingsIdle(native.page)
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        codexAsyncQuestionToolCall('grouped-call-1', [
          {
            title: 'Which color?',
            options: ['Red', 'Blue'],
          },
        ]),
        codexAsyncQuestionToolCall('grouped-call-2', [
          {
            title: 'Which shape?',
            options: ['Round', 'Square'],
          },
        ]),
      ],
    },
    { text: 'I asked two questions.' },
    { text: 'Both recorded.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask about color and shape.'))
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)

  await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked 2 questions.')
  const opened = await openPendingQuestions(native.page)
  await expect(opened).toContainText('Question 1 of 2')
  await expect(opened).toContainText('Which color?')
  await pickQuestionOption(opened, 'Red')
  await expect(opened).toContainText('Question 2 of 2')
  await expect(opened).toContainText('Which shape?')
  await pickQuestionOption(opened, 'Round')
  await controlButton(native.page, 'submit').click()
  await expectNoControlBanner(native.page)

  await native.modelScript.waitForSteps(start + 3)
  await waitForAgentIdle(native.page)
  const request = await native.modelScript.requestAt(start + 2)
  const userText = nativeModelLastUserText(request)
  expect(userText).toContain(`<${ASYNC_QUESTION_REPLY_TAG}>`)
  expect(userText).toContain('"answer":"Red"')
  expect(userText).toContain('"question":"Which color?"')
  expect(userText).toContain('"answer":"Round"')
  expect(userText).toContain('"question":"Which shape?"')
  const answerBubble = userBubbles(native.page).filter({ hasText: 'Which color?' }).first()
  await expect(answerBubble).toContainText('Red')
  await expect(answerBubble).toContainText('Which shape?')
  await expect(answerBubble).toContainText('Round')
  await native.page.reload()
  const reloadedBubble = userBubbles(native.page).filter({ hasText: 'Which color?' }).first()
  await expect(reloadedBubble).toContainText('Red')
  await expect(reloadedBubble).toContainText('Which shape?')
  await expect(reloadedBubble).toContainText('Round')
})

codexTest('skips only the active question in a pending async group and submits the rest together', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
  await waitForSettingsIdle(native.page)
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        codexAsyncQuestionToolCall('skip-group-call', [
          {
            title: 'Which color?',
            options: ['Red', 'Blue'],
          },
          {
            title: 'Which shade?',
            options: ['Light', 'Dark'],
          },
          {
            title: 'Which shape?',
            options: ['Round', 'Square'],
          },
        ]),
      ],
    },
    { text: 'I asked three questions.' },
    { text: 'Two recorded.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask three questions.'))
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)

  await expect(pendingQuestionsBanner(native.page)).toContainText('The agent asked 3 questions.')
  const opened = await openPendingQuestions(native.page)
  await expect(opened).toContainText('Question 1 of 3')
  await pickQuestionOption(opened, 'Red')
  await expect(opened).toContainText('Question 2 of 3')
  await expect(opened).toContainText('Which shade?')
  await controlButton(native.page, 'skip').click()
  await expect(opened).toContainText('Question 2 of 2')
  await expect(opened).toContainText('Which shape?')
  await pickQuestionOption(opened, 'Round')
  await controlButton(native.page, 'submit').click()
  await expectNoControlBanner(native.page)

  await native.modelScript.waitForSteps(start + 3)
  await waitForAgentIdle(native.page)
  const request = await native.modelScript.requestAt(start + 2)
  const userText = nativeModelLastUserText(request)
  expect(userText).toContain('"answer":"Red"')
  expect(userText).toContain('"answer":"Round"')
  expect(userText).not.toContain('Which shade?')
})

codexTest('keeps two active-turn answers paused as one grouped response until the queue resumes', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
  await waitForSettingsIdle(native.page)
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        codexAsyncQuestionToolCall('paused-questions', [
          {
            title: 'Which color?',
            options: ['Red', 'Blue'],
          },
          {
            title: 'Which shape?',
            options: ['Round', 'Square'],
          },
        ]),
      ],
    },
    { text: 'The turn continues.', gate: 'paused-question-turn' },
    { text: 'Both answers were recorded.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask about color and shape.'))
  await native.modelScript.waitForGate('paused-question-turn')
  await queuePauseButton(native.page).click()
  await expect(queuePauseButton(native.page)).toHaveText('Resume Queue')
  const opened = await openPendingQuestions(native.page)
  await expect(opened).toContainText('Question 1 of 2')
  await pickQuestionOption(opened, 'Red')
  await expect(opened).toContainText('Question 2 of 2')
  await pickQuestionOption(opened, 'Round')
  await controlButton(native.page, 'submit').click()
  const queued = visibleOnly(native.page.getByTestId(/^queued-input-/))
  await expect(queued).toHaveCount(1)
  await expect(queued.first()).toContainText('Red')
  await expect(queued.first()).toContainText('Round')
  await resumePausedQueue(native.page)
  await expect(queued).toHaveCount(0)
  await native.modelScript.releaseGate('paused-question-turn')
  await native.modelScript.waitForSteps(start + 3)
  await waitForAgentIdle(native.page)
  const request = await native.modelScript.requestAt(start + 2)
  expect(JSON.stringify(request.body)).toContain('Red')
  expect(JSON.stringify(request.body)).toContain('Round')
})

codexTest('attaches files to an open question without leaking into the normal composer draft and delivers staged paths', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
  await waitForSettingsIdle(native.page)
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        codexAsyncQuestionToolCall('picker-question', [
          {
            title: 'Which color?',
            options: ['Red', 'Blue'],
          },
        ]),
      ],
    },
    { text: 'The question can wait.' },
    { text: 'Got the attached answer.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask about the color.'))
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  await expect(pendingQuestionsBanner(native.page)).toBeVisible()

  const opened = await openPendingQuestions(native.page)
  const fileInput = native.page.getByTestId('file-input')
  await expect(fileInput).toBeEnabled()
  const questionFile = writeAttachmentFixture('text', 'question-choice.txt')
  await attachFile(native.page, questionFile)
  await expect(attachmentPills(native.page)).toContainText('question-choice.txt')

  // Closing the question restores the normal composer without leaking the question attachment.
  await opened.getByTestId('control-answer-later').click()
  await expectNoControlBanner(native.page)
  await expect(fileInput).toBeEnabled()
  await expect(attachmentPills(native.page)).toHaveCount(0)

  // Normal composer keeps its own draft attachments separate from the pending question.
  await attachFile(native.page, writeAttachmentFixture('text', 'normal-choice.txt'))
  await expect(attachmentPills(native.page)).toContainText('normal-choice.txt')

  // Reopen the question: question-choice.txt returns, and submitting delivers its staged upload path.
  await openPendingQuestions(native.page)
  await expect(attachmentPills(native.page)).toContainText('question-choice.txt')
  await controlButton(native.page, 'submit').click()
  await expectNoControlBanner(native.page)

  await native.modelScript.waitForSteps(start + 3)
  await waitForAgentIdle(native.page)
  const request = await native.modelScript.requestAt(start + 2)
  const userText = nativeModelLastUserText(request)
  expect(userText).toContain(`<${ASYNC_QUESTION_REPLY_TAG}>`)
  expectStagedUpload(userText, questionFile)
  await expectAnswerRowNamesFile(native.page, 'Which color?', 'question-choice.txt')

  // Normal draft attachment survives untouched after the question finishes.
  await expect(attachmentPills(native.page)).toContainText('normal-choice.txt')
  await visibleOnly(native.page.getByTestId('attachment-remove')).click()
})

codexTest('refuses a file that the user picked for the chat when a question opened while the file dialog was open', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${CODEX_ASYNC_QUESTION_MODEL}`)
  await waitForSettingsIdle(native.page)
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        codexAsyncQuestionToolCall('late-dialog-question', [
          {
            title: 'Which color?',
            options: ['Red', 'Blue'],
          },
        ]),
      ],
    },
    { text: 'The question can wait.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask about the color.'))
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  await expect(pendingQuestionsBanner(native.page)).toBeVisible()

  await native.page.getByTestId('composer-plus-trigger').click()
  const chooserPromise = native.page.waitForEvent('filechooser')
  await native.page.getByTestId('composer-attach-file').click()
  const chooser = await chooserPromise
  const opened = await openPendingQuestions(native.page)
  await clearRecordedToasts(native.page)
  const file = writeAttachmentFixture('text', 'late-choice.txt')
  await chooser.setFiles(file)
  await expectToastRecorded(native.page, 'The composer changed while the file dialog was open. Attach the files again.')
  await expect(attachmentPills(native.page)).toHaveCount(0)

  // The file reached neither draft, and a new selection for the chat works.
  await opened.getByTestId('control-answer-later').click()
  await expectNoControlBanner(native.page)
  await expect(attachmentPills(native.page)).toHaveCount(0)
  await attachFile(native.page, file)
  await expect(attachmentPills(native.page)).toContainText('late-choice.txt')
  await visibleOnly(native.page.getByTestId('attachment-remove')).click()
  native.modelScript.allowUnconsumed('the question remains unanswered')
})

codexTest('rejects file attachments while an ineligible elicitation control prompt is active', async ({ native }) => {
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        mcpToolCall(native.provider, 'codex-ineligible-form', { server: MCP_FORM_SERVER_NAME, tool: 'ask', input: {} }),
      ],
    },
    { text: 'Cancelled.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Call the form server ask tool.'))
  await native.modelScript.waitForSteps(start + 1)

  const permission = await waitForControlBanner(native.page)
  await expect(permission).toContainText(`Allow the ${MCP_FORM_SERVER_NAME} MCP server to run tool "ask"?`)
  await answerControl(native.page, 'allow')

  await expect(native.page.getByTestId('elicitation-form').filter({ visible: true })).toBeVisible()
  await expect(native.page.getByTestId('file-input')).toBeDisabled()
  await expect(attachmentPills(native.page)).toHaveCount(0)
  // A form takes no typed text, so the composer hides its input and shows only the action row.
  await expectActionRowAtComposerEdge(native.page, 'a form')
  await inNarrowComposer(native.page, () => expectActionRowAtComposerEdge(native.page, 'a form in a narrow composer'))

  await answerControl(native.page, 'deny')
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
})
