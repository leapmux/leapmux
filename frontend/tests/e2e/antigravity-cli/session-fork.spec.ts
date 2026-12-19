import { antigravityTest } from '../antigravity-fixtures'
import { exerciseForkDirectory } from '../helpers/forkDirectory'
import { exerciseNativeFork } from '../helpers/nativeFork'

antigravityTest('forks conversation history into an isolated native session', async ({ native }) => {
  await exerciseNativeFork(native)
})

for (const destination of ['same', 'existing', 'worktree'] as const) {
  antigravityTest(`checks the fork directory before and after restart for ${destination}`, async ({ native }) => {
    await exerciseForkDirectory(native, destination, true)
  })
}
