import { forkTests } from '../helpers/forkDirectory'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'
import { authenticatedAgentWorkspace } from '../helpers/workspace'
import { piTest } from '../pi-fixtures'
import { PI_AGENT } from './scenarios'

piTest.use({
  providerWorkspace: authenticatedAgentWorkspace({ ...PI_AGENT, workingDir: gitRepositoryWorkingDir }),
})

for (const { title, run } of forkTests('pi')) {
  piTest(title, async ({ native }) => run(native))
}
