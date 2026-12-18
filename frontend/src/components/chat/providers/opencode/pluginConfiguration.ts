import type { ProviderConfigurationCapability } from '../capabilities'
import { OPENCODE_NATIVE_AUDIO_MIME, OPENCODE_NATIVE_VIDEO_MIME } from '~/generated/contracts/opencode-native-protocol'

export const openCodeConfiguration: ProviderConfigurationCapability = {
  attachments: {
    text: true,
    image: true,
    pdf: true,
    // The Worker also requires the selected native model to list audio input.
    audio: [...OPENCODE_NATIVE_AUDIO_MIME],
    // Video files only: OpenCode leaves any other binary file out of the model request. The Worker also requires the
    // selected native model to list video input.
    binary: [...OPENCODE_NATIVE_VIDEO_MIME],
  },
  triggerModeGroupKey: 'primaryAgent',
  planMode: {
    groupKey: 'primaryAgent',
    currentMode: agent => agent.optionValues?.primaryAgent ?? 'build',
    planValue: 'plan',
    defaultValue: 'build',
  },
  supportsSubagentSend: true,
}
