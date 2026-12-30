import type { MessageInitShape } from '@bufbuild/protobuf'
import type { GitSetup, GitSetupSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { createMemo, createSignal } from 'solid-js'
import { shallowEqual } from '~/lib/shallowEqual'

/**
 * Identifiers for the GitOptions modes. Numeric enum (not string union)
 * so the comparison sites compile down to integer equality and TS
 * narrows discriminator-style switches exhaustively across the variants
 * of {@link GitModeIntent}.
 *
 * The NUMBERS are frontend-only and never leave memory, so reordering the
 * members stays safe. Anything that outlives the page -- the remembered
 * per-repository mode in browser storage -- stores a {@link GitModeToken}
 * instead, which is what keeps that promise true.
 */
export enum GitMode {
  Current,
  SwitchBranch,
  CreateBranch,
  CreateWorktree,
  UseWorktree,
}

/**
 * The name each mode goes by, EVERYWHERE it is named.
 *
 * One table so the dialog's radio and the menu item that opens the dialog on
 * that radio cannot drift: the item the user picks names what they then see.
 * `GitOptions` and `BranchContextMenu` held nine literals between them before
 * this, and pairing a mode with another mode's label was a plain typo away.
 *
 * `Record<GitMode, string>` makes a sixth mode a compile error rather than an
 * item that renders `undefined`.
 *
 * It lives HERE rather than in `GitOptions.tsx` because `BranchContextMenu`
 * renders once per branch row of every workspace, and `GitOptions.tsx` pulls in
 * `wordSlugs`, `workerRpc`, `BranchSelect`, `WorktreeSelect` and
 * `validate`. At run time this module imports only `solid-js` and
 * `~/lib/shallowEqual` (its proto imports are type-only and erased), and both
 * surfaces already import it -- so the table costs no new import edge.
 */
export const GIT_MODE_LABELS: Record<GitMode, string> = {
  [GitMode.Current]: 'Use Current State',
  [GitMode.SwitchBranch]: 'Switch to Branch',
  [GitMode.CreateBranch]: 'Create New Branch',
  [GitMode.CreateWorktree]: 'Create New Worktree',
  [GitMode.UseWorktree]: 'Use Existing Worktree',
}

/**
 * The serialized spelling of a mode, for anything that outlives the page.
 *
 * A token rather than the enum's number, because {@link GitMode}'s own doc
 * licenses reordering its members -- and it can only keep doing so while no
 * stored value depends on the numbering. A stale number would silently select
 * a different mode after a reorder; a stale token resolves to nothing and the
 * caller falls back.
 */
export type GitModeToken
  = | 'current'
    | 'switch-branch'
    | 'create-branch'
    | 'create-worktree'
    | 'use-worktree'

/**
 * A `Record`, so a sixth mode is a compile error rather than a mode that
 * silently cannot be remembered.
 */
const GIT_MODE_TOKENS: Record<GitMode, GitModeToken> = {
  [GitMode.Current]: 'current',
  [GitMode.SwitchBranch]: 'switch-branch',
  [GitMode.CreateBranch]: 'create-branch',
  [GitMode.CreateWorktree]: 'create-worktree',
  [GitMode.UseWorktree]: 'use-worktree',
}

/** The token to store for `mode`. */
export function gitModeToken(mode: GitMode): GitModeToken {
  return GIT_MODE_TOKENS[mode]
}

/**
 * The mode a stored token names, or undefined for anything else.
 *
 * `unknown` rather than `GitModeToken`, because the argument comes back off the
 * wire of browser storage: a previous build, a hand edit, or a truncated write
 * can put any JSON there.
 */
export function gitModeFromToken(stored: unknown): GitMode | undefined {
  if (typeof stored !== 'string')
    return undefined
  for (const [mode, token] of Object.entries(GIT_MODE_TOKENS)) {
    if (token === stored)
      return Number(mode) as GitMode
  }
  return undefined
}

/**
 * The seed intent for a dialog opened directly on `mode`.
 *
 * Every field is empty, because the values belong to GitOptions: it owns the
 * branch picker, the name input and the base-branch picker, and it emits a
 * complete intent for its active mode on its first flush. What this seed
 * carries is the MODE alone, which GitOptions reads once (untracked) to paint
 * the correct radio on the first render.
 *
 * A dialog that seeds nothing paints its default mode first and swaps a moment
 * later, so every menu item that opens the dialog on its own mode would flash
 * the same one before landing.
 */
export function initialIntentForMode(mode: GitMode): GitModeIntent {
  switch (mode) {
    case GitMode.Current:
      return { mode }
    case GitMode.SwitchBranch:
      return { mode, checkoutBranch: '', checkoutBranchError: null }
    case GitMode.CreateBranch:
      return {
        mode,
        createBranch: '',
        createBranchError: null,
        createBranchBase: '',
      }
    case GitMode.CreateWorktree:
      return {
        mode,
        worktreeBranch: '',
        worktreeBranchError: null,
        worktreeBaseBranch: '',
      }
    case GitMode.UseWorktree:
      return { mode, useWorktreePath: '' }
  }
}

/**
 * The same name as a MENU item that opens a dialog on that mode.
 *
 * The three ASCII dots are the whole difference from {@link GIT_MODE_LABELS},
 * and they belong to the menu: an item that opens a dialog says so, and a radio
 * inside that dialog does not.
 */
export function gitModeMenuLabel(mode: GitMode): string {
  return `${GIT_MODE_LABELS[mode]}…`
}

/**
 * A `Record`, not a `switch` with a `default`: a sixth mode added to `GitMode`
 * is then a compile error here rather than a mode that silently falls through
 * to "no warning". `null` states that a mode deliberately shows none.
 */
const DIRTY_WARNINGS: Record<GitMode, string | null> = {
  [GitMode.Current]: null,
  [GitMode.SwitchBranch]: 'The working copy has uncommitted changes. They stay in the working copy when you switch the branch. When the other branch changes the same files, Git refuses the switch and changes nothing.',
  [GitMode.CreateBranch]: 'The working copy has uncommitted changes. Creating a new branch will include them.',
  [GitMode.CreateWorktree]: 'The selected working copy has uncommitted changes that will not be transferred to the new worktree.',
  [GitMode.UseWorktree]: null,
}

/**
 * Per-mode dirty-worktree warning copy. Exported so tests can pin the exact
 * strings shown for each mode without rendering the full GitOptions component
 * (which depends on auth context, RPC mocks, etc.). Returns null for a mode
 * that surfaces no dirty-tree warning.
 */
export function dirtyWarningCopy(mode: GitMode): string | null {
  return DIRTY_WARNINGS[mode]
}

/**
 * Tagged-union payload emitted by GitOptions when the user's selection
 * changes. Each variant only carries fields that mode actually consumes
 * so callers don't have to pass undefined sentinels for unrelated modes.
 *
 * Every variant is a flat object of primitive fields, so `shallowEqual`
 * works as the `equals` callback for a `createMemo<GitModeIntent>` — `mode` is
 * itself one of the compared keys, so two variants with different modes differ
 * on that key whatever their shapes are.
 *
 * Do NOT restate that as a key-count argument. `CreateBranch` and
 * `CreateWorktree` carry four keys each, so a reader who believes the counts
 * discriminate would think dropping `mode` from a payload is safe. It is not.
 */
export type GitModeIntent
  = | { mode: GitMode.Current }
    | { mode: GitMode.SwitchBranch, checkoutBranch: string, checkoutBranchError: string | null }
    | { mode: GitMode.CreateBranch, createBranch: string, createBranchError: string | null, createBranchBase: string }
    | { mode: GitMode.CreateWorktree, worktreeBranch: string, worktreeBranchError: string | null, worktreeBaseBranch: string }
    /** `useWorktreeBranch` is for a stored choice of a worktree by its branch. The user selects a path. */
    | { mode: GitMode.UseWorktree, useWorktreePath: string, useWorktreeBranch?: string }

/**
 * Modes accepted by the ChangeBranchDialog. Defined here rather than at
 * the dialog so the validation helper and the dialog can both reference
 * the same tuple, and so {@link isChangeBranchSubmitDisabled} can
 * exhaustively check membership without enumerating each mode inline.
 */
export const CHANGE_BRANCH_MODES = [
  GitMode.SwitchBranch,
  GitMode.CreateBranch,
  GitMode.CreateWorktree,
] as const
export type ChangeBranchMode = (typeof CHANGE_BRANCH_MODES)[number]
export function isChangeBranchMode(mode: GitMode): mode is ChangeBranchMode {
  return CHANGE_BRANCH_MODES.includes(mode as ChangeBranchMode)
}

/**
 * The seed intent for a ChangeBranchDialog opened directly on `mode`.
 *
 * A narrowing delegate to {@link initialIntentForMode}, which covers all five
 * modes. The narrow signature is what the dialog wants -- it offers three -- and
 * a second copy of the per-mode field lists is what this avoids.
 */
export function changeBranchInitialIntent(mode: ChangeBranchMode): GitModeIntent {
  return initialIntentForMode(mode)
}

/**
 * The `git_setup` of an openAgent / openTerminal request. Absent means "use
 * the directory as it is"; a present setup selects exactly one mode, so a
 * stale value from a previously-selected mode cannot reach the wire.
 */
export type GitSetupInit = MessageInitShape<typeof GitSetupSchema>

/**
 * Per-mode projections from a narrowed {@link GitModeIntent} to the
 * `git_setup` of an openAgent / openTerminal request. Each helper takes the
 * matching variant directly (the caller already switched on `mode`).
 *
 * Use these from a `switch (intent.mode)` block where TypeScript has
 * already narrowed the intent; use {@link GitModeState.toGitSetup} from
 * call sites that submit across any active mode without switching.
 */
export function setupForCheckoutBranch(
  intent: Extract<GitModeIntent, { mode: GitMode.SwitchBranch }>,
): GitSetupInit {
  return {
    mode: { case: 'checkoutBranch', value: intent.checkoutBranch },
  }
}
export function setupForCreateBranch(
  intent: Extract<GitModeIntent, { mode: GitMode.CreateBranch }>,
): GitSetupInit {
  return {
    mode: {
      case: 'createBranch',
      value: { name: intent.createBranch, baseBranch: intent.createBranchBase },
    },
  }
}
export function setupForCreateWorktree(
  intent: Extract<GitModeIntent, { mode: GitMode.CreateWorktree }>,
): GitSetupInit {
  return {
    mode: {
      case: 'createWorktree',
      value: { branch: intent.worktreeBranch, baseBranch: intent.worktreeBaseBranch },
    },
  }
}
export function setupForUseWorktree(
  intent: Extract<GitModeIntent, { mode: GitMode.UseWorktree }>,
): GitSetupInit {
  return {
    mode: {
      case: 'useWorktree',
      value: {
        selector: intent.useWorktreeBranch
          ? { case: 'branch', value: intent.useWorktreeBranch }
          : { case: 'path', value: intent.useWorktreePath },
      },
    },
  }
}

/** The `git_setup` for any intent. The current state needs none, and the Worker then uses the folder as it is. */
export function setupForIntent(intent: GitModeIntent): GitSetupInit | undefined {
  switch (intent.mode) {
    case GitMode.Current:
      return undefined
    case GitMode.SwitchBranch:
      return setupForCheckoutBranch(intent)
    case GitMode.CreateBranch:
      return setupForCreateBranch(intent)
    case GitMode.CreateWorktree:
      return setupForCreateWorktree(intent)
    case GitMode.UseWorktree:
      return setupForUseWorktree(intent)
  }
}

/** The intent that stands for a stored `git_setup`. An absent one, or one without a mode, is the current state. */
export function intentForSetup(setup: GitSetup | undefined): GitModeIntent {
  const mode = setup?.mode
  switch (mode?.case) {
    case 'checkoutBranch':
      return { mode: GitMode.SwitchBranch, checkoutBranch: mode.value, checkoutBranchError: null }
    case 'createBranch':
      return { mode: GitMode.CreateBranch, createBranch: mode.value.name, createBranchError: null, createBranchBase: mode.value.baseBranch }
    case 'createWorktree':
      return { mode: GitMode.CreateWorktree, worktreeBranch: mode.value.branch, worktreeBranchError: null, worktreeBaseBranch: mode.value.baseBranch }
    case 'useWorktree':
      return mode.value.selector.case === 'branch'
        ? { mode: GitMode.UseWorktree, useWorktreePath: '', useWorktreeBranch: mode.value.selector.value }
        : { mode: GitMode.UseWorktree, useWorktreePath: mode.value.selector.value ?? '' }
    default:
      return { mode: GitMode.Current }
  }
}

/**
 * Reactive store for the active GitModeIntent. GitOptions emits intents
 * via `handleGitModeChange` (a thin setter wrapper), consumers read
 * `currentIntent()` to validate or `toGitSetup()` to build an RPC
 * payload. The intent is the single source of truth — there are no
 * parallel per-mode signals to keep in lockstep.
 *
 * `initial` lets a dialog opening on a non-default mode (e.g.
 * ChangeBranchDialog defaults to `SwitchBranch`) seed the signal up
 * front so the radio paints correctly on first render — GitOptions
 * reads its mode from this signal, so without the seed the dialog
 * would briefly show `Current` before the first emit replaces it.
 */
export function useGitModeState(initial: GitModeIntent = { mode: GitMode.Current }) {
  // Compare intents structurally at the signal so equal writes from
  // GitOptions and direct callers do not notify downstream effects.
  const [currentIntent, setIntent] = createSignal<GitModeIntent>(
    initial,
    { equals: shallowEqual },
  )

  // Memoed so per-keystroke writes inside a single mode (e.g. typing in
  // the CreateBranch input updates `currentIntent` via shallowEqual but
  // leaves `.mode` unchanged) don't refire every `gitMode()`-dependent
  // <Show> / effect downstream.
  const gitMode = createMemo(() => currentIntent().mode)
  const handleGitModeChange = (next: GitModeIntent) => setIntent(next)

  /** The `git_setup` that openAgent and openTerminal send for the present choice. */
  const toGitSetup = (): GitSetupInit | undefined => setupForIntent(currentIntent())

  return {
    gitMode,
    handleGitModeChange,
    toGitSetup,
    currentIntent,
  }
}

export type GitModeState = ReturnType<typeof useGitModeState>
