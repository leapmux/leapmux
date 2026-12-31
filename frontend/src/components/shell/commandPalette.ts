import type { ResolvedNavigationHistoryItem } from './useNavigationHistory'
import type { LevelKey, LevelKind } from '~/components/memory/levelKeys'
import type { AttentionItem, TabAttentionItem } from '~/components/workspace/attentionQueue'
import type { AgentCommand, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { CompletionTargetContext } from '~/lib/completion/types'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { permissionSubject, subjectIsProse } from '~/components/chat/model/permissionPromptFormat'
import { keyOfLevel, levelParts } from '~/components/memory/levelKeys'
import { permissionOf } from '~/components/workspace/permissionAnswers'
import { buildTree, NO_BRANCH_LABEL, workspacePlaceText } from '~/components/workspace/workspaceTabTree.model'
import { AgentCommandAvailability } from '~/generated/proto/leapmux/v1/agent_pb'
import { showHiddenCharacters, showHiddenInCode } from '~/lib/hiddenCharacters'
import { getAllCommands } from '~/lib/shortcuts/commands'
import { getPrimaryShortcutHintText } from '~/lib/shortcuts/display'
import { isCommandAvailable } from '~/lib/shortcuts/keybindings'
import { workspaceTitleText } from '~/lib/workspaceTitle'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { formatHistoryItemDetail } from './useNavigationHistory'

/** How many changed files stand in the list before the user searches. */
const FILES_WITHOUT_SEARCH = 10

/** A command that the palette never offers. */
const HIDDEN_COMMANDS: ReadonlySet<string> = new Set([
  'app.commandPalette',
  // It presses Send in the composer, and an empty composer approves an open permission prompt once.
  // No entry of the palette may answer a prompt.
  'chat.sendMessage',
])

export interface PaletteEntry {
  id: string
  label: string
  /** The text at the end of the row. */
  detail?: string | undefined
  run: () => void
}

export interface PaletteWorkspace extends PaletteEntry {
  /** It belongs to an Automation. */
  isAutomation: boolean
}

export interface PaletteTab extends PaletteEntry {
  tab: Tab
}

export interface PaletteHistoryEntry extends PaletteEntry {
  tab?: Tab | undefined
  kind: 'tab' | 'draft' | 'workspace'
}

export interface PaletteFile extends PaletteEntry {
  linesAdded: number
  linesDeleted: number
}

export interface PaletteMemoryEntry extends PaletteEntry {
  level: LevelKind
}

export interface PaletteAgentSkillTarget {
  id: string
  kind: 'active-agent' | 'mru-agent'
  agentId: string
  workerId: string
  title: string
  workingDir?: string | undefined
  workspaceId?: string | undefined
  provider?: AgentProvider | undefined
  idle: boolean
  allowClientBuiltins?: boolean | undefined
  supportsSideQuestion?: boolean | undefined
  workerOnline?: boolean | undefined
  workerName?: string | undefined
}

export interface PaletteDraftSkillTarget {
  id: string
  kind: 'draft-tab'
  draftId: string
  workerId: string
  title: string
  provider?: AgentProvider | undefined
  workingDir?: string | undefined
  additionalDirs?: readonly string[] | undefined
  workspaceId?: string | undefined
  workerOnline?: boolean | undefined
  workerName?: string | undefined
}

export interface PaletteNewDraftSkillTarget {
  id: string
  kind: 'new-draft'
  workerId: string
  title: string
  provider?: AgentProvider | undefined
  workingDir?: string | undefined
  workspaceId?: string | undefined
  workerOnline?: boolean | undefined
  workerName?: string | undefined
}

/** Resolved target for Command Palette skill discovery and invocation. */
export type PaletteSkillTarget
  = | PaletteAgentSkillTarget
    | PaletteDraftSkillTarget
    | PaletteNewDraftSkillTarget

/** One invocable skill row shown in the Command Palette. */
export interface PaletteSkill {
  id: string
  command: AgentCommand
  label: string
  detail?: string | undefined
  description?: string | undefined
  argumentHint?: string | undefined
  disabled?: boolean | undefined
  disabledReason?: string | undefined
  searchText?: string | undefined
}

export function skillTargetToCompletionContext(target: PaletteSkillTarget): CompletionTargetContext {
  if (target.kind === 'active-agent' || target.kind === 'mru-agent') {
    return {
      workerId: target.workerId,
      agentId: target.agentId,
      workingDir: target.workingDir,
      workspaceId: target.workspaceId,
      isDraft: false,
      allowClientBuiltins: target.allowClientBuiltins ?? true,
      supportsSideQuestion: target.supportsSideQuestion,
      workerOnline: target.workerOnline,
      workerName: target.workerName,
    }
  }
  return {
    workerId: target.workerId,
    provider: target.provider,
    workingDir: target.workingDir,
    additionalDirs: target.kind === 'draft-tab' ? target.additionalDirs : undefined,
    workspaceId: target.workspaceId,
    isDraft: true,
    allowClientBuiltins: false,
    workerOnline: target.workerOnline,
    workerName: target.workerName,
  }
}

export function agentCommandsToPaletteSkills(commands: readonly AgentCommand[]): PaletteSkill[] {
  const out: PaletteSkill[] = []
  for (const cmd of commands) {
    if (cmd.userInvocable === false)
      continue
    const leading = cmd.leadingText || `/${cmd.name} `
    const displayLabel = leading.trim()
    const trustRequired = cmd.availability === AgentCommandAvailability.TRUST_REQUIRED
    out.push({
      id: `skill:${cmd.source}:${cmd.name}:${displayLabel}`,
      command: cmd,
      label: displayLabel,
      detail: cmd.sourceLabel || undefined,
      description: cmd.description || undefined,
      argumentHint: cmd.argumentHint || undefined,
      disabled: trustRequired,
      disabledReason: trustRequired ? 'Requires trusting this workspace before running' : undefined,
      searchText: [cmd.name, cmd.description, cmd.sourceLabel, cmd.argumentHint].filter(Boolean).join(' '),
    })
  }
  return out
}

/** What the palette offers. It is a snapshot, so no entry moves under the finger of the user. */
export interface PaletteContent {
  approvals: PaletteEntry[]
  history: PaletteHistoryEntry[]
  workspaces: PaletteWorkspace[]
  tabs: PaletteTab[]
  /** The entries of the shared memory. They show only in a search. */
  memory: PaletteMemoryEntry[]
  files: PaletteFile[]
  commands: PaletteEntry[]
}

export interface PaletteActions {
  /** Opens the tab of the entry with the focus on its prompt. It answers nothing. */
  openPrompt: (item: TabAttentionItem) => void
  openHistoryEntry?: (visitId: string) => void
  openWorkspace: (workspaceId: string) => void
  openTab: (tab: Tab) => void
  /** Opens the memory view at an entry. It changes nothing. */
  openMemory: (target: { level: LevelKey, entryId: string }) => void
  /** `path` is relative to the checkout, as Git writes it. */
  openFile: (path: string) => void
  runCommand: (id: string) => void
}

function oneLine(text: string): string {
  return text.replace(/\s+/g, ' ').trim()
}

function promptLabel(item: TabAttentionItem): string {
  const permission = permissionOf(item.request)
  let text: string
  if (permission) {
    const subject = oneLine(permissionSubject(permission))
    const shown = subject
      ? (subjectIsProse(permission) ? showHiddenCharacters(subject) : showHiddenInCode(subject))
      : showHiddenCharacters(oneLine(permission.title ?? '') || item.title)
    text = `Approval: ${shown}`
  }
  else {
    text = `${showHiddenCharacters(item.reasonLabel)}: ${showHiddenCharacters(item.title)}`
  }
  return `${showHiddenCharacters(item.workspaceTitle)} · ${text}`
}

/** The place of a workspace in parentheses. A checkout without a branch has a label with parentheses already. */
function inParentheses(place: string): string {
  return place === NO_BRANCH_LABEL
    ? place
    : `(${place})`
}

/** Read everything that the palette can open. Call it before the dialog opens, because it takes the focus. */
export function paletteContent(sources: {
  attentionItems: readonly AttentionItem[]
  /** The workspaces that are not archived. */
  workspaces: readonly Workspace[]
  titleOf: WorkspaceTitleFn
  activeWorkspaceId: string | null
  tabsOf: (workspaceId: string) => readonly Tab[]
  pinsOf: (workspaceId: string) => readonly ResolvedPin[]
  workerInfoFn: (workerId: string) => WorkerInfo | null
  repoGitStore: RepoGitStore
  /** What the Automation of a workspace does now, or undefined for a workspace of the user. */
  automationStateOf: (workspaceId: string) => { text: string | undefined } | undefined
  memoryEntries: readonly MemoryEntryView[]
  levelName: (level: LevelKey) => string
  historyEntries?: readonly ResolvedNavigationHistoryItem[]
}, actions: PaletteActions): PaletteContent {
  const nextAttention = getPrimaryShortcutHintText('app.nextAttentionTab')
  const workspaces = sources.workspaces.map(workspace => ({
    id: workspace.id,
    title: workspaceTitleText(sources.titleOf(workspace)) || 'Workspace',
    tabs: sources.tabsOf(workspace.id),
  }))
  const branch = sources.repoGitStore.focusedKey()
  return {
    approvals: sources.attentionItems.filter(item => item.kind === 'tab').filter(item => item.request).map((item, index) => ({
      id: `prompt:${item.key}`,
      label: promptLabel(item),
      // The key opens the first entry of the queue.
      detail: index === 0
        ? nextAttention
        : undefined,
      run: () => actions.openPrompt(item),
    })),
    history: (sources.historyEntries ?? []).map((item) => {
      const detail = formatHistoryItemDetail(item)
      return {
        id: `history:${item.visitId}`,
        label: item.title,
        ...(detail !== undefined ? { detail } : {}),
        ...(item.tab ? { tab: item.tab } : {}),
        kind: item.kind,
        run: () => actions.openHistoryEntry?.(item.visitId),
      }
    }),
    workspaces: workspaces.map(({ id, title, tabs }) => {
      const automation = sources.automationStateOf(id)
      if (automation) {
        return {
          id: `workspace:${id}`,
          label: `Automation · ${title}`,
          detail: automation.text,
          isAutomation: true,
          run: () => actions.openWorkspace(id),
        }
      }
      // The order of the tiles and the state of the Workers do not change the place, so the tree gets neither.
      const place = workspacePlaceText(buildTree([...tabs], sources.repoGitStore, undefined, sources.workerInfoFn, undefined, sources.pinsOf(id)), title)
      return {
        id: `workspace:${id}`,
        label: `Workspace · ${title}${place ? ` ${inParentheses(place)}` : ''}`,
        detail: id === sources.activeWorkspaceId
          ? 'Active'
          : undefined,
        isAutomation: false,
        run: () => actions.openWorkspace(id),
      }
    }),
    tabs: workspaces.flatMap(({ title, tabs }) => tabs.map(tab => ({
      id: `tab:${tab.type}:${tab.id}`,
      label: `Tab · ${tabDisplayLabel(tab)}`,
      detail: title,
      tab,
      run: () => actions.openTab(tab),
    }))),
    memory: sources.memoryEntries.flatMap(({ entryId, entry }) => {
      const level = keyOfLevel(entry?.level)
      return entry && level
        ? [{
            id: `memory:${entryId}`,
            label: entry.title,
            detail: sources.levelName(level),
            level: levelParts(level).kind,
            run: () => actions.openMemory({ level, entryId }),
          }]
        : []
    }),
    files: (branch && sources.repoGitStore.branches.get(branch)
      ? sources.repoGitStore.getChangedFiles('branch')
      : []).map(({ path, linesAdded, linesDeleted }) => ({
      id: `file:${path}`,
      label: path,
      linesAdded,
      linesDeleted,
      run: () => actions.openFile(path),
    })),
    commands: getAllCommands().filter(({ id }) => !HIDDEN_COMMANDS.has(id) && isCommandAvailable(id)).map(({ id, title }) => ({
      id: `command:${id}`,
      label: title,
      detail: getPrimaryShortcutHintText(id),
      run: () => actions.runCommand(id),
    })),
  }
}

/** The files that the list shows: all of them for a search, and otherwise the first ones. */
export function shownFiles(files: readonly PaletteFile[], query: string): readonly PaletteFile[] {
  return query.trim() === ''
    ? files.slice(0, FILES_WITHOUT_SEARCH)
    : files
}
