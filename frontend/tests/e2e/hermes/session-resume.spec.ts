import { exerciseSessionResume } from '../helpers/nativeLifecycle'
import { exerciseWorkerRestart } from '../helpers/nativeWorkerRestart'
import { hermesProcessTest, hermesTest } from '../hermes-fixtures'

hermesTest('reopens a native session and restores its stored Worker transcript', async ({ native }) => {
  await exerciseSessionResume(native)
})

for (const restart of ['worker', 'hub-and-worker'] as const) {
  hermesProcessTest(`retains native context and transcript after a ${restart} restart`, async ({ native, separateHubWorker }) => {
    await exerciseWorkerRestart(native, separateHubWorker, restart)
  })
}
