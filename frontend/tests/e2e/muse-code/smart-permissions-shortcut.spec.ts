/**
 * The Smart shortcut selects Muse's Auto-review: the onRequest approval mode on the
 * :auto-review permission profile. Before a person sees an approval, the model of that
 * profile judges it through a `muse.submit_approval_assessment` call. It can approve the
 * action, refuse it, or escalate it to a person. Every other mode runs on :ask-me, so
 * only Smart sends a review request to the mock.
 *
 * The transcript shows each verdict as an auto-review row, also after a reload.
 */
import type { Page } from '@playwright/test'
import type { MuseVerdictRow } from './verdictRow'
import { existsSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { expectNoNativeControl } from '../helpers/nativeControlObservation'
import { expectNoUnrenderedRow } from '../helpers/nativeConversation'
import { createNativePermissionFileWrite, exerciseNativePermissionDecision } from '../helpers/nativePermission'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { nativeToolResultContent } from '../helpers/nativeToolResult'
import { applyPermissionPreset, expectNoControlBanner, expectPermissionShortcuts, expectSettingsOptionChosen, waitForSettingsHydrated } from '../helpers/ui'
import { museTest } from '../muse-fixtures'
import { MUSE_AUTO_REVIEW_MODE, museReviewRule } from './autoReview'
import { expectVerdictRow } from './verdictRow'

async function reloadTranscript(page: Page): Promise<void> {
  await page.reload()
  await waitForSettingsHydrated(page, 'permissionMode')
}

museTest('approves a write through Muse auto-review and keeps the preset after reload', async ({ native }) => {
  const { page, modelScript } = native
  const rule = 'muse-auto-review-approves'
  await modelScript.rule(museReviewRule(rule, { outcome: 'approve', rationale: 'The user asked for this reversible fixture write.' }))
  await waitForSettingsHydrated(page, 'permissionMode')
  await applyPermissionPreset(page, 'smart')
  const approved: MuseVerdictRow[] = []
  for (const reload of [false, true]) {
    if (reload)
      await reloadTranscript(page)
    // The row of the approval before the reload stays.
    for (const verdict of approved)
      await expectVerdictRow(page, verdict)
    await expectSettingsOptionChosen(page, MUSE_AUTO_REVIEW_MODE)
    await expectPermissionShortcuts(page, { smart: 'disabled', bypass: 'offered' })
    const operation = await createNativePermissionFileWrite(native, {
      fileName: `muse-auto-review-approved-${Number(reload)}.txt`,
      callId: `muse-auto-review-approved-${Number(reload)}`,
      outputPrefix: `MUSE_AUTO_REVIEW_APPROVED_${Number(reload)}_`,
    })
    const reviews = (await modelScript.status()).ruleMatches[rule] ?? 0
    await expectNoNativeControl(native, {
      testId: 'control-banner',
      relatedProof: async () => {
        await operation.beforeDecision()
        const { resultRequest } = await runNativeToolTurn(native, {
          toolCalls: [operation.toolCall],
          prompt: 'Run the scripted write that the reviewer approves.',
          answer: 'The reviewer approved the write.',
          permissions: 'none',
        })
        await operation.nativeProof(resultRequest)
      },
    })
    // Muse asks its reviewer once for each approval.
    expect((await modelScript.status()).ruleMatches[rule]).toBe(reviews + 1)
    await expectNoControlBanner(page)
    const verdict: MuseVerdictRow = { toolCall: operation.toolCall, outcome: 'approved', title: 'Auto-review approved' }
    await expectVerdictRow(page, verdict)
    approved.push(verdict)
    // The review frames of Muse leave no row that the chat cannot draw.
    await expectNoUnrenderedRow(page)
  }
})

museTest('refuses a write through Muse auto-review without asking', async ({ native }) => {
  const { page, modelScript } = native
  const rule = 'muse-auto-review-refuses'
  const rationale = 'The fixture write is not authorized.'
  await modelScript.rule(museReviewRule(rule, { outcome: 'refuse', rationale }))
  await waitForSettingsHydrated(page, 'permissionMode')
  await applyPermissionPreset(page, 'smart')
  await expectSettingsOptionChosen(page, MUSE_AUTO_REVIEW_MODE)
  const agent = await currentNativeAgent(native)
  const callId = 'muse-auto-review-refused'
  const operation = await createNativePermissionFileWrite(native, {
    fileName: 'muse-auto-review-refused.txt',
    callId,
    outputPrefix: 'MUSE_AUTO_REVIEW_REFUSED_',
  })
  await expectNoNativeControl(native, {
    testId: 'control-banner',
    relatedProof: async () => {
      const { resultRequest } = await runNativeToolTurn(native, {
        toolCalls: [operation.toolCall],
        prompt: 'Run the scripted write that the reviewer refuses.',
        answer: 'The reviewer refused the write.',
        permissions: 'none',
      })
      expect(String(nativeToolResultContent(resultRequest, callId))).toContain(`Auto-review refused this action: ${rationale}`)
    },
  })
  expect((await modelScript.status()).ruleMatches[rule]).toBe(1)
  expect(existsSync(join(agent.workingDir, 'muse-auto-review-refused.txt'))).toBe(false)
  // No approval frame of Muse states the rationale of a refusal, so the row omits it.
  const verdict: MuseVerdictRow = { toolCall: operation.toolCall, outcome: 'denied', title: 'Auto-review denied' }
  await expectVerdictRow(page, verdict)
  await expectNoUnrenderedRow(page)
  await reloadTranscript(page)
  await expectVerdictRow(page, verdict)
  await expectNoUnrenderedRow(page)
})

museTest('asks about a write that Muse auto-review escalates, with the reason of the reviewer', async ({ native }) => {
  const { page, modelScript } = native
  const rule = 'muse-auto-review-escalates'
  const rationale = 'The reviewer cannot tell whether the user wants this write.'
  await modelScript.rule(museReviewRule(rule, { outcome: 'escalate', rationale }))
  await waitForSettingsHydrated(page, 'permissionMode')
  await applyPermissionPreset(page, 'smart')
  await expectSettingsOptionChosen(page, MUSE_AUTO_REVIEW_MODE)
  const operation = await createNativePermissionFileWrite(native, {
    fileName: 'muse-auto-review-escalated.txt',
    callId: 'muse-auto-review-escalated',
    outputPrefix: 'MUSE_AUTO_REVIEW_ESCALATED_',
  })
  const verdict: MuseVerdictRow = {
    toolCall: operation.toolCall,
    outcome: 'escalated',
    title: 'Auto-review asked for your approval',
    rationale,
  }
  await exerciseNativePermissionDecision(native, {
    toolCall: operation.toolCall,
    decision: 'allow',
    beforeDecision: async (banner) => {
      // Muse shows the first sentence of the rationale of the reviewer to the person.
      await expect(banner).toContainText(rationale)
      // The row of the escalation precedes the banner that asks the person.
      await expectVerdictRow(page, verdict)
      await operation.beforeDecision()
    },
    nativeProof: operation.nativeProof,
  })
  expect((await modelScript.status()).ruleMatches[rule]).toBe(1)
  await expectVerdictRow(page, verdict)
  await expectNoUnrenderedRow(page)
  await reloadTranscript(page)
  await expectVerdictRow(page, verdict)
  await expectNoUnrenderedRow(page)
})
