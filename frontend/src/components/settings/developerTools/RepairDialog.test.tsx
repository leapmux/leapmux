import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupEditDecision, SetupIntentSchema, SetupMode, SetupResourceSchema, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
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
})
