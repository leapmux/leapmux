import type { PaletteNewDraftSkillTarget, PaletteSkill, PaletteSkillTarget } from './commandPalette'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { EditorRef, InsertOutcome } from '~/stores/editorRef.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { isLeapMuxBtwCommand } from '~/lib/completion/sources/skillSource'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { isSteerableAgentTab, tabDisplayLabel } from '~/stores/tab.helpers'

const ACTIVE_PROMPT_OR_QUEUE_EDIT_NOTICE = 'Finish the active prompt or queue edit first, or use Run to queue this skill.'

export interface ResolvePaletteSkillTargetsDeps {
  activeWorkspaceId: () => string | null | undefined
  isWorkspaceArchived: (workspaceId: string) => boolean
  activeDraft: () => DraftTab | undefined
  activeTab: () => Tab | null | undefined
  resolveSelectionDestination?: ((source?: {
    agentId?: string | undefined
    workerId?: string | undefined
    workingDir?: string | undefined
    gitToplevel?: string | undefined
  }) => { agentId: string } | undefined) | undefined
  getAgentTab: (agentId: string) => AgentTab | undefined
  workspaceTabs: (workspaceId: string) => readonly Tab[]
  agentActivity: (agentId: string) => AgentActivityState | undefined
  isWorkerOnline: (workerId: string) => boolean
  workerName: (workerId: string) => string | undefined
  firstOnlineWorkerId: () => string | undefined
  defaultProvider: (workerId: string) => AgentProvider | undefined
  focusedCheckout: () => { workerId: string, workingDir: string } | undefined
  hasPendingControlRequests?: (agentId: string) => boolean
  /** Whether a side chat can be about the agent. */
  acceptsSideChat: (agent: AgentTab) => boolean
  getEditorRef: (agentId: string) => EditorRef | undefined
}

