import { geminiTest } from '../gemini-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

geminiTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
