import { cleanName } from '~/lib/validate'

/** A title that this browser has. It is empty when the Workers have none for the workspace. */
export interface KnownWorkspaceTitle {
  readonly kind: 'known'
  readonly title: string
  /** The change that made this title. Empty without a title. A rename states what the user saw with it. */
  readonly changeId: string
}

/** What the browser knows about the title of a workspace. Only the Workers of the user keep it. */
export type WorkspaceTitle
  = | KnownWorkspaceTitle
    /** A Worker connects, so its answer can come at any moment. */
    | { readonly kind: 'loading' }
    /** No Worker that answers has it, and this browser never saw it. */
    | { readonly kind: 'unavailable' }

/** What stands in the place of an empty title. */
export const UNTITLED_WORKSPACE_LABEL = 'Untitled workspace'

/** What a text shows for a title that nobody can give now. A row shows its tabs in its place. */
export const UNAVAILABLE_TITLE_LABEL = 'Title unavailable'

/** What a text shows for a title that is on its way. A row shows a bar in its place. */
export const PENDING_WORKSPACE_LABEL = 'Loading title…'

/** The title of a workspace whose launch says nothing about its work. */
export const DEFAULT_WORKSPACE_TITLE = 'New workspace'

const MAX_PROMPT_TITLE = 60

/** The text of a title, for a place that can show neither a bar nor the tabs. */
export function workspaceTitleText(title: WorkspaceTitle): string {
  switch (title.kind) {
    case 'known':
      return title.title || UNTITLED_WORKSPACE_LABEL
    case 'loading':
      return PENDING_WORKSPACE_LABEL
    case 'unavailable':
      return UNAVAILABLE_TITLE_LABEL
  }
}

/** The title that a user can search and sort by. It is empty while nobody knows it. */
export function searchableWorkspaceTitle(title: WorkspaceTitle): string {
  return title.kind === 'known'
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
