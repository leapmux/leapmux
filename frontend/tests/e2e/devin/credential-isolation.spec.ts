import { join } from 'node:path'
import { devinTest } from '../devin-fixtures'
import { MODEL_KEY } from '../helpers/mockAgentEnvironment'
import { exerciseCredentialIsolation } from '../helpers/nativeCredentialIsolation'

devinTest('loads private native configuration and calls only the suite mock', async ({ native, leapmuxServer }) => {
  const environment = leapmuxServer.agentEnv
  const dataDirectory = join(environment.XDG_DATA_HOME!, 'devin')
  const configDirectory = join(environment.XDG_CONFIG_HOME!, 'devin')
  await exerciseCredentialIsolation(native, {
    configurationFiles: [
      join(dataDirectory, 'credentials.toml'),
      join(configDirectory, 'config.json'),
    ],
    privateDirectories: [dataDirectory, configDirectory],
    expectedCredential: MODEL_KEY,
  })
})
