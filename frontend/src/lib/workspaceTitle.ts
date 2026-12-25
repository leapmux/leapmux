import type { WorkspaceTitle } from '~/stores/accountKeyring.store'
import { cleanName } from '~/lib/validate'

/** What a row shows for a title that no key of this browser opens. */
export const LOCKED_WORKSPACE_LABEL = 'Locked workspace'

/** What a text shows for a title that the browser still opens. A row shows a bar in its place. */
export const PENDING_WORKSPACE_LABEL = 'Loading title…'

/** The title of a workspace whose launch says nothing about its work. */
export const DEFAULT_WORKSPACE_TITLE = 'New workspace'

/** Why a new workspace and a rename are off. The notice in the sidebar says what the user can do. */
export const NO_CURRENT_KEY_REASON = 'This device does not have the current key of your workspace titles.'

const MAX_PROMPT_TITLE = 60

/** The text of a title, for a place that can show neither a lock nor a bar. */
export function workspaceTitleText(title: WorkspaceTitle): string {
  switch (title.kind) {
    case 'open':
      return title.title
    case 'locked':
      return LOCKED_WORKSPACE_LABEL
    case 'opening':
      return PENDING_WORKSPACE_LABEL
  }
}

/** The title that a user can search and sort by. A locked title is not known, so it is empty. */
export function searchableWorkspaceTitle(title: WorkspaceTitle): string {
  return title.kind === 'open'
    ? title.title
    : ''
}

/** What a launch says about its work. Each source is optional. */
export interface LaunchTitleSources {
  prompt?: string | undefined
  command?: string | undefined
  /** The branch of a worktree that the launch creates. */
  newBranch?: string | undefined
  workingDir?: string | undefined
}

/** The first clause of a prompt: the text before the first end of a sentence, a line, or a clause. */
function firstClause(prompt: string): string {
  const line = prompt.trim().split('\n', 1)[0]!
  const clause = line.split(/[.!?;:,](?=\s|$)|[。！？；：，]/, 1)[0]!.trim()
  // A clause of punctuation alone, as in "... then what", says nothing.
  const text = /[\p{L}\p{N}]/u.test(clause)
    ? clause
    : line
  const characters = [...text]
  if (characters.length <= MAX_PROMPT_TITLE)
    return text
  const cut = characters.slice(0, MAX_PROMPT_TITLE).join('')
  // Cut at a word, unless the text has no space in its second half, as Japanese has none.
  const space = cut.lastIndexOf(' ')
  return space > cut.length / 2
    ? cut.slice(0, space)
    : cut
}

function folderName(path: string): string {
  const name = path.trim().split(/[\\/]+/).findLast(part => part !== '') ?? ''
  return name === '~' || name === '.' || /^[A-Z]:$/i.test(name)
    ? ''
    : name
}

/** The title of a workspace that a launch creates. */
export function titleFromLaunch(sources: LaunchTitleSources): string {
  return firstTitle([
    firstClause(sources.prompt ?? ''),
    sources.command ?? '',
    sources.newBranch ?? '',
    folderName(sources.workingDir ?? ''),
  ])
}

/** What the Worker says about a checkout whose tabs get a workspace of their own. */
export interface CheckoutTitleSources {
  /** The root of the repository, which its linked worktrees share. */
  repoRoot: string
  /** Empty on a detached `HEAD`. */
  branch: string
  /** The base that the Worker uses when nobody chooses one, such as `origin/main`. Empty without one. */
  defaultBase: string
}

/**
 * The title of the workspace that gets the tabs of a checkout: its branch, or the folder of the
 * repository on the default branch, whose name says nothing about the work. `checkoutTitle` in Go
 * follows the same rule, and testdata/checkout_title_conformance.json holds the cases of both.
 */
export function titleFromCheckout({ repoRoot, branch, defaultBase }: CheckoutTitleSources): string {
  // A bare repository is `app.git`, or the folder `.git` in `app`.
  const folder = folderName(repoRoot.replace(/[\\/]+$/, '').replace(/\.git$/, ''))
  return firstTitle(branch === defaultBase.replace(/^origin\//, '')
    ? [folder, branch]
    : [branch, folder])
}

/** The first text that can be a title. The Hub never sees a title, so the rules for a name apply here. */
function firstTitle(candidates: readonly string[]): string {
  for (const candidate of candidates) {
    const title = cleanName(candidate)
    if (title)
      return title
  }
  return DEFAULT_WORKSPACE_TITLE
}
