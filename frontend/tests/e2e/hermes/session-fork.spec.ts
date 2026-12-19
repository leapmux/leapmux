import { exerciseForkDirectory } from '../helpers/forkDirectory'
import { exerciseNativeFork } from '../helpers/nativeFork'
import { hermesTest } from '../hermes-fixtures'

hermesTest('copies the native conversation into a separate session', async ({ native }) => {
  await exerciseNativeFork(native)
})

for (const destination of ['same', 'existing', 'worktree'] as const) {
  hermesTest(`checks the fork directory before and after restart for ${destination}`, async ({ native }) => {
    await exerciseForkDirectory(native, destination, true)
  })
}
