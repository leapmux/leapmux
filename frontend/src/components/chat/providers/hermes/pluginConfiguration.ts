import type { ProviderConfigurationCapability } from '../capabilities'
import { OPTION_ID_PERMISSION_MODE } from '../../settingsGroups'

export const hermesConfiguration: ProviderConfigurationCapability = {
  triggerModeGroupKey: OPTION_ID_PERMISSION_MODE,
  // The gateway stores every file in the home of the profile. A file that the model
  // cannot read itself stays available to the tools of the agent.
  attachments: {
    text: true,
    image: true,
    pdf: true,
    audio: true,
    binary: true,
  },
}
