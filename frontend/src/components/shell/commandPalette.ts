import type { AttentionItem } from '~/components/workspace/attentionQueue'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { permissionSubject } from '~/components/workspace/attentionQueue'
import { permissionOf } from '~/components/workspace/permissionAnswers'
import { buildTree, NO_BRANCH_LABEL, workspacePlaceText } from '~/components/workspace/workspaceTabTree.model'
import { getAllCommands } from '~/lib/shortcuts/commands'
import { getPrimaryShortcutHintText } from '~/lib/shortcuts/display'
import { isCommandAvailable } from '~/lib/shortcuts/keybindings'
import { workspaceTitleText } from '~/lib/workspaceTitle'
import { tabDisplayLabel } from '~/stores/tab.helpers'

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

export interface PaletteTab extends PaletteEntry {
  tab: Tab
}

export interface PaletteFile extends PaletteEntry {
  linesAdded: number
  linesDeleted: number
}

/** What the palette offers. It is a snapshot, so no entry moves under the finger of the user. */
export interface PaletteContent {
  approvals: PaletteEntry[]
  workspaces: PaletteEntry[]
  tabs: PaletteTab[]
  files: PaletteFile[]
  commands: PaletteEntry[]
}

export interface PaletteActions {
  /** Opens the tab of the entry with the focus on its prompt. It answers nothing. */
  openPrompt: (item: AttentionItem) => void
  openWorkspace: (workspaceId: string) => void
  openTab: (tab: Tab) => void
  /** `path` is relative to the checkout, as Git writes it. */
  openFile: (path: string) => void
  runCommand: (id: string) => void
}

function oneLine(text: string): string {
  return text.replace(/\s+/g, ' ').trim()
}

function promptLabel(item: AttentionItem): string {
  const permission = permissionOf(item.request)
  const text = permission
    ? `Approval: ${oneLine(permissionSubject(permission)) || oneLine(permission.title ?? '') || tabDisplayLabel(item.tab)}`
    : `${item.reasonLabel}: ${tabDisplayLabel(item.tab)}`
  return `${item.workspaceTitle} · ${text}`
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
}, actions: PaletteActions): PaletteContent {
  const nextAttention = getPrimaryShortcutHintText('app.nextAttentionTab')
  const workspaces = sources.workspaces.map(workspace => ({
    id: workspace.id,
    title: workspaceTitleText(sources.titleOf(workspace)) || 'Workspace',
    tabs: sources.tabsOf(workspace.id),
  }))
  const branch = sources.repoGitStore.focusedKey()
  return {
    approvals: sources.attentionItems.filter(item => item.request).map((item, index) => ({
      id: `prompt:${item.key}`,
      label: promptLabel(item),
      // The key opens the first entry of the queue.
      detail: index === 0
        ? nextAttention
        : undefined,
      run: () => actions.openPrompt(item),
    })),
    workspaces: workspaces.map(({ id, title, tabs }) => {
      // The order of the tiles and the state of the Workers do not change the place, so the tree gets neither.
      const place = workspacePlaceText(buildTree([...tabs], sources.repoGitStore, undefined, sources.workerInfoFn, undefined, sources.pinsOf(id)), title)
      return {
        id: `workspace:${id}`,
        label: `Workspace · ${title}${place ? ` ${inParentheses(place)}` : ''}`,
        detail: id === sources.activeWorkspaceId
          ? 'Active'
          : undefined,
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
