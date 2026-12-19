import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { forkTests } from '../helpers/forkDirectory'

for (const { title, run } of forkTests('deepseek-harness')) {
  deepseekHarnessTest(title, async ({ native }) => run(native))
}
