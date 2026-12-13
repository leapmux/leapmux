import type { ProviderConfigurationCapability } from '../capabilities'
import { CLINE_PERMISSION_MODE } from '~/generated/contracts/cline-protocol'
import { buildPlanMode } from '../../settingsGroups'

/** The complete Cline configuration channel, separate from registration. */
export const clineConfiguration: ProviderConfigurationCapability = {
  // Cline reads text files through userFiles. The Worker puts PDF paths in the prompt.
  attachments: {
    text: true,
    image: true,
    pdf: true,
    audio: false,
    binary: false,
  },
  // Plan, Act and Auto-approve share the permission-mode axis, and Plan is the plan
  // toggle's value, as it is for Claude and Kimi Code.
  triggerModeGroupKey: 'permissionMode',
  planMode: buildPlanMode('permissionMode', CLINE_PERMISSION_MODE.Plan, CLINE_PERMISSION_MODE.Act),
}
