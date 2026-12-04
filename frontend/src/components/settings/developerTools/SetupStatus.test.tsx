import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { InspectSetupResponseSchema, SetupShell, SetupState } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupStatus } from './SetupStatus'

afterEach(cleanup)
describe('SetupStatus', () => {
  it.each([
    [false],
    [true],
  ])('shows each skill directory state and repairs the edited copy with a third directory %s', (third) => {
    const targets = [
      { name: 'claude', state: SetupState.MODIFIED, id: 'edited' },
      {
        name: 'codex',
        state: third ? SetupState.CURRENT : SetupState.OUTDATED,
        id: 'other',
      },
      ...third
        ? [
            { name: 'agents', state: SetupState.OUTDATED, id: 'bundled' },
          ]
        : [],
    ]
    const inventory = create(InspectSetupResponseSchema, {
      resources: targets.map(({ name, state, id }) => ({
        id,
        state,
        name: 'SKILL.md',
        path: `/${name}/skills/example/SKILL.md`,
        key: {
          option: { case: 'skillName' as const, value: 'example' },
        },
        qualifiers: [
          {
            option: { case: 'skillTarget' as const, value: name },
          },
        ],
      })),
    })
    const repair = vi.fn()
    const destination = {
      route: 'one',
      label: 'Build',
      online: true,
      inventory,
    }
    render(() => <SetupStatus selected={[destination]} busy={false} refresh={vi.fn()} history={vi.fn()} edit={vi.fn()} repair={repair} verify={vi.fn()} suggestions={vi.fn()} startupUpdates={vi.fn()} />)
    fireEvent.click(screen.getByText(/^Agent Skills ·/))
    const summary = within(screen.getByRole('region', { name: 'example' }))
    expect(summary.getByText('claude · Local edit')).toBeVisible()
    expect(summary.getByText(third ? 'codex · Installed' : 'codex · Update available')).toBeVisible()
    if (third)
      expect(summary.getByText('agents · Update available')).toBeVisible()
    fireEvent.click(summary.getByText('claude · Local edit'))
    const repairButton = summary.getByRole('button', { name: 'Review local file' })
    fireEvent.click(repairButton)
    expect(repair).toHaveBeenCalledExactlyOnceWith(destination, expect.objectContaining({ path: '/claude/skills/example/SKILL.md' }), repairButton)
  })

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
        refresh={vi.fn()}
        history={vi.fn()}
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
