import type { Accessor, Component } from 'solid-js'
import type { PillOptionSpec } from '~/components/common/pillOptions'
import type { GitBranchEntry } from '~/generated/proto/leapmux/v1/git_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { GitPathInfo } from '~/hooks/useGitPathInfo'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import GitBranch from 'lucide-solid/icons/git-branch'
import { batch, createEffect, createMemo, createSignal, createUniqueId, For, Match, on, Show, Switch, untrack } from 'solid-js'
import { workerGit } from '~/api/workerRpc'
import { labelRow, pathPreview } from '~/components/common/Dialog.css'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { WorktreeSelect } from '~/components/shell/WorktreeSelect'
import { BranchSelect, createCheckoutSelection, partitionBranches, remoteCheckoutChoices } from '~/components/workspace/BranchSelect'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { dirtyWarningCopy, GIT_MODE_LABELS, GitMode } from '~/hooks/useGitModeState'
import { createLogger } from '~/lib/logger'
import { detectFlavor, join, parentDirectory, tildify } from '~/lib/paths'
import { validateBranchName } from '~/lib/validate'
import { generateSlug } from '~/lib/wordSlugs'
import { fieldTriggerChevron, srOnly, warningText } from '~/styles/shared.css'
import * as styles from './GitOptions.css'
import * as contextCss from './LauncherContextBar.css'

const log = createLogger('GitOptions')

interface GitOptionsProps {
  workerId: string
  selectedPath: string
  homeDir?: string
  /**
   * Resolved repo identity (loading, isGitRepo, repoRoot, etc.) sourced
   * from `useGitPathInfo`. GitOptions does not
   * issue the getGitInfo probe itself; the caller owns the probe and
   * decides when to mount this component (typically only when
   * `gitInfo.showGitOptions()` is true). Fields are read via
   * `gitInfo.info().X`.
   */
  gitInfo: GitPathInfo
  /**
   * Seed mode for the radio selection. Read ONCE on mount (untracked)
   * and then ignored — GitOptions owns the active mode internally and
   * emits every change via `onGitModeChange`. Pass the parent's
   * `useGitModeState.gitMode` accessor here: its current value at
   * mount-time seeds the radio; subsequent updates flow OUT (radio
   * click → `onGitModeChange`), not IN.
   */
  gitMode: Accessor<GitMode>
  /**
   * Emits a tagged intent every time the user's mode or any mode-relevant
   * field changes. Each variant only carries the fields its mode
   * consumes, so consumers can switch on `intent.mode` without optional-
   * field bookkeeping.
   */
  onGitModeChange: (intent: GitModeIntent) => void
  refreshKey?: number
  /**
   * Which git modes to render as selectable radios. Defaults to all five.
   * Pre-seed the parent's intent via `useGitModeState(initial)` to
   * select a non-default starting mode.
   */
  modes?: readonly GitMode[]
  /**
   * Pre-fetched branches list. When set, GitOptions reads its branches
   * from this accessor instead of issuing its own ListGitBranches RPC.
   * Used by dialogs that already bundle the probe + branches into a
   * single round trip (e.g. ChangeBranchDialog → InspectBranchChange):
   * passing this prop drops the redundant ListGitBranches call.
   *
   * The accessor returns `null` while the parent's bundle RPC is still
   * in flight; GitOptions treats that the same as a loading state.
   */
  preloadedBranches?: Accessor<GitBranchEntry[] | null>
  /**
   * Loading flag paired with {@link preloadedBranches}. While true the
   * dialog's BranchSelect renders its "Loading branches..." placeholder
   * even when `preloadedBranches()` is empty/null.
   */
  preloadedBranchesLoading?: Accessor<boolean>
  /**
   * Refresh hook paired with {@link preloadedBranches}. Invoked when the
   * user clicks the Refresh button while a branches-consuming mode is
   * active. The parent is expected to re-issue its bundle RPC.
   */
  onRefreshBranches?: () => void
  /**
   * Visual container style:
   * - `'card'` (default): compact Warm Precision card with a `<DropdownMenu>` mode selector.
   * - `'inline'`: borderless dialog section using `<PillGroup small>` when up to 4 modes are shown (`ChangeBranchDialog`).
   * - `'chip'`: compact chip inside `LauncherContextBar` with an attached sub-row when a non-Current mode is active.
   */
  variant?: 'card' | 'inline' | 'chip'
  onClose?: () => void
  /** Incrementing this nonce re-rolls the generated branch name during CreateBranch/CreateWorktree. */
  branchResetNonce?: Accessor<number>
}

