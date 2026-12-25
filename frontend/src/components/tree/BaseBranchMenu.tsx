import type { Component } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { GitBranchEntry } from '~/generated/proto/leapmux/v1/git_pb'
import type { BranchChanges } from '~/stores/branchChanges'
import type { RepoKey } from '~/stores/repoGit'
import GitBranch from 'lucide-solid/icons/git-branch'
import { createMemo, createSignal, onCleanup } from 'solid-js'
import { workerGit } from '~/api/workerRpc'
import { Icon } from '~/components/common/Icon'
import { SelectMenu } from '~/components/common/SelectMenu'
import { partitionBranches } from '~/components/workspace/BranchSelect'
import { formatErrorMessage } from '~/lib/errors'
import { branchRef, refLabel } from '~/lib/gitRefs'
import { repoKeyParts } from '~/stores/repoGit'
import { reviewBaseOf, setReviewBase } from '~/stores/reviewBases'
import { warningText } from '~/styles/shared.css'
import * as styles from './FilesSection.css'

/** The value of **Default Base**. No branch has it, because the ref of a branch starts with `refs/`. */
const DEFAULT_BASE = 'default'

/** What the button says: how much the branch changes, and since which base. */
function changesLabel(changes: BranchChanges | undefined): string {
  if (!changes)
    return 'Loading changes…'
  const base = refLabel(changes.baseRef)
  if (!base)
    return 'Choose a Base Branch'
  if (changes.error)
    return `Changes since ${base}`
  const count = changes.truncated
    ? `${changes.files.length}+`
    : changes.files.length
  return `${count} changed since ${base}`
}

/**
 * The base branch of a review. It belongs to the checkout, so every place that shows the changes of
 * the checkout follows the choice. Mount one menu for each checkout.
 */
export const BaseBranchMenu: Component<{
  repoKey: RepoKey
  changes: BranchChanges | undefined
}> = (props) => {
  const [branches, setBranches] = createSignal<readonly GitBranchEntry[]>([])
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal('')
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  async function load() {
    if (loading())
      return
    const { workerId, path } = repoKeyParts(props.repoKey)
    setLoading(true)
    try {
      const listed = await workerGit.listGitBranches(workerId, { path })
      if (disposed)
        return
      // A branch has no changes since itself.
      setBranches(listed.branches.filter(branch => branch.isRemote || branch.name !== listed.currentBranch))
      setError('')
    }
    catch (cause) {
      if (!disposed)
        setError(formatErrorMessage(cause, 'Cannot list the branches.'))
    }
    finally {
      if (!disposed)
        setLoading(false)
    }
  }

  const options = createMemo<SelectMenuOption[]>(() => {
    const { local, remote } = partitionBranches(branches())
    const defaultBase = refLabel(props.changes?.defaultBaseRef ?? '')
    const entries = (group: string, list: readonly GitBranchEntry[]) => list.map((branch): SelectMenuOption => ({
      value: branchRef(branch),
      label: branch.name,
      group,
      leading: () => <Icon icon={GitBranch} size="xs" />,
    }))
    return [
      {
        value: DEFAULT_BASE,
        label: 'Default Base',
        ...(defaultBase
          ? { detail: { text: () => defaultBase, mono: true } }
          : {}),
      },
      ...entries('Local', local),
      ...entries('Remote', remote),
    ]
  })

  return (
    <SelectMenu
      variant="chip"
      ariaLabel="Base Branch"
      triggerLabel={changesLabel(props.changes)}
      triggerClass={styles.baseBranchTrigger}
      triggerTestId="files-base-branch"
      data-testid="files-base-branch-menu"
      optionTestIdPrefix="files-base-branch-option"
      value={reviewBaseOf(props.repoKey) || DEFAULT_BASE}
      options={options()}
      emptyLabel="No branches found"
      filter
      filterPlaceholder="Filter branches…"
      onOpen={() => void load()}
      onRefresh={() => void load()}
      refreshing={loading()}
      refreshTitle="Refresh Branches"
      footer={error()
        ? <span class={`${warningText} ${styles.baseBranchError}`}>{error()}</span>
        : undefined}
      onChange={value => setReviewBase(props.repoKey, value === DEFAULT_BASE
        ? ''
        : value)}
    />
  )
}
