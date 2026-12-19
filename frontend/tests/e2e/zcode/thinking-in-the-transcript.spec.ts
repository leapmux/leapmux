import { expect } from '@playwright/test'
import { withCleanup } from '../helpers/cleanup'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { bandRows, sendMessage, visibleOnly, waitForAgentIdle } from '../helpers/ui'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('keeps a thought before its answer after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

zcodeTest('shows reasoning before the first answer chunk and replaces the preview on completion', async ({ native }) => {
  const { page, modelScript } = native
  const gate = 'live-reasoning'
  const reasoning = 'I check the two inputs before choosing a result.'
  const answer = 'The inputs agree.'
  await withCleanup(async () => {
    await modelScript.queue({
      reasoning,
      text: answer,
      stream: {
        chunkChars: reasoning.length,
        delayMs: 0,
        gates: [
          { afterChunk: 1, name: gate },
        ],
      },
    })
    await sendMessage(page, modelScript.prompt('Compare the two inputs.'))
    await modelScript.waitForGate(gate)
    await expect(visibleOnly(page.getByTestId('live-reasoning'))).toContainText(reasoning)
    await modelScript.releaseGate(gate)
    await waitForAgentIdle(page)
    await expect(visibleOnly(page.getByTestId('live-reasoning'))).toHaveCount(0)
    await expect(bandRows(page, 'thought').filter({ hasText: reasoning })).toHaveCount(1)
    await expect(bandRows(page, 'text').filter({ hasText: answer })).toHaveCount(1)
  }, async () => { await modelScript.releaseGateIfHeld(gate) })
})
