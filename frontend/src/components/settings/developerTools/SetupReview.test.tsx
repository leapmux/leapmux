import { create } from '@bufbuild/protobuf'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreviewSetupResponseSchema, SetupAction } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'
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
        onInspectProfile={vi.fn()}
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
    expect(screen.getByRole('button', { name: 'Apply changes' })).toBeDisabled()
    cleanup()
    display(true)
    expect(screen.getByRole('button', { name: 'Save manual step' })).toBeEnabled()
    expect(screen.getByText('/a/SKILL.md')).toBeVisible()
    expect(screen.getByText('/a/keep.md')).toBeVisible()
  })

  it('discloses a backup only for the existing startup file the host will replace', () => {
    const destination = { route: 'build', label: 'Build', online: true }
    render(() => (
      <SetupReview
        disabled={false}
        onEdit={vi.fn()}
        onApply={vi.fn()}
        onRepair={vi.fn()}
        onInspectProfile={vi.fn()}
        rows={[
          {
            destination,
            preview: create(PreviewSetupResponseSchema, {
              changes: [
                {
                  action: SetupAction.EDIT_PROFILE,
                  actionable: true,
                  backsUpOriginal: true,
                  paths: ['/build/.zshrc'],
                },
                {
                  action: SetupAction.EDIT_PROFILE,
                  actionable: true,
                  paths: ['/build/.bashrc'],
                },
              ],
            }),
          },
        ]}
      />
    ))
    const disclosure = screen.getByText('Apply will save a backup of the original file.')
    expect(disclosure.closest('article')).toHaveTextContent('/build/.zshrc')
    expect(screen.getByText('/build/.bashrc').closest('article')).not.toHaveTextContent('backup')
  })

  it('renders unified diff headers with diffMeta, removals with diffRemove, additions with diffAdd, and shows truncation notice', () => {
    const destination = { route: 'build', label: 'Build', online: true }
    render(() => (
      <SetupReview
        disabled={false}
        onEdit={vi.fn()}
        onApply={vi.fn()}
        onRepair={vi.fn()}
        onInspectProfile={vi.fn()}
        rows={[
          {
            destination,
            preview: create(PreviewSetupResponseSchema, {
              changes: [
                {
                  action: SetupAction.EDIT_PROFILE,
                  actionable: true,
                  summary: 'Update profile',
                  diff: '--- a/f\n+++ b/f\n@@ -1 +1 @@\n context\n-old\n+new',
                  diffTruncated: true,
                },
              ],
            }),
          },
        ]}
      />
    ))
    expect(screen.getByText('--- a/f')).toHaveClass(styles.diffMeta)
    expect(screen.getByText('--- a/f')).not.toHaveClass(styles.diffRemove)
    expect(screen.getByText('+++ b/f')).toHaveClass(styles.diffMeta)
    expect(screen.getByText('+++ b/f')).not.toHaveClass(styles.diffAdd)
    expect(screen.getByText('@@ -1 +1 @@')).toHaveClass(styles.diffMeta)
    expect(screen.getByText('-old')).toHaveClass(styles.diffRemove)
    expect(screen.getByText('+new')).toHaveClass(styles.diffAdd)
    expect(screen.getByText('This comparison was truncated.')).toBeVisible()
  })
})
