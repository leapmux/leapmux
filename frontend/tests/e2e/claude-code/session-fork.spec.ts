import { claudeTest } from '../claude-fixtures'
import { forkTests } from '../helpers/forkDirectory'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'
import { authenticatedAgentWorkspace } from '../helpers/workspace'
import { CLAUDE_AGENT } from './scenarios'

claudeTest.use({
  providerWorkspace: authenticatedAgentWorkspace({ ...CLAUDE_AGENT, workingDir: gitRepositoryWorkingDir }),
})

for (const { title, run } of forkTests('claude-code')) {
  claudeTest(title, async ({ native }) => run(native))
}
