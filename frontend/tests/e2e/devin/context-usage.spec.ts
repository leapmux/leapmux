import { devinTest } from '../devin-fixtures'
import { exerciseContextUsage } from '../helpers/contextUsage'

devinTest('reports model usage in the agent info card', async ({ native }) => {
  await exerciseContextUsage(native)
})
