import { expectNoPlanReview } from '../helpers/unsupportedPlanMode'
import { hermesTest } from '../hermes-fixtures'
import { exerciseHermesPlan } from './planScenario'

// Hermes writes its plan into a file and ends the turn. No request of its protocol asks the user to approve the plan.
hermesTest('ends a real native plan without a plan review request', async ({ native }) => {
  await expectNoPlanReview(native, {
    relatedProof: async () => { await exerciseHermesPlan(native) },
  })
})
