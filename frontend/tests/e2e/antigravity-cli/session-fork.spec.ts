import { antigravityTest } from '../antigravity-fixtures'
import { forkTests } from '../helpers/forkDirectory'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'
import { authenticatedAgentWorkspace } from '../helpers/workspace'
import { ANTIGRAVITY_AGENT } from './scenarios'

antigravityTest.use({
  providerWorkspace: authenticatedAgentWorkspace({ ...ANTIGRAVITY_AGENT, workingDir: gitRepositoryWorkingDir }),
})

for (const { title, run } of forkTests('antigravity-cli')) {
  antigravityTest(title, async ({ native }) => run(native))
}
