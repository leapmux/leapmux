import type { Overrides } from './sharedChoices'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupMode, SetupOptionSchema, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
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
    const profile = screen.getByRole<HTMLInputElement>('checkbox', { name: /Update Nushell startup file/ })
    expect(profile.indeterminate).toBe(true)
    expect(within(profile.closest('label')!).getByText('Mixed · 1 of 2')).toBeVisible()
    fireEvent.click(profile)
    expect(profile.indeterminate).toBe(false)
    expect(profile.checked).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: /^Undo Update / }))
    expect(profile.indeterminate).toBe(true)
    expect(document.activeElement).toBe(profile)
  })
})
