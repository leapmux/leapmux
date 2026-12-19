import { forkTests } from '../helpers/forkDirectory'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'
import { authenticatedAgentWorkspace } from '../helpers/workspace'
import { opencodeTest } from '../opencode-fixtures'
import { OPENCODE_AGENT } from './scenarios'

opencodeTest.use({
  providerWorkspace: authenticatedAgentWorkspace({ ...OPENCODE_AGENT, workingDir: gitRepositoryWorkingDir }),
})

for (const { title, run } of forkTests('opencode')) {
  opencodeTest(title, async ({ native }) => run(native))
}
