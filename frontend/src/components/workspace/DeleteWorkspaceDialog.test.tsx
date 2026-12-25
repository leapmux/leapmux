import type { ScratchFolderRef } from './scratchFolders'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { DeleteWorkspaceDialog } from './DeleteWorkspaceDialog'

const folder = (workerId: string, scratchId: string): ScratchFolderRef => ({ workerId, scratchId, path: `/data/scratch/${scratchId}` })

function setup(initial: readonly ScratchFolderRef[] = [], loading = false) {
  const [folders, setFolders] = createSignal(initial)
  const [checking, setChecking] = createSignal(loading)
  const onAnswer = vi.fn()
  render(() => (
    <DeleteWorkspaceDialog
      scratchFolders={folders()}
      checking={checking()}
      workerName={id => id === 'w1' ? 'imac' : 'gpu-01'}
      onAnswer={onAnswer}
    />
  ))
  return { setFolders, setChecking, onAnswer }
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