/** Resolve the 4-state Command Palette skill target and available switcher targets. */
export function resolvePaletteSkillTargetsWith(deps: ResolvePaletteSkillTargetsDeps): {
  initial: PaletteSkillTarget | undefined
  available: PaletteSkillTarget[]
} {
  const wsId = deps.activeWorkspaceId()
  const wsArchived = wsId ? deps.isWorkspaceArchived(wsId) : false
  const activeDraft = deps.activeDraft()
  const active = deps.activeTab()
  const available: PaletteSkillTarget[] = []
  const seenIds = new Set<string>()
  const pushTarget = (t: PaletteSkillTarget) => {
    if (seenIds.has(t.id))
      return
    seenIds.add(t.id)
    available.push(t)
  }

  const toAgentTarget = (tab: Tab, kind: 'active-agent' | 'mru-agent'): PaletteSkillTarget | undefined => {
    if (tab.type !== TabType.AGENT || !tab.workerId || !isSteerableAgentTab(tab))
      return undefined
    const editor = deps.getEditorRef(tab.id)
    const control = editor?.composerMode?.() === 'control' || deps.hasPendingControlRequests?.(tab.id)
    if (editor?.writable() === false && !control)
      return undefined
    const activity = deps.agentActivity(tab.id)
    const workerOnline = deps.isWorkerOnline(tab.workerId)
    return {
      id: `agent:${tab.id}`,
      kind,
      agentId: tab.id,
      workerId: tab.workerId,
      title: tabDisplayLabel(tab),
      workingDir: tab.workingDir,
      workspaceId: tab.workspaceId,
      provider: tab.agentProvider,
      idle: activity === AgentActivityState.IDLE,
      supportsSideQuestion: deps.acceptsSideChat(tab),
      allowClientBuiltins: !control && (editor?.composerMode?.() ?? 'message') === 'message',
      workerOnline,
      workerName: deps.workerName(tab.workerId),
    }
  }

  let initial: PaletteSkillTarget | undefined

  // State 2: Active draft tab in agent mode.
  if (activeDraft && activeDraft.mode === 'agent' && activeDraft.phase === 'editing' && activeDraft.forms.agent.workerId) {
    const form = activeDraft.forms.agent
    const draftTarget: PaletteSkillTarget = {
      id: `draft:${activeDraft.id}`,
      kind: 'draft-tab',
      draftId: activeDraft.id,
      workerId: form.workerId,
      title: `${draftTabLabel(activeDraft)} (Draft)`,
      provider: form.provider ?? deps.defaultProvider(form.workerId),
      workingDir: activeDraft.scratch ? '' : form.workingDir,
      additionalDirs: [...form.additionalDirs],
      workspaceId: activeDraft.workspaceId || undefined,
      workerOnline: deps.isWorkerOnline(form.workerId),
      workerName: deps.workerName(form.workerId),
    }
    initial = draftTarget
    pushTarget(draftTarget)
  }

  // A blocking prompt can own the composer while the queue still accepts skills.
  if (!initial && active && !wsArchived) {
    initial = toAgentTarget(active, 'active-agent')
    if (initial)
      pushTarget(initial)
  }

  // State 3: Non-agent tab in a workspace with a writable agent -> MRU writable agent.
  if (!initial && !wsArchived) {
    const mruDest = deps.resolveSelectionDestination?.(active
      ? {
          workerId: active.workerId,
          workingDir: active.workingDir,
          gitToplevel: active.gitToplevel,
        }
      : undefined)
    const mruTab = mruDest?.agentId
      ? deps.getAgentTab(mruDest.agentId)
      : undefined
    if (mruTab) {
      const target = toAgentTarget(mruTab, 'mru-agent')
      if (target) {
        initial = target
        pushTarget(target)
      }
    }
  }

  // Add all writable agents in the active workspace to the Change… target picker.
  if (wsId && !wsArchived) {
    for (const tab of deps.workspaceTabs(wsId)) {
      const target = toAgentTarget(tab, active?.id === tab.id ? 'active-agent' : 'mru-agent')
      if (target)
        pushTarget(target)
    }
    initial ??= available[0]
  }

  // State 4: Workspace with no writable agent (non-archived, online Worker) -> new draft target.
  if (!initial && wsId && !wsArchived) {
    const checkout = deps.focusedCheckout()
    const onlineWorkerId = checkout && deps.isWorkerOnline(checkout.workerId) ? checkout.workerId : deps.firstOnlineWorkerId()
    if (onlineWorkerId) {
      const workingDir = checkout?.workerId === onlineWorkerId ? checkout.workingDir : undefined
      const wName = deps.workerName(onlineWorkerId) || onlineWorkerId
      const newDraftTarget: PaletteNewDraftSkillTarget = {
        id: `new-draft:${onlineWorkerId}:${workingDir ?? ''}`,
        kind: 'new-draft',
        workerId: onlineWorkerId,
        title: `New Agent (${wName})`,
        provider: deps.defaultProvider(onlineWorkerId),
        workingDir,
        workspaceId: wsId,
        workerOnline: true,
        workerName: wName,
      }
      initial = newDraftTarget
      pushTarget(newDraftTarget)
    }
  }

  return { initial, available }
}

export interface FastPathSkillDeps {
  getEditorRef: (agentId: string) => EditorRef | undefined
  getAttachmentCount: (agentId: string) => number
  hasPendingAttachmentReads: (agentId: string) => boolean
  hasPendingControlRequests: (agentId: string) => boolean
}

export function canFastPathRunPaletteSkillWith(
  skill: PaletteSkill,
  target: PaletteSkillTarget,
  deps: FastPathSkillDeps,
): boolean {
  if (!skill.command.fastPathBuiltin || target.kind !== 'active-agent' || !target.idle)
    return false
  const editorRef = deps.getEditorRef(target.agentId)
  if (!editorRef?.writable() || editorRef.composerMode?.() !== 'message')
    return false
  if (editorRef.get().trim() !== '')
    return false
  if (deps.getAttachmentCount(target.agentId) > 0 || deps.hasPendingAttachmentReads(target.agentId))
    return false
  if (deps.hasPendingControlRequests(target.agentId))
    return false
  return true
}

