import type { ScratchFolderRef } from './scratchFolders'
import type { WorkspaceMemory } from '~/components/memory/workspaceMemory'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { workspaceMemory } from '~/test-support/workspaceMemory'
import { DeleteWorkspaceDialog } from './DeleteWorkspaceDialog'

const folder = (workerId: string, scratchId: string): ScratchFolderRef => ({ workerId, scratchId, path: `/data/scratch/${scratchId}` })

function setup(initial: readonly ScratchFolderRef[] = [], loading = false, memory: Partial<WorkspaceMemory> = {}) {
  const [folders, setFolders] = createSignal(initial)
  const [checking, setChecking] = createSignal(loading)
  const onAnswer = vi.fn()
  const parts = workspaceMemory(memory)
  render(() => (
    <DeleteWorkspaceDialog
      scratchFolders={folders()}
      checking={checking()}
      workerName={id => id === 'w1' ? 'imac' : 'gpu-01'}
      memory={parts}
      onAnswer={onAnswer}
    />
  ))
  return { setFolders, setChecking, onAnswer, move: parts.move }
}

const boxes = () => screen.queryAllByRole('checkbox')

async function confirm() {
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
}

describe('DeleteWorkspaceDialog', () => {
  it('offers no folder for a workspace without one', async () => {
    const h = setup()
    expect(screen.getByRole('dialog')).toHaveTextContent('This closes every tab of the workspace, and running work stops. Worktrees stay on disk.')
    expect(boxes()).toEqual([])
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] })
  })

  it('keeps the folder unless the user chooses it', async () => {
    const h = setup([folder('w1', 's1')])
    expect(boxes()[0]).not.toBeChecked()
    expect(boxes()[0]).toHaveAccessibleName(/^Also delete the scratch folder on imac/)
    expect(boxes()[0]).toHaveAccessibleDescription('This deletes every file in the folder. You cannot undo it.')
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] })
  })

  it('answers with the chosen folders alone', async () => {
    const h = setup([folder('w1', 's1'), folder('w1', 's2'), folder('w2', 's3')])
    // Two folders on one Worker need their paths.
    const options = screen.getAllByTestId('delete-scratch-folder')
    expect(options[0]).toHaveTextContent('s1')
    expect(options[2]).not.toHaveTextContent('s3')
    fireEvent.click(boxes()[1]!)
    fireEvent.click(boxes()[2]!)
    fireEvent.click(boxes()[2]!)
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [folder('w1', 's2')] })
  })

  it('shows a folder that loads later, and drops a chosen one that disappears', async () => {
    const h = setup([], true)
    expect(screen.getByRole('status')).toHaveTextContent('Looking for scratch folders')
    h.setFolders([folder('w1', 's1')])
    h.setChecking(false)
    expect(screen.queryByRole('status')).toBeNull()
    fireEvent.click(boxes()[0]!)
    // Its Worker went offline.
    h.setFolders([])
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] })
  })

  it('answers nothing after a cancel', () => {
    const h = setup([folder('w1', 's1')])
    fireEvent.click(boxes()[0]!)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith(undefined)
  })
})

