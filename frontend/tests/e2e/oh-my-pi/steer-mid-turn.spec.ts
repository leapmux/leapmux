import { expect } from '@playwright/test'
import { nativeModelContextText } from '../helpers/nativeScenario'
import { exerciseSteerBeforeTool, exerciseSteerDuringText } from '../helpers/nativeToolSteering'
import { ohMyPiTest } from '../ohmypi-fixtures'

/**
 * The queued input enters the same native turn after the running tool. The next native request must carry the input.
 *
 * The Worker drives `omp --mode rpc-ui` through its JSON Lines protocol.
 *
 * omp 19.6.0 moves a running bash command to the background when a steer arrives (`bash.ts`, reason "incoming
 * message"), so the steered request carries the background notice as the command's result. The command's own result
 * arrives later as a follow-up, which runs one more turn and draws a second turn divider.
 */
ohMyPiTest('steers a queued message into the active turn', async ({ native }) => {
  const steered = await exerciseSteerBeforeTool(native, {
    resultDividers: 2,
    turnsAfterSteer: [
      { text: 'The background command finished.' },
    ],
  })
  expect(nativeModelContextText(steered), 'the steer moved the command to the background').toContain('backgrounded as ')
})

ohMyPiTest('places a steer after the complete answer that precedes it', async ({ native }) => {
  await exerciseSteerDuringText(native, { answer: 'continue' })
})
