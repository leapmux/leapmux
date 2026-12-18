import { exerciseStopWithPendingSteer } from '../helpers/nativeToolSteering'
import { hermesTest } from '../hermes-fixtures'

hermesTest('queues a message again that the stopped turn did not read', async ({ native }) => {
  // Hermes accepts the message at once, and only its stored messages prove later that the model did not read it.
  await exerciseStopWithPendingSteer(native, { rowAt: 'acceptance' })
})
