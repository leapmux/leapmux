import { exerciseShellToolExecution } from '../helpers/nativeToolExecution'
import { hermesTest } from '../hermes-fixtures'

hermesTest('runs native commands and preserves their output and nonzero exit codes', async ({ native }) => {
  await exerciseShellToolExecution(native)
})
