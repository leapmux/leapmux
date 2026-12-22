import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DesktopLogFile } from './DesktopLogFile'

const { getDesktopLogFile, openDesktopLogFolder, showWarnToast } = vi.hoisted(() => ({
  getDesktopLogFile: vi.fn<() => Promise<string | null>>(),
  openDesktopLogFolder: vi.fn<() => Promise<void>>(),
  showWarnToast: vi.fn(),
}))

vi.mock('~/api/platformBridge', () => ({
  platformBridge: { getDesktopLogFile, openDesktopLogFolder },
}))
vi.mock('~/components/common/Toast', () => ({ showWarnToast }))

const LOG_FILE = '/Users/me/.local/state/leapmux/desktop/logs/18841f2c0d7a1b000000000000001a2b.log'

describe('desktopLogFile', () => {
  beforeEach(() => {
    getDesktopLogFile.mockReset().mockResolvedValue(LOG_FILE)
    openDesktopLogFolder.mockReset().mockResolvedValue(undefined)
    showWarnToast.mockReset()
  })
  afterEach(cleanup)

  it('shows the whole path and opens its folder', async () => {
    render(() => <DesktopLogFile />)

    expect(await screen.findByText(LOG_FILE)).toBeInTheDocument()
    expect(openDesktopLogFolder).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Open Log Folder' }))

    // The shell knows the folder, so the page passes no path.
    expect(openDesktopLogFolder).toHaveBeenCalledExactlyOnceWith()
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('reports a folder that does not open', async () => {
    const failure = new Error('open the log folder: no file manager')
    openDesktopLogFolder.mockRejectedValue(failure)
    render(() => <DesktopLogFile />)

    fireEvent.click(await screen.findByRole('button', { name: 'Open Log Folder' }))

    await vi.waitFor(() => {
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not open the log folder', failure)
    })
  })

  it.each([
    [
      'has no file',
      () => getDesktopLogFile.mockResolvedValue(null),
    ],
    [
      'does not answer',
      () => getDesktopLogFile.mockRejectedValue(new Error('unknown command')),
    ],
  ])('renders nothing when the app %s', async (_, arrange) => {
    arrange()
    const { container } = render(() => <DesktopLogFile />)

    await vi.waitFor(() => expect(getDesktopLogFile).toHaveBeenCalledOnce())
    await Promise.resolve()

    expect(container).toBeEmptyDOMElement()
    expect(showWarnToast).not.toHaveBeenCalled()
  })
})
