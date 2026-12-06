import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupEditDecision, SetupIntentSchema, SetupMode, SetupPredecessorSchema, SetupResourceSchema, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import { RepairDialog } from './RepairDialog'

const { preview } = vi.hoisted(() => ({
  preview: vi.fn(),
}))
vi.mock('~/api/developerTools', () => ({
  setupClient: () => ({ previewSetup: preview }),
}))
afterEach(cleanup)
describe('RepairDialog', () => {
  it('shows a prospective removal for the original scoped uninstall', async () => {
    const host = setupHost('one')
    const resource = create(SetupResourceSchema, {
      id: 'local-copy',
      revision: 'new-revision',
      path: '/fixture/skills/example/SKILL.md',
      key: {
        option: { case: 'skillName', value: 'example' },
      },
    })
    const intent = create(SetupIntentSchema, {
      destinationId: host.destinationId,
      mode: SetupMode.UNINSTALL_SKILLS,
      tools: [SetupTool.SKILLS],
      changes: [
        {
          key: {
            option: { case: 'skillName', value: 'other' },
          },
          selected: false,
        },
      ],
    })
    preview.mockResolvedValue({
      destinationId: host.destinationId,
      recoveryScopeId: host.recoveryScopeId,
      changes: [
        { resourceId: resource.id, diff: '-local edit' },
      ],
    })
    const decide = vi.fn()
    render(() => (
      <RepairDialog
        destination={{
          route: 'one',
          inventory: host,
          online: true,
          workerId: 'one',
          label: 'Developer',
        }}
        resource={resource}
        intent={intent}
        onClose={vi.fn()}
        decide={decide}
      />
    ))
    expect(await screen.findByText('-local edit')).toBeVisible()
    expect(preview.mock.lastCall?.[0].intent).toMatchObject({
      ...intent,
      repairs: [
        expect.objectContaining({ resourceId: resource.id, revision: resource.revision, decision: SetupEditDecision.BACK_UP_AND_REPLACE }),
      ],
    })
    fireEvent.click(screen.getByRole('button', { name: 'Back up and remove…' }))
    expect(decide).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm backup and removal' }))
    expect(decide).toHaveBeenCalledExactlyOnceWith(SetupEditDecision.BACK_UP_AND_REPLACE)
  })

  it('focuses Keep, shows an exact file comparison and requires two uninterrupted clicks to replace it', async () => {
    const decide = vi.fn()
    const host = setupHost('one')
    const r = create(SetupResourceSchema, {
      id: 'res',
      revision: 'r1',
      path: '/home/dev/nu.config',
      key: {
        option: { case: 'completion', value: 4 },
      },
    })
    preview.mockResolvedValue({
      destinationId: 'one',
      recoveryScopeId: host.recoveryScopeId,
      changes: [
        { resourceId: 'res', diff: '-custom\n+bundled' },
      ],
    })
    render(() => (
      <RepairDialog
        destination={{
          route: 'one',
          inventory: host,
          online: true,
          workerId: 'one',
          label: 'Developer',
        }}
        resource={r}
        onClose={vi.fn()}
        decide={decide}
      />
    ))
    // initialFocus sets focus synchronously on mount before the comparison resolves.
    expect(screen.getByRole('button', { name: 'Keep my copy' })).toHaveFocus()
    await screen.findByText(/-custom/)
    expect(screen.getByRole('button', { name: 'Keep my copy' })).toHaveFocus()
    const replace = screen.getByRole('button', { name: /Back up and replace/ })
    fireEvent.click(replace)
    expect(decide).not.toHaveBeenCalled()
    fireEvent.blur(replace)
    await waitFor(() => expect(replace).toHaveAccessibleName(/Back up and replace/))
    fireEvent.click(replace)
    expect(decide).not.toHaveBeenCalled()
    fireEvent.click(replace)
    expect(decide).toHaveBeenCalledExactlyOnceWith(SetupEditDecision.BACK_UP_AND_REPLACE)
  })

  it('shows an error alert, keeps Back up and replace disabled, and keeps Keep my copy enabled when comparison fails', async () => {
    const decide = vi.fn()
    const host = setupHost('one')
    const r = create(SetupResourceSchema, {
      id: 'res',
      revision: 'r1',
      path: '/home/dev/nu.config',
      key: {
        option: { case: 'completion', value: 4 },
      },
    })
    preview.mockRejectedValueOnce(new Error('Comparison unavailable'))
    render(() => (
      <RepairDialog
        destination={{
          route: 'one',
          inventory: host,
          online: true,
          workerId: 'one',
          label: 'Developer',
        }}
        resource={r}
        onClose={vi.fn()}
        decide={decide}
      />
    ))
    expect(await screen.findByRole('alert')).toHaveTextContent('Comparison unavailable')
    expect(screen.getByRole('button', { name: 'Back up and replace…' })).toBeDisabled()
    const keep = screen.getByRole('button', { name: 'Keep my copy' })
    expect(keep).toBeEnabled()
    fireEvent.click(keep)
    expect(decide).toHaveBeenCalledExactlyOnceWith(SetupEditDecision.KEEP)
  })

  it('sends repairs instead of compareResourceIds for RECOVER_SKILL_UNIT and restricts UNINSTALL_COMPLETION recovery to Keep', async () => {
    const host = setupHost('one')
    const skillRes = create(SetupResourceSchema, {
      id: 'skill-copy',
      revision: 'rev-1',
      path: '/fixture/skills/example/SKILL.md',
      key: {
        option: { case: 'skillName', value: 'example' },
      },
    })
    const skillIntent = create(SetupIntentSchema, {
      destinationId: host.destinationId,
      mode: SetupMode.RECOVER_SKILL_UNIT,
      predecessors: [
        create(SetupPredecessorSchema, { operationId: 'op-1', unitId: 'u-1', journalRevision: 'j-1' }),
      ],
    })
    preview.mockResolvedValueOnce({
      destinationId: host.destinationId,
      recoveryScopeId: host.recoveryScopeId,
      changes: [
        { resourceId: skillRes.id, diff: '-edited\n+recovered' },
      ],
    })
    const first = render(() => (
      <RepairDialog
        destination={{
          route: 'one',
          inventory: host,
          online: true,
          workerId: 'one',
          label: 'Developer',
        }}
        resource={skillRes}
        intent={skillIntent}
        onClose={vi.fn()}
        decide={vi.fn()}
      />
    ))
    expect(await screen.findByText('-edited')).toBeVisible()
    const calledIntent = preview.mock.lastCall?.[0].intent
    expect(calledIntent.compareResourceIds ?? []).toEqual([])
    expect(calledIntent.repairs).toEqual([
      expect.objectContaining({ resourceId: skillRes.id, decision: SetupEditDecision.BACK_UP_AND_REPLACE }),
    ])
    first.unmount()

    preview.mockClear()
    const compRes = create(SetupResourceSchema, {
      id: 'comp-copy',
      revision: 'rev-2',
      path: '/fixture/completions/_leapmux',
      key: {
        option: { case: 'completion', value: 2 },
      },
    })
    const compRecoveryIntent = create(SetupIntentSchema, {
      destinationId: host.destinationId,
      mode: SetupMode.UNINSTALL_COMPLETION,
      predecessors: [
        create(SetupPredecessorSchema, { operationId: 'op-2', unitId: 'u-2', journalRevision: 'j-2' }),
      ],
    })
    const decide = vi.fn()
    render(() => (
      <RepairDialog
        destination={{
          route: 'one',
          inventory: host,
          online: true,
          workerId: 'one',
          label: 'Developer',
        }}
        resource={compRes}
        intent={compRecoveryIntent}
        onClose={vi.fn()}
        decide={decide}
      />
    ))
    // Must not call previewSetup with BACK_UP_AND_REPLACE (rejected by backend uninstall_recovery.go).
    expect(preview).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /Back up and remove/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Keep my copy' }))
    expect(decide).toHaveBeenCalledExactlyOnceWith(SetupEditDecision.KEEP)
  })

  it('re-fetches comparison diff when resource prop changes without unmounting', async () => {
    const host = setupHost('one')
    const r1 = create(SetupResourceSchema, {
      id: 'res-1',
      revision: 'rev-1',
      path: '/home/dev/first.nu',
      key: {
        option: { case: 'completion', value: 4 },
      },
    })
    const r2 = create(SetupResourceSchema, {
      id: 'res-2',
      revision: 'rev-2',
      path: '/home/dev/second.nu',
      key: {
        option: { case: 'completion', value: 4 },
      },
    })
    preview
      .mockResolvedValueOnce({
        destinationId: host.destinationId,
        recoveryScopeId: host.recoveryScopeId,
        changes: [
          { resourceId: 'res-1', diff: '-first' },
        ],
      })
      .mockResolvedValueOnce({
        destinationId: host.destinationId,
        recoveryScopeId: host.recoveryScopeId,
        changes: [
          { resourceId: 'res-2', diff: '-second' },
        ],
      })
    const [resource, setResource] = createSignal(r1)
    render(() => (
      <RepairDialog
        destination={{
          route: 'one',
          inventory: host,
          online: true,
          workerId: 'one',
          label: 'Developer',
        }}
        resource={resource()}
        onClose={vi.fn()}
        decide={vi.fn()}
      />
    ))
    expect(await screen.findByText('-first')).toBeVisible()
    setResource(r2)
    expect(await screen.findByText('-second')).toBeVisible()
  })
})
