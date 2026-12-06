import { claudeTest } from '../claude-fixtures'
import { exerciseArtifactPublication } from '../helpers/artifactPublication'

claudeTest('publishes, retries, revises, and reads artifacts through the scoped CLI', async ({ native }) => {
  await exerciseArtifactPublication(native)
})
