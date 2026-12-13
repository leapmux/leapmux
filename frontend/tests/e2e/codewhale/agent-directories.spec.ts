import { codewhaleTest } from '../codewhale-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

codewhaleTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
