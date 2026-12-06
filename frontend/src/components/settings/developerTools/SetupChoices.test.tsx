import type { Overrides } from './sharedChoices'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupMode, SetupOptionSchema, SetupShell, SetupShellInstallationSchema, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import { SetupChoices } from './SetupChoices'
import { projectChoices } from './sharedChoices'

afterEach(cleanup)

describe('SetupChoices', () => {
  it('explains an available skill, maps target labels, and omits startup policy from skill uninstall', () => {
    const host = setupHost('build')
    const description = 'Inspect workspaces, agents, and Workers from the command line.'
    host.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'agents' },
        },
        applicable: true,
        selectedByDefault: true,
        resolvedPaths: ['/home/dev/.agents/skills'],
        reason: 'Review the changed skill directory before saving its new identity.',
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillName', value: 'leapmux' },
        },
        applicable: true,
        selectedByDefault: true,
        description,
      }),
    )
    const values = { [`tool:${SetupTool.SKILLS}`]: true, 'startupUpdates:': true }
    render(() => <SetupChoices hosts={[host]} task={values} overrides={{}} mode={SetupMode.UNINSTALL_SKILLS} onChange={vi.fn()} />)
    expect(screen.getByRole('checkbox', { name: /Shared agents/ })).toBeVisible()
    expect(screen.getByRole('checkbox', { name: /^leapmux/ })).toBeVisible()
    expect(screen.getByText(description)).toBeVisible()
    expect(screen.getByText('Review the changed skill directory before saving its new identity.')).toBeVisible()
    expect(screen.queryByRole('checkbox', { name: /Worker startup/ })).not.toBeInTheDocument()
    const intent = projectChoices(host, values, SetupMode.UNINSTALL_SKILLS)
    expect(intent.changes.some(choice => choice.key?.option.case === 'startupUpdates')).toBe(false)
  })

  it('supports shell completion uninstall with multi-machine mixed checkboxes and Undo focus restoration', () => {
    const hosts = [
      setupHost('mac'),
      setupHost('linux', true, true),
      setupHost('windows', false),
    ]
    const [values, setValues] = createSignal<Overrides>({})
    const task = { [`tool:${SetupTool.COMPLETION}`]: true }
    render(() => (
      <SetupChoices
        hosts={hosts}
        task={task}
        overrides={values()}
        mode={SetupMode.UNINSTALL_COMPLETION}
        onChange={setValues}
      />
    ))
    const shell = screen.getByRole<HTMLInputElement>('checkbox', { name: /^Nushell/ })
    expect(shell.checked).toBe(true)
    expect(shell.indeterminate).toBe(false)

    const profile = screen.getByRole<HTMLInputElement>('checkbox', { name: /Update Nushell startup file/ })
    expect(profile.indeterminate).toBe(true)
    expect(within(profile.closest('label')!).getByText('Mixed · 1 of 2')).toBeVisible()
    fireEvent.click(profile)
    expect(profile.indeterminate).toBe(false)
    expect(profile.checked).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: /^Undo Update / }))
    expect(profile.indeterminate).toBe(true)
    expect(document.activeElement).toBe(profile)

    // Toggling the parent shell checkbox off disables the child profile and Undo restores it.
    fireEvent.click(profile)
    fireEvent.click(shell)
    expect(shell.checked).toBe(false)
    expect(profile).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: /^Undo Update / }))
    expect(document.activeElement).toBe(shell)
    fireEvent.click(screen.getByRole('button', { name: /^Undo Nushell/ }))
    expect(shell.checked).toBe(true)
    expect(profile).toBeEnabled()
  })

  it('disables Undo while busy, shows Mixed on single-host multi-profile shells, preserves Compare open state, supports Select all, and hides conflicting multi-host paths', () => {
    const hostA = setupHost('mac')
    hostA.installedShells = [
      create(SetupShellInstallationSchema, {
        shell: SetupShell.BASH,
        edition: 'Bash',
        profileScope: 'Login',
        profileId: 'bash-login',
        profileResolved: true,
      }),
      create(SetupShellInstallationSchema, {
        shell: SetupShell.BASH,
        edition: 'Bash',
        profileScope: 'Interactive',
        profileId: 'bash-interactive',
        profileResolved: true,
      }),
    ]
    hostA.options = [
      create(SetupOptionSchema, {
        key: {
          option: { case: 'tool', value: SetupTool.COMPLETION },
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
      create(SetupOptionSchema, {
        key: {
          option: { case: 'completion', value: SetupShell.ZSH },
        },
        applicable: true,
        selectedByDefault: false,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'startupProfileId', value: 'bash-login' },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'startupProfileId', value: 'bash-interactive' },
        },
        applicable: true,
        selectedByDefault: false,
      }),
    ]

    const [values, setValues] = createSignal<Overrides>({})
    const [busy, setBusy] = createSignal(false)
    const task = { [`tool:${SetupTool.COMPLETION}`]: true }
    const first = render(() => (
      <SetupChoices
        hosts={[hostA]}
        task={task}
        overrides={values()}
        mode={SetupMode.UNINSTALL_COMPLETION}
        disabled={busy()}
        onChange={setValues}
      />
    ))

    // Single-host multi-profile Bash shows Mixed · 1 of 2 on the aggregate startup checkbox.
    const aggregate = screen.getByRole<HTMLInputElement>('checkbox', { name: /Update Bash startup file/ })
    expect(aggregate.indeterminate).toBe(true)
    expect(within(aggregate.closest('label')!).getByText('Mixed · 1 of 2')).toBeVisible()

    // Select all toggles shells in the group.
    fireEvent.click(screen.getByRole('button', { name: 'Select all' }))
    expect(screen.getByRole<HTMLInputElement>('checkbox', { name: /^zsh/ }).checked).toBe(true)

    // Undo button is disabled when busy is true.
    setBusy(true)
    expect(screen.getByRole('button', { name: /^Undo zsh/ })).toBeDisabled()
    first.unmount()

    // Multi-host skill targets with different resolvedPaths do not display only the first host's path,
    // and Compare current settings keeps its open state across override updates.
    const hostB = setupHost('linux')
    hostA.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'tool', value: SetupTool.SKILLS },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'agents' },
        },
        applicable: true,
        selectedByDefault: true,
        resolvedPaths: ['/Users/alice/.agents/skills'],
      }),
    )
    hostB.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'tool', value: SetupTool.SKILLS },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'agents' },
        },
        applicable: true,
        selectedByDefault: true,
        resolvedPaths: ['/home/bob/.agents/skills'],
      }),
    )
    const [skillValues, setSkillValues] = createSignal<Overrides>({})
    render(() => (
      <SetupChoices
        hosts={[hostA, hostB]}
        task={{ [`tool:${SetupTool.SKILLS}`]: true }}
        overrides={skillValues()}
        mode={SetupMode.UNINSTALL_SKILLS}
        onChange={setSkillValues}
      />
    ))
    const targetCard = screen.getByRole('checkbox', { name: /Shared agents/ }).closest('label')!
    expect(within(targetCard).queryByText('/Users/alice/.agents/skills')).toBeNull()

    const compareDetails = screen.getByText('Compare current settings').closest('details')!
    compareDetails.open = true
    fireEvent(compareDetails, new Event('toggle'))
    fireEvent.click(screen.getByRole('checkbox', { name: /Shared agents/ }))
    expect(compareDetails.open).toBe(true)
  })
})
