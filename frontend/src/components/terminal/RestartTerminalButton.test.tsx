import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { RestartTerminalButton } from './RestartTerminalButton'

const listAvailableShells = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({ workerTerminal: { listAvailableShells } }))

describe('RestartTerminalButton', () => {
  beforeEach(() => {
    listAvailableShells.mockReset()
  })

  it('restarts with the same shell, or with the one that the user picks from its Worker', async () => {
    listAvailableShells.mockResolvedValue({ shells: ['/bin/zsh', '/bin/bash'], defaultShell: '/bin/zsh' })
    const first = deferred<void>()
    const onRestart = vi.fn((_shell?: string) => Promise.resolve()).mockReturnValueOnce(first.promise)
    render(() => <RestartTerminalButton workerId="w-2" onRestart={onRestart} />)
    const main = screen.getByRole('button', { name: 'Restart Terminal' })
    const choose = await screen.findByRole('button', { name: 'Choose Another Shell' })
    expect(listAvailableShells).toHaveBeenCalledWith('w-2')

    fireEvent.click(main)
    expect(onRestart).toHaveBeenLastCalledWith(undefined)
    expect(main).toBeDisabled()
    expect(choose).toBeDisabled()
    first.resolve()
    await waitFor(() => expect(main).toBeEnabled())

    fireEvent.click(choose)
    const menu = within(screen.getByTestId('terminal-restart-menu'))
    expect(menu.getByRole('menuitem', { name: /zsh/, hidden: true })).toHaveTextContent('(default)')
    fireEvent.click(menu.getByRole('menuitem', { name: '/bin/bash', hidden: true }))
    expect(onRestart).toHaveBeenLastCalledWith('/bin/bash')
  })

  it('still offers the restart when the Worker lists no shell', async () => {
    listAvailableShells.mockRejectedValue(new Error('offline'))
    render(() => <RestartTerminalButton workerId="w-1" onRestart={() => Promise.resolve()} />)
    await waitFor(() => expect(listAvailableShells).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: 'Restart Terminal' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: 'Choose Another Shell' })).toBeNull()
  })
})
