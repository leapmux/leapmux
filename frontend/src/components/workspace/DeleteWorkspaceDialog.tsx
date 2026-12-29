import type { Component } from 'solid-js'
import type { ScratchFolderRef } from './scratchFolders'
import type { AutomationRef } from '~/components/automation/automationShell'
import type { WorkspaceMemory } from '~/components/memory/workspaceMemory'
import { createEffect, createMemo, createSignal, createUniqueId, For, on, onCleanup, Show } from 'solid-js'
import { workerAutomation } from '~/api/workerRpc'
import { deleteOnMachines, failureText, familyReach, offlineText, reportKeptFolders } from '~/components/automation/automationActions'
import { FamilyChoice } from '~/components/automation/AutomationFamilyDialogs'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { WorkerRef } from '~/components/common/EntityRef'
import { NoticeBox } from '~/components/common/NoticeBox'
import { PathTail } from '~/components/common/PathTail'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { pluralize } from '~/lib/plural'
import { isWorkerKnownOnline } from '~/lib/workerLiveness'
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

/** Moves the entries of a workspace before it goes, when the user wants that. `kept` says what is still there after a failure. */
function createEntriesStep(memory: () => WorkspaceMemory, kept: string) {
  /** What the user chose for the entries. Undefined before the first choice. */
  const [chosenMove, setChosenMove] = createSignal<boolean>()
  const [chosenRepository, setChosenRepository] = createSignal<string>()
  const [moving, setMoving] = createSignal(false)
  const [problem, setProblem] = createSignal<string>()
  const repository = () => memory().repositories().find(({ key }) => key === chosenRepository()) ?? memory().repositories()[0]
  const canMove = () => memory().entries() > 0 && repository() !== undefined && !memory().block()
  // Several repositories need a decision, so the entries move only when the user says so.
  const moves = () => canMove() && (chosenMove() ?? memory().repositories().length === 1)
  return {
    moving,
    problem,
    setProblem,
    moves,
    /** Move the entries. It resolves with whether the deletion can go on. */
    move: async (): Promise<boolean> => {
      setProblem(undefined)
      setMoving(true)
      // The tabs of an archived workspace can still load, so the target is the one that shows at this moment.
      const reason = await memory().move(repository()!.key)
      setMoving(false)
      if (reason === undefined)
        return true
      setProblem(`${reason} ${kept}`)
      return false
    },
    choice: (disabled: () => boolean) => (
      <Show when={memory().entries() > 0 || memory().hasInstructions()}>
        <EntriesChoice
          memory={memory()}
          moves={moves()}
          disabled={disabled()}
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
    ),
  }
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

  const entries = createEntriesStep(() => props.memory, 'The workspace is still here.')

  const confirm = async () => {
    if (entries.moves() && !await entries.move())
      return
    props.onAnswer({ scratchFolders: props.scratchFolders.filter(folder => chosen().has(scratchFolderKey(folder))) })
  }

  return (
    <ConfirmDialog
      title="Delete Workspace"
      confirmLabel="Delete"
      danger
      busy={entries.moving()}
      onConfirm={() => void confirm()}
      onCancel={() => props.onAnswer(undefined)}
    >
      <p>This closes every tab of the workspace, and running work stops. Worktrees stay on disk.</p>
      {entries.choice(entries.moving)}
      <Show when={entries.problem()}>
        {text => <NoticeBox warning class={styles.problem}>{text()}</NoticeBox>}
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
                <strong><WorkerRef workerId={folder.workerId} label={props.workerName(folder.workerId)} /></strong>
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

/** How a dialog about an Automation ended. `offline` leaves the rest to the Hub, because only its machine knows the Automation. */
export type AutomationDeletionResult = 'deleted' | 'offline' | undefined

/**
 * The second form, for an Automation: its workspace goes with it. It does the steps itself, because one of them can fail. Then it
 * says so, and a second click goes on with what is left.
 */
export const DeleteAutomationDialog: Component<{
  automation: AutomationRef
  /** The entries and the instructions that end with its workspace. */
  memory: WorkspaceMemory
  /** Runs once, also after the user closed the dialog during a long deletion. */
  onAnswer: (result: AutomationDeletionResult) => void
  onClose: () => void
}> = (props) => {
  const registry = useWorkerRegistry()
  // oxlint-disable-next-line solid/reactivity -- The host shows one dialog for one Automation.
  const { automation } = props
  const entries = createEntriesStep(() => props.memory, 'The Automation is still here.')
  const isOnline = () => isWorkerKnownOnline(registry?.workers() ?? [], automation.workerId)
  const reach = createMemo(() => familyReach(automation.automationId, registry?.workers() ?? []))
  const [withFamily, setWithFamily] = createSignal(false)
  const [withFolders, setWithFolders] = createSignal(false)
  const [deleting, setDeleting] = createSignal(false)
  const scratchAdviceId = createUniqueId()
  let isClosed = false
  onCleanup(() => {
    isClosed = true
  })

  /** How many scratch folders its runs still have. Undefined while its machine counts them, and `null` when it could not. */
  const [folders, setFolders] = createSignal<number | null>()
  const { run: countFolders } = createGuardedFetch<void, number>({
    fetch: async (_, signal) => (await workerAutomation.getAutomation(automation.workerId, { automationId: automation.automationId }, { signal })).scratchFolders,
    applySuccess: setFolders,
    onError: () => setFolders(null),
  })
  createEffect(on(isOnline, online => online && void countFolders()))

  const close = () => {
    const { onAnswer, onClose } = props
    if (!deleting())
      onAnswer(undefined)
    onClose()
  }
  const answer = (result: AutomationDeletionResult) => {
    const { onAnswer, onClose } = props
    onAnswer(result)
    if (!isClosed)
      onClose()
  }
  const confirm = async () => {
    const { onAnswer } = props
    if (deleting() || (entries.moves() && !await entries.move()))
      return
    entries.setProblem(undefined)
    if (!isOnline()) {
      answer('offline')
      return
    }
    setDeleting(true)
    try {
      reportKeptFolders(await deleteOnMachines(automation, { members: withFamily() ? reach().members : [], deleteScratch: withFolders() }))
      answer('deleted')
    }
    catch (err) {
      const reason = failureText(err, automation.workerId)
      if (isClosed) {
        showWarnToastWithLoggedCause(`LeapMux could not delete “${automation.name}”. ${reason}`, err)
        onAnswer(undefined)
        return
      }
      setDeleting(false)
      entries.setProblem(reason)
    }
  }

  return (
    <ConfirmDialog
      title={`Delete ${automation.name}`}
      confirmLabel="Delete"
      danger
      busy={entries.moving()}
      confirmDisabled={deleting()}
      cancelLabel={deleting() ? 'Close' : 'Cancel'}
      onConfirm={() => void confirm()}
      onCancel={close}
      data-testid="delete-automation-dialog"
    >
      <p>This closes its workspace, and a run that works now stops. Its worktrees stay on disk.</p>
      {entries.choice(() => entries.moving() || deleting())}
      <Show
        when={isOnline()}
        fallback={(
          <NoticeBox warning class={styles.problem}>
            {`${offlineText(automation.workerId)} When it is back, the Automation pauses there, and Needs Attention asks you what to do.`}
          </NoticeBox>
        )}
      >
        <Show when={folders()}>
          {count => (
            <label class={styles.option} data-testid="delete-automation-scratch">
              <input type="checkbox" checked={withFolders()} disabled={deleting()} aria-describedby={scratchAdviceId} onChange={event => setWithFolders(event.currentTarget.checked)} />
              <span>{count() === 1 ? 'Also delete the scratch folder of its runs' : `Also delete the ${count()} scratch folders of its runs`}</span>
              <span id={scratchAdviceId} class={styles.advice}>{`This deletes every file in ${count() === 1 ? 'the folder' : 'the folders'}. You cannot undo it.`}</span>
            </label>
          )}
        </Show>
        <Show when={folders() === undefined}>
          <p class={styles.checking} role="status">
            <Spinner size="xs" />
            Looking for scratch folders…
          </p>
        </Show>
        <Show when={folders() === null}>
          <p class={styles.checking}>LeapMux could not count the scratch folders of its runs. They stay on disk.</p>
        </Show>
        <FamilyChoice verb="Delete" reach={reach()} checked={withFamily()} disabled={deleting()} onChange={setWithFamily} />
      </Show>
      <Show when={entries.problem()}>
        {text => <NoticeBox warning class={styles.problem}>{text()}</NoticeBox>}
      </Show>
      <Show when={deleting()}>
        <p class={styles.checking} role="status">
          <Spinner size="xs" />
          LeapMux waits for its programs. You can close this dialog.
        </p>
      </Show>
    </ConfirmDialog>
  )
}
