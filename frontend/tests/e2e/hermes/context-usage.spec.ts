import { exerciseContextUsage } from '../helpers/contextUsage'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows the actual native context use', async ({ native }) => {
  await exerciseContextUsage(native)
})
