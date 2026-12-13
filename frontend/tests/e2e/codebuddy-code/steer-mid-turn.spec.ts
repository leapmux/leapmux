import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { codebuddyTest } from '../codebuddy-fixtures'
import { expectNativeAttachmentProof } from '../helpers/attachmentModelProbe'
import { attachFile, sendWithAttachment, writeAttachmentFixture } from '../helpers/attachments'
import { withCleanup } from '../helpers/cleanup'
import { lastUserText } from '../helpers/mockModelScript'
import { exerciseSteerBeforeTool } from '../helpers/nativeToolSteering'
import { bashToolCall } from '../helpers/providerToolCalls'
import { expectSteerAccepted, queuedInputRow, steerButton } from '../helpers/steer'
import { getRecordedToasts } from '../helpers/toast'
import { assistantBubbles, sendMessage, userBubbles, waitForAgentIdle } from '../helpers/ui'

codebuddyTest.describe('CodeBuddy Code steering', () => {
  codebuddyTest('steers queued text into the active native turn', async ({ native }) => {
    const steered = await exerciseSteerBeforeTool(native)
    // CodeBuddy drains a steered message from its message queue into the request after the tool step.
    expect(steered.protocol).toBe('openai-chat-completions')
    expect(JSON.stringify(steered.body)).toContain('message-queue')
  })

  codebuddyTest('steers the saved image path into the same native turn', async ({ authenticatedCodebuddyWorkspace, page, modelScript }) => {
    const gate = 'codebuddy-image-steer'
    const start = await modelScript.queue(
      {
        gate,
        toolCalls: [
          bashToolCall(AgentProvider.CODEBUDDY, 'image-steer-shell', 'printf codebuddy-steer-ready'),
        ],
      },
      { text: 'I saw the queued image.' },
    )
    await sendMessage(page, modelScript.prompt('Run the scripted shell command, then reply.'))
    await modelScript.waitForGate(gate)

    const attachment = writeAttachmentFixture('image', 'codebuddy-steer.png')
    await withCleanup(async () => {
      await attachFile(page, attachment)
      await sendWithAttachment(page, 'Also inspect the image I attached.')
      const queued = queuedInputRow(page, 'Also inspect the image')
      await expect(queued).toBeVisible()
      await steerButton(queued).click()
      await expectSteerAccepted(page, queued)
    }, async () => { await modelScript.releaseGateIfHeld(gate) })

    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    const continuation = await modelScript.requestAt(start + 1)
    expect(continuation.protocol).toBe('openai-chat-completions')
    const root = join(authenticatedCodebuddyWorkspace.workingDir, '.leapmux', 'uploads', 'steer-images')
    const batches = readdirSync(root)
    expect(batches).toHaveLength(1)
    const path = join(root, batches[0]!, 'codebuddy-steer.png')
    const text = lastUserText(continuation.protocol, continuation.body)
    expect(text).toContain('Also inspect the image I attached.')
    expect(text).toContain(path)
    expect(readFileSync(path)).toEqual(readFileSync(attachment))
    await expect(queuedInputRow(page, 'Also inspect the image')).toHaveCount(0)
    await expect(userBubbles(page).filter({ hasText: 'codebuddy-steer.png' })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: 'I saw the queued image.' })).toBeVisible()
    await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(1)
  })

  codebuddyTest('does not steer an attached PDF and runs it as the next turn', async ({ authenticatedCodebuddyWorkspace, page, modelScript }) => {
    void authenticatedCodebuddyWorkspace
    const gate = 'codebuddy-pdf-steer'
    const start = await modelScript.queue(
      {
        gate,
        toolCalls: [
          bashToolCall(AgentProvider.CODEBUDDY, 'pdf-steer-shell', 'printf codebuddy-steer-ready'),
        ],
      },
      { text: 'I finished the first turn.' },
      { text: 'I saw the queued PDF.' },
    )
    await sendMessage(page, modelScript.prompt('Run the scripted shell command, then reply.'))
    await modelScript.waitForGate(gate)

    const attachment = writeAttachmentFixture('pdf', 'codebuddy-steer.pdf')
    await withCleanup(async () => {
      await attachFile(page, attachment)
      await sendWithAttachment(page, 'Also inspect the PDF I attached.')
      const queued = queuedInputRow(page, 'Also inspect the PDF')
      await expect(queued).toBeVisible()
      await steerButton(queued).click()
      // CodeBuddy's steer path accepts text and saved image paths only, so the
      // worker refuses to steer a PDF. The refusal shows a danger toast, and
      // the queued item waits for the next turn.
      await expect.poll(async () => (await getRecordedToasts(page)).some(toast => toast.variant === 'danger' && toast.message.includes('steer'))).toBe(true)
      await expect(queued).toBeVisible()
    }, async () => { await modelScript.releaseGateIfHeld(gate) })

    const status = await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)

    const continuation = await modelScript.requestAt(start + 1)
    expect(continuation.protocol).toBe('openai-chat-completions')
    const continuationBody = JSON.stringify(continuation.body)
    expect(continuationBody.includes('Also inspect the PDF')).toBe(false)
    expect(continuationBody.includes('codebuddy-steer.pdf')).toBe(false)

    const nextTurn = await modelScript.requestAt(start + 2)
    expect(nextTurn.protocol).toBe('openai-chat-completions')
    expect(lastUserText(nextTurn.protocol, nextTurn.body)).toContain('Also inspect the PDF I attached.')
    await expectNativeAttachmentProof(page, status, 'pdf', attachment, { protocol: 'openai-chat-completions', stepIndex: start + 2 })
    await expect(assistantBubbles(page).filter({ hasText: 'I finished the first turn.' })).toBeVisible()
    await expect(assistantBubbles(page).filter({ hasText: 'I saw the queued PDF.' })).toBeVisible()
    await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(2)
  })
})
