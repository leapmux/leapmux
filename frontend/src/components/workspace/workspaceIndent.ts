import { treeIndent } from '~/styles/tokens'

/**
 * The indent of the rows below **Workspaces** and **Archived**: a repository, a workspace, a place, a tab, and its children.
 *
 * What stands directly below the top row has no indent, and each deeper level is one step. The top row is the header of a
 * repository, or the workspace without groups. So a workspace is always at the left, and what stands below it moves by
 * one step when the groups are on. The files have the same rule, with the root as the top row.
 *
 * The title or the icon of a row follows its arrow at a fixed distance, also in a row without an arrow, so the rows of
 * one level have their content in one column. A row states only its level, and `treeIndent` is the width of one, so a
 * change of the width renders no row again.
 */

/** The level of a tab below its workspace: 0 directly below it. A place has 0 always. */
export const LEVEL_VAR = '--level'
/** 1 for everything below a workspace that stands below the header of its repository. */
export const GROUP_LEVEL_VAR = '--group-level'
/** Where the title or the icon of a row starts. The row computes it, and its arrow reads it. */
export const CONTENT_START_VAR = '--content-start'

/** The size of an arrow. The header of a repository has the same one. */
const ARROW_PX = 14

/** Where the content of a row on a level starts: behind the space of an arrow and a gap. */
export function contentStart(level: string): string {
  return `calc(var(--space-1) + ${ARROW_PX}px + var(--space-1) + ${level} * ${treeIndent})`
}

/** The level of a row below a workspace. */
export const ROW_LEVEL = `(var(${LEVEL_VAR}, 0) + var(${GROUP_LEVEL_VAR}, 0))`
