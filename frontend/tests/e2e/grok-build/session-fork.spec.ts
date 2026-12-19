import { grokTest } from '../grok-fixtures'
import { forkTests } from '../helpers/forkDirectory'

for (const { title, run } of forkTests('grok-build')) {
  grokTest(title, async ({ native }) => run(native))
}