const DEFAULT_GIT_MODES: readonly GitMode[] = [
  GitMode.Current,
  GitMode.SwitchBranch,
  GitMode.CreateBranch,
  GitMode.CreateWorktree,
  GitMode.UseWorktree,
]

export interface BranchIndex {
  /** Local branches, in original input order. */
  local: GitBranchEntry[]
  /** Remote branches, in original input order. */
  remote: GitBranchEntry[]
  /** Only an existing local ref prevents creating a local branch. */
  localNames: Set<string>
}

export function indexBranches(branches: readonly GitBranchEntry[]): BranchIndex {
  const { local, remote } = partitionBranches(branches)
  return {
    local,
    remote,
    localNames: new Set(local.map(branch => branch.name)),
  }
}

type WorkingTreeState
  = { kind: 'unrequested' }
    | { kind: 'known', isDirty: boolean }
    | { kind: 'unavailable' }

export const GitOptions: Component<GitOptionsProps> = (props) => {
  const branchNameErrorId = createUniqueId()
  // `?? DEFAULT_GIT_MODES` only triggers on null/undefined, not on an
  // empty array — but an empty array is the more dangerous shape: it
  // would yield `enabledModeList()[0] === undefined` below and the
  // active-mode signal would be left at `undefined`, breaking every
  // downstream switch on a value the type system claims is impossible.
  // Treat empty as missing and fall back to the default set.
  const enabledModeList = () => {
    const m = props.modes
    return m && m.length > 0
      ? m
      : DEFAULT_GIT_MODES
  }
  // Memoized Set so the per-mode `enabledModes().has(...)` checks in the
  // radio render loop are O(1) and recompute only when `props.modes`
  // identity actually changes.
  const enabledModes = createMemo(() => new Set(enabledModeList()))
  // The mode this dialog falls back to on a (worker, path) reset. Picks
  // Current when enabled, else the first enabled mode (e.g.
  // ChangeBranchDialog excludes Current and defaults to SwitchBranch).
  const defaultMode = (): GitMode => {
    if (enabledModes().has(GitMode.Current))
      return GitMode.Current
    // Unreachable — enabledModeList() never yields an empty array (see the
    // comment above) — but the element access cannot prove it, so Current is
    // the stand-in the has-check above already excluded.
    return enabledModeList()[0] ?? GitMode.Current
  }

  // Active mode is owned here, not in the parent. The seed comes from
  // `props.gitMode()`, read once with `untrack` so subsequent parent
  // updates to that accessor are ignored — mode changes flow OUT via
  // `onGitModeChange`, not IN via the prop. The parent's `gitMode`
  // (e.g. `useGitModeState.gitMode`) reflects the emitted intent's
  // `.mode` for its own conditional renders, but that value never
  // re-enters GitOptions.
  //
  // The active mode is DERIVED, not stored. A mode outside the enabled set
  // leaves every radio unchecked -- each row is `enabledModes().has` -- while
  // the emit effect still reports that mode's intent, so the dialog submits a
  // mode it never showed. The remembered per-repository mode makes that
  // reachable: a mode stored by one dialog can be absent from the next one's
  // set. Deriving makes the state unrepresentable rather than repairing it at
  // the two moments it can arise (the seed, and a set that narrows later).
  const clampMode = (mode: GitMode): GitMode =>
    enabledModes().has(mode)
      ? mode
      : defaultMode()
  const [rawMode, setRawMode] = createSignal<GitMode>(untrack(() => props.gitMode()))
  const activeMode = createMemo(() => clampMode(rawMode()))
  const [resetGeneration, setResetGeneration] = createSignal(0)

  // Branch-name UX. CreateBranch and CreateWorktree are mutually
  // exclusive radios that both render the same "Branch name" input +
  // Randomize button. One shared signal holds the name (seeded with a
  // random slug), staying alive across a toggle; Randomize swaps in a
  // fresh slug, which is visible in whichever mode is currently active.
  // The literal value is bound directly to the input, so clearing it
  // leaves the field empty and surfaces the existing "must not be empty"
  // validation — matching the NewWorkspace title field, rather than
  // silently snapping back to a stored slug.
  const [branchName, setBranchName] = createSignal(generateSlug(3, { format: 'kebab' }))

  // Branch list for switch-branch and base branch selector. Either driven
  // by the internal `ListGitBranches` fetcher OR seeded from the parent's
  // bundle RPC via `preloadedBranches` — `branches()` below is the memo
  // that picks whichever source the dialog is using.
  const [internalBranches, setInternalBranches] = createSignal<GitBranchEntry[]>([])
  const branches = createMemo<GitBranchEntry[]>(() => props.preloadedBranches?.() ?? internalBranches())
  const [branchListFailed, setBranchListFailed] = createSignal(false)
  // Base branch picker. Shared between CreateBranch and CreateWorktree
  // for the same reason as branchName above.
  const [explicitBase, setExplicitBase] = createSignal<string>()
  const [listedAttachedBranch, setListedAttachedBranch] = createSignal<string | null>(null)

  // Worktree list for use-worktree mode. The main working tree is
  // filtered out below, so every stored entry is a linked worktree.
  const [worktrees, setWorktrees] = createSignal<{ path: string, branch: string }[]>([])
  const [selectedWorktreePath, setSelectedWorktreePath] = createSignal('')
  const [workingTreeState, setWorkingTreeState] = createSignal<WorkingTreeState>({ kind: 'unrequested' })

  // Creation bases and collision checks keep the last successful inventory.
  // Switch requires a current list of distinct checkout targets.
  const branchIndex = createMemo(() => indexBranches(branches()))
  const checkoutRemotes = createMemo(() => remoteCheckoutChoices(branchIndex().remote, branchIndex().localNames))
  const checkoutGroups = createMemo(() => branchListFailed()
    ? { local: [], remote: [] }
    : {
        local: branchIndex().local,
        remote: checkoutRemotes(),
      })
  const checkoutSelection = createCheckoutSelection(checkoutGroups)

  const branchExists = (name: string) => branchIndex().localNames.has(name)

  const branchError = createMemo(() => {
    const formatErr = validateBranchName(branchName())
    if (formatErr)
      return formatErr
    if (branchExists(branchName()))
      return 'A branch with this name already exists'
    return null
  })

  const worktreePath = () => {
    const i = props.gitInfo.info()
    if (!i.repoRoot || !branchName())
      return ''
    const flavor = detectFlavor(i.repoRoot)
    return join([
      parentDirectory(i.repoRoot, flavor),
      `${i.repoDirName}-worktrees`,
      branchName(),
    ], flavor)
  }

  // Lazy fetcher for switch-branch / create-branch / create-worktree
  // modes. The guarded helper batches the loading flag with the list
  // update on success, so <BranchSelect> never renders a list and a
  // loading state that disagree. The `<select>` this replaced needed that
  // atomicity to keep the browser from resetting `selectedIndex`; a menu
  // derives its checked item from `value` on every render, so what the
  // batching buys now is that the menu's own loading gate and its options
  // flip together. Skipped entirely when the parent supplies
  // `preloadedBranches`.
  const branchFetcher = createGuardedFetch<{ wid: string, path: string }, Awaited<ReturnType<typeof workerGit.listGitBranches>>>({
    fetch: ({ wid, path }) => workerGit.listGitBranches(wid, { path }),
    applySuccess: (resp) => {
      setBranchListFailed(false)
      setInternalBranches(resp.branches)
      setListedAttachedBranch(resp.attachedBranch)
    },
    onError: (err) => {
      log.warn('Failed to list git branches', err)
      setBranchListFailed(true)
    },
  })
  const branchesLoading = () => props.preloadedBranchesLoading?.() ?? branchFetcher.loading()

  // Preserve the pick during a refresh, but withhold it from submission.
  const checkoutTarget = () => branchesLoading()
    ? ''
    : checkoutSelection.ref()
  const attachedBranch = () => props.preloadedBranches
    ? props.gitInfo.info().attachedBranch
    : listedAttachedBranch() ?? props.gitInfo.info().attachedBranch
  const checkoutBranchNoopNotice = createMemo(() => {
    const target = checkoutSelection.value()
    // An unborn attachment has no local ref. Its remote can create that ref.
    return !branchesLoading() && target && target === attachedBranch() && branchIndex().localNames.has(target)
      ? 'Working directory is already on this branch.'
      : null
  })

  const fetchBranches = async () => {
    // When the parent owns the branches list, refresh delegates back to
    // it (e.g. ChangeBranchDialog re-issues its InspectBranchChange).
    if (props.preloadedBranches) {
      props.onRefreshBranches?.()
      return
    }
    if (!props.workerId || !props.selectedPath)
      return
    await branchFetcher.run({ wid: props.workerId, path: props.selectedPath })
  }

  // Omit the automatic base on an unborn or detached HEAD. A selected
  // base retains its namespace even after it disappears from the list.
  const selectedBaseBranch = createMemo(() => {
    const attached = attachedBranch()
    return explicitBase() ?? (branchIndex().localNames.has(attached)
      ? `refs/heads/${attached}`
      : '')
  })

  const worktreeFetcher = createGuardedFetch<{ wid: string, path: string }, Awaited<ReturnType<typeof workerGit.listGitWorktrees>>>({
    fetch: ({ wid, path }) => workerGit.listGitWorktrees(wid, { path }),
    applySuccess: (resp) => {
      // Only show actual worktrees (exclude the main working tree).
      setWorktrees(resp.worktrees.filter(wt => !wt.isMain).map(wt => ({ path: wt.path, branch: wt.branch })))
    },
    onError: err => log.warn('Failed to list git worktrees', err),
  })
  const worktreesLoading = worktreeFetcher.loading

  const fetchWorktrees = async () => {
    if (!props.workerId || !props.selectedPath)
      return
    await worktreeFetcher.run({ wid: props.workerId, path: props.selectedPath })
  }

  const workingTreeFetcher = createGuardedFetch<{ wid: string, path: string }, Awaited<ReturnType<typeof workerGit.getGitWorkingTreeState>>>({
    fetch: ({ wid, path }, signal) => workerGit.getGitWorkingTreeState(wid, { path }, { signal }),
    applySuccess: resp => setWorkingTreeState({ kind: 'known', isDirty: resp.isDirty }),
    onError: (err) => {
      log.warn('Failed to read git working tree state', err)
      setWorkingTreeState({ kind: 'unavailable' })
    },
  })

  const fetchWorkingTree = async () => {
    if (!props.workerId || !props.selectedPath)
      return
    await workingTreeFetcher.run({ wid: props.workerId, path: props.selectedPath })
  }

  // The emit effect builds the active mode's intent here after a radio
  // change, a field edit or a reset of the worker or path.
  const intentFor = (mode: GitMode): GitModeIntent => {
    switch (mode) {
      case GitMode.Current:
        return { mode }
      case GitMode.SwitchBranch:
        return {
          mode,
          checkoutBranch: checkoutTarget(),
          checkoutBranchError: checkoutBranchNoopNotice(),
        }
      case GitMode.CreateBranch:
        return {
          mode,
          createBranch: branchName(),
          createBranchError: branchError(),
          createBranchBase: selectedBaseBranch(),
        }
      case GitMode.CreateWorktree:
        return {
          mode,
          worktreeBranch: branchName(),
          worktreeBranchError: branchError(),
          worktreeBaseBranch: selectedBaseBranch(),
        }
      case GitMode.UseWorktree:
        return {
          mode,
          useWorktreePath: selectedWorktreePath(),
        }
    }
  }

  // Reset the lists and selections when the worker or path changes.
  // Reset rawMode to the dialog's default mode; activeMode derives from it,
  // and the emit effect notifies the parent.
  //
  // `props.modes` is deliberately NOT a dependency: `activeMode` is derived
  // through `clampMode`, so a set that narrows re-derives on its own and needs
  // no reset -- which also stops a narrowing from discarding the branch list,
  // the worktrees and all three selections along with a still-valid pick.
  createEffect(on(() => [props.workerId, props.selectedPath] as const, () => {
    batch(() => {
      branchFetcher.run(null)
      worktreeFetcher.run(null)
      workingTreeFetcher.run(null)
      setWorkingTreeState({ kind: 'unrequested' })
      setInternalBranches([])
      setWorktrees([])
      setBranchListFailed(false)
      checkoutSelection.select('')
      setExplicitBase(undefined)
      setListedAttachedBranch(null)
      setSelectedWorktreePath('')
      setRawMode(defaultMode())
      setResetGeneration(generation => generation + 1)
    })
  }, { defer: true }))

  // Whether the active mode consumes the branches list vs. the
  // worktrees list. Both effects below dispatch through this so adding
  // a new mode that needs branches only touches the predicate.
  const modeNeedsBranches = (mode: GitMode) =>
    mode === GitMode.SwitchBranch || mode === GitMode.CreateBranch || mode === GitMode.CreateWorktree
  const modeNeedsWorktrees = (mode: GitMode) => mode === GitMode.UseWorktree

  const refetchForMode = (mode: GitMode) => {
    if (dirtyWarningCopy(mode) !== null)
      fetchWorkingTree()
    if (modeNeedsBranches(mode))
      fetchBranches()
    if (modeNeedsWorktrees(mode))
      fetchWorktrees()
  }

  // The folder reset selects the default mode before this effect runs.
  // A path dependency could request status with the previous mode while browsing.
  // Fetch branches/worktrees when the path resolves to a known repo and
  // the active mode needs them. The combined effect re-runs whenever
  // readiness or the mode changes, or after a target reset. The empty-list guards make
  // mode toggles a no-op once a list is cached. When the parent supplies
  // `preloadedBranches`, the branches list is parent-owned — skip the
  // auto-fetch (the parent's bundle RPC is the single source).
  // Observe completed resets even when the default mode stays equal.
  createEffect(on(() => [
    props.gitInfo.showGitOptions(),
    activeMode(),
    resetGeneration(),
  ] as const, ([ready, mode]) => {
    if (!ready)
      return
    if (dirtyWarningCopy(mode) !== null && workingTreeState().kind !== 'known' && !workingTreeFetcher.loading())
      fetchWorkingTree()
    if (modeNeedsBranches(mode) && !props.preloadedBranches && branches().length === 0)
      fetchBranches()
    if (modeNeedsWorktrees(mode) && worktrees().length === 0)
      fetchWorktrees()
  }))

  // Re-fetch branches/worktrees when the refresh button is clicked.
  createEffect(on(() => props.refreshKey, () => {
    refetchForMode(activeMode())
  }, { defer: true }))

  // Re-roll the generated branch name after a background launch so consecutive
  // launches never collide on the same branch/worktree name.
  createEffect(on(() => props.branchResetNonce?.(), () => {
    if (activeMode() === GitMode.CreateBranch || activeMode() === GitMode.CreateWorktree)
      setBranchName(generateSlug(3, { format: 'kebab' }))
  }, { defer: true }))

  // Single uni-directional emit point: radio clicks and typed input
  // changes flow through `setRawMode` / `setBranchName` / etc.
  // → `intentFor` recomputes → this effect fires → parent's `setIntent`
  // lands. Dedup lives at the parent's signal (its `equals: shallowEqual`
  // skips notification for identity-equal intents) so no-op recomputes
  // here cost only one object allocation, not a downstream cascade.
  createEffect(() => props.onGitModeChange(intentFor(activeMode())))

  const randomizeBranch = () => {
    setBranchName(generateSlug(3, { format: 'kebab' }))
  }

  const renderDirtyWarning = (mode: GitMode) => (
    <>
      <Show when={(() => {
        const state = workingTreeState()
        return state.kind === 'known' && state.isDirty
      })()}
      >
        <div class={warningText}>{dirtyWarningCopy(mode)}</div>
      </Show>
      <Show when={workingTreeState().kind === 'unavailable'}>
        <div class={warningText} role="status">
          Working-tree status is unavailable.
          {' '}
          <button type="button" class="outline small" onClick={fetchWorkingTree} disabled={workingTreeFetcher.loading()}>Retry</button>
        </div>
      </Show>
    </>
  )

  const pickerGroups = () => activeMode() === GitMode.SwitchBranch
    ? checkoutGroups()
    : branchIndex()
  const renderBranchSelect = (selectProps: {
    value: string
    onChange: (v: string) => void
    showCurrent?: boolean
  }) => (
    <BranchSelect
      {...(activeMode() === GitMode.SwitchBranch
        ? {}
        : { baseLocalNames: branchIndex().localNames })}
      value={selectProps.value}
      onChange={selectProps.onChange}
      local={pickerGroups().local}
      remote={pickerGroups().remote}
      loading={branchesLoading()}
      currentBranch={attachedBranch()}
      {...(selectProps.showCurrent !== undefined
        ? { showCurrent: selectProps.showCurrent }
        : {})}
    />
  )

  // Shared "Branch Name + Randomize + error" + "Base Branch picker"
  // block. CreateBranch and CreateWorktree both render this identical
  // pair of fields under the same branchName()/branchError()/
  // selectedBaseBranch() signals — the only thing that varies is the
  // optional worktree-path preview the caller slots in below.
  const renderBranchNameAndBase = () => (
    <div class={styles.branchFieldsGrid}>
      <LabeledField
        label="Branch Name"
        actions={<RefreshButton onClick={randomizeBranch} title="Generate random name" />}
        error={branchError()}
        errorId={branchNameErrorId}
      >
        <input
          type="text"
          aria-label="Branch Name"
          aria-invalid={branchError()
            ? 'true'
            : undefined}
          aria-describedby={branchError()
            ? branchNameErrorId
            : undefined}
          value={branchName()}
          onInput={e => setBranchName(e.currentTarget.value)}
          placeholder="feature-branch"
        />
      </LabeledField>
      <LabeledField label="Base Branch">
        {renderBranchSelect({
          value: selectedBaseBranch(),
          onChange: setExplicitBase,
          showCurrent: true,
        })}
      </LabeledField>
    </div>
  )

  let modeMenuPanel: HTMLElement | undefined
  const isInline = () => props.variant === 'inline'
  const isChip = () => props.variant === 'chip'
  const validPillOptions = createMemo(() => {
    const options: readonly PillOptionSpec<GitMode>[] = enabledModeList().map(mode => ({
      key: mode,
      label: GIT_MODE_LABELS[mode],
    }))
    return isPillOptions(options)
      ? options
      : undefined
  })
  const renderModeMenu = () => (
    <DropdownMenu
      as="div"
      aria-label="Git options"
      class={styles.modeMenu}
      popoverRef={(el) => { modeMenuPanel = el }}
      onToggle={(open) => {
        if (!open)
          props.onClose?.()
      }}
      trigger={trigger => (
        <Show
          when={isChip()}
          fallback={(
            <button
              type="button"
              aria-label="Git mode"
              data-testid="git-mode-trigger"
              data-customized={activeMode() !== GitMode.Current
                ? 'true'
                : 'false'}
              {...trigger}
              class={styles.modeTrigger}
            >
              <span class={styles.modeTriggerLabel}>{GIT_MODE_LABELS[activeMode()]}</span>
              <Icon icon={ChevronDown} size="xs" class={fieldTriggerChevron} />
            </button>
          )}
        >
          <Tooltip text={props.gitInfo.info().currentBranch
            ? `${props.gitInfo.info().currentBranch} · ${GIT_MODE_LABELS[activeMode()]}`
            : GIT_MODE_LABELS[activeMode()]}
          >
            <button
              type="button"
              aria-label="Git mode"
              data-testid="git-mode-trigger"
              data-customized={activeMode() !== GitMode.Current
                ? 'true'
                : 'false'}
              {...trigger}
              class={contextCss.chip}
            >
              <Icon icon={GitBranch} size="xs" class={contextCss.chipIcon} />
              <Show when={props.gitInfo.info().currentBranch}>
                {branch => (
                  <>
                    <span class={contextCss.chipLabel}>{branch()}</span>
                    <span aria-hidden="true">·</span>
                  </>
                )}
              </Show>
              <span class={styles.modeTriggerLabel}>{GIT_MODE_LABELS[activeMode()]}</span>
              <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
            </button>
          </Tooltip>
        </Show>
      )}
    >
      <div role="menu" aria-label="Git options">
        <For each={enabledModeList()}>
          {mode => (
            <DropdownMenuCheckableItem
              kind="radio"
              label={GIT_MODE_LABELS[mode]}
              checked={activeMode() === mode}
              onSelect={() => {
                setRawMode(mode)
                modeMenuPanel?.hidePopover()
              }}
            />
          )}
        </For>
      </div>
    </DropdownMenu>
  )
  const subContentClass = () => (isInline() || isChip()
    ? styles.subContentInline
    : styles.subContent)

  const renderActiveSubContent = () => (
    <Switch>
      <Match when={activeMode() === GitMode.SwitchBranch}>
        <div class={subContentClass()}>
          {renderDirtyWarning(GitMode.SwitchBranch)}
          {renderBranchSelect({
            value: checkoutSelection.value(),
            onChange: checkoutSelection.select,
            // Label the current branch with `(current)` so the user
            // can see which one is the no-op pick — paired with the
            // checkoutBranchNoopNotice + disabled Apply below.
            showCurrent: true,
          })}
          <Show when={checkoutBranchNoopNotice()}>
            <div class={warningText}>{checkoutBranchNoopNotice()}</div>
          </Show>
        </div>
      </Match>
      <Match when={activeMode() === GitMode.CreateBranch}>
        <div class={subContentClass()}>
          {renderDirtyWarning(GitMode.CreateBranch)}
          {renderBranchNameAndBase()}
        </div>
      </Match>
      <Match when={activeMode() === GitMode.CreateWorktree}>
        <div class={subContentClass()}>
          {renderDirtyWarning(GitMode.CreateWorktree)}
          {renderBranchNameAndBase()}
          <Show when={worktreePath()}>
            <div class={pathPreview}>
              Worktree path:
              {' '}
              <Tooltip text={worktreePath()}><code>{tildify(worktreePath(), props.homeDir)}</code></Tooltip>
            </div>
          </Show>
        </div>
      </Match>
      <Match when={activeMode() === GitMode.UseWorktree}>
        <div class={subContentClass()}>
          <WorktreeSelect
            value={selectedWorktreePath()}
            onChange={setSelectedWorktreePath}
            worktrees={worktrees()}
            loading={worktreesLoading()}
            {...(props.homeDir !== undefined
              ? { homeDir: props.homeDir }
              : {})}
          />
        </div>
      </Match>
    </Switch>
  )

  return (
    <Show
      when={!isChip()}
      fallback={(
        <div class={contextCss.chipSection}>
          <section class={contextCss.chipItem} aria-label="Git options">
            {renderModeMenu()}
          </section>
          <Show when={activeMode() !== GitMode.Current}>
            <div class={`${contextCss.attachedPanel} ${contextCss.attachedGit}`}>
              {renderActiveSubContent()}
            </div>
          </Show>
        </div>
      )}
    >
      <section
        class={isInline()
          ? styles.inline
          : styles.card}
        aria-label="Git options"
      >
        <Show
          when={!isInline()}
          fallback={(
            <>
              <div class={labelRow}>Git options</div>
              <Show when={validPillOptions()} fallback={renderModeMenu()}>
                {options => (
                  <PillGroup
                    label="Git options"
                    small
                    options={options()}
                    selectedKey={activeMode()}
                    onSelect={mode => setRawMode(mode)}
                  />
                )}
              </Show>
            </>
          )}
        >
          <div class={styles.header}>
            <div class={styles.headerIdentity}>
              <span class={styles.title}>
                <Icon icon={GitBranch} size="xs" />
                Git options
              </span>
              <Show when={props.gitInfo.info().currentBranch}>
                <span
                  class={styles.branchBadge}
                  data-detached={props.gitInfo.info().attachedBranch
                    ? 'false'
                    : 'true'}
                >
                  <Show
                    when={props.gitInfo.info().attachedBranch}
                    fallback={`Detached HEAD: ${props.gitInfo.info().currentBranch}`}
                  >
                    <span class={srOnly}>Currently on branch: </span>
                    {props.gitInfo.info().currentBranch}
                  </Show>
                </span>
              </Show>
            </div>
            {renderModeMenu()}
          </div>
        </Show>

        {renderActiveSubContent()}
      </section>
    </Show>
  )
}
