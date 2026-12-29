import type { Component } from 'solid-js'
import type { StartWorkspaceArgs } from '~/components/shell/useWorkspaceCreation'
import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { newAutomation } from '~/components/automation/automationShell'
import { DropdownMenu, DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { SubMenu } from '~/components/common/SubMenu'
import { showWarnToast } from '~/components/common/Toast'
import { openMemory } from '~/components/memory/memoryShell'
import { dualScalar } from '~/components/settings/registry/bindings'
import { listRepoStartPoints } from '~/components/workspace/repoStartPoints'
import {
  groupsByRepository,
  isSectionFilterShown,
  setGroupsByRepository,
  setWorkspaceSortOrder,
  workspaceSortOrder,
} from '~/components/workspace/workspaceListState'
import { gitModeStickyKey, readStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { usePreferences } from '~/context/PreferencesContext'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { GIT_MODE_LABELS } from '~/hooks/useGitModeState'
import { optionalProp } from '~/lib/optionalProp'
import { basename } from '~/lib/paths'
import { getShortcutHintsText } from '~/lib/shortcuts/display'
import {
  sortDirectionLabel,
  sortKeyLabel,
  WORKSPACE_SORT_DIRECTIONS,
  WORKSPACE_SORT_KEYS,
} from '~/lib/workspaceSort'
import { dangerMenuItem, menuSectionHeader } from '~/styles/shared.css'
import { sectionTypeTestId } from './sectionUtils'

/**
 * How many repositories the "New Workspace in" group offers.
 *
 * A cap rather than the whole list: the group is a shortcut past the directory
 * picker, and a menu longer than the screen is not a shortcut. The launcher's
 * directory tree reaches everything else.
 */
const MAX_REPO_ROWS = 8

export interface WorkspaceSectionMenuProps {
  section: Section
  triggerRef?: (el: HTMLElement) => void
  /** Whether a workspace may be created into this section. */
  canCreate: boolean
  /** Every tab of every workspace this section holds. */
  getTabs: () => Tab[]
  /** Monotonic activation counter lookup for a tab, or undefined when untouched. */
  getTabMru: (tabId: string) => number | undefined
  /** The workspaces this section holds, in the order the rows are drawn. */
  getWorkspaceIds: () => string[]
  repoGitStore: RepoGitStore
  workerInfoFn?: (id: string) => WorkerInfo | null
  isWorkerOnline?: (workerId: string) => boolean
  /** Whether the active workspace is one of this section's. */
  hasActiveWorkspace: () => boolean
  hasActiveTab: boolean
  onLocate: () => void
  onCollapseAll: () => void
  onExpandAll: () => void
  /** Show or hide this section's filter box, expanding the section to show it. */
  onToggleFilter: () => void
  onStartWorkspace: (args: StartWorkspaceArgs) => void
  /**
   * Whether the ARCHIVE holds anything, unfiltered.
   *
   * Deliberately not `getWorkspaceIds().length`: that is the filtered view, and
   * the two operations below act on the whole archive. Gating them on the view
   * hid them while a filter matched nothing, and offered "Empty Archive..." --
   * which cannot be undone -- while the user could see one row of fifty.
   */
  hasArchivedWorkspaces: () => boolean
  /** Archived only: move every archived workspace back to Workspaces. */
  onUnarchiveAll: () => void
  /** Archived only: delete every archived workspace, after one confirm. */
  onEmptyArchive: () => void
}

/**
 * The section header's menu, which starts new work and sorts the section.
 *
 * The trigger is `moreHorizontalTrigger`, NOT `rowContextMenuTrigger`: the
 * latter adds the `menuTrigger` class, whose `opacity: 0` reveal depends on
 * sitting inside a hovered row's `sidebarActions` box. A section header is not
 * a row, which is the case that helper's own comment describes.
 */
export const WorkspaceSectionMenu: Component<WorkspaceSectionMenuProps> = (props) => {
  const [menuOpen, setMenuOpen] = createSignal(false)
  const preferences = usePreferences()

  /** Change the tier that Preferences would change: the value of this device when it has one, and else the account. */
  const changeIndentation = async (compact: boolean) => {
    try {
      await dualScalar(preferences.dual.compactIndentation).set(compact)
    }
    catch (err) {
      showWarnToast('Could not save the indentation.', err)
    }
  }

  const isArchived = () => props.section.sectionType === SectionType.WORKSPACES_ARCHIVED

  /**
   * The repositories this section works on.
   *
   * `menuOpen()` restricts it, and it must be the MEMO rather than a `<Show>`
   * around the rows: a `<Show>` hides the DOM and keeps the subscriptions, so
   * every section's menu would re-scan every tab on every reactive tick while
   * closed. `FileActionsMenu` documents the same trap for its info rows.
   */
  const repos = createMemo(() => {
    if (!menuOpen() || !props.canCreate)
      return []
    const rows = listRepoStartPoints(props.getTabs(), props.repoGitStore, {
      getMru: props.getTabMru,
      // Omitted when absent: the option type takes no explicit undefined.
      ...(props.workerInfoFn === undefined
        ? {}
        : { workerInfoFn: props.workerInfoFn }),
      ...(props.isWorkerOnline === undefined
        ? {}
        : { isWorkerOnline: props.isWorkerOnline }),
      limit: MAX_REPO_ROWS,
    })
    // A repository suggests the initial location. Creation never launches a tab.
    return rows.map((row) => {
      const sp = row.startPoint
      const folder = basename(sp.gitToplevel) || row.label
      const mode = readStickyGitMode(gitModeStickyKey(sp.workerId, sp.gitToplevel))
      return {
        ...row,
        detail: mode === undefined
          ? `Opens with ${folder} selected`
          : `Opens with ${folder} selected · ${GIT_MODE_LABELS[mode]}`,
      }
    })
  })

  /**
   * Whether this section shows any row.
   *
   * Collapse All and Expand All share one mapping from the memoized rows
   * to IDs. Keep it live while the menu closes so the selected action
   * still sees the rows that the user saw.
   *
   * It answers about the VISIBLE rows, which is what Collapse All and Expand
   * all act on. The archive operations below ask a different question, because
   * they act on the whole archive.
   */
  const hasWorkspaces = createMemo(() => props.getWorkspaceIds().length > 0)

  return (
    <DropdownMenu
      onToggle={setMenuOpen}
      data-testid={`sidebar-section-menu-${sectionTypeTestId(props.section.sectionType)}-popover`}
      aria-label={`${props.section.name} Actions`}
      // `title` is a GETTER. The section name is live now, and reading it
      // eagerly would rebuild the options object -- and with it the trigger
      // element -- on every rename, taking any open popover with it.
      trigger={trigger => moreHorizontalTrigger({
        'data-testid': `sidebar-section-menu-${sectionTypeTestId(props.section.sectionType)}`,
        get 'title'() { return `${props.section.name} Actions` },
      })({
        get 'aria-expanded'() { return trigger['aria-expanded'] },
        'onPointerDown': trigger.onPointerDown,
        'onClick': trigger.onClick,
        'ref': (el) => {
          trigger.ref(el)
          props.triggerRef?.(el)
        },
      })}
    >
      <Show when={props.canCreate}>
        <button
          type="button"
          role="menuitem"
          data-testid="sidebar-new-workspace"
          onClick={() => props.onStartWorkspace({})}
        >
          <DropdownMenuItemContent
            label="New Workspace"
            {...optionalProp('detail', getShortcutHintsText('app.newWorkspace'))}
          />
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="sidebar-new-scratch-agent"
          onClick={() => props.onStartWorkspace({ mode: 'agent', scratch: true })}
        >
          <DropdownMenuItemContent
            label="New Scratch Agent"
            {...optionalProp('detail', getShortcutHintsText('app.newScratchAgent'))}
          />
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="sidebar-new-scratch-terminal"
          onClick={() => props.onStartWorkspace({ mode: 'terminal', scratch: true })}
        >
          <DropdownMenuItemContent
            label="New Scratch Terminal"
            {...optionalProp('detail', getShortcutHintsText('app.newScratchTerminal'))}
          />
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="sidebar-new-automation"
          onClick={() => newAutomation()}
        >
          <DropdownMenuItemContent
            label="New Automation…"
            {...optionalProp('detail', getShortcutHintsText('app.newAutomation'))}
          />
        </button>

        {/* The group and its header disappear together when there is no
            repository to offer. An empty group header, or a separator over
            nothing, is a menu describing a list that is not there. */}
        <Show when={repos().length > 0}>
          <div role="group" aria-label="New Workspace In">
            <div class={menuSectionHeader} aria-hidden="true">New Workspace In</div>
            <For each={repos()}>
              {repo => (
                <button
                  type="button"
                  role="menuitem"
                  // One shared test id, not one per repository: the key joins
                  // a worker id and a path with a control byte, which is not
                  // something a CSS selector can carry. Scoped to this
                  // section's popover, `.first()` is unambiguous.
                  data-testid="sidebar-new-workspace-repo"
                  onClick={() => props.onStartWorkspace({ startPoint: repo.startPoint })}
                >
                  <DropdownMenuItemContent label={repo.label} detail={repo.detail} />
                </button>
              )}
            </For>
          </div>
        </Show>
        {/* RESERVED: the future "Clone repository..." and "Create empty
            repository..." items land here, after their own <hr/>. The rule is
            that the <hr/> arrives WITH the first item -- a trailing rule over
            nothing is a bug, which is why the group above carries its own. */}
        <hr />
      </Show>

      {/* Through a prop, not `toggleSectionFilter` directly: the box lives in
          the section BODY, and this menu opens while the section is collapsed
          -- where a hidden input cannot take focus and the checkbox would
          report itself checked for a control nobody can see. The section def
          expands first, the same rule "Locate" follows. */}
      <DropdownMenuCheckableItem
        kind="checkbox"
        label="Filter Workspaces"
        checked={isSectionFilterShown(props.section.id)}
        data-testid="sidebar-filter-workspaces"
        onSelect={() => props.onToggleFilter()}
      />
      <DropdownMenuCheckableItem
        kind="checkbox"
        label="Compact Indentation"
        checked={preferences.compactIndentation()}
        data-testid="sidebar-compact-indentation"
        onSelect={() => void changeIndentation(!preferences.compactIndentation())}
      />

      {/* The submenu is `as="div"`: it holds TWO independent radio groups, and
          a `menu` popover dismisses on any click inside it -- so picking a
          criterion would close the panel before the user reached the order.
          `FilesSortMenu` is the working precedent and states the same reason.
          `as="div"` is also why the `role="menu"` / `role="group"` scaffolding
          below is written out by hand. */}
      <SubMenu
        label="Sort By"
        as="div"
        data-testid="sidebar-sort-by"
        popoverTestId="sidebar-sort-by-popover"
      >
        <div role="menu" aria-label="Sort Workspaces">
          <div role="group" aria-label="Sort By">
            <div class={menuSectionHeader} aria-hidden="true">Sort By</div>
            <For each={WORKSPACE_SORT_KEYS}>
              {key => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={sortKeyLabel(key)}
                  checked={workspaceSortOrder().key === key}
                  data-testid={`workspace-sort-key-${key}`}
                  onSelect={() => setWorkspaceSortOrder({
                    ...workspaceSortOrder(),
                    key,
                  })}
                />
              )}
            </For>
          </div>
          <hr />
          <div role="group" aria-label="Order">
            <div class={menuSectionHeader} aria-hidden="true">Order</div>
            <For each={WORKSPACE_SORT_DIRECTIONS}>
              {direction => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={sortDirectionLabel(workspaceSortOrder().key, direction)}
                  checked={workspaceSortOrder().direction === direction}
                  data-testid={`workspace-sort-direction-${direction}`}
                  onSelect={() => setWorkspaceSortOrder({
                    ...workspaceSortOrder(),
                    direction,
                  })}
                />
              )}
            </For>
          </div>
          <Show when={!isArchived()}>
            <hr />
            <DropdownMenuCheckableItem
              kind="checkbox"
              label="Group by Repository"
              checked={groupsByRepository()}
              data-testid="workspace-group-by-repository"
              onSelect={() => setGroupsByRepository(!groupsByRepository())}
            />
          </Show>
        </div>
      </SubMenu>

      <button type="button" role="menuitem" disabled={!hasWorkspaces()} onClick={() => props.onCollapseAll()}>
        Collapse All
      </button>
      <button type="button" role="menuitem" disabled={!hasWorkspaces()} onClick={() => props.onExpandAll()}>
        Expand All
      </button>
      <Show when={props.hasActiveWorkspace()}>
        <button type="button" role="menuitem" onClick={() => props.onLocate()}>
          {props.hasActiveTab ? 'Locate Active Tab' : 'Locate Active Workspace'}
        </button>
      </Show>

      {/* It stands here also while the shared memory is off, because the view says how to turn it on. */}
      <Show when={!isArchived()}>
        <hr />
        <button type="button" role="menuitem" data-testid="sidebar-open-memory" onClick={() => openMemory()}>
          Memory…
        </button>
      </Show>

      {/* Hidden when the archive is empty: "Unarchive All" and "Empty
          Archive…" on nothing are two items that do nothing, and the second
          one asks for a confirmation first. */}
      <Show when={isArchived() && props.hasArchivedWorkspaces()}>
        <hr />
        <button type="button" role="menuitem" onClick={() => props.onUnarchiveAll()}>
          Unarchive All
        </button>
        <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => props.onEmptyArchive()}>
          Empty Archive…
        </button>
      </Show>
    </DropdownMenu>
  )
}
