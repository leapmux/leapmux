import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
