import { devinTest } from '../devin-fixtures'
import { exerciseTokenProgress } from '../helpers/generationProgress'

devinTest('proves the live native generation counter', async ({ native }) => {
  await exerciseTokenProgress(native, { supported: true })
})
