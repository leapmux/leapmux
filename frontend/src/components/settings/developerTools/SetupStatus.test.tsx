import type { Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  InspectSetupResponseSchema,
  SetupDirectory,
  SetupMode,
  SetupOptionSchema,
  SetupResourceSchema,
  SetupShell,
  SetupShellInstallationSchema,
  SetupState,
  SetupSuggestion,
  SetupTool,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import { SetupStatus } from './SetupStatus'
import { projectDirectEdit } from './sharedChoices'

afterEach(cleanup)

function dest(route: string, inventory: ReturnType<typeof setupHost>, extra?: Partial<SetupDestination>): SetupDestination {
  return {
    route,
    label: route,
    online: true,
    workerId: route,
    inventory,
    ...extra,
  }
}

function addInstalledCompletionResource(host: ReturnType<typeof setupHost>, shell: SetupShell) {
  host.resources.push(create(SetupResourceSchema, {
    id: `comp-${host.destinationId}-${shell}`,
    name: 'completion',
    state: SetupState.CURRENT,
    key: {
      option: { case: 'completion', value: shell },
    },
  }))
}

describe('SetupStatus', () => {
  it('summarizes installed commands and selected skills accurately without inflating counts with unselected absent copies', () => {
    const skillNames = [
      's1',
      's2',
      's3',
      's4',
      's5',
      's6',
      's7',
    ]
    const unselected = [
      'claude',
      'codex',
      'cursor',
      'gemini',
      'antigravity',
    ]
    const inventory = create(InspectSetupResponseSchema, {
      destinationId: 'mac',
      options: [
        create(SetupOptionSchema, {
          key: {
            option: { case: 'tool', value: SetupTool.SKILLS },
          },
          applicable: true,
          savedChoice: true,
        }),
        create(SetupOptionSchema, {
          key: {
            option: { case: 'skillTarget', value: 'agents' },
          },
          applicable: true,
          savedChoice: true,
        }),
        ...skillNames.map(name => create(SetupOptionSchema, {
          key: {
            option: { case: 'skillName', value: name },
          },
          applicable: true,
          savedChoice: true,
        })),
      ],
      resources: [
        create(SetupResourceSchema, {
          id: 'u1',
          name: 'leapmux',
          path: '~/.local/bin/leapmux',
          state: SetupState.CURRENT,
          key: {
            option: { case: 'cliDirectory', value: SetupDirectory.USER },
          },
        }),
        create(SetupResourceSchema, {
          id: 'u2',
          name: 'lmx',
          path: '~/.local/bin/lmx',
          state: SetupState.CURRENT,
          key: {
            option: { case: 'cliDirectory', value: SetupDirectory.USER },
          },
        }),
        create(SetupResourceSchema, {
          id: 's1',
          name: 'leapmux',
          path: '/usr/local/bin/leapmux',
          state: SetupState.ABSENT,
          key: {
            option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
          },
        }),
        create(SetupResourceSchema, {
          id: 's2',
          name: 'lmx',
          path: '/usr/local/bin/lmx',
          state: SetupState.ABSENT,
          key: {
            option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
          },
        }),
        ...skillNames.map(name => create(SetupResourceSchema, {
          id: `agents:${name}`,
          name,
          state: SetupState.CURRENT,
          key: {
            option: { case: 'skillName', value: name },
          },
          qualifiers: [
            {
              option: { case: 'skillTarget', value: 'agents' },
            },
          ],
        })),
        ...unselected.flatMap(target => skillNames.map(name => create(SetupResourceSchema, {
          id: `${target}:${name}`,
          name,
          state: SetupState.ABSENT,
          key: {
            option: { case: 'skillName', value: name },
          },
          qualifiers: [
            {
              option: { case: 'skillTarget', value: target },
            },
          ],
        }))),
      ],
    })
    render(() => (
      <SetupStatus
        selected={[
          dest('mac', inventory),
        ]}
        overrides={{}}
        busy={false}
        onChangeOverrides={vi.fn()}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    const cliSection = within(screen.getByRole('region', { name: 'Command-line tools' }))
    expect(cliSection.getAllByText('Installed').length).toBeGreaterThan(0)
    expect(screen.queryByText(/2 installed, 2 not installed/i)).toBeNull()

    const skillsSection = within(screen.getByRole('region', { name: 'Agent Skills' }))
    expect(skillsSection.getByText('7 of 7 installed')).toBeVisible()
    expect(screen.queryByText(/7 installed, 35 not installed/i)).toBeNull()
  })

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
      ...(third
        ? [
            { name: 'agents', state: SetupState.OUTDATED, id: 'bundled' },
          ]
        : []),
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
    render(() => (
      <SetupStatus
        selected={[destination]}
        overrides={{}}
        busy={false}
        onChangeOverrides={vi.fn()}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={repair}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    const skillRegion = within(screen.getByRole('region', { name: 'example' }))
    expect(skillRegion.getByText('Local edit')).toBeVisible()
    fireEvent.click(skillRegion.getByRole('button', { name: 'Details' }))
    expect(skillRegion.getByText('Claude Code')).toBeVisible()
    expect(skillRegion.getByText('Codex')).toBeVisible()
    expect(skillRegion.getByText(third ? 'Installed' : 'Update available')).toBeVisible()
    if (third)
      expect(skillRegion.getByText('Shared agents')).toBeVisible()
    const repairButton = skillRegion.getByRole('button', { name: 'Resolve conflict…' })
    fireEvent.click(repairButton)
    expect(repair).toHaveBeenCalledExactlyOnceWith(destination, expect.objectContaining({ path: '/claude/skills/example/SKILL.md' }), repairButton)
  })

  it('gives each PowerShell edition its own executable, scope and profile confirmation command with a copy button', () => {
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
        overrides={{}}
        busy={false}
        onChangeOverrides={vi.fn()}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    for (const shell of installedShells) {
      expect(screen.getByText(shell.executable)).toBeInTheDocument()
      expect(screen.getByText(new RegExp(`resolve-profile .*--profile-id ${shell.profileId}(?: |$)`))).toBeInTheDocument()
    }
    expect(screen.getAllByRole('button', { name: 'Copy' })).toHaveLength(2)
  })

  it('keeps the comparison open and restores the mixed checkbox and keyboard focus on Undo', () => {
    const mac = setupHost('mac')
    const linux = setupHost('linux', true, true)
    const windows = setupHost('windows', false)
    addInstalledCompletionResource(mac, SetupShell.NUSHELL)
    addInstalledCompletionResource(linux, SetupShell.NUSHELL)
    const destinations = [
      dest('mac', mac),
      dest('linux', linux),
      dest('windows', windows),
    ]
    const [values, setValues] = createSignal<Overrides>({})
    render(() => (
      <SetupStatus
        selected={destinations}
        overrides={values()}
        busy={false}
        onChangeOverrides={setValues}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    const profile = screen.getByRole<HTMLInputElement>('checkbox', { name: /Update Nushell startup file/ })
    const compare = screen.getByText('Compare current settings').parentElement as HTMLDetailsElement
    compare.open = true
    expect(profile.indeterminate).toBe(true)
    fireEvent.click(profile)
    expect(profile.indeterminate).toBe(false)
    expect(profile.checked).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: /^Undo Update / }))
    expect(profile.indeterminate).toBe(true)
    expect(document.activeElement).toBe(profile)
    expect(compare.open).toBe(true)
  })

  it('returns Undo focus to the shell checkbox that disabled startup files', () => {
    const host = setupHost('build', true, true)
    const [values, setValues] = createSignal<Overrides>({})
    render(() => (
      <SetupStatus
        selected={[
          dest('build', host),
        ]}
        overrides={values()}
        busy={false}
        onChangeOverrides={setValues}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    const nushell = screen.getByRole('checkbox', { name: /^Nushell/ })
    const startup = screen.getByRole('checkbox', { name: /^Update Nushell startup file/ })
    expect(startup).toBeDisabled()
    fireEvent.click(nushell)
    expect(startup).toBeEnabled()
    fireEvent.click(startup)
    fireEvent.click(nushell)
    expect(startup).toBeDisabled()
    const undo = screen.getByRole('button', { name: 'Undo Update Nushell startup file' })
    undo.focus()
    fireEvent.click(undo)
    expect(nushell).toHaveFocus()
  })

  it('aggregates one host’s Bash profiles and lets an executable and scope be edited independently', () => {
    const host = setupHost('build', false)
    const bash = [
      { profileId: 'system-login', profileScope: 'login', executable: '/bin/bash' },
      { profileId: 'system-interactive', profileScope: 'interactive', executable: '/bin/bash' },
      { profileId: 'local-interactive', profileScope: 'interactive', executable: '/usr/local/bin/bash' },
    ]
    host.installedShells = bash.map(profile => create(SetupShellInstallationSchema, {
      ...profile,
      shell: SetupShell.BASH,
      edition: 'bash',
      profileResolved: true,
    }))
    host.options.push(create(SetupOptionSchema, {
      key: {
        option: { case: 'completion', value: SetupShell.BASH },
      },
      applicable: true,
      selectedByDefault: true,
    }))
    addInstalledCompletionResource(host, SetupShell.BASH)
    for (const profile of bash) {
      host.options.push(create(SetupOptionSchema, {
        key: {
          option: { case: 'startupProfileId', value: profile.profileId },
        },
        applicable: true,
        selectedByDefault: profile.profileId !== 'system-login',
      }))
    }
    const [values, setValues] = createSignal<Overrides>({})
    render(() => (
      <SetupStatus
        selected={[
          dest('build', host),
        ]}
        overrides={values()}
        busy={false}
        onChangeOverrides={setValues}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    const family = screen.getByRole<HTMLInputElement>('checkbox', { name: /^Update Bash startup file/ })
    expect(family.indeterminate).toBe(true)
    ;(screen.getByText('Bash startup profiles').parentElement as HTMLDetailsElement).open = true
    const local = screen.getByRole('checkbox', { name: /bash · interactive · \/usr\/local\/bin\/bash/ })
    expect(screen.getByRole('checkbox', { name: /bash · login/ })).not.toBeChecked()
    fireEvent.click(local)
    expect(family.indeterminate).toBe(true)
    expect(projectDirectEdit(host, untrack(values)).changes.map(change => change.key?.option.value)).toEqual(['local-interactive'])
    fireEvent.click(family)
    expect(family).toBeChecked()
    expect(projectDirectEdit(host, untrack(values)).changes.map(change => change.key?.option.value)).toEqual(['system-login'])
    fireEvent.click(screen.getByRole('button', { name: 'Undo Update Bash startup file' }))
    expect(family.indeterminate).toBe(true)
    expect(family).toHaveFocus()
  })

  it('places the shared shell choices and each profile disclosure in order across refreshed inventories', () => {
    const host = setupHost('build')
    host.installedShells.push(create(SetupShellInstallationSchema, {
      shell: SetupShell.BASH,
      edition: 'bash',
      profileScope: 'interactive',
      profileId: 'bash-interactive',
      profileResolved: true,
    }))
    host.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'startupProfileId', value: 'bash-interactive' },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'completion', value: SetupShell.BASH },
        },
        applicable: true,
        selectedByDefault: true,
      }),
    )
    const [selected, setSelected] = createSignal([
      dest('build', host),
    ])
    render(() => (
      <SetupStatus
        selected={selected()}
        overrides={{}}
        busy={false}
        onChangeOverrides={vi.fn()}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    function checkOrder() {
      const controls = [
        screen.getByRole('checkbox', { name: /^Bash/ }),
        screen.getByRole('checkbox', { name: /^Update Bash startup file/ }),
        screen.getByText('Bash startup profiles'),
        screen.getByRole('checkbox', { name: /^Nushell/ }),
        screen.getByRole('checkbox', { name: /^Update Nushell startup file/ }),
        screen.getByText('Nushell startup profiles'),
      ]
      for (const [index, control] of controls.slice(1).entries())
        expect(controls[index]!.compareDocumentPosition(control) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    }
    checkOrder()
    setSelected([
      dest('build', {
        ...host,
        installedShells: host.installedShells.toReversed(),
        options: host.options.toReversed(),
      }),
    ])
    checkOrder()
  })

  it('selects and clears CLI and skill directories and preserves choices when a machine rejoins', () => {
    const hosts = [
      setupHost('studio'),
      setupHost('build'),
    ]
    for (const host of hosts) {
      host.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)!.savedChoice = true
      host.options.push(
        ...[SetupDirectory.USER, SetupDirectory.SYSTEM].map(value => create(SetupOptionSchema, {
          key: {
            option: { case: 'cliDirectory', value },
          },
          applicable: host === hosts[0] || value === SetupDirectory.USER,
          selectedByDefault: value === SetupDirectory.USER,
        })),
        ...['shared', 'claude'].map(value => create(SetupOptionSchema, {
          key: {
            option: { case: 'skillTarget', value },
          },
          applicable: host === hosts[0] || value === 'shared',
          selectedByDefault: value === 'shared',
        })),
      )
    }
    const allDests = [
      dest('studio', hosts[0]!),
      dest('build', hosts[1]!),
    ]
    const [selected, setSelected] = createSignal(allDests)
    const [values, setValues] = createSignal<Overrides>({})
    render(() => (
      <SetupStatus
        selected={selected()}
        overrides={values()}
        busy={false}
        onChangeOverrides={setValues}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    const changes = (host: typeof hosts[number], overrides: Overrides) => projectDirectEdit(host, overrides).changes.map(c => [c.key?.option.value, c.selected])
    fireEvent.click(screen.getByRole('checkbox', { name: /^User/ }))
    fireEvent.click(screen.getByRole('checkbox', { name: /^System/ }))
    const skillsSection = within(screen.getByRole('region', { name: 'Agent Skills' }))
    fireEvent.click(skillsSection.getByRole('button', { name: 'Select all' }))

    expect(changes(hosts[0]!, untrack(values))).toEqual([
      [SetupDirectory.SYSTEM, true],
      ['claude', true],
    ])
    expect(changes(hosts[1]!, untrack(values))).toEqual([])
    setSelected([allDests[1]!])
    expect(skillsSection.queryByRole('button', { name: 'Select all' })).toBeNull()
    setSelected(allDests)
    expect(changes(hosts[0]!, untrack(values))).toEqual([
      [SetupDirectory.SYSTEM, true],
      ['claude', true],
    ])
  })

  it('covers direct-edit UI branches: sticky bar, callout, offline/error, PATH warning, Verify, uninstall visibility, backToBatch, and empty browser snippet', () => {
    const onDiscard = vi.fn()
    const onReviewDirect = vi.fn()
    const onReviewRecommended = vi.fn()
    const onVerify = vi.fn()
    const onUninstall = vi.fn()
    const onBack = vi.fn()

    // Empty browser state shows leapmux setup snippet.
    const emptyRender = render(() => (
      <SetupStatus
        selected={[]}
        overrides={{}}
        busy={false}
        onChangeOverrides={vi.fn()}
        onDiscard={vi.fn()}
        onReviewDirect={vi.fn()}
        onReviewRecommended={vi.fn()}
        onToolAction={vi.fn()}
        onUninstall={vi.fn()}
        onRepair={vi.fn()}
        onVerify={vi.fn()}
        onToggleSuggestions={vi.fn()}
      />
    ))
    expect(screen.getByText('leapmux setup')).toBeVisible()
    emptyRender.unmount()

    const host = setupHost('studio')
    host.suggestions = SetupSuggestion.AVAILABLE
    host.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)!.savedChoice = true
    host.options.find(o => o.key?.option.case === 'startupUpdates')!.applicable = false
    host.options.find(o => o.key?.option.case === 'startupUpdates')!.reason = 'Startup updates paused.'
    host.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'cliDirectory', value: SetupDirectory.USER },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillName', value: 'leapmux' },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillName', value: 'leapmux-review' },
        },
        applicable: true,
        selectedByDefault: true,
      }),
    )
    host.resources.push(
      create(SetupResourceSchema, {
        id: 'cmd-shadow',
        name: 'leapmux',
        path: '/home/dev/.local/bin/leapmux',
        state: SetupState.SHADOWED,
        pathWinner: '/usr/bin/leapmux',
        key: {
          option: { case: 'cliDirectory', value: SetupDirectory.USER },
        },
      }),
      create(SetupResourceSchema, {
        id: 'comp-nu',
        name: 'nu completion',
        state: SetupState.MODIFIED,
        key: {
          option: { case: 'completion', value: SetupShell.NUSHELL },
        },
      }),
    )

    const [overrides, setOverrides] = createSignal<Overrides>({})
    const readyDest: SetupDestination = {
      route: 'desktop',
      label: 'desktop',
      online: true,
      inventory: host,
    }
    const offlineDest: SetupDestination = {
      route: 'off',
      label: 'OfflineBox',
      online: false,
      workerId: 'off',
    }
    const errDest: SetupDestination = {
      route: 'err',
      label: 'BrokenBox',
      online: true,
      workerId: 'err',
      error: 'RPC failed',
    }

    render(() => (
      <SetupStatus
        selected={[readyDest, offlineDest, errDest]}
        overrides={overrides()}
        busy={false}
        backToBatch={onBack}
        onChangeOverrides={setOverrides}
        onDiscard={() => {
          setOverrides({})
          onDiscard()
        }}
        onReviewDirect={onReviewDirect}
        onReviewRecommended={onReviewRecommended}
        onToolAction={vi.fn()}
        onUninstall={onUninstall}
        onRepair={vi.fn()}
        onVerify={onVerify}
        onToggleSuggestions={vi.fn()}
      />
    ))

    expect(screen.getByText(/Worker offline/)).toBeVisible()
    expect(screen.getByText('RPC failed')).toBeVisible()
    expect(screen.getByText(/Shadowed by \/usr\/bin\/leapmux/)).toBeVisible()
    expect(screen.getByText(/Startup updates paused/)).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'All machine results' }))
    expect(onBack).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Review updates…' }))
    expect(onReviewRecommended).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(onVerify).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Uninstall completions…' }))
    expect(onUninstall).toHaveBeenCalledWith(SetupTool.COMPLETION, SetupMode.UNINSTALL_COMPLETION, expect.any(HTMLButtonElement))

    fireEvent.click(screen.getByRole('button', { name: 'Uninstall skills…' }))
    expect(onUninstall).toHaveBeenCalledWith(SetupTool.SKILLS, SetupMode.UNINSTALL_SKILLS, expect.any(HTMLButtonElement))

    const skillsSection = within(screen.getByRole('region', { name: 'Agent Skills' }))
    fireEvent.click(skillsSection.getByRole('button', { name: 'Select all' }))
    expect(screen.getByRole('region', { name: 'Pending changes' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply…' }))
    expect(onReviewDirect).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    expect(onDiscard).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('region', { name: 'Pending changes' })).toBeNull()
  })
})
