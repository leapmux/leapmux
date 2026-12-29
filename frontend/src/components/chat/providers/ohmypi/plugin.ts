import type { ProviderPlugin } from '../capabilities'
import { OH_MY_PI_MODE, OH_MY_PI_OPTION } from '~/generated/contracts/ohmypi-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { buildPlanMode } from '../../settingsGroups'
import { registerProvider } from '../registry'
import { classifyOhMyPiMessage } from './classification'
import { ohMyPiCompactionBoundary, ohMyPiCompactionStart, ohMyPiNotificationEntry } from './extractors/notification'
import { ohMyPiResultDivider } from './extractors/resultDivider'
import { ohMyPiExtractRow } from './extractors/row'
import { resolveOhMyPiMessage } from './resolveMessage'
import { ohMyPiValidateResumeHandle } from './resumeHandle'
import { ohMyPiContextUsageFromMessage } from './sessionMetadata'
import { ohMyPiNeedsRequest, ohMyPiSpanRole } from './spanRole'

const ohMyPiPlugin: ProviderPlugin = {
  transcript: {
    resolveMessage: resolveOhMyPiMessage,
    spanRole: ohMyPiSpanRole,
    needsRequest: ohMyPiNeedsRequest,
    classify: classifyOhMyPiMessage,
    extractRow: ohMyPiExtractRow,
    notificationEntry: ohMyPiNotificationEntry,
    compactionStart: ohMyPiCompactionStart,
    extractDivider: ohMyPiResultDivider,
  },
  session: {
    contextUsageFromMessage: ohMyPiContextUsageFromMessage,
    compactionBoundaryFromMessage: ohMyPiCompactionBoundary,
    // The worker reports the session FILE as resumeHandle, so the UI shortens it to
    // its base name and labels the copy action "session file path".
    sessionIdIsFilePath: true,
    validateResumeHandle: ohMyPiValidateResumeHandle,
  },
  configuration: {
    // The native input accepts text and images. The Worker includes PDF paths in the text.
    attachments: {
      text: true,
      image: true,
      pdf: true,
      audio: false,
      binary: false,
    },
    // Oh My Pi's Mode axis switches between Default and native Plan mode while
    // Approval Mode (`permissionMode`) controls tool approvals independently.
    triggerModeGroupKey: OH_MY_PI_OPTION.Mode,
    planMode: buildPlanMode(OH_MY_PI_OPTION.Mode, OH_MY_PI_MODE.Plan, OH_MY_PI_MODE.Default),
  },
}

registerProvider(AgentProvider.OH_MY_PI, ohMyPiPlugin)
