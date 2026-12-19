import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'scheduled-quota')
})
