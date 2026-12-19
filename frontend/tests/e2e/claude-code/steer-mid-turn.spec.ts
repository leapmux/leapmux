import { readFileSync } from 'node:fs'
import { expect } from '@playwright/test'
import { claudeTest, claudeProcessTest as test } from '../claude-fixtures'
import { expectNativePdfPart, nativeUserStrings } from '../helpers/attachmentModelProbe'
import { attachFile, sendWithAttachment, writeAttachmentFixture } from '../helpers/attachments'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { exerciseSteerAfterTool } from '../helpers/nativeToolSteering'
import { queuedInputRow, steerButton, steerQueuedInput } from '../helpers/steer'
import { expectToastRecorded } from '../helpers/toast'
import { assistantBubbles, chooseSettingsOption, interruptButton, sendMessage, waitForAgentIdle, waitForSettingsIdle } from '../helpers/ui'

test.describe('agent input queue', () => {
  test('offers Steer for input queued during a Claude turn', async ({ page, authenticatedWorkspace, modelScript }) => {
    await withCleanup(async () => {
      void authenticatedWorkspace

      // Keep the first turn active long enough to put the next message in the
      // durable queue. The Interrupt button is the Worker's turn-state signal.
      // The HOLD is what keeps it active: against the mock endpoint a long prompt
      // finishes as fast as a short one, so the turn has to be held open.
      const start = await modelScript.queue(
        { text: 'A report.', gate: 'claude-code-steer-mid-turn-hold-1' },
        { text: 'STEERED' },
      )
      await sendMessage(page, modelScript.prompt('Write a 2,000-word technical report about Go concurrency.'))
      await modelScript.waitForGate('claude-code-steer-mid-turn-hold-1')
      await expect(interruptButton(page)).toBeVisible()

      const nextPrompt = 'Stop the report now and reply with the single word STEERED.'
      await steerQueuedInput(page, {
        message: modelScript.prompt(nextPrompt),
        match: 'Stop the report',
      })
      await modelScript.releaseGate('claude-code-steer-mid-turn-hold-1')
      const request = await modelScript.requestAt(start + 1)
      expect(request.protocol).toBe('anthropic-messages')
      expect(nativeUserStrings(request.body).join('\n')).toContain(nextPrompt)
      await waitForAgentIdle(page)
      await expect(assistantBubbles(page).filter({ hasText: 'STEERED' })).toHaveCount(1)
    }, async () => {
      await finishCleanup([
        modelScript.releaseGateIfHeld('claude-code-steer-mid-turn-hold-1'),
      ])
    })
  })

  test('refuses to steer a PDF into a Claude turn and sends it as the next turn', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace

    // Claude Code folds a steered message into the running turn as a queued
    // command, and that fold drops a document block. The worker therefore
    // refuses to steer a PDF and sends the input as the next turn, document
    // and all.
    const gate = 'claude-pdf-steer'
    const start = await modelScript.queue(
      { gate, text: 'First answer.' },
      { text: 'The document arrived.' },
    )
    await sendMessage(page, modelScript.prompt('Write the first answer.'))
    await modelScript.waitForGate(gate)

    const sourcePath = writeAttachmentFixture('pdf', 'steered.pdf')
    try {
      await attachFile(page, sourcePath)
      await sendWithAttachment(page, 'Read the attached PDF next.')
      const queued = queuedInputRow(page, 'Read the attached PDF')
      await expect(queued).toBeVisible()
      await steerButton(queued).click()
      // The refusal states the provider's reason.
      await expectToastRecorded(page, 'a steered turn of Claude Code keeps text and images only, so "steered.pdf" goes in the next turn')
      expect((await modelScript.status()).requests.some(request => request.stepIndex === start + 1)).toBe(false)
    }
    finally {
      await modelScript.releaseGate(gate)
    }

    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    const second = await modelScript.requestAt(start + 1)
    expect(second.protocol).toBe('anthropic-messages')
    expectNativePdfPart(second, readFileSync(sourcePath))
    expect(nativeUserStrings(second.body).join('\n')).toContain('Read the attached PDF next.')
  })
})

claudeTest('delivers steering to the actual native tool turn before its single turn end', async ({ native }) => {
  await chooseSettingsOption(native.page, 'permissionMode-bypassPermissions')
  await waitForSettingsIdle(native.page)
  // Claude Code streams no output of a running shell command. Its `tool_progress`
  // frame carries the elapsed time alone, so the first output reaches the
  // transcript only with the tool result, after the steer. The helper still
  // proves that the next native request read both outputs of the command.
  await exerciseSteerAfterTool(native, { expectDisplayedOutput: false })
})

claudeTest('keeps the turn active while a steer that waited at the turn end runs', async ({ native }) => {
  const { page, modelScript } = native
  const firstGate = 'claude-first-answer'
  const steerGate = 'claude-steered-answer'
  await withCleanup(async () => {
    const start = await modelScript.queue(
      { text: 'A report.', gate: firstGate },
      { text: 'STEERED', gate: steerGate },
      { text: 'THIRD_ANSWER' },
    )
    await sendMessage(page, modelScript.prompt('Write the report.'))
    await modelScript.waitForGate(firstGate)
    await steerQueuedInput(page, {
      message: modelScript.prompt('Reply STEERED'),
      match: 'Reply STEERED',
    })
    await modelScript.releaseGate(firstGate)
    await expect(assistantBubbles(page).filter({ hasText: 'A report.' })).toHaveCount(1)
    await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(1)
    await modelScript.waitForGate(steerGate)
    await expect(interruptButton(page)).toBeVisible()
    await sendMessage(page, modelScript.prompt('Deliver the third prompt.'))
    await expect(queuedInputRow(page, 'Deliver the third prompt.')).toBeVisible()
    expect((await modelScript.status()).requests.some(request => request.stepIndex === start + 2)).toBe(false)
    await modelScript.releaseGate(steerGate)
    await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)
    await expect(assistantBubbles(page).filter({ hasText: 'STEERED' })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: 'THIRD_ANSWER' })).toHaveCount(1)
    await expect(queuedInputRow(page, 'Deliver the third prompt.')).toHaveCount(0)
  }, async () => {
    await finishCleanup([
      modelScript.releaseGateIfHeld(firstGate),
      modelScript.releaseGateIfHeld(steerGate),
    ])
  })
})
