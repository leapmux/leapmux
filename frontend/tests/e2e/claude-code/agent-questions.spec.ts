import type { Locator, Page } from '@playwright/test'
import type { ModelScript } from '../helpers/modelScriptFixture'
import type { NativeScenarioContext } from '../helpers/nativeScenario'
import type { QuestionRequest } from '../helpers/providerToolCalls'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { claudeTest } from '../claude-fixtures'
import { recordActionRow } from '../helpers/actionRow'
import { createWorkspaceViaAPI, openAgentViaAPI } from '../helpers/api'
import { attachFile, attachmentPills, writeAttachmentFixture } from '../helpers/attachments'
import { withCleanup } from '../helpers/cleanup'
import { expectActionRowAtComposerEdge, inNarrowComposer } from '../helpers/composerLayout'
import { expectAnswerRowNamesFile, expectAttachmentStripBetweenBannerAndEditor, expectStagedUpload } from '../helpers/controlAttachments'
import { ASKED_QUESTIONS_CALL_ID, askQuestions, exerciseQuestionAnswer, exerciseQuestionPages, exerciseQuestionPreviews, exerciseTypedQuestionAnswer, pickQuestionOption } from '../helpers/nativeQuestion'
import { exerciseQuestionIsolation } from '../helpers/nativeQuestionIsolation'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { PHONE_METRICS } from '../helpers/touch'
import { agentTabs, collapseWorkspaceRow, composerEditor, controlBanner, controlButton, expectNoControlBanner, focusComposer, loginViaToken, openAgentViaUI, openWorkspace, questionPagination, sidebarLeaves, stableBox, waitForAgentIdle, waitForControlBanner, waitForEditorDraft, waitForWorkspaceReady, workspaceRow, workspaceRowTitle } from '../helpers/ui'

// The mock scripts the actual native question tool. The banner must show these exact options.

const COLOR_Q_3: QuestionRequest = {
  question: 'Pick a color',
  header: 'Color',
  options: [
    { label: 'Red', description: 'Red color' },
    { label: 'Blue', description: 'Blue color' },
    { label: 'Green', description: 'Green color' },
  ],
}

const COLOR_Q_2: QuestionRequest = {
  question: 'Pick a color',
  header: 'Color',
  options: [
    { label: 'Red', description: 'Red color' },
    { label: 'Blue', description: 'Blue color' },
  ],
}

const SIZE_Q: QuestionRequest = {
  question: 'Pick a size',
  header: 'Size',
  options: [
    { label: 'Small', description: 'Small size' },
    { label: 'Large', description: 'Large size' },
  ],
}

/** The question context of the agent that these tests open: a Claude Code agent that this test's script drives. */
function claude(page: Page, modelScript: ModelScript): NativeScenarioContext {
  return { page, modelScript, provider: AgentProvider.CLAUDE_CODE }
}

/** Prove selected answers in the new native call-ID result, then require completion in the browser. */
async function expectQuestionAnswers(page: Page, script: ModelScript, before: number, values: readonly string[]): Promise<void> {
  await waitForAgentIdle(page)
  const status = await script.status()
  const request = status.requests.slice(before + 1).find(record => record.fallback === true)
  if (!request)
    throw new Error('The question answer reached no following native model request.')
  expect(request.protocol).toBe('anthropic-messages')
  const answer = nativeToolResult(request, ASKED_QUESTIONS_CALL_ID)
  for (const value of values)
    expect(answer).toContain(value)
  await expectNoControlBanner(page)
}

/** Submit the answers of the visible banner once Submit accepts them. */
async function submitAnswers(page: Page): Promise<void> {
  const submit = controlButton(page, 'submit')
  await expect(submit).toBeEnabled()
  await submit.click()
}

