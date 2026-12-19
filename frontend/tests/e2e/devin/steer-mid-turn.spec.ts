import { devinTest } from '../devin-fixtures'
import { exerciseSteerBeforeTool, exerciseSteerDuringText } from '../helpers/nativeToolSteering'
import { applyPermissionPreset } from '../helpers/ui'

devinTest('steers a queued message into the active turn', async ({ native }) => {
  await applyPermissionPreset(native.page, 'bypass')
  await exerciseSteerBeforeTool(native)
})

// Devin ends the answer that streams, keeps its text, and reads the steer.
devinTest('places a steer after the text that precedes it', async ({ native }) => {
  await exerciseSteerDuringText(native, { answer: 'preempt' })
})
