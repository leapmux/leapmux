import { copilotTest } from '../copilot-fixtures'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { chooseSettingsOption } from '../helpers/ui'

copilotTest('keeps a thought before its answer after reload', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${MOCK_MODELS.copilotReasoning}`)
  await exerciseThinkingRows(native)
})

copilotTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await chooseSettingsOption(native.page, `model-${MOCK_MODELS.copilotReasoning}`)
  await exerciseCompletedMessageRows(native)
})
