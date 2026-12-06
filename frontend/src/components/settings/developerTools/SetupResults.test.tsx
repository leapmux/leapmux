import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupOutcome, SetupReceiptSchema, SetupRecovery, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'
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
    expect(screen.getByRole('heading', { name: 'Setup results' })).toHaveFocus()
    expect(screen.getByText('/private/original')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Compare with backup' }))
    expect(compare).toHaveBeenCalledWith(first, 'opaque')
    const verify = screen.getByRole('button', { name: 'Verify' })
    fireEvent.click(verify)
    expect(recover).toHaveBeenCalledWith(first, first.receipt.items[0], verify)
    expect(screen.getByRole('button', { name: 'Check manual link' })).toBeVisible()
    expect(screen.getByText('manual fixture step')).toBeVisible()
  })

  it('shows the All changes applied banner, folds operation IDs in Technical details, and renders structured backup comparison', () => {
    const completed = {
      label: 'Studio',
      member: { destinationId: 'studio', operationId: 'op-12345678' },
      receipt: create(SetupReceiptSchema, {
        state: SetupRunState.COMPLETE,
        items: [
          {
            detail: 'Installed leapmux',
            outcome: SetupOutcome.APPLIED,
            paths: ['/home/dev/.local/bin/leapmux'],
          },
        ],
      }),
    }
    render(() => (
      <SetupResults
        rows={[completed]}
        disabled={false}
        comparison={{
          label: 'Studio backup',
          summary: 'Backup diff',
          paths: ['/home/dev/.zshrc'],
          diff: '-before\n+after',
          truncated: false,
        }}
        recover={vi.fn()}
        compare={vi.fn()}
        retire={vi.fn()}
        refresh={vi.fn()}
        history={vi.fn()}
        status={vi.fn()}
      />
    ))
    expect(screen.getByText('All changes applied')).toBeVisible()
    const details = screen.getByText('Technical details').closest('details') as HTMLDetailsElement
    expect(details.open).toBe(false)
    details.open = true
    expect(screen.getByText('op-12345678')).toBeVisible()

    const comparisonRegion = within(screen.getByRole('region', { name: 'Backup comparison' }))
    expect(comparisonRegion.getByText('Studio backup')).toBeVisible()
    expect(comparisonRegion.getByText('Backup diff')).toBeVisible()
    expect(comparisonRegion.getByText('/home/dev/.zshrc')).toBeVisible()
    expect(comparisonRegion.getByText('-before')).toHaveClass(styles.diffRemove)
    expect(comparisonRegion.getByText('+after')).toHaveClass(styles.diffAdd)
  })

  it('shows follow-up count banner when one machine fails and renders each path in its own code element', () => {
    const completed = {
      label: 'Studio',
      member: { destinationId: 'studio', operationId: 'op-1' },
      receipt: create(SetupReceiptSchema, {
        state: SetupRunState.COMPLETE,
        items: [
          {
            detail: 'Installed commands',
            outcome: SetupOutcome.APPLIED,
            paths: ['/home/dev/.local/bin/leapmux', '/home/dev/.local/bin/lmx'],
          },
        ],
      }),
    }
    const failed = {
      label: 'Build',
      member: { destinationId: 'build', operationId: 'op-2' },
      error: 'Worker disconnected before reply.',
    }
    render(() => (
      <SetupResults
        rows={[completed, failed]}
        disabled={false}
        recover={vi.fn()}
        compare={vi.fn()}
        retire={vi.fn()}
        refresh={vi.fn()}
        history={vi.fn()}
        status={vi.fn()}
      />
    ))
    expect(screen.getByText('1 of 2 machines need follow-up')).toBeVisible()
    expect(screen.getByText('/home/dev/.local/bin/leapmux').tagName).toBe('CODE')
    expect(screen.getByText('/home/dev/.local/bin/lmx').tagName).toBe('CODE')
    expect(screen.getByText('Worker disconnected before reply.')).toBeVisible()
  })
})
