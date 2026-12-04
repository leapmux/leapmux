import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupReceiptSchema, SetupRecovery } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupResults } from './SetupResults'

afterEach(cleanup)
describe('SetupResults', () => {
  it('shows a backup, leaves the other destination available and sends the exact item to verification', () => {
    const recover = vi.fn()
    const compare = vi.fn()
    const first = {
      label: 'Studio',
      member: { destinationId: 'studio', operationId: 'one' },
      receipt: create(SetupReceiptSchema, {
        items: [
          {
            resourceId: 'profile',
            expectedRevision: 'reviewed',
            nextAction: SetupRecovery.VERIFY,
            backupPath: '/private/original',
            backupResourceId: 'opaque',
          },
        ],
      }),
    }
    const second = {
      label: 'Worker',
      member: { destinationId: 'worker', operationId: 'two' },
      receipt: create(SetupReceiptSchema, {
        items: [
          { resourceId: 'alias', nextAction: SetupRecovery.MANUAL_LINK, manualCommand: 'manual fixture step' },
        ],
      }),
    }
    render(() => <SetupResults rows={[first, second]} disabled={false} recover={recover} compare={compare} retire={vi.fn()} refresh={vi.fn()} history={vi.fn()} status={vi.fn()} />)
    expect(screen.getByRole('heading', { name: 'Results by destination' })).toHaveFocus()
    expect(screen.getByText('/private/original')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Compare with backup' }))
    expect(compare).toHaveBeenCalledWith(first, 'opaque')
    const verify = screen.getByRole('button', { name: 'Verify both commands' })
    fireEvent.click(verify)
    expect(recover).toHaveBeenCalledWith(first, first.receipt.items[0], verify)
    expect(screen.getByRole('button', { name: 'Check manual link' })).toBeVisible()
    expect(screen.getByText('manual fixture step')).toBeVisible()
  })
})
