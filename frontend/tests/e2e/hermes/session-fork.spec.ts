import { forkTests } from '../helpers/forkDirectory'
import { hermesTest } from '../hermes-fixtures'

for (const { title, run } of forkTests('hermes')) {
  hermesTest(title, async ({ native }) => run(native))
}
