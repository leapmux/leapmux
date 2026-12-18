import { exerciseFileToolExecution } from '../helpers/nativeToolExecution'
import { hermesTest } from '../hermes-fixtures'

hermesTest('reads and changes actual file bytes through native tools', async ({ native }) => {
  await exerciseFileToolExecution(native)
})
