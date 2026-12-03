import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupEditDecision, SetupResourceSchema } from '~/generated/proto/leapmux/v1/setup_pb'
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
})
