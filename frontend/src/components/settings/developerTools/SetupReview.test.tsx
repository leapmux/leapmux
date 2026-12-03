import { create } from '@bufbuild/protobuf'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreviewSetupResponseSchema, SetupAction } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupReview } from './SetupReview'

afterEach(cleanup)
describe('SetupReview', () => {
  it('requires an actionable change and distinguishes a manual-only review', () => {
    const destination = { route: 'one', label: 'Studio', online: true }
    const display = (actionable: boolean) => render(() => (
      <SetupReview
        disabled={false}
        onEdit={vi.fn()}
        onApply={vi.fn()}
        onRepair={vi.fn()}
        rows={[
          {
            destination,
            preview: create(PreviewSetupResponseSchema, {
              changes: [
                {
                  action: SetupAction.MANUAL_STEP,
                  actionable,
                  filesLeavingUpdates: ['/a/SKILL.md'],
                  retainedFiles: ['/a/keep.md'],
                },
              ],
            }),
          },
        ]}
      />
    ))
    display(false)
    expect(screen.getByRole('button', { name: 'Apply selected' })).toBeDisabled()
    cleanup()
    display(true)
    expect(screen.getByRole('button', { name: 'Save manual step' })).toBeEnabled()
    expect(screen.getByText('/a/SKILL.md')).toBeVisible()
    expect(screen.getByText('/a/keep.md')).toBeVisible()
  })
})
