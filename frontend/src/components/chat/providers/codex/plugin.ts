import type { ProviderPlugin } from '../capabilities'
import { buildPlanMode } from '~/components/chat/settingsGroups'
import { CODEX_AUDIO_MIME, CODEX_OPTION, CODEX_OPTION_DEFAULT } from '~/generated/contracts/codex-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { registerProvider } from '../registry'
import { classifyCodexMessage } from './classification'
import { codexCompactionBoundary, codexCompactionStart, codexNotificationEntry } from './extractors/notification'
import { codexResultDivider } from './extractors/resultDivider'
import { codexExtractRow } from './extractors/row'
import { resolveCodexMessage } from './resolveMessage'
import { codexContextUsageFromNotification } from './sessionMetadata'
import { codexNeedsRequest, codexSpanRole } from './spanRole'

const codexPlugin: ProviderPlugin = {
  transcript: {
    compactionStart: codexCompactionStart,
    resolveMessage: resolveCodexMessage,
    spanRole: codexSpanRole,
    needsRequest: codexNeedsRequest,
    classify: classifyCodexMessage,
    extractRow: codexExtractRow,
    extractDivider: codexResultDivider,
    notificationEntry: codexNotificationEntry,
  },
  session: {
    contextUsageFromMessage: codexContextUsageFromNotification,
    compactionBoundaryFromMessage: codexCompactionBoundary,
  },
  configuration: {
    // Seed a new Codex agent with its default collaboration mode only. Do not seed
    // permission_profile here: it belongs to Codex's permission presets, so sending it on
    // every launch would look like an explicit user override and suppress preferred
    // permissions (Smart / Bypass). The Worker defaults permission_profile when unset.
    defaultProviderOptions: {
      [CODEX_OPTION.CollaborationMode]: CODEX_OPTION_DEFAULT.CollaborationMode,
    },
    // Multi-Agent V2 rejects direct app-server input for spawned child threads.
    // The child tab is a read-only transcript.
    supportsSubagentSend: false,
    attachments: {
      text: true,
      image: true,
      pdf: true,
      audio: [...CODEX_AUDIO_MIME],
      binary: false,
    },
    planMode: buildPlanMode(CODEX_OPTION.CollaborationMode, 'plan', CODEX_OPTION_DEFAULT.CollaborationMode),
    // The trigger's mode segment shows the "Workflow" (collaboration_mode) group --
    // Codex's mode axis -- not the approval policy. It reads "Plan Mode" when the
    // workflow sits at its plan value.
    triggerModeGroupKey: CODEX_OPTION.CollaborationMode,
  },
}

registerProvider(AgentProvider.CODEX, codexPlugin)
