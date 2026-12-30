import type { MessageInitShape } from '@bufbuild/protobuf'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import { create } from '@bufbuild/protobuf'
import { createEffect, createRoot } from 'solid-js'
import { describe, expect, it, onTestFinished } from 'vitest'
import { GitSetupSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  CHANGE_BRANCH_MODES,
  changeBranchInitialIntent,
  dirtyWarningCopy,
  GIT_MODE_LABELS,
  GitMode,
  gitModeFromToken,
  gitModeMenuLabel,
  gitModeToken,
  initialIntentForMode,
  intentForSetup,
  isChangeBranchMode,
  setupForCheckoutBranch,
  setupForCreateBranch,
  setupForCreateWorktree,
  setupForIntent,
  setupForUseWorktree,
  useGitModeState,
} from '~/hooks/useGitModeState'
import { shallowEqual } from '~/lib/shallowEqual'
import { flush } from '~/test-support/async'

// useGitModeState uses shallowEqual as the intent signal's equality callback.
// It suppresses downstream notifications when GitOptions or a direct caller
// supplies an unchanged intent. These tests cover equality for each intent variant.

function switchBranch(checkoutBranch: string, checkoutBranchError: string | null = null): GitModeIntent {
  return { mode: GitMode.SwitchBranch, checkoutBranch, checkoutBranchError }
}

function createBranch(overrides: Partial<{
  createBranch: string
  createBranchError: string | null
  createBranchBase: string
}> = {}): GitModeIntent {
  return {
    mode: GitMode.CreateBranch,
    createBranch: overrides.createBranch ?? 'feature-x',
    createBranchError: overrides.createBranchError ?? null,
    createBranchBase: overrides.createBranchBase ?? 'main',
  }
}

function createWorktree(overrides: Partial<{
  worktreeBranch: string
  worktreeBranchError: string | null
  worktreeBaseBranch: string
}> = {}): GitModeIntent {
  return {
    mode: GitMode.CreateWorktree,
    worktreeBranch: overrides.worktreeBranch ?? 'feature-x',
    worktreeBranchError: overrides.worktreeBranchError ?? null,
    worktreeBaseBranch: overrides.worktreeBaseBranch ?? 'main',
  }
}

describe('shallowEqual (GitModeIntent semantics)', () => {
  it('reports unequal across different modes', () => {
    expect(shallowEqual({ mode: GitMode.Current }, switchBranch('main'))).toBe(false)
    expect(shallowEqual(createBranch(), createWorktree())).toBe(false)
    expect(shallowEqual(
      { mode: GitMode.UseWorktree, useWorktreePath: '/wt' },
      { mode: GitMode.Current },
    )).toBe(false)
  })

  it('current variant equals itself (no fields to compare)', () => {
    expect(shallowEqual({ mode: GitMode.Current }, { mode: GitMode.Current })).toBe(true)
  })

  it('compares checkoutBranch for the switchBranch variant', () => {
    expect(shallowEqual(switchBranch('main'), switchBranch('main'))).toBe(true)
    expect(shallowEqual(switchBranch('main'), switchBranch('dev'))).toBe(false)
  })

  it('compares all three payload fields for the createBranch variant', () => {
    const base = createBranch({ createBranch: 'feat', createBranchBase: 'main', createBranchError: null })
    expect(shallowEqual(base, createBranch({ createBranch: 'feat', createBranchBase: 'main', createBranchError: null }))).toBe(true)
    // Each field flip should break equality independently.
    expect(shallowEqual(base, createBranch({ createBranch: 'other', createBranchBase: 'main', createBranchError: null }))).toBe(false)
    expect(shallowEqual(base, createBranch({ createBranch: 'feat', createBranchBase: 'dev', createBranchError: null }))).toBe(false)
    expect(shallowEqual(base, createBranch({ createBranch: 'feat', createBranchBase: 'main', createBranchError: 'invalid' }))).toBe(false)
  })

  it('compares all three payload fields for the createWorktree variant', () => {
    const base = createWorktree()
    expect(shallowEqual(base, createWorktree())).toBe(true)
    expect(shallowEqual(base, createWorktree({ worktreeBranch: 'other' }))).toBe(false)
    expect(shallowEqual(base, createWorktree({ worktreeBaseBranch: 'dev' }))).toBe(false)
    expect(shallowEqual(base, createWorktree({ worktreeBranchError: 'bad' }))).toBe(false)
  })

  it('compares useWorktreePath for the useWorktree variant', () => {
    const a: GitModeIntent = { mode: GitMode.UseWorktree, useWorktreePath: '/wt-a' }
    const b: GitModeIntent = { mode: GitMode.UseWorktree, useWorktreePath: '/wt-a' }
    const c: GitModeIntent = { mode: GitMode.UseWorktree, useWorktreePath: '/wt-b' }
    expect(shallowEqual(a, b)).toBe(true)
    expect(shallowEqual(a, c)).toBe(false)
  })

  it('treats null and "" as distinct error states (so a typo-clear fires onGitModeChange)', () => {
    // Regression guard: an empty-string error vs. null error are
    // semantically different to dialogValidation — null means "no
    // validation problem", "" would be a programming bug but must not
    // accidentally compare equal.
    const cleared = createBranch({ createBranchError: null })
    const empty = createBranch({ createBranchError: '' })
    expect(shallowEqual(cleared, empty)).toBe(false)
  })
})

