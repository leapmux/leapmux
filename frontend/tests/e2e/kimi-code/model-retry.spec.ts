import { kimiTest } from '../kimi-fixtures'
import { exerciseKimiModelRetry } from './scenarios'

kimiTest('shows the resolved retry without the withdrawn partial answer, live and after a reload', async ({ native }) => {
  await exerciseKimiModelRetry(native)
})
