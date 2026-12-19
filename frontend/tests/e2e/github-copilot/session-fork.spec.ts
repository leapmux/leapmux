import { copilotTest } from '../copilot-fixtures'
import { forkTests } from '../helpers/forkDirectory'

for (const { title, run } of forkTests('github-copilot')) {
  copilotTest(title, async ({ native }) => run(native))
}