describe('useGitModeState', () => {
  it('seeds to the Current variant when no initial intent is provided', () => {
    const s = useGitModeState()
    expect(s.gitMode()).toBe(GitMode.Current)
    expect(s.currentIntent()).toEqual({ mode: GitMode.Current })
  })

  it('seeds to the provided initial intent so the dialog opens on the right mode', () => {
    // ChangeBranchDialog opens on SwitchBranch (Current is intentionally
    // excluded from its enabled modes). Without this seed the radio
    // would paint Current on first render before GitOptions' on-mount
    // emit overrode it — a one-frame flicker, and also `state.gitMode()`
    // reads in dialog Show conditions would briefly see Current.
    const seed: GitModeIntent = { mode: GitMode.SwitchBranch, checkoutBranch: '', checkoutBranchError: null }
    const s = useGitModeState(seed)
    expect(s.gitMode()).toBe(GitMode.SwitchBranch)
    expect(s.currentIntent()).toEqual(seed)
  })

  it('seeded initial intent propagates through toGitSetup', () => {
    // The RPC-payload projection must respect the seed too — a dialog
    // that submits before any user interaction (unlikely but possible)
    // would otherwise ship no setup despite the visible mode.
    const s = useGitModeState({
      mode: GitMode.CreateBranch,
      createBranch: 'feat',
      createBranchError: null,
      createBranchBase: 'main',
    })
    expect(s.toGitSetup()).toEqual({
      mode: {
        case: 'createBranch',
        value: { name: 'feat', baseBranch: 'main' },
      },
    })
  })

  it('swaps the variant cleanly when handleGitModeChange runs after a seed (no leftover seed fields)', () => {
    // Defensive: the signal's `equals: shallowEqual` could mask a
    // setter that forgot to clear a previous variant's fields. The
    // initial-intent path must not be a special case — once
    // handleGitModeChange runs, the new variant is the only truth.
    const s = useGitModeState({ mode: GitMode.SwitchBranch, checkoutBranch: 'main', checkoutBranchError: null })
    s.handleGitModeChange({ mode: GitMode.Current })
    expect(s.gitMode()).toBe(GitMode.Current)
    expect(s.currentIntent()).toEqual({ mode: GitMode.Current })
    expect(s.toGitSetup()).toBeUndefined()
  })

  it('swaps the active variant atomically when handleGitModeChange runs', () => {
    const s = useGitModeState()
    s.handleGitModeChange(switchBranch('main'))
    expect(s.gitMode()).toBe(GitMode.SwitchBranch)
    expect(s.currentIntent()).toEqual({ mode: GitMode.SwitchBranch, checkoutBranch: 'main', checkoutBranchError: null })
  })

  it('leaves the setup absent when toGitSetup runs in the Current mode', () => {
    // Absent means "use the directory as it is" on the worker.
    const s = useGitModeState()
    expect(s.toGitSetup()).toBeUndefined()
  })

  it('does not carry a previous variant into the setup when switching modes', () => {
    // Regression guard: the setup holds one case, so a mode toggle can
    // never submit a stale value from the previous mode on the wire.
    const s = useGitModeState()
    s.handleGitModeChange(createBranch({ createBranch: 'old', createBranchBase: 'main' }))
    s.handleGitModeChange(switchBranch('newBranch'))
    expect(s.toGitSetup()).toEqual({
      mode: { case: 'checkoutBranch', value: 'newBranch' },
    })
  })

  it('dedupes gitMode() across same-mode field updates (memo equality)', async () => {
    // Regression guard for the `gitMode = createMemo(() => currentIntent().mode)`
    // optimization. CreateBranch field-level writes (per-keystroke in the
    // branch-name input) change `currentIntent` but leave `.mode`
    // unchanged. A plain `() => currentIntent().mode` accessor would
    // refire every `<Show when={state.gitMode() === X}>` and every
    // gitMode-keyed effect on every keystroke. The memo's default `===`
    // equality drops same-mode emissions.
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const s = useGitModeState()
      let runs = 0
      createEffect(() => {
        void s.gitMode()
        runs++
      })
      await flush()
      expect(runs).toBe(1)

      // Enter CreateBranch — mode changes, expect a refire.
      s.handleGitModeChange(createBranch({ createBranch: 'feat', createBranchBase: 'main' }))
      await flush()
      expect(runs).toBe(2)

      // Per-keystroke field update inside CreateBranch — mode unchanged,
      // gitMode() subscriber must stay quiet.
      s.handleGitModeChange(createBranch({ createBranch: 'featu', createBranchBase: 'main' }))
      s.handleGitModeChange(createBranch({ createBranch: 'featur', createBranchBase: 'main' }))
      s.handleGitModeChange(createBranch({ createBranch: 'feature', createBranchBase: 'main' }))
      await flush()
      expect(runs).toBe(2)

      // Base-branch field change inside CreateBranch — still same mode.
      s.handleGitModeChange(createBranch({ createBranch: 'feature', createBranchBase: 'dev' }))
      await flush()
      expect(runs).toBe(2)

      // Mode flip — must refire.
      s.handleGitModeChange(switchBranch('main'))
      await flush()
      expect(runs).toBe(3)
    })
  })

  it('does NOT refire downstream effects when handleGitModeChange receives a structurally-identical intent', async () => {
    // Regression guard for the `{ equals: shallowEqual }` option on the
    // intent signal. Without it, every handleGitModeChange call would
    // notify subscribers even when the payload didn't change — defeating
    // every consumer's own dedup work.
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const s = useGitModeState()
      let runs = 0
      createEffect(() => {
        // Track currentIntent identity; bumps on every setIntent call
        // unless the signal's `equals` short-circuits it.
        void s.currentIntent()
        runs++
      })
      await flush()
      expect(runs).toBe(1)

      s.handleGitModeChange(switchBranch('main'))
      await flush()
      expect(runs).toBe(2)

      // Identical-shape intent: equals should drop it.
      s.handleGitModeChange(switchBranch('main'))
      await flush()
      expect(runs).toBe(2)

      // A real change does fire.
      s.handleGitModeChange(switchBranch('dev'))
      await flush()
      expect(runs).toBe(3)
    })
  })
})

