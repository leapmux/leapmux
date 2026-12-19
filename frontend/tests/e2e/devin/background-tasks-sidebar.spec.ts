import { devinTest } from '../devin-fixtures'
import { exerciseHeldChildRow } from '../helpers/subagentRegistry'
import { applyPermissionPreset } from '../helpers/ui'

devinTest('keeps the actual native background task row through completion and reload', async ({ page, native }) => {
  await applyPermissionPreset(page, 'bypass')
  await exerciseHeldChildRow(native)
})
