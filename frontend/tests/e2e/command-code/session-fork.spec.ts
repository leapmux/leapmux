import { commandCodeTest } from '../command-code-fixtures'
import { forkTests } from '../helpers/forkDirectory'

for (const { title, run } of forkTests('command-code')) {
  commandCodeTest(title, async ({ native }) => run(native))
}
