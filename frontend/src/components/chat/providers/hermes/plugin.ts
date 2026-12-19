import type { ProviderPlugin } from '../capabilities'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { registerProvider } from '../registry'
import { classifyHermesMessage } from './classification'
import { hermesCompactionBoundary, hermesNotificationEntry } from './extractors/notification'
import { hermesOutputFilePaths } from './extractors/outputFilePaths'
import { hermesResultDivider } from './extractors/resultDivider'
import { hermesExtractRow } from './extractors/row'
import { hermesConfiguration } from './pluginConfiguration'
import { resolveHermesMessage } from './resolveMessage'
import { hermesContextUsage } from './sessionMetadata'
import { hermesNeedsRequest, hermesSpanRole } from './spanRole'

const hermesPlugin: ProviderPlugin = {
  transcript: {
    outputFilePaths: hermesOutputFilePaths,
    resolveMessage: resolveHermesMessage,
    classify: classifyHermesMessage,
    spanRole: hermesSpanRole,
    needsRequest: hermesNeedsRequest,
    extractRow: hermesExtractRow,
    extractDivider: hermesResultDivider,
    notificationEntry: hermesNotificationEntry,
  },
  configuration: hermesConfiguration,
  session: {
    contextUsageFromMessage: hermesContextUsage,
    compactionBoundaryFromMessage: hermesCompactionBoundary,
  },
}

registerProvider(AgentProvider.HERMES, hermesPlugin)
