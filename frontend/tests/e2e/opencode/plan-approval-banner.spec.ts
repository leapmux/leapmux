import { opencodeTest } from '../opencode-fixtures'
import { exerciseOpenCodeReadOnlyPlan } from './readOnlyPlan'

opencodeTest('completes a native read-only plan without a dedicated approval banner', async ({ native }) => {
  await exerciseOpenCodeReadOnlyPlan(native)
})
