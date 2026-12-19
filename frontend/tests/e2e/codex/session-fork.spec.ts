import { codexTest } from '../codex-fixtures'
import { forkTests } from '../helpers/forkDirectory'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'
import { authenticatedAgentWorkspace } from '../helpers/workspace'
import { CODEX_AGENT } from './scenarios'

codexTest.use({
  providerWorkspace: authenticatedAgentWorkspace({ ...CODEX_AGENT, workingDir: gitRepositoryWorkingDir }),
})

for (const { title, run } of forkTests('codex')) {
  codexTest(title, async ({ native }) => run(native))
}
