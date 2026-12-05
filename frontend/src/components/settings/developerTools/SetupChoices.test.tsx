import type { Overrides } from './sharedChoices'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { SetupDirectory, SetupMode, SetupOptionSchema, SetupShell, SetupShellInstallationSchema, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import { SetupChoices } from './SetupChoices'
import { projectChoices } from './sharedChoices'

afterEach(cleanup)

describe('SetupChoices', () => {
  it('explains an available skill and omits startup policy from skill uninstall', () => {
    const host = setupHost('build')
    const description = 'Inspect workspaces, agents, and Workers from the command line.'
    host.options.push(create(SetupOptionSchema, {
      key: {
        option: { case: 'skillName', value: 'leapmux' },
      },
      applicable: true,
      selectedByDefault: true,
      description,
    }))
    const values = { [`tool:${SetupTool.SKILLS}`]: true, 'startupUpdates:': true }
    render(() => <SetupChoices hosts={[host]} overrides={values} mode={SetupMode.UNINSTALL_SKILLS} onChange={vi.fn()} />)
    expect(screen.getByRole('checkbox', { name: /^leapmux / })).toBeVisible()
    expect(screen.getByText(description)).toBeVisible()
    expect(screen.queryByRole('checkbox', { name: /Worker startup/ })).not.toBeInTheDocument()
    const intent = projectChoices(host, values, SetupMode.UNINSTALL_SKILLS)
    expect(intent.changes.some(choice => choice.key?.option.case === 'startupUpdates')).toBe(false)
  })

  it('keeps the comparison open and restores the mixed checkbox and keyboard focus on Undo', () => {
    const hosts = [
      setupHost('mac'),
      setupHost('linux', true, true),
      setupHost('windows', false),
    ]
    const [values, setValues] = createSignal({})
    render(() => <SetupChoices hosts={hosts} overrides={values()} onChange={setValues} />)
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
  it.each([
    /^Nushell\s*Installed on/,
    /^Shell completion/,
  ])('returns Undo focus to the checkbox that disabled startup files (%s)', (label) => {
    const host = setupHost('build', true, true)
    const [values, setValues] = createSignal({})
    render(() => <SetupChoices hosts={[host]} overrides={values()} onChange={setValues} />)
    const startup = screen.getByRole('checkbox', { name: /^Update Nushell startup file/ })
    const dependency = screen.getByRole('checkbox', { name: label })
    fireEvent.click(startup)
    fireEvent.click(dependency)
    expect(startup).toBeDisabled()
    const undo = screen.getByRole('button', { name: 'Undo Update Nushell startup file' })
    undo.focus()
    fireEvent.click(undo)
    expect(dependency).toHaveFocus()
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
    for (const profile of bash) {
      host.options.push(create(SetupOptionSchema, {
        key: {
          option: { case: 'startupProfileId', value: profile.profileId },
        },
        applicable: true,
        selectedByDefault: profile.profileId !== 'system-login',
      }))
    }
    const [values, setValues] = createSignal({})
    render(() => <SetupChoices hosts={[host]} overrides={values()} onChange={setValues} />)
    const family = screen.getByRole<HTMLInputElement>('checkbox', { name: /^Update Bash startup file/ })
    expect(family.indeterminate).toBe(true)
    ;(screen.getByText('Bash startup profiles').parentElement as HTMLDetailsElement).open = true
    const local = screen.getByRole('checkbox', { name: /bash · interactive · \/usr\/local\/bin\/bash/ })
    expect(screen.getByRole('checkbox', { name: /bash · login/ })).not.toBeChecked()
    fireEvent.click(local)
    expect(family.indeterminate).toBe(true)
    expect(projectChoices(host, untrack(values)).changes.map(change => change.key?.option.value)).toEqual(['local-interactive'])
    fireEvent.click(family)
    expect(family).toBeChecked()
    expect(projectChoices(host, untrack(values)).changes.map(change => change.key?.option.value)).toEqual(['system-login'])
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
    const [hosts, setHosts] = createSignal([host])
    render(() => <SetupChoices hosts={hosts()} overrides={{}} onChange={() => {}} />)
    function checkOrder() {
      const controls = [
        screen.getByRole('checkbox', { name: /^Shell completion/ }),
        screen.getByRole('button', { name: 'All detected shells' }),
        screen.getByRole('checkbox', { name: /^Bash.*Installed on/ }),
        screen.getByRole('checkbox', { name: /^Update Bash startup file/ }),
        screen.getByText('Bash startup profiles'),
        screen.getByRole('checkbox', { name: /^Nushell.*Installed on/ }),
        screen.getByRole('checkbox', { name: /^Update Nushell startup file/ }),
        screen.getByText('Nushell startup profiles'),
      ]
      for (const [index, control] of controls.slice(1).entries())
        expect(controls[index]!.compareDocumentPosition(control) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    }
    checkOrder()
    setHosts([
      {
        ...host,
        installedShells: host.installedShells.toReversed(),
        options: host.options.toReversed(),
      },
    ])
    checkOrder()
  })

  it('selects and clears CLI and skill directories and preserves choices when a machine rejoins', () => {
    const hosts = [
      setupHost('studio'),
      setupHost('build'),
    ]
    for (const host of hosts) {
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
    const [selected, setSelected] = createSignal(hosts)
    const [values, setValues] = createSignal({})
    const task = { [`tool:${SetupTool.SKILLS}`]: true }
    render(() => <SetupChoices hosts={selected()} task={task} overrides={values()} onChange={setValues} />)
    const cli = screen.getByRole('button', { name: 'All CLI directories' })
    const skills = screen.getByRole('button', { name: 'All skill directories' })
    const changes = (host: typeof hosts[number], overrides: Overrides) => projectChoices(host, {
      ...task,
      ...overrides,
    }).changes.map(c => [c.key?.option.value, c.selected])
    fireEvent.click(cli)
    fireEvent.click(skills)
    expect(changes(hosts[0]!, untrack(values))).toEqual([
      [SetupDirectory.SYSTEM, true],
      ['claude', true],
    ])
    expect(changes(hosts[1]!, untrack(values))).toEqual([])
    setSelected([hosts[1]!])
    expect(screen.queryByRole('button', { name: 'All CLI directories' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'All skill directories' })).toBeNull()
    setSelected(hosts)
    expect(changes(hosts[0]!, untrack(values))).toEqual([
      [SetupDirectory.SYSTEM, true],
      ['claude', true],
    ])
    fireEvent.click(screen.getByRole('button', { name: 'All CLI directories' }))
    fireEvent.click(screen.getByRole('button', { name: 'All skill directories' }))
    expect(hosts.map(host => changes(host, untrack(values)))).toEqual(hosts.map(() => [
      [SetupDirectory.USER, false],
      ['shared', false],
    ]))
  })
})