claudeTest.describe('native question controls', () => {
  claudeTest('selects an option for a single native question', async ({ page, authenticatedWorkspace, modelScript }) => {
    const { result } = await exerciseQuestionAnswer(claude(page, modelScript), {
      questions: [COLOR_Q_3],
      callId: ASKED_QUESTIONS_CALL_ID,
      reply: async (banner) => {
        await expect(banner.getByText('Pick a color')).toBeVisible()
        await expect(banner.getByTestId('question-option-Red')).toBeVisible()
        await expect(banner.getByTestId('question-option-Blue')).toBeVisible()
        await expect(banner.getByTestId('question-option-Green')).toBeVisible()
        await pickQuestionOption(banner, 'Blue')
        await expect(controlButton(page, 'stop')).toBeVisible()
        await expect(controlButton(page, 'submit')).toBeVisible()
        await submitAnswers(page)
      },
      readResult: (request, callId) => {
        expect(request.protocol).toBe('anthropic-messages')
        return nativeToolResult(request, callId)
      },
    })
    expect(result).toContain('Blue')
    expect(result).not.toContain('Red color')
    expect(result).not.toContain('Green color')
  })

  claudeTest('keeps selected answers across native question pages', async ({ page, authenticatedWorkspace, modelScript }) => {
    // Send a message with 2 questions
    const before = await askQuestions(claude(page, modelScript), [COLOR_Q_2, SIZE_Q])

    const banner = await waitForControlBanner(page)

    // Verify only question 1 is shown (scoped to banner)
    await expect(banner.getByText('Pick a color')).toBeVisible()
    await expect(banner.getByText('Pick a size')).not.toBeVisible()

    // Verify pagination shows 2 page items
    const pagination = questionPagination(page)
    await expect(pagination).toBeVisible()
    const pageButtons = pagination.locator('button')
    await expect(pageButtons).toHaveCount(2)

    // Answer question 1 by clicking "Red" -- should auto-advance to page 2
    await pickQuestionOption(controlBanner(page), 'Red')

    // Verify question 2 is now shown (scoped to banner)
    await expect(banner.getByText('Pick a size')).toBeVisible()
    await expect(banner.getByText('Pick a color')).not.toBeVisible()

    // Answer question 2 by clicking "Large"
    await pickQuestionOption(controlBanner(page), 'Large')

    await submitAnswers(page)

    await expectQuestionAnswers(page, modelScript, before, ['Red', 'Large'])
  })

  claudeTest('advances to the next question after a single choice', async ({ page, authenticatedWorkspace, modelScript }) => {
    const before = await askQuestions(claude(page, modelScript), [COLOR_Q_2, SIZE_Q])

    const banner = await waitForControlBanner(page)

    // Verify page 1 shown (scoped to banner)
    await expect(banner.getByText('Pick a color')).toBeVisible()

    // Click "Red" -- should auto-advance
    await pickQuestionOption(controlBanner(page), 'Red')

    // Verify auto-advanced to page 2 (scoped to banner)
    await expect(banner.getByText('Pick a size')).toBeVisible()

    // Click "Large" on page 2 -- should stay on page 2 (last page)
    await pickQuestionOption(controlBanner(page), 'Large')
    await expect(banner.getByText('Pick a size')).toBeVisible()

    await submitAnswers(page)

    await expectQuestionAnswers(page, modelScript, before, ['Red', 'Large'])
  })

  claudeTest('fills unanswered questions through Use Recommended', async ({ page, authenticatedWorkspace, modelScript }) => {
    const before = await askQuestions(claude(page, modelScript), [COLOR_Q_2, SIZE_Q])

    await waitForControlBanner(page)

    // Answer only question 1
    await pickQuestionOption(controlBanner(page), 'Red')

    // The button stays available while the second question is unanswered.
    const useRecommended = controlButton(page, 'use-recommended')
    await expect(useRecommended).toHaveText('Use Recommended')

    await useRecommended.click()

    await expectQuestionAnswers(page, modelScript, before, ['Red', 'Go with the recommended option.'])
  })

  claudeTest('keeps the page numbers beside Submit on a phone', async ({ page, authenticatedWorkspace, modelScript }) => {
    // At 390px the two groups can fit on one line. Use a narrower phone to exercise wrapping.
    await page.setViewportSize({ width: 360, height: 780 })
    await askQuestions(claude(page, modelScript), [COLOR_Q_2, SIZE_Q])
    await waitForControlBanner(page)

    /** The height of the middle of an element, which two elements on one line share. */
    const line = async (locator: Locator) => {
      const box = await stableBox(locator)
      return Math.round(box.y + box.height / 2)
    }
    const actions = await line(controlButton(page, 'use-recommended'))
    const decisions = await line(controlButton(page, 'submit'))
    expect(await line(controlButton(page, 'stop'))).toBe(actions)
    expect(await line(questionPagination(page))).toBe(decisions)
    expect(actions).toBeLessThan(decisions)
  })

  claudeTest('moves no button on a phone while an answer goes out', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 390, height: 780 })
    await askQuestions(claude(page, modelScript), [COLOR_Q_2])
    await waitForControlBanner(page)
    await pickQuestionOption(controlBanner(page), 'Red')
    await expect(controlButton(page, 'submit')).toBeEnabled()

    const record = await recordActionRow(page)
    await submitAnswers(page)
    await expectNoControlBanner(page)
    const { places, busyNames } = await record()
    expect(busyNames).toEqual(['Submitting…'])
    expect(Object.keys(places).sort()).toEqual(['control-stop-btn', 'control-submit-btn', 'control-use-recommended-btn'])
    for (const [button, seen] of Object.entries(places))
      expect(seen, button).toHaveLength(1)
  })

  claudeTest('rejects the question through Stop', async ({ page, authenticatedWorkspace, modelScript }) => {
    await askQuestions(claude(page, modelScript), [COLOR_Q_2])

    await waitForControlBanner(page)

    // Click Stop
    await controlButton(page, 'stop').click()

    // Verify control banner disappears
    await expectNoControlBanner(page)
  })

  claudeTest('multi-question control request stays on the correct agent tab', async ({ page, authenticatedWorkspace, modelScript }) => {
    const tabs = agentTabs(page)
    await expect(tabs).toHaveCount(1)

    // Open a second agent tab; the new tab becomes active.
    await openAgentViaUI(page)
    await expect(tabs).toHaveCount(2)

    const firstAgentTab = tabs.first()
    const secondAgentTab = tabs.nth(1)

    // Trigger AskUserQuestion only on the second agent.
    await secondAgentTab.click()
    const before = await askQuestions(claude(page, modelScript), [COLOR_Q_2, SIZE_Q])

    const secondBanner = await waitForControlBanner(page)
    await expect(secondBanner.getByText('Pick a color')).toBeVisible()

    // Switch to the first agent and verify the control request did not leak there.
    // The second agent's request stays pending, so the check counts visible banners only.
    await firstAgentTab.click()
    await expect(firstAgentTab).toHaveAttribute('aria-selected', 'true')
    await expect(controlBanner(page)).toHaveCount(0)

    // Switch back to the second agent and complete the request there.
    await secondAgentTab.click()
    await expect(secondAgentTab).toHaveAttribute('aria-selected', 'true')
    const banner = await waitForControlBanner(page)
    await expect(banner.getByText('Pick a color')).toBeVisible()

    await pickQuestionOption(controlBanner(page), 'Red')
    await expect(banner.getByText('Pick a size')).toBeVisible()
    await pickQuestionOption(controlBanner(page), 'Large')

    await submitAnswers(page)

    await expectQuestionAnswers(page, modelScript, before, ['Red', 'Large'])
  })

  claudeTest('control request on a background agent tab badges it', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const tabs = agentTabs(page)
    await openAgentViaUI(page)
    await expect(tabs).toHaveCount(2)

    // Hold the actual response until agent 2 is selected. The new question must notify the hidden agent's tab.
    const gate = 'claude-question-background-tab'
    await tabs.first().click()
    await askQuestions(claude(page, modelScript), [COLOR_Q_2], { gate })
    try {
      await tabs.nth(1).click()
      await expect(tabs.nth(1)).toHaveAttribute('aria-selected', 'true')
      await modelScript.releaseGate(gate)

      await expect(tabs.first().locator('[data-testid="tab-notification"]')).toBeVisible()
      // The first agent's request is pending, so the check counts visible banners only.
      await expect(controlBanner(page)).toHaveCount(0)

      await tabs.first().click()
      await expect(tabs.first().locator('[data-testid="tab-notification"]')).not.toBeVisible()
      await waitForControlBanner(page)
    }
    finally {
      await modelScript.releaseGateIfHeld(gate)
    }
  })

  claudeTest('control request on a background workspace badges its tab when returned to', async ({ page, leapmuxServer, modelScript }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    // The per-test reset of the suite hub deletes both workspaces, so the test deletes neither.
    const ws1 = await createWorkspaceViaAPI(hubUrl, adminToken, 'Control Active')
    const ws2 = await createWorkspaceViaAPI(hubUrl, adminToken, 'Control Background')
    const gate = 'claude-question-background-workspace'
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, ws1)
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, ws2)
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, ws2)
    await withCleanup(async () => {
      await loginViaToken(page, adminToken)
      await openWorkspace(page, ws2)
      await waitForWorkspaceReady(page)

      const tabs = agentTabs(page)
      await expect(tabs).toHaveCount(2)
      // Hold the response until the other workspace becomes active. Agent 1 must retain its badge after return.
      await tabs.first().click()
      await askQuestions(claude(page, modelScript), [COLOR_Q_2], { gate })
      await tabs.nth(1).click()
      await workspaceRowTitle(page, ws1).click()
      await waitForWorkspaceReady(page)
      await modelScript.releaseGate(gate)

      // The sidebar must show the notification while the other workspace's tab strip stays off screen.
      const sidebarMarker = '[data-testid="sidebar-tab-notification"]'
      await expect(sidebarLeaves(page, ws2).locator(sidebarMarker)).toHaveCount(1)

      // A folded workspace shows the notification on its own row.
      // Its leaves remain mounted and an expanded child can retain visibility inside the clipped grid.
      // Use data-expanded to prove the workspace's actual fold state.
      await collapseWorkspaceRow(page, ws2)
      await expect(workspaceRow(page, ws2).locator(sidebarMarker)).toBeVisible()

      // Return with agent 2 selected. Require agent 1's notification after its background question arrives.
      await expect(async () => {
        await workspaceRowTitle(page, ws2).click()
        await waitForWorkspaceReady(page)
        expect(await tabs.first().locator('[data-testid="tab-notification"]').count()).toBe(1)
      }).toPass()

      // Activating the workspace expands it. The notification returns from its workspace row to its own leaf.
      await expect(workspaceRow(page, ws2)).toHaveAttribute('data-expanded', 'true')
      await expect(workspaceRow(page, ws2).locator(sidebarMarker)).toHaveCount(0)
      await expect(sidebarLeaves(page, ws2).locator(sidebarMarker)).toHaveCount(1)
    }, () => modelScript.releaseGateIfHeld(gate).then(() => {}))
  })
})