export interface PreparePaletteSkillDeps {
  getEditorRef: (agentId: string) => EditorRef | undefined
  hasPendingControlRequests: (agentId: string) => boolean
  getAgentTab: (agentId: string) => AgentTab | undefined
  revealTab: (tab: Tab) => void
  prependToAgentEditor: (
    agentId: string,
    text: string,
    options?: { canInsert?: () => boolean, onDropped?: (reason: 'unavailable' | 'read-only') => void },
  ) => InsertOutcome
  prependDraftPrompt: (draftId: string, prefix: string) => boolean
  openNewDraft: (target: PaletteNewDraftSkillTarget, initialPrompt: string) => void
  showInfoToast: (message: string) => void
}

export function preparePaletteSkillWith(
  skill: PaletteSkill,
  target: PaletteSkillTarget,
  deps: PreparePaletteSkillDeps,
): void {
  const leadingText = skill.command.leadingText || `/${skill.command.name} `
  if (target.kind === 'active-agent' || target.kind === 'mru-agent') {
    const isMessageComposer = (): boolean => {
      if (deps.hasPendingControlRequests(target.agentId))
        return false
      const ref = deps.getEditorRef(target.agentId)
      if (!ref)
        return true
      return ref.composerMode ? ref.composerMode() === 'message' : true
    }
    if (!isMessageComposer()) {
      deps.showInfoToast(ACTIVE_PROMPT_OR_QUEUE_EDIT_NOTICE)
      return
    }
    const outcome = deps.prependToAgentEditor(target.agentId, leadingText, {
      canInsert: isMessageComposer,
      onDropped: () => deps.showInfoToast(ACTIVE_PROMPT_OR_QUEUE_EDIT_NOTICE),
    })
    if (outcome === 'refused') {
      deps.showInfoToast(ACTIVE_PROMPT_OR_QUEUE_EDIT_NOTICE)
      return
    }
    if (target.kind === 'mru-agent') {
      const live = deps.getAgentTab(target.agentId)
      if (live)
        deps.revealTab(live)
    }
    return
  }
  if (target.kind === 'draft-tab') {
    if (!deps.prependDraftPrompt(target.draftId, leadingText))
      deps.showInfoToast('The draft no longer accepts changes.')
    return
  }
  if (target.kind === 'new-draft')
    deps.openNewDraft(target, leadingText)
}

export interface RunPaletteSkillDeps {
  getEditorRef: (agentId: string) => EditorRef | undefined
  hasPendingControlRequests: (agentId: string) => boolean
  getAgentTab: (agentId: string) => AgentTab | undefined
  revealTab: (tab: Tab) => void
  /** Opens an empty side chat above the composer of the agent. */
  openSideChat: (agentId: string) => void
  sendAgentInput: (req: { agentId: string, workerId: string, message: string, mode: 'queue' }) => Promise<unknown>
  showInfoToast: (message: string) => void
  showWarnToast: (message: string, err?: unknown) => void
}

export function runPaletteSkillWith(
  skill: PaletteSkill,
  target: PaletteSkillTarget,
  deps: RunPaletteSkillDeps,
): void {
  if (target.kind !== 'active-agent' && target.kind !== 'mru-agent')
    return
  if (isLeapMuxBtwCommand(skill.command)) {
    const editorRef = deps.getEditorRef(target.agentId)
    if (
      deps.hasPendingControlRequests(target.agentId)
      || (editorRef?.composerMode && editorRef.composerMode() !== 'message')
    ) {
      deps.showInfoToast('Side chats are available while composing a normal message.')
      return
    }
    // The card belongs to the workspace that is active when it opens.
    if (target.kind === 'mru-agent') {
      const live = deps.getAgentTab(target.agentId)
      if (live)
        deps.revealTab(live)
    }
    deps.openSideChat(target.agentId)
    return
  }
  const text = (skill.command.leadingText || `/${skill.command.name}`).trim()
  void deps.sendAgentInput({
    agentId: target.agentId,
    workerId: target.workerId,
    message: text,
    mode: 'queue',
  }).catch((err: unknown) => {
    deps.showWarnToast(`Could not run ${skill.label}`, err)
  })
}
