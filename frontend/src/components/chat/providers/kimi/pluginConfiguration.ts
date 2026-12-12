import type { ProviderConfigurationCapability } from '../capabilities'
import { KIMI_DEFAULT_MODE, KIMI_MODE } from '~/generated/contracts/kimi-protocol'
import { buildPlanMode } from '../../settingsGroups'

/** The complete Kimi Code configuration channel, separate from registration. */
export const kimiConfiguration: ProviderConfigurationCapability = {
  // The Worker sends text and PDF paths in the prompt and checks image support against the model.
  attachments: {
    text: true,
    image: true,
    pdf: true,
    audio: false,
    binary: false,
  },
  // Plan mode is one value of the permission-mode axis, as it is for Claude and ZCode.
  triggerModeGroupKey: 'permissionMode',
  planMode: buildPlanMode('permissionMode', KIMI_MODE.Plan, KIMI_DEFAULT_MODE),
  // A subagent's tab sends it messages, which the server runs as its next turn.
  supportsSubagentSend: true,
}