describe('isChangeBranchMode', () => {
  it('admits the three modes the dialog renders', () => {
    expect(isChangeBranchMode(GitMode.SwitchBranch)).toBe(true)
    expect(isChangeBranchMode(GitMode.CreateBranch)).toBe(true)
    expect(isChangeBranchMode(GitMode.CreateWorktree)).toBe(true)
  })

  it('rejects modes the dialog never offers', () => {
    // Defensive: `current` (excluded from CHANGE_BRANCH_MODES) and
    // `use-worktree` (a different dialog's mode) must both fail. A
    // dialog opened against an unseeded useGitModeState would briefly
    // observe Current — the predicate rejects it so submit stays refused.
    expect(isChangeBranchMode(GitMode.Current)).toBe(false)
    expect(isChangeBranchMode(GitMode.UseWorktree)).toBe(false)
  })

  it('exposes exactly the three admitted modes via CHANGE_BRANCH_MODES', () => {
    // Pin the three modes that the predicate and ChangeBranchDialog admit.
    expect([...CHANGE_BRANCH_MODES].toSorted()).toEqual(
      [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree].toSorted(),
    )
  })
})

// ----- Per-mode setup projections -----
//
// ChangeBranchDialog dispatches to a specific RPC inside a switch on
// `intent.mode` and reads the narrowed intent directly. The setupFor*
// helpers are the per-mode projection onto the `git_setup` of an openAgent /
// openTerminal request. Each test below pins the exact case and value, so the
// `toEqual` assertions are intentional (not `toMatchObject`).

