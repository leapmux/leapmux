import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { exerciseForkDirectory } from '../helpers/forkDirectory'
import { exerciseNativeFork } from '../helpers/nativeFork'

deepseekHarnessTest('forks conversation history into an isolated native session', async ({ native }) => {
  await exerciseNativeFork(native)
})

for (const destination of ['same', 'existing', 'worktree'] as const) {
  deepseekHarnessTest(`checks the fork directory before and after restart for ${destination}`, async ({ native }) => {
    await exerciseForkDirectory(native, destination, true)
  })
}
