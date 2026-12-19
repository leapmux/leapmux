import { forkTests } from '../helpers/forkDirectory'
import { museTest } from '../muse-fixtures'

for (const { title, run } of forkTests('muse-code')) {
  museTest(title, async ({ native }) => run(native))
}