describe('setupForCheckoutBranch', () => {
  it('selects checkout_branch with the target', () => {
    expect(setupForCheckoutBranch({
      mode: GitMode.SwitchBranch,
      checkoutBranch: 'origin/main',
      checkoutBranchError: null,
    })).toEqual({
      mode: { case: 'checkoutBranch', value: 'origin/main' },
    })
  })

  it('forwards an empty target verbatim — the dialog controls submit, not this projection', () => {
    // Defensive: the helper does not own validation. The submit rule lives
    // in dialogValidation, and the worker refuses an empty checkout_branch.
    expect(setupForCheckoutBranch({
      mode: GitMode.SwitchBranch,
      checkoutBranch: '',
      checkoutBranchError: null,
    })).toEqual({
      mode: { case: 'checkoutBranch', value: '' },
    })
  })
})

describe('setupForCreateBranch', () => {
  it('selects create_branch with the name and base', () => {
    expect(setupForCreateBranch({
      mode: GitMode.CreateBranch,
      createBranch: 'feature/x',
      createBranchError: null,
      createBranchBase: 'main',
    })).toEqual({
      mode: {
        case: 'createBranch',
        value: { name: 'feature/x', baseBranch: 'main' },
      },
    })
  })

  it('forwards an empty base; the worker treats "" as the current branch', () => {
    // The base-branch picker can legitimately be left blank. The
    // projection must pass that through so the backend's
    // current-branch fallback fires.
    expect(setupForCreateBranch({
      mode: GitMode.CreateBranch,
      createBranch: 'feat',
      createBranchError: null,
      createBranchBase: '',
    })).toEqual({
      mode: {
        case: 'createBranch',
        value: { name: 'feat', baseBranch: '' },
      },
    })
  })
})

describe('setupForCreateWorktree', () => {
  it('selects create_worktree with the branch and base', () => {
    expect(setupForCreateWorktree({
      mode: GitMode.CreateWorktree,
      worktreeBranch: 'feature/wt',
      worktreeBranchError: null,
      worktreeBaseBranch: 'main',
    })).toEqual({
      mode: {
        case: 'createWorktree',
        value: { branch: 'feature/wt', baseBranch: 'main' },
      },
    })
  })

  it('selects create_worktree even when the branch is empty (validation is upstream)', () => {
    // The case is the discriminator: a CreateWorktree intent must select
    // create_worktree regardless of the branch, so the worker refuses the
    // empty branch with a precise error instead of using the directory.
    expect(setupForCreateWorktree({
      mode: GitMode.CreateWorktree,
      worktreeBranch: '',
      worktreeBranchError: 'Branch name is required',
      worktreeBaseBranch: '',
    })).toEqual({
      mode: {
        case: 'createWorktree',
        value: { branch: '', baseBranch: '' },
      },
    })
  })
})

