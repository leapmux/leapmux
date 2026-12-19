import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { attachFile, sendWithAttachment, writeAttachmentFixture } from '../helpers/attachments'
import { withCleanup } from '../helpers/cleanup'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { exerciseSteerAfterTool } from '../helpers/nativeToolSteering'
import { bashToolCall } from '../helpers/providerToolCalls'
import { printfMarkerCommand } from '../helpers/shellArguments'
import { expectSteerAccepted, queuedInputRow, steerButton } from '../helpers/steer'
import { assistantBubbles, sendMessage, userBubbles, waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('delivers steering to the current native turn before its real command ends', async ({ native }) => {
  // Hermes sends the output of a foreground command only with its result.
  await exerciseSteerAfterTool(native, { expectDisplayedOutput: false })
})

// A message to a running turn carries text only, so the text states the file that LeapMux saved.
hermesTest('steers the path of a saved image into the same native turn', async ({ native }) => {
  const { page, modelScript } = native
  const gate = 'hermes-image-steer'
  const message = 'Also inspect the image that I attached.'
  const answer = 'I read the path of the image.'
  const start = await modelScript.queue(
    {
      gate,
      toolCalls: [
        bashToolCall(native.provider, 'image-steer-shell', printfMarkerCommand('STEERREADY-', 42)),
      ],
    },
    { text: answer },
  )
  await sendMessage(page, modelScript.prompt('Run the scripted shell command, then reply.'))
  await modelScript.waitForGate(gate)
  const attachment = writeAttachmentFixture('image', 'hermes-steer.png')
  await withCleanup(async () => {
    await attachFile(page, attachment)
    await sendWithAttachment(page, message)
    const queued = queuedInputRow(page, message)
    await expect(queued).toBeVisible()
    await steerButton(queued).click()
    await expectSteerAccepted(page, queued)
  }, async () => {
    await modelScript.releaseGateIfHeld(gate)
  })
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  const root = join((await currentNativeAgent(native)).workingDir, '.leapmux', 'uploads', 'steer-images')
  const batches = readdirSync(root)
  expect(batches).toHaveLength(1)
  const path = join(root, batches[0]!, 'hermes-steer.png')
  expect(readFileSync(path)).toEqual(readFileSync(attachment))
  const text = nativeModelContextText(await modelScript.requestAt(start + 1))
  expect(text).toContain(message)
  expect(text).toContain(path)
  await expect(queuedInputRow(page, message)).toHaveCount(0)
  await expect(userBubbles(page).filter({ hasText: 'hermes-steer.png' })).toHaveCount(1)
  await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
  await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(1)
})
