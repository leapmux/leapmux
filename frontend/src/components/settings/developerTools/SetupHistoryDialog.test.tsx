import { create } from '@bufbuild/protobuf'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupResultSummarySchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupHistoryDialog } from './SetupHistoryDialog'

afterEach(cleanup)

describe('SetupHistoryDialog', () => {
  it('pluralizes remaining step counts and disables View results and unlinked operation buttons while busy', () => {
    render(() => (
      <SetupHistoryDialog
        busy
        invalidHistory={[]}
        historyRows={[
          {
            batch: {
              batchId: 'batch-1',
              destinations: [
                { destinationId: 'one', operationId: 'op-1' },
                { destinationId: 'two', operationId: 'op-2' },
              ],
            },
            created: 1700000000000,
            destinations: [
              {
                label: 'One',
                summary: create(SetupResultSummarySchema, { outstandingItems: 1 }),
              },
              {
                label: 'Two',
                summary: create(SetupResultSummarySchema, { outstandingItems: 2 }),
              },
            ],
          },
        ]}
        unGrouped={[
          {
            destination: { route: 'one', label: 'One', online: true },
            members: [
              { destinationId: 'one', operationId: 'unlinked-1' },
            ],
            summaries: new Map(),
          },
        ]}
        onViewMembers={vi.fn()}
        onForgetBatch={vi.fn()}
        onRefresh={vi.fn()}
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByText('One · 1 remaining step')).toBeVisible()
    expect(screen.getByText('Two · 2 remaining steps')).toBeVisible()
    expect(screen.getByRole('button', { name: 'View results for 2 machines' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'unlinked-1' })).toBeDisabled()
  })
})
