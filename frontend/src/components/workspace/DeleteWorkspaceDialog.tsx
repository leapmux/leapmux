import type { Component } from 'solid-js'
import type { ScratchFolderRef } from './scratchFolders'
import type { WorkspaceMemory } from '~/components/memory/workspaceMemory'
import { createSignal, createUniqueId, For, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { PathTail } from '~/components/common/PathTail'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { NoticeBox } from '~/components/memory/NoticeBox'
import { pluralize } from '~/lib/plural'
import * as styles from './DeleteWorkspaceDialog.css'
import { scratchFolderKey } from './scratchFolders'

/** The deletion that the user confirmed. */
export interface WorkspaceDeletion {
  /** The scratch folders that the user chose. LeapMux deletes no other one. */
  scratchFolders: readonly ScratchFolderRef[]
}

interface DeleteWorkspaceDialogProps {
  /** The folders that the dialog offers. A folder on an offline Worker is not one of them. */
  scratchFolders: readonly ScratchFolderRef[]
  /** The tabs of an archived workspace still load, so a folder can still appear. */
  checking: boolean
  workerName: (workerId: string) => string
  /** The entries and the instructions that end with the workspace. */
  memory: WorkspaceMemory
  onAnswer: (deletion: WorkspaceDeletion | undefined) => void
}

/** Says what the memory of the workspace holds, and asks where its entries go. */
const EntriesChoice: Component<{
  memory: WorkspaceMemory
  moves: boolean
  disabled: boolean
  target: { key: string, name: string } | undefined
  onMoves: (on: boolean) => void
  onTarget: (key: string) => void
}> = (props) => {
  const name = createUniqueId()
  const count = () => props.memory.entries()
  const hasMenu = () => props.memory.repositories().length > 1
  const entries = () => <strong>{pluralize(count(), 'entry', 'entries')}</strong>
  const instructions = () => props.memory.hasInstructions()
    ? ' The instructions of the workspace end with it.'
    : ''
  return (
    <div class={styles.memory} role="group" aria-label="The Memory of This Workspace" data-testid="delete-workspace-memory">
      <Show when={count() > 0} fallback="This also deletes the instructions that you wrote for the agents of this workspace.">
        <Show
          when={props.target}
          fallback={(
            <span>
              Its
              {' '}
              {entries()}
              {` ${count() === 1 ? 'goes' : 'go'} to Memory → Deleted for 30 days.${instructions()}`}
            </span>
          )}
        >
          {target => (
            <>
              <div>
                The memory of this workspace has
                {' '}
                {entries()}
                .
              </div>
              <Tooltip text={props.memory.block()}>
                <div class={styles.choice}>
                  <label>
                    <input type="radio" name={name} checked={props.moves} disabled={props.disabled || Boolean(props.memory.block())} onChange={() => props.onMoves(true)} />
                    {count() === 1 ? 'Move it to' : 'Move them to'}
                    <Show when={!hasMenu()}>
                      {' '}
                      <strong class={styles.target}>{target().name}</strong>
                    </Show>
                  </label>
                  <Show when={hasMenu()}>
                    <SelectMenu
                      options={props.memory.repositories().map(repository => ({ value: repository.key, label: repository.name }))}
                      value={target().key}
                      ariaLabel="Repository"
                      emptyLabel="No repository"
                      disabled={props.disabled || Boolean(props.memory.block())}
                      data-testid="delete-workspace-memory-target"
                      onChange={props.onTarget}
                    />
                  </Show>
                </div>
              </Tooltip>
              <label class={styles.choice}>
                <input type="radio" name={name} checked={!props.moves} disabled={props.disabled} onChange={() => props.onMoves(false)} />
                {count() === 1 ? 'Delete it' : 'Delete them'}
              </label>
              <div class={styles.memoryAdvice}>{`Deleted entries stay under Memory → Deleted for 30 days.${instructions()}`}</div>
            </>
          )}
        </Show>
      </Show>
    </div>
  )
}

export const DeleteWorkspaceDialog: Component<DeleteWorkspaceDialogProps> = (props) => {
  const [chosen, setChosen] = createSignal<ReadonlySet<string>>(new Set())
  const choose = (folder: ScratchFolderRef, on: boolean) => setChosen((previous) => {
    const next = new Set(previous)
    if (on)
      next.add(scratchFolderKey(folder))
    else
      next.delete(scratchFolderKey(folder))
    return next
  })
  const sharesWorker = (folder: ScratchFolderRef) => props.scratchFolders.filter(other => other.workerId === folder.workerId).length > 1

  /** What the user chose for the entries. Undefined before the first choice. */
  const [chosenMove, setChosenMove] = createSignal<boolean>()
  const [chosenRepository, setChosenRepository] = createSignal<string>()
  const [moving, setMoving] = createSignal(false)
  const [problem, setProblem] = createSignal<string>()
  const repository = () => props.memory.repositories().find(({ key }) => key === chosenRepository()) ?? props.memory.repositories()[0]
  const canMove = () => props.memory.entries() > 0 && repository() !== undefined && !props.memory.block()
  // Several repositories need a decision, so the entries move only when the user says so.
  const moves = () => canMove() && (chosenMove() ?? props.memory.repositories().length === 1)

  const confirm = async () => {
    // The tabs of an archived workspace can still load, so the target is the one that shows at this moment.
    const target = repository()
    if (target && moves()) {
      setProblem(undefined)
      setMoving(true)
      const reason = await props.memory.move(target.key)
      setMoving(false)
      if (reason !== undefined) {
        setProblem(reason)
        return
      }
    }
    props.onAnswer({ scratchFolders: props.scratchFolders.filter(folder => chosen().has(scratchFolderKey(folder))) })
  }

  return (
    <ConfirmDialog
      title="Delete Workspace"
      confirmLabel="Delete"
      danger
      busy={moving()}
      onConfirm={() => void confirm()}
      onCancel={() => props.onAnswer(undefined)}
    >
      <p>This closes every tab of the workspace, and running work stops. Worktrees stay on disk.</p>
      <Show when={props.memory.entries() > 0 || props.memory.hasInstructions()}>
        <EntriesChoice
          memory={props.memory}
          moves={moves()}
          disabled={moving()}
          target={repository()}
          onMoves={(on) => {
            setChosenMove(on)
            setProblem(undefined)
          }}
          onTarget={(key) => {
            setChosenRepository(key)
            setChosenMove(true)
            setProblem(undefined)
          }}
        />
      </Show>
      <Show when={problem()}>
        {text => <NoticeBox warning class={styles.problem}>{`${text()} The workspace is still here.`}</NoticeBox>}
      </Show>
      <For each={props.scratchFolders}>
        {(folder) => {
          const adviceId = createUniqueId()
          return (
            <label class={styles.option} data-testid="delete-scratch-folder">
              <input
                type="checkbox"
                checked={chosen().has(scratchFolderKey(folder))}
                aria-describedby={adviceId}
                onChange={e => choose(folder, e.currentTarget.checked)}
              />
              <span>
                Also delete the scratch folder on
                {' '}
                <strong>{props.workerName(folder.workerId)}</strong>
              </span>
              <Show when={sharesWorker(folder)}>
                <PathTail path={folder.path} class={styles.path} mutedPrefix strongName tooltip />
              </Show>
              <span id={adviceId} class={styles.advice}>This deletes every file in the folder. You cannot undo it.</span>
            </label>
          )
        }}
      </For>
      <Show when={props.checking}>
        <p class={styles.checking} role="status">
          <Spinner size="xs" />
          Looking for scratch folders…
        </p>
      </Show>
    </ConfirmDialog>
  )
}
