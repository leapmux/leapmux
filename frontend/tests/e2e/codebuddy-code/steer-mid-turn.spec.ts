import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { codebuddyTest } from '../codebuddy-fixtures'
import { attachFile, sendWithAttachment, writeAttachmentFixture } from '../helpers/attachments'
import { withCleanup } from '../helpers/cleanup'
import { lastUserText } from '../helpers/mockModelScript'
import { exerciseSteerBeforeTool } from '../helpers/nativeToolSteering'
import { bashToolCall } from '../helpers/providerToolCalls'
import { expectSteerAccepted, queuedInputRow, steerButton } from '../helpers/steer'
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
})
