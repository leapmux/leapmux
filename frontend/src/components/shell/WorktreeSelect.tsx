import type { Component } from 'solid-js'
import { createMemo } from 'solid-js'
import { SelectMenu } from '~/components/common/SelectMenu'
import { tildify } from '~/lib/paths'

export interface WorktreeOption {
  path: string
  branch: string
}

interface WorktreeSelectProps {
  value: string
  onChange: (value: string) => void
  worktrees: WorktreeOption[]
  loading: boolean
  /** Home directory used to abbreviate the worktree path with `~/`. */
  homeDir?: string
  onClose?: () => void
}

export const WorktreeSelect: Component<WorktreeSelectProps> = (props) => {
  const options = createMemo(() => props.worktrees.map(wt => ({
    value: wt.path,
    label: `${wt.branch
      ? `${wt.branch} — `
      : ''}${tildify(wt.path, props.homeDir)}`,
  })))

  return (
    <SelectMenu
      ariaLabel="Worktree"
      value={props.value}
      onChange={props.onChange}
      loadingLabel={props.loading ? 'Loading worktrees...' : undefined}
      onClose={props.onClose}
      emptyLabel="No worktrees found"
      placeholder="Select a worktree..."
      options={options()}
      data-testid="worktree-select-menu"
    />
  )
}
