import { devinTest } from '../devin-fixtures'
import { exerciseShellToolExecution } from '../helpers/nativeToolExecution'
import { applyPermissionPreset } from '../helpers/ui'

devinTest('proves calculated native stdout and failed stderr reach the next turn', async ({ native }) => {
  await applyPermissionPreset(native.page, 'bypass')
  await exerciseShellToolExecution(native)
})
