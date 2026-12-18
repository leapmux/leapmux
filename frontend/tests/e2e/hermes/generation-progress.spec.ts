import { exerciseTokenProgress } from '../helpers/generationProgress'
import { hermesTest } from '../hermes-fixtures'

hermesTest('counts advancing native model chunks and retains their completed output', async ({ native }) => {
  await exerciseTokenProgress(native, { supported: true })
})
