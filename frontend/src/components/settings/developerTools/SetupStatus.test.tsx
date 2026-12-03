import { create } from '@bufbuild/protobuf'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { InspectSetupResponseSchema, SetupShell } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupStatus } from './SetupStatus'

afterEach(cleanup)
describe('SetupStatus', () => {
  it('gives each PowerShell edition its own executable, scope and profile confirmation command', () => {
    const installedShells = ['pwsh', 'powershell'].map(edition => ({
      shell: SetupShell.POWERSHELL,
      edition,
      executable: `C:/Apps/${edition}.exe`,
      profileScope: 'CurrentUserAllHosts',
      profileId: `id-${edition}`,
    }))
    const inventory = create(InspectSetupResponseSchema, { installedShells })
    render(() => (
      <SetupStatus
        selected={[
          {
            route: 'one',
            label: 'Build',
            online: true,
            inventory,
          },
        ]}
        busy={false}
        edit={vi.fn()}
        repair={vi.fn()}
        verify={vi.fn()}
        suggestions={vi.fn()}
        startupUpdates={vi.fn()}
      />
    ))
    for (const shell of installedShells) {
      expect(screen.getByText(shell.executable)).toBeInTheDocument()
      expect(screen.getByText(new RegExp(`resolve-profile .*--profile-id ${shell.profileId}(?: |$)`))).toBeInTheDocument()
    }
  })
})