describe('setupForUseWorktree', () => {
  it('selects the exact worktree path', () => {
    expect(setupForUseWorktree({
      mode: GitMode.UseWorktree,
      useWorktreePath: '/abs/path',
    })).toEqual({
      mode: {
        case: 'useWorktree',
        value: {
          selector: { case: 'path', value: '/abs/path' },
        },
      },
    })
  })
})

describe('toGitSetup projects every active mode onto one setup case', () => {
  // toGitSetup is what consumers actually call (AgentLaunchFields,
  // TerminalLaunchFields). Asserting on the concrete
  // payload — not on equality with the helper invocation we'd otherwise
  // compare to — catches a refactor that swaps in the wrong helper.
  it('selects checkout_branch for the switchBranch mode', () => {
    const s = useGitModeState()
    s.handleGitModeChange(switchBranch('main'))
    expect(s.toGitSetup()).toEqual({
      mode: { case: 'checkoutBranch', value: 'main' },
    })
  })

  it('selects create_branch for the createBranch mode', () => {
    const s = useGitModeState()
    s.handleGitModeChange(createBranch({ createBranch: 'feat', createBranchBase: 'main' }))
    expect(s.toGitSetup()).toEqual({
      mode: {
        case: 'createBranch',
        value: { name: 'feat', baseBranch: 'main' },
      },
    })
  })

  it('selects create_worktree for the createWorktree mode', () => {
    const s = useGitModeState()
    s.handleGitModeChange(createWorktree({ worktreeBranch: 'feat-wt', worktreeBaseBranch: 'main' }))
    expect(s.toGitSetup()).toEqual({
      mode: {
        case: 'createWorktree',
        value: { branch: 'feat-wt', baseBranch: 'main' },
      },
    })
  })

  it('sends the selected worktree path', () => {
    const s = useGitModeState()
    s.handleGitModeChange({ mode: GitMode.UseWorktree, useWorktreePath: '/wt' })
    expect(s.toGitSetup()).toEqual({
      mode: {
        case: 'useWorktree',
        value: {
          selector: { case: 'path', value: '/wt' },
        },
      },
    })
  })

  it('current leaves the setup absent', () => {
    const s = useGitModeState()
    s.handleGitModeChange(switchBranch('main'))
    s.handleGitModeChange({ mode: GitMode.Current })
    expect(s.toGitSetup()).toBeUndefined()
  })

  it('mints a fresh setup per call, so a mutation cannot leak', () => {
    const s = useGitModeState()
    s.handleGitModeChange(switchBranch('main'))
    const first = s.toGitSetup()
    expect(s.toGitSetup()).not.toBe(first)
  })
})

// The seed the branch context menu's three items hand ChangeBranchDialog. It
// carries the MODE alone -- GitOptions owns every field and emits a complete
// intent on its first flush -- so each item paints its own radio immediately
// instead of flashing SwitchBranch first.
describe('changeBranchInitialIntent', () => {
  it('returns the matching variant for each mode', () => {
    expect(changeBranchInitialIntent(GitMode.SwitchBranch)).toEqual({
      mode: GitMode.SwitchBranch,
      checkoutBranch: '',
      checkoutBranchError: null,
    })
    expect(changeBranchInitialIntent(GitMode.CreateBranch)).toEqual({
      mode: GitMode.CreateBranch,
      createBranch: '',
      createBranchError: null,
      createBranchBase: '',
    })
    expect(changeBranchInitialIntent(GitMode.CreateWorktree)).toEqual({
      mode: GitMode.CreateWorktree,
      worktreeBranch: '',
      worktreeBranchError: null,
      worktreeBaseBranch: '',
    })
  })

  it('covers every mode the dialog offers', () => {
    for (const mode of CHANGE_BRANCH_MODES)
      expect(changeBranchInitialIntent(mode).mode).toBe(mode)
  })

  // The seed feeds `useGitModeState`, whose `toGitSetup` must select the
  // seeded mode with empty values if the dialog is submitted before GitOptions
  // emits, so the worker refuses the empty value instead of guessing.
  it('projects to the seeded case with empty values', () => {
    expect(useGitModeState(changeBranchInitialIntent(GitMode.SwitchBranch)).toGitSetup())
      .toEqual({
        mode: { case: 'checkoutBranch', value: '' },
      })
    expect(useGitModeState(changeBranchInitialIntent(GitMode.CreateBranch)).toGitSetup())
      .toEqual({
        mode: {
          case: 'createBranch',
          value: { name: '', baseBranch: '' },
        },
      })
    expect(useGitModeState(changeBranchInitialIntent(GitMode.CreateWorktree)).toGitSetup())
      .toEqual({
        mode: {
          case: 'createWorktree',
          value: { branch: '', baseBranch: '' },
        },
      })
  })

  it('mints a fresh object per call, so a mutation cannot leak', () => {
    const first = changeBranchInitialIntent(GitMode.CreateBranch)
    expect(changeBranchInitialIntent(GitMode.CreateBranch)).not.toBe(first)
  })
})