claudeTest.describe('answering a control request above the phone keyboard', () => {
  claudeTest.use(PHONE_METRICS)

  for (const keyboard of ['visual viewport', 'layout viewport'] as const) {
    claudeTest(`keeps the custom answer and Submit visible when the ${keyboard} shrinks`, async ({ page, authenticatedWorkspace, modelScript }) => {
      const before = await askQuestions(claude(page, modelScript), [{
        ...COLOR_Q_3,
        options: Array.from({ length: 4 }, (_, index) => ({ label: `Color ${index}`, description: 'Use this color for the background of the page in both light and dark mode.' })),
      }])
      const banner = await waitForControlBanner(page)
      const editor = await focusComposer(page)
      await expect(editor).toBeFocused()
      const answer = page.getByTestId('composer-editor').filter({ visible: true })
      const submit = controlButton(page, 'submit')
      const size = page.viewportSize()!
      const height = 262
      if (keyboard === 'layout viewport') {
        await page.setViewportSize({ ...size, height })
      }
      else {
        // Safari keeps the layout viewport and pans the shorter visible region.
        await page.evaluate((height) => {
          const viewport = window.visualViewport!
          Object.defineProperties(viewport, {
            height: { configurable: true, value: height },
            offsetTop: { configurable: true, value: 120 },
          })
          viewport.dispatchEvent(new Event('resize'))
        }, height)
      }
      await expect(page.getByTestId('tab-bar')).toBeHidden()
      const aboveKeyboard = async () => {
        const band = await stableBox(page.getByTestId('mobile-swipe-band'))
        expect(band.height).toBeLessThanOrEqual(height)
        const question = await stableBox(banner)
        const input = await stableBox(answer)
        const button = await stableBox(submit)
        expect(question.y).toBeGreaterThanOrEqual(band.y)
        expect(question.height).toBeGreaterThan(30)
        expect(input.y).toBeGreaterThanOrEqual(question.y + question.height - 1)
        expect(input.height).toBeGreaterThanOrEqual(24)
        expect(input.y + input.height).toBeLessThanOrEqual(button.y + 1)
        expect(button.y + button.height).toBeLessThanOrEqual(band.y + band.height + 1)
        await expect(submit).toBeInViewport({ ratio: 1 })
      }
      await aboveKeyboard()
      await page.keyboard.insertText('Custom answer with several lines. '.repeat(12))
      await aboveKeyboard()
      await expect(editor).toBeFocused()
      // The question and the reply each keep their own scroll range.
      for (const area of [banner, answer]) {
        expect(await area.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true)
      }
      await submit.tap()
      if (keyboard === 'layout viewport') {
        await page.setViewportSize(size)
      }
      else {
        await page.evaluate(() => {
          const viewport = window.visualViewport!
          Reflect.deleteProperty(viewport, 'height')
          Reflect.deleteProperty(viewport, 'offsetTop')
          viewport.dispatchEvent(new Event('resize'))
        })
      }
      await expect(page.getByTestId('tab-bar')).toBeVisible()
      await expectQuestionAnswers(page, modelScript, before, ['Custom answer with several lines.'])
    })
  }
})

