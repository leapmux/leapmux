import { devinTest } from '../devin-fixtures'
import { exerciseDevinCompaction, exerciseFailedDevinCompaction } from './compactionScenario'

devinTest('compacts the native context on request and holds the next message until its end', async ({ native }) => {
  await exerciseDevinCompaction(native)
})

devinTest('keeps the session usable after a native summary fails', async ({ native }) => {
  await exerciseFailedDevinCompaction(native)
})