// ----- Labels and the serialized token -----
//
// The label and token tables use Record<GitMode, …>, so the compiler requires
// an entry for each mode. The runtime count assertion below detects a new
// label-table entry missing from the pinned tuple.
//
// Do NOT iterate `Object.values(GitMode)` instead. An unannotated numeric enum
// emits reverse mappings, so it yields TEN entries -- five names and five
// numbers -- and type-checks clean as `GitMode[]`.
const ALL_GIT_MODES = [
  GitMode.Current,
  GitMode.SwitchBranch,
  GitMode.CreateBranch,
  GitMode.CreateWorktree,
  GitMode.UseWorktree,
] as const

describe('the mode label table (GIT_MODE_LABELS)', () => {
  it('covers every mode of the pinned tuple', () => {
    expect(Object.keys(GIT_MODE_LABELS)).toHaveLength(ALL_GIT_MODES.length)
    for (const mode of ALL_GIT_MODES)
      expect(GIT_MODE_LABELS[mode]).toBeTruthy()
  })

  it('gives every mode a distinct name', () => {
    const labels = ALL_GIT_MODES.map(m => GIT_MODE_LABELS[m])
    expect(new Set(labels).size).toBe(labels.length)
  })
})

describe('gitModeMenuLabel', () => {
  it('is the radio label plus the ellipsis a dialog-opening item carries', () => {
    for (const mode of ALL_GIT_MODES)
      expect(gitModeMenuLabel(mode)).toBe(`${GIT_MODE_LABELS[mode]}…`)
  })

  it('uses a Unicode ellipsis character instead of ASCII dots', () => {
    expect(gitModeMenuLabel(GitMode.SwitchBranch).endsWith('…')).toBe(true)
    expect(gitModeMenuLabel(GitMode.SwitchBranch)).not.toContain('...')
  })
})

describe('gitModeToken / gitModeFromToken', () => {
  it('round-trips every mode', () => {
    for (const mode of ALL_GIT_MODES)
      expect(gitModeFromToken(gitModeToken(mode))).toBe(mode)
  })

  it('mints a distinct token per mode', () => {
    const tokens = ALL_GIT_MODES.map(m => gitModeToken(m))
    expect(new Set(tokens).size).toBe(tokens.length)
  })

  it('never stores the enum NUMBER, which reordering would invalidate', () => {
    for (const mode of ALL_GIT_MODES)
      expect(Number.isNaN(Number(gitModeToken(mode)))).toBe(true)
  })

  it('refuses anything a previous build or a hand edit could have left behind', () => {
    expect(gitModeFromToken(undefined)).toBeUndefined()
    expect(gitModeFromToken(null)).toBeUndefined()
    expect(gitModeFromToken('')).toBeUndefined()
    expect(gitModeFromToken('no-such-mode')).toBeUndefined()
    // A stored NUMBER is the exact shape this type exists to reject: it would
    // resolve to a different mode after the enum is reordered.
    expect(gitModeFromToken(0)).toBeUndefined()
    expect(gitModeFromToken('0')).toBeUndefined()
    expect(gitModeFromToken({ mode: 'current' })).toBeUndefined()
  })
})

