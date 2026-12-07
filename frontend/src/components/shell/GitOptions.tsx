import type { Accessor, Component, JSX } from 'solid-js'
import type { GitBranchEntry } from '~/generated/proto/leapmux/v1/git_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { GitPathInfo } from '~/hooks/useGitPathInfo'
import { generateSlug } from 'random-word-slugs'
import { batch, createEffect, createMemo, createSignal, on, Show, untrack } from 'solid-js'
import { workerGit } from '~/api/workerRpc'
import { labelRow, pathPreview, radioGroup, radioRow, radioSubContent } from '~/components/common/Dialog.css'
import { LabeledField } from '~/components/common/LabeledField'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { WorktreeSelect } from '~/components/shell/WorktreeSelect'
import { BranchSelect } from '~/components/workspace/BranchSelect'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { dirtyWarningCopy, GIT_MODE_LABELS, GitMode } from '~/hooks/useGitModeState'
import { createLogger } from '~/lib/logger'
import { detectFlavor, join, parentDirectory, tildify } from '~/lib/paths'
import { stripRemotePrefix, validateBranchName } from '~/lib/validate'
import { warningText } from '~/styles/shared.css'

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
  /**
   * Every name that should count as a collision when the user types a
   * new branch name. Local branches contribute their exact name; remote
   * branches additionally contribute the FIRST `/`-separated suffix
   * (mirroring `gitutil.StripRemotePrefix` and the frontend
   * `stripRemotePrefix` helper, which both strip exactly one leading
   * segment). A remote `origin/feature/foo` flags `feature/foo` but
   * NOT `foo` — `foo` cannot collide via the worker's single-segment
   * strip, and the earlier "expand every `/`" pass over-blocked
   * legitimate names users wanted to type on repos with deep remote
   * namespaces.
   */
  existingNames: Set<string>
  /** Local branch names only — used to detect "this remote shadows an existing local". */
  localNames: Set<string>
}

/**
 * Walk `branches` once and produce the local/remote partition plus the
 * collision-name sets the dialog's validation needs. Exported so unit
 * tests can pin the remote suffix-expansion semantics without mounting
 * GitOptions.
 */
export function indexBranches(branches: readonly GitBranchEntry[]): BranchIndex {
  const local: GitBranchEntry[] = []
  const remote: GitBranchEntry[] = []
  const existingNames = new Set<string>()
  const localNames = new Set<string>()
  for (const b of branches) {
    existingNames.add(b.name)
    if (b.isRemote) {
      remote.push(b)
      const idx = b.name.indexOf('/')
      if (idx !== -1) {
        existingNames.add(b.name.slice(idx + 1))
      }
    }
    else {
      local.push(b)
      localNames.add(b.name)
    }
  }
  return {
    local,
    remote,
    existingNames,
    localNames,
  }
}

/** The branch-name error node's id, so its input can point at it. */
const BRANCH_NAME_ERROR_ID = 'git-options-branch-name-error'

type WorkingTreeState
  = { kind: 'unrequested' }
    | { kind: 'known', isDirty: boolean }
    | { kind: 'unavailable' }

