import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { copyTextToClipboard } from '~/lib/clipboard'
import { withPreferences } from '~/test-support/preferencesProvider'
import { FolderContextMenu } from './FolderContextMenu'

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('~/api/platformBridge', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/platformBridge')>(),
  revealInFileManager: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('~/hooks/useAvailableProviders', () => ({
  useAvailableProviders: () => ({
    providers: () => undefined,
  }),
}))

vi.mock('~/hooks/useAvailableShells', () => ({
  useAvailableShells: () => ({
    shells: () => [],
    defaultShell: () => undefined,
  }),
}))

vi.mock('~/hooks/useExternalApps', () => ({
  useExternalApps: () => ({
    apps: () => [],
    preferred: () => undefined,
    preferredId: () => null,
    refresh: vi.fn(),
    refreshing: () => false,
    launch: vi.fn(),
  }),
}))

describe('FolderContextMenu', () => {
  it('copies the folder path and hides local reveal for remote workers', () => {
    const onNewAgent = vi.fn()
    render(withPreferences(() => (
      <FolderContextMenu
        workerId="w-remote"
        dir="/home/dev/notes"
        isLocal={false}
        actions={{
          onNewAgent,
          onNewAgentAdvanced: vi.fn(),
          onNewTerminalWithShell: vi.fn(),
          onNewTerminalAdvanced: vi.fn(),
          onNewBrowser: vi.fn(),
          onNewComputer: vi.fn(),
        }}
      />
    )))

    fireEvent.click(screen.getByTestId('folder-copy-path'))
    expect(copyTextToClipboard).toHaveBeenCalledWith('/home/dev/notes')
    expect(screen.queryByTestId('folder-reveal-button')).toBeNull()
  })

  it('shows local reveal in file manager for local workers', () => {
    render(withPreferences(() => (
      <FolderContextMenu
        workerId="w-local"
        dir="/Users/me/notes"
        isLocal
      />
    )))

    expect(screen.getByTestId('folder-reveal-button')).toBeInTheDocument()
  })
})
