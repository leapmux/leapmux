import { devinTest } from '../devin-fixtures'
import { exerciseModelError, nativeErrorMarker } from '../helpers/nativeModelError'

devinTest('shows the native model failure and accepts the next valid prompt', async ({ native }) => {
  await exerciseModelError(native, { queueAfterFailure: 'running' })
})

// Devin sends the request two more times when the service is not available, and ends the turn after the third failure.
devinTest('shows the failure of an unavailable service after the native retries', async ({ native }) => {
  await exerciseModelError(native, {
    queueAfterFailure: 'running',
    attempts: 3,
    error: {
      status: 503,
      code: 'unavailable',
      message: nativeErrorMarker(),
    },
  })
})