describe('the memory in DeleteWorkspaceDialog', () => {
  const APP = { key: 'github.com/acme/payments-api', name: 'acme/payments-api' }
  const WEB = { key: 'github.com/acme/web', name: 'acme/web' }
  const box = () => screen.getByTestId('delete-workspace-memory')
  const move = () => within(box()).getByRole('radio', { name: /^Move/ })
  const drop = () => within(box()).getByRole('radio', { name: /^Delete/ })

  it('says nothing about a workspace without a memory', () => {
    setup([], false, { repositories: () => [APP] })
    expect(screen.queryByTestId('delete-workspace-memory')).toBeNull()
  })

  it('moves the entries to the only repository first', async () => {
    const moved = deferred<string | undefined>()
    const h = setup([], false, { entries: () => 5, repositories: () => [APP], move: vi.fn(() => moved.promise) })
    expect(box()).toHaveTextContent('The memory of this workspace has 5 entries.')
    expect(box()).toHaveTextContent('Deleted entries stay under Memory → Deleted for 30 days.')
    expect(move()).toHaveAccessibleName('Move them to acme/payments-api')
    expect(move()).toBeChecked()
    await confirm()
    expect(h.move).toHaveBeenCalledExactlyOnceWith(APP.key)
    expect(h.onAnswer).not.toHaveBeenCalled()
    expect(screen.getByTestId('confirm-dialog-spinner')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    moved.resolve(undefined)
    await vi.waitFor(() => expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] }))
  })

  it('keeps the workspace when the entries did not move, and tries again', async () => {
    const reasons = ['mac-mini did not answer.', undefined]
    const h = setup([], false, { entries: () => 5, repositories: () => [APP], move: vi.fn(async () => reasons.shift()) })
    await confirm()
    expect(await screen.findByRole('alert')).toHaveTextContent('mac-mini did not answer. The workspace is still here.')
    expect(h.onAnswer).not.toHaveBeenCalled()
    await confirm()
    await vi.waitFor(() => expect(h.onAnswer).toHaveBeenCalledOnce())
    expect(h.move).toHaveBeenCalledTimes(2)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('moves nothing when the user deletes the entries', async () => {
    const h = setup([], false, { entries: () => 1, repositories: () => [APP] })
    expect(move()).toHaveAccessibleName('Move it to acme/payments-api')
    fireEvent.click(drop())
    expect(move()).not.toBeChecked()
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledOnce()
    expect(h.move).not.toHaveBeenCalled()
  })

  it('moves to one of several repositories only when the user says so', async () => {
    const h = setup([], false, { entries: () => 5, repositories: () => [APP, WEB] })
    expect(drop()).toBeChecked()
    fireEvent.click(within(box()).getByRole('button', { name: /Repository/ }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'acme/web' }))
    expect(move()).toBeChecked()
    await confirm()
    await vi.waitFor(() => expect(h.onAnswer).toHaveBeenCalledOnce())
    expect(h.move).toHaveBeenCalledExactlyOnceWith(WEB.key)
  })

  it.each<[string, Partial<WorkspaceMemory>, string]>([
    ['entries without a repository', { entries: () => 5 }, 'Its 5 entries go to Memory → Deleted for 30 days.'],
    ['one entry without a repository', { entries: () => 1 }, 'Its 1 entry goes to Memory → Deleted for 30 days.'],
    ['entries and instructions', { entries: () => 5, hasInstructions: () => true }, 'Its 5 entries go to Memory → Deleted for 30 days. The instructions of the workspace end with it.'],
    ['only instructions', { hasInstructions: () => true, repositories: () => [APP] }, 'This also deletes the instructions that you wrote for the agents of this workspace.'],
  ])('only says what happens with %s', async (_, memory, text) => {
    const h = setup([], false, memory)
    expect(box().textContent).toBe(text)
    expect(within(box()).queryByRole('radio')).toBeNull()
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledOnce()
    expect(h.move).not.toHaveBeenCalled()
  })

  it('offers no move while no machine can save it', async () => {
    const h = setup([], false, { entries: () => 5, repositories: () => [APP], block: () => 'No machine is online.' })
    expect(move()).toBeDisabled()
    expect(drop()).toBeChecked()
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledOnce()
    expect(h.move).not.toHaveBeenCalled()
  })

  it('offers a repository that a tab of an archived workspace shows later', async () => {
    const [repositories, setRepositories] = createSignal<{ key: string, name: string }[]>([])
    const h = setup([], true, { entries: () => 5, repositories })
    expect(within(box()).queryByRole('radio')).toBeNull()
    setRepositories([APP])
    expect(move()).toBeChecked()
    await confirm()
    expect(h.move).toHaveBeenCalledExactlyOnceWith(APP.key)
  })
})
