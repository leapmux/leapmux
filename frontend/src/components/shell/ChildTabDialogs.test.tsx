import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NewChildTabDialog } from './ChildTabDialogs'

describe('NewChildTabDialog', () => {
  it('waits for the live parent directory before opening a relative File path', () => {
    const [workingDir, setWorkingDir] = createSignal('')
    const open = vi.fn()
    render(() => (
      <NewChildTabDialog
        parent={{
          type: TabType.TERMINAL,
          id: 'parent',
          workspaceId: 'workspace',
          workingDir: workingDir(),
        }}
        onOpen={open}
        onCancel={vi.fn()}
      />
    ))

    fireEvent.click(screen.getByRole('radio', { name: /^File$/ }))
    fireEvent.input(screen.getByRole('textbox', { name: 'File path' }), {
      target: { value: 'README.md' },
    })
    const submit = screen.getByRole('button', { name: 'Continue' })
    expect(submit).toBeDisabled()

    setWorkingDir('/repo/subdirectory')
    expect(submit).toBeEnabled()
    fireEvent.click(screen.getByRole('radio', { name: 'Staged diff' }))
    fireEvent.click(submit)
    expect(open).toHaveBeenCalledExactlyOnceWith('file', '/repo/subdirectory/README.md', 'staged')
  })
})
