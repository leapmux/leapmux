import { forkTests } from '../helpers/forkDirectory'
import { qoderTest } from '../qoder-fixtures'

for (const { title, run } of forkTests('qoder-cli')) {
  qoderTest(title, async ({ native }) => run(native))
}
