import { DEVIN_CONFIG, DEVIN_DEFAULT_MODE, DEVIN_MODE } from '~/generated/contracts/devin-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { registerACPProvider } from '../acp/registerACPProvider'
import { devinAgentTurnEnd } from './classification'
import { devinOutputFilePaths } from './extractors/outputFilePaths'
import { devinToolCallAdapter } from './extractors/toolCall'
import { devinNativeNotifications } from './notification'

registerACPProvider({
  provider: AgentProvider.DEVIN,
  toolCallAdapter: devinToolCallAdapter,
  outputFilePaths: devinOutputFilePaths,
  defaultPermissionMode: DEVIN_DEFAULT_MODE,
  planValue: DEVIN_MODE.Plan,
  effortGroupKey: DEVIN_CONFIG.ThoughtLevel,
  agentTurnEnd: devinAgentTurnEnd,
  nativeNotifications: devinNativeNotifications,
  attachments: {
    text: true,
    image: true,
    // Devin reads no PDF document. The Worker saves the file and gives Devin its path.
    pdf: true,
    audio: false,
    binary: false,
  },
})
