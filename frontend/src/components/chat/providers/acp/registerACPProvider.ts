import type { AttachmentCapabilities, ProviderConfigurationCapability, ProviderPlugin, ProviderTranscriptCapability } from '../capabilities'
import type { ACPToolCallAdapter } from './extractors/toolCall'
import type { ACPNativeNotifications } from './notification'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { PermissionMode } from '~/utils/controlResponse'
import { buildPlanMode, OPTION_ID_PERMISSION_MODE } from '../../settingsGroups'
import { registerProvider } from '../registry'
import { classifyACPMessage } from './classification'
import { acpDividerReader } from './extractors/resultDivider'
import { createACPRowExtractor } from './extractors/row'
import { resolveACPMessage } from './extractors/toolCall'
import { createACPCompactionBoundaryReader } from './notification'
import { acpNeedsRequest, acpSpanRole } from './spanRole'

export interface ACPProviderOptions {
  provider: AgentProvider
  nativeNotifications?: ACPNativeNotifications
  /** The provider's own reading of one call, for the kind-discriminated pair. */
  toolCallAdapter?: ACPToolCallAdapter
  /** The provider's pure reader of reported output file paths. */
  outputFilePaths?: ProviderTranscriptCapability['outputFilePaths']
  defaultPermissionMode: PermissionMode
  /**
   * Mode value that represents "plan" for this provider's plan-mode toggle.
   * Omit to disable plan-mode wiring.
   */
  planValue?: string
  /**
   * Attachment capabilities. Each provider declares the kinds its native input accepts.
   */
  attachments: AttachmentCapabilities
  /**
   * The stop reason that the provider's own frame states for the end of a turn the
   * agent started by itself (Grok Build's `turn_completed`), or undefined for any other frame. The worker stores that
   * frame as the turn-end row, and this reads it into the same divider as a prompt
   * response.
   */
  agentTurnEnd?: (parent: Record<string, unknown>) => string | undefined
  /**
   * The id of the agent's own reasoning-effort config option, when it is not the
   * well-known `effort`. See {@link ProviderConfigurationCapability.effortGroupKey}.
   */
  effortGroupKey?: string
}

/**
 * Construct an ACP plugin without registration.
 * A provider can compose these captured hooks with its own native transcript hooks.
 */
export function createACPProvider(opts: Omit<ACPProviderOptions, 'provider'>): ProviderPlugin {
  // Each hook below is composed from the options and imported readers only: the
  // registration rule refuses a hook that a local value supplies.
  const configuration: ProviderConfigurationCapability = {
    attachments: opts.attachments,
    ...(opts.planValue !== undefined
      ? {
          planMode: buildPlanMode(OPTION_ID_PERMISSION_MODE, opts.planValue, opts.defaultPermissionMode),
        }
      : {}),
    triggerModeGroupKey: OPTION_ID_PERMISSION_MODE,
    ...(opts.effortGroupKey !== undefined
      ? { effortGroupKey: opts.effortGroupKey }
      : {}),
  }
  const plugin: ProviderPlugin = {
    transcript: {
      ...(opts.outputFilePaths
        ? { outputFilePaths: opts.outputFilePaths }
        : {}),
      resolveMessage: resolveACPMessage,
      classify: classifyACPMessage({
        ...(opts.nativeNotifications
          ? { nativeNotifications: opts.nativeNotifications }
          : {}),
        ...(opts.agentTurnEnd
          ? { agentTurnEnd: opts.agentTurnEnd }
          : {}),
      }),
      spanRole: acpSpanRole,
      needsRequest: acpNeedsRequest,
      extractRow: createACPRowExtractor(opts.toolCallAdapter),
      extractDivider: acpDividerReader(opts.agentTurnEnd),
      ...(opts.nativeNotifications
        ? { notificationEntry: opts.nativeNotifications.entries }
        : {}),
      ...(opts.nativeNotifications?.formatAgentError
        ? { formatAgentError: opts.nativeNotifications.formatAgentError }
        : {}),
      ...(opts.nativeNotifications?.compactionStart
        ? { compactionStart: opts.nativeNotifications.compactionStart }
        : {}),
    },
    ...(opts.nativeNotifications?.compactionBoundary
      ? {
          session: {
            compactionBoundaryFromMessage: createACPCompactionBoundaryReader(opts.nativeNotifications.compactionBoundary),
          },
        }
      : {}),
    configuration,
  }

  return plugin
}

/** Construct and register one ACP provider. */
export function registerACPProvider(opts: ACPProviderOptions): void {
  registerProvider(opts.provider, createACPProvider(opts))
}