describe('initialIntentForMode', () => {
  it('returns an intent carrying the requested mode, for all five', () => {
    for (const mode of ALL_GIT_MODES)
      expect(initialIntentForMode(mode).mode).toBe(mode)
  })

  it('leaves every value field empty, because GitOptions owns them', () => {
    for (const mode of ALL_GIT_MODES) {
      const intent = initialIntentForMode(mode) as Record<string, unknown>
      for (const [key, value] of Object.entries(intent)) {
        if (key === 'mode')
          continue
        expect(value === '' || value === null).toBe(true)
      }
    }
  })

  it('agrees with changeBranchInitialIntent on the three modes they share', () => {
    for (const mode of CHANGE_BRANCH_MODES)
      expect(changeBranchInitialIntent(mode)).toEqual(initialIntentForMode(mode))
  })
})

describe('dirtyWarningCopy', () => {
  it('states that a switch keeps the changes, or that Git refuses it', () => {
    const copy = dirtyWarningCopy(GitMode.SwitchBranch)
    expect(copy).toMatch(/uncommitted changes/i)
    // The Worker runs `git switch` without a force flag, so Git carries the
    // changes over, or refuses the switch and changes nothing.
    expect(copy).toMatch(/stay in the working copy/i)
    expect(copy).toMatch(/Git refuses the switch/i)
    expect(copy).not.toMatch(/discard/i)
  })

  it('says the new branch will inherit uncommitted changes for CreateBranch', () => {
    const copy = dirtyWarningCopy(GitMode.CreateBranch)
    expect(copy).toMatch(/uncommitted changes/i)
    expect(copy).toMatch(/include/i)
  })

  it('says the new worktree will NOT receive the changes for CreateWorktree', () => {
    const copy = dirtyWarningCopy(GitMode.CreateWorktree)
    expect(copy).toMatch(/uncommitted changes/i)
    // CreateWorktree is the inverse of CreateBranch: the new tree
    // starts clean, so the copy must say so explicitly.
    expect(copy).toMatch(/not be transferred/i)
  })

  it('returns null for modes without a dirty-tree warning', () => {
    expect(dirtyWarningCopy(GitMode.Current)).toBeNull()
    expect(dirtyWarningCopy(GitMode.UseWorktree)).toBeNull()
  })

  it('returns distinct copy per warning mode (no accidental shared strings)', () => {
    const a = dirtyWarningCopy(GitMode.SwitchBranch)
    const b = dirtyWarningCopy(GitMode.CreateBranch)
    const c = dirtyWarningCopy(GitMode.CreateWorktree)
    expect(a).not.toEqual(b)
    expect(b).not.toEqual(c)
    expect(a).not.toEqual(c)
  })
})

describe('intentForSetup', () => {
  const setups: [string, MessageInitShape<typeof GitSetupSchema> | undefined][] = [
    ['no setup', undefined],
    ['a branch', { mode: { case: 'checkoutBranch', value: 'refs/heads/x' } }],
    ['a new branch', { mode: { case: 'createBranch', value: { name: 'x', baseBranch: 'origin/main' } } }],
    ['a new worktree without a base', { mode: { case: 'createWorktree', value: { branch: 'x', baseBranch: '' } } }],
    ['a worktree by its path', { mode: { case: 'useWorktree', value: { selector: { case: 'path', value: '/x' } } } }],
    ['a worktree by its branch', { mode: { case: 'useWorktree', value: { selector: { case: 'branch', value: 'x' } } } }],
  ]

  it.each(setups)('gives the intent that stands for %s', (_name, init) => {
    const setup = init && create(GitSetupSchema, init)
    const back = setupForIntent(intentForSetup(setup))
    expect(back && create(GitSetupSchema, back)).toEqual(setup)
  })

  it('takes a setup without a mode for the current state', () => {
    expect(intentForSetup(create(GitSetupSchema))).toEqual({ mode: GitMode.Current })
  })
})
