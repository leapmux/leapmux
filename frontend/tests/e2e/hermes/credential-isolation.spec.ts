import { join } from 'node:path'
import { MOCK_MODELS, MODEL_KEY } from '../helpers/mockAgentEnvironment'
import { exerciseCredentialIsolation } from '../helpers/nativeCredentialIsolation'
import { hermesTest } from '../hermes-fixtures'

hermesTest('uses a private native home and the exact mock credential', async ({ native, leapmuxServer }) => {
  const home = leapmuxServer.agentEnv.HERMES_HOME
  if (!home)
    throw new Error('The private Hermes home is absent.')
  await exerciseCredentialIsolation(native, {
    privateDirectories: [home],
    expectedCredential: MODEL_KEY,
    configurationFiles: [
      join(home, 'config.yaml'),
    ],
    configurationMarkers: ['adopt_external_logins', MOCK_MODELS.hermes],
  })
})
