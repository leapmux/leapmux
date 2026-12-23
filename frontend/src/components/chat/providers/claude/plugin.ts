import type { ProviderPlugin } from '../capabilities'
import { CLAUDE_DEFAULT_MODE, CLAUDE_MODE } from '~/generated/contracts/claude-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { buildPlanMode } from '../../settingsGroups'
import { registerProvider } from '../registry'
import { classifyClaudeCodeMessage } from './classification'
import { claudeCompactionBoundary, claudeCompactionStart, claudeNotificationEntry } from './extractors/notification'
import { claudeOutputFilePaths } from './extractors/outputFilePaths'
import { claudeResultDivider } from './extractors/resultDivider'
import { claudeExtractRow } from './extractors/row'
import { claudeRateLimitsFromMessage } from './rateLimits'
import { claudeContextUsageFromMessage } from './sessionMetadata'
import { claudeNeedsRequest, claudeSpanRole } from './spanRole'

const claudeCodePlugin: ProviderPlugin = {
  transcript: {
    compactionStart: claudeCompactionStart,
    outputFilePaths: claudeOutputFilePaths,
    classify: classifyClaudeCodeMessage,
    spanRole: claudeSpanRole,
    needsRequest: claudeNeedsRequest,
    extractRow: claudeExtractRow,
    notificationEntry: claudeNotificationEntry,
    extractDivider: claudeResultDivider,
  },
  session: {
    goalStatusUnconfirmed: true,
    rateLimitsFromMessage: claudeRateLimitsFromMessage,
    contextUsageFromMessage: claudeContextUsageFromMessage,
    compactionBoundaryFromMessage: claudeCompactionBoundary,
  },
  configuration: {
    attachments: {
      text: true,
      image: true,
      pdf: true,
      audio: false,
      binary: false,
    },
    planMode: buildPlanMode('permissionMode', CLAUDE_MODE.Plan, CLAUDE_DEFAULT_MODE),
    // The trigger's mode segment shows the permission mode (which is also Claude's
    // plan axis, so it naturally reads "Plan Mode" when in plan).
    triggerModeGroupKey: 'permissionMode',
  },
}

registerProvider(AgentProvider.CLAUDE_CODE, claudeCodePlugin)