export const GitOptions: Component<GitOptionsProps> = (props) => {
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
  const [selectedCheckoutBranch, setSelectedCheckoutBranch] = createSignal('')
  // Base branch picker. Shared between CreateBranch and CreateWorktree
  // for the same reason as branchName above.
  const [selectedBaseBranch, setSelectedBaseBranch] = createSignal('')
  const [baseSelectionExplicit, setBaseSelectionExplicit] = createSignal(false)
  const [listedAttachedBranch, setListedAttachedBranch] = createSignal<string | null>(null)

  // Worktree list for use-worktree mode. The main working tree is
  // filtered out below, so every stored entry is a linked worktree.
  const [worktrees, setWorktrees] = createSignal<{ path: string, branch: string }[]>([])
  const [selectedWorktreePath, setSelectedWorktreePath] = createSignal('')
  const [workingTreeState, setWorkingTreeState] = createSignal<WorkingTreeState>({ kind: 'unrequested' })

  // Single pass over branches() that yields the local/remote partition
  // AND the existing-name / local-name sets every downstream check
  // needs. The `local` / `remote` arrays feed every BranchSelect this
  // dialog renders (one per Switch/CreateBase) so the picker doesn't
  // re-partition on its own. See {@link indexBranches} for the exact
  // remote suffix-expansion semantics.
  const branchIndex = createMemo(() => indexBranches(branches()))

  const branchExists = (name: string) => branchIndex().existingNames.has(name)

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

  const localBranchNames = createMemo(() => branchIndex().localNames)

  // Hint when the SwitchBranch destination would resolve to the branch
  // the working directory is already on. The dialog also blocks submit
  // via isChangeBranchSubmitDisabled / isSwitchBranchNoop — this memo
  // is the user-facing copy that explains why Apply is disabled.
  // Handles both a direct local match and a remote ref (e.g.
  // `origin/main` while on `main`) whose strip-to-local equals current.
  const checkoutBranchNoopNotice = createMemo(() => {
    const selected = selectedCheckoutBranch()
    if (!selected)
      return null
    const cur = props.gitInfo.info().attachedBranch
    if (!cur)
      return null
    if (selected === cur)
      return 'Working directory is already on this branch.'
    const entry = branches().find(b => b.name === selected)
    if (entry?.isRemote && stripRemotePrefix(selected) === cur)
      return `Working directory is already on local branch "${cur}".`
    return null
  })

  // Warn when a remote branch is selected but a local branch with the
  // same name already exists AND that local isn't the current branch.
  // The "current" overlap is surfaced by checkoutBranchNoopNotice with
  // submit disabled — this warning is for the still-actionable case.
  const checkoutBranchWarning = createMemo(() => {
    const selected = selectedCheckoutBranch()
    if (!selected)
      return null
    const entry = branches().find(b => b.name === selected)
    if (!entry?.isRemote)
      return null
    const localName = stripRemotePrefix(selected)
    if (!localBranchNames().has(localName))
      return null
    if (localName === props.gitInfo.info().attachedBranch)
      return null
    return `Local branch "${localName}" already exists and will be checked out instead.`
  })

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
      setInternalBranches(resp.branches)
      setListedAttachedBranch(resp.attachedBranch)
    },
    onError: err => log.warn('Failed to list git branches', err),
  })
  const branchesLoading = () => props.preloadedBranchesLoading?.() ?? branchFetcher.loading()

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

  // Only authoritative attachment seeds an automatic base. An explicit choice
  // survives refresh; a detached response clears an automatic previous base.
  createEffect(() => {
    if (baseSelectionExplicit())
      return
    const attached = props.preloadedBranches
      ? props.gitInfo.info().attachedBranch
      : listedAttachedBranch() ?? props.gitInfo.info().attachedBranch
    setSelectedBaseBranch(attached)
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

  // Build the intent for a given mode using whatever typed values are
  // live right now. Shared by the per-mode auto-emit effect, the radio
  // click handler, and the (worker, path) reset — keeping all three in
  // lockstep means a new mode variant only needs editing here.
  const intentFor = (mode: GitMode): GitModeIntent => {
    switch (mode) {
      case GitMode.Current:
        return { mode }
      case GitMode.SwitchBranch:
        return {
          mode,
          checkoutBranch: selectedCheckoutBranch(),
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
      setSelectedCheckoutBranch('')
      setBaseSelectionExplicit(false)
      setListedAttachedBranch(null)
      setSelectedBaseBranch('')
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

  const renderBranchSelect = (selectProps: {
    value: string
    onChange: (v: string) => void
    showCurrent?: boolean
  }) => (
    <BranchSelect
      value={selectProps.value}
      onChange={selectProps.onChange}
      local={branchIndex().local}
      remote={branchIndex().remote}
      loading={branchesLoading()}
      currentBranch={props.gitInfo.info().attachedBranch}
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
    <>
      <LabeledField
        label="Branch Name"
        actions={<RefreshButton onClick={randomizeBranch} title="Generate random name" />}
        error={branchError()}
        errorId={BRANCH_NAME_ERROR_ID}
      >
        <input
          type="text"
          aria-label="Branch Name"
          aria-invalid={branchError()
            ? 'true'
            : undefined}
          aria-describedby={branchError()
            ? BRANCH_NAME_ERROR_ID
            : undefined}
          value={branchName()}
          onInput={e => setBranchName(e.currentTarget.value)}
          placeholder="feature-branch"
        />
      </LabeledField>
      <LabeledField label="Base Branch">
        {renderBranchSelect({
          value: selectedBaseBranch(),
          onChange: (value) => {
            setBaseSelectionExplicit(true)
            setSelectedBaseBranch(value)
          },
          showCurrent: true,
        })}
      </LabeledField>
    </>
  )

  // Per-mode row: enabledModes() controls the whole block, the active mode
  // controls the sub-content. Callers own the `<div class={radioSubContent}>`
  // wrapper inside `children` so the Current mode can omit it when there's
  // no branch to display (an empty wrapper would still take a `gap` slot
  // in `radioGroup`).
  //
  // The label comes from the shared table, NOT from a prop: pairing a mode with
  // another mode's label is then impossible, and the menu item that opens this
  // dialog on that radio reads the same table.
  const ModeRadio: Component<{ mode: GitMode, children?: JSX.Element }> = rp => (
    <Show when={enabledModes().has(rp.mode)}>
      <label class={radioRow}>
        <input
          type="radio"
          name="git-mode"
          checked={activeMode() === rp.mode}
          onChange={() => setRawMode(rp.mode)}
        />
        {GIT_MODE_LABELS[rp.mode]}
      </label>
      <Show when={activeMode() === rp.mode}>
        {rp.children}
      </Show>
    </Show>
  )

  return (
    <div class="vstack gap-2">
      <div class={labelRow}>Git options</div>
      <div class={radioGroup}>
        <ModeRadio mode={GitMode.Current}>
          <Show when={props.gitInfo.info().currentBranch}>
            <div class={radioSubContent}>
              <div class={pathPreview}>
                {props.gitInfo.info().attachedBranch
                  ? 'Currently on branch: '
                  : 'Detached HEAD: '}
                {props.gitInfo.info().currentBranch}
              </div>
            </div>
          </Show>
        </ModeRadio>

        <ModeRadio mode={GitMode.SwitchBranch}>
          <div class={radioSubContent}>
            {renderDirtyWarning(GitMode.SwitchBranch)}
            {renderBranchSelect({
              value: selectedCheckoutBranch(),
              onChange: setSelectedCheckoutBranch,
              // Label the current branch with `(current)` so the user
              // can see which one is the no-op pick — paired with the
              // checkoutBranchNoopNotice + disabled Apply below.
              showCurrent: true,
            })}
            <Show when={checkoutBranchNoopNotice()}>
              <div class={warningText}>{checkoutBranchNoopNotice()}</div>
            </Show>
            <Show when={checkoutBranchWarning()}>
              <div class={warningText}>{checkoutBranchWarning()}</div>
            </Show>
          </div>
        </ModeRadio>

        <ModeRadio mode={GitMode.CreateBranch}>
          <div class={radioSubContent}>
            {renderDirtyWarning(GitMode.CreateBranch)}
            {renderBranchNameAndBase()}
          </div>
        </ModeRadio>

        <ModeRadio mode={GitMode.CreateWorktree}>
          <div class={radioSubContent}>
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
        </ModeRadio>

        <ModeRadio mode={GitMode.UseWorktree}>
          <div class={radioSubContent}>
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
        </ModeRadio>
      </div>
    </div>
  )
}