claudeTest.describe('control request draft persistence', () => {
  claudeTest('restores a custom question draft after reload', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    // Trigger AskUserQuestion.
    await askQuestions(claude(page, modelScript), [COLOR_Q_3])

    // Wait for the control banner.
    await waitForControlBanner(page)

    // Type custom text in the editor.
    await focusComposer(page)
    await page.keyboard.type('my custom color answer', { delay: 100 })

    // Wait for the debounced save to actually land, not for a fixed margin.
    await waitForEditorDraft(page, leapmuxServer.adminUserId, 'my custom color answer')

    // Reload the page.
    await page.reload()

    // Wait for the control banner to reappear.
    await waitForControlBanner(page)

    // Verify the editor still contains the custom text.
    await expect(composerEditor(page)).toContainText('my custom color answer')
  })

  claudeTest('keeps question and conversation drafts separate', async ({ native }) => {
    await exerciseQuestionIsolation(native, { customAnswerDraft: true })
  })
})

claudeTest('preserves answers across native question pages and reloads', async ({ native }) => {
  await exerciseQuestionPages(native)
})

claudeTest('preserves native option previews in a narrow layout after reload', async ({ native }) => {
  await exerciseQuestionPreviews(native)
})

claudeTest('returns a custom native answer after its draft survives reload', async ({ native }) => {
  await exerciseTypedQuestionAnswer(native)
})

claudeTest('attaches a file to a native question answer and delivers its staged upload path', async ({ page, authenticatedWorkspace, modelScript }) => {
  const source = writeAttachmentFixture('text', 'question-evidence.txt')
  const { result } = await exerciseQuestionAnswer(claude(page, modelScript), {
    questions: [COLOR_Q_2],
    callId: 'claude-question-attachment',
    reply: async (banner) => {
      await expect(banner.getByText('Pick a color')).toBeVisible()
      await attachFile(page, source)
      await expect(attachmentPills(page)).toContainText('question-evidence.txt')
      await expectAttachmentStripBetweenBannerAndEditor(page)
      await expectActionRowAtComposerEdge(page, 'a question')
      await inNarrowComposer(page, () => expectActionRowAtComposerEdge(page, 'a question in a narrow composer'))
      await submitAnswers(page)
    },
    readResult: (request, callId) => {
      expect(request.protocol).toBe('anthropic-messages')
      return nativeToolResult(request, callId)
    },
  })

  expectStagedUpload(result, source)
  await expectAnswerRowNamesFile(page, COLOR_Q_2.header, 'question-evidence.txt')
})
