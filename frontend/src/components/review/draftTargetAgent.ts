import type { TargetAgentPickerProps } from './TargetAgentPicker'
import type { DraftCommentsStore, WorkspaceDraftComment } from '~/stores/draftComments.store'

/**
 * What `TargetAgentPicker` shows for the agent that receives the draft comments. `source` gives the
 * context for the automatic choice. `drafts` are the comments whose attachments the agent must accept.
 */
export function draftTargetPickerProps(
  draftComments: DraftCommentsStore | undefined,
  source: () => Parameters<DraftCommentsStore['resolvedTargetAgent']>[0],
  drafts: () => readonly WorkspaceDraftComment[] | undefined,
): Pick<TargetAgentPickerProps, 'agents' | 'value' | 'onChange' | 'label' | 'prefix' | 'warningFor' | 'emptyLabel' | 'disabledReason'> {
  return {
    get agents() { return draftComments?.writableAgents() ?? [] },
    get value() { return draftComments?.resolvedTargetAgent(source())?.agentId },
    onChange: agentId => draftComments?.setSelectedTargetAgentId(agentId),
    label: 'Target Agent',
    prefix: 'To:',
    warningFor: agent => draftComments?.unsupportedAttachmentsFor(agent, drafts())[0],
    emptyLabel: 'No writable agents',
    get disabledReason() {
      return (draftComments?.writableAgents() ?? []).length === 0 ? 'No writable agent in this workspace.' : undefined
    },
  }
}
