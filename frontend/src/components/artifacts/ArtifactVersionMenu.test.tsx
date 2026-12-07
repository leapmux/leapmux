import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred, flush } from '~/test-support/async'
import { invalidateArtifactHistory } from './artifactHistory'
import { artifactLinkAddress } from './artifactLinks'
import { ArtifactVersionMenu } from './ArtifactVersionMenu'

const { listArtifactRevisions } = vi.hoisted(() => ({
  listArtifactRevisions: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({
  workerArtifact: { listArtifactRevisions },
}))

const address = artifactLinkAddress({
  workspaceId: 'workspace',
  workerId: 'worker',
  artifactId: 'family',
  revisionId: 'revision',
  sourceKind: 'tab',
  sourceId: 'viewer',
})
const empty = { revisions: [], nextBeforeOrdinal: 0n }

beforeEach(() => listArtifactRevisions.mockReset())

describe('ArtifactVersionMenu', () => {
  it('opens a revision with the returned access source when it has no transcript origin', async () => {
    const ref = { artifactId: 'family', revisionId: 'newer' }
    listArtifactRevisions.mockResolvedValue({
      revisions: [
        {
          revision: { ref, ordinal: 2n, title: 'Newer report' },
          source: address.source,
        },
      ],
      nextBeforeOrdinal: 0n,
    })
    const open = vi.fn()
    render(() => <ArtifactVersionMenu workerId="worker" address={address} current={1n} visible open={open} />)
    fireEvent.click(await screen.findByRole('button', { name: 'View revision 2' }))
    expect(open).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      ref: expect.objectContaining(ref),
      source: address.source,
    }))
  })

  it('coalesces a readiness signal and the same family changes during a request', async () => {
    const first = deferred<typeof empty>()
    listArtifactRevisions.mockResolvedValue(empty).mockReturnValueOnce(first.promise)
    render(() => <ArtifactVersionMenu workerId="worker" address={address} current={1n} visible open={vi.fn()} />)
    const signal = listArtifactRevisions.mock.calls[0]![2].signal as AbortSignal

    invalidateArtifactHistory('worker')
    invalidateArtifactHistory('worker', 'family')
    invalidateArtifactHistory('worker', 'family')
    invalidateArtifactHistory('other-worker', 'family')
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(1)
    expect(signal.aborted).toBe(false)

    first.resolve(empty)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)

    invalidateArtifactHistory('worker', 'unrelated-family')
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    expect(screen.getByText('Version 1')).toBeInTheDocument()
  })

  it('drops queued refreshes when the viewer is hidden', async () => {
    const first = deferred<typeof empty>()
    listArtifactRevisions.mockResolvedValue(empty).mockReturnValueOnce(first.promise)
    const [visible, setVisible] = createSignal(true)
    render(() => <ArtifactVersionMenu workerId="worker" address={address} current={1n} visible={visible()} open={vi.fn()} />)
    const signal = listArtifactRevisions.mock.calls[0]![2].signal as AbortSignal

    invalidateArtifactHistory('worker', 'family')
    setVisible(false)
    first.resolve(empty)
    await flush()
    expect(signal.aborted).toBe(true)
    expect(listArtifactRevisions).toHaveBeenCalledTimes(1)

    setVisible(true)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
  })

  it('shows timestamp and summary, omits unchanged titles, and displays renamed titles', async () => {
    const now = Date.now()
    const twoMinAgo = new Date(now - 2 * 60 * 1000).toISOString()
    const oneHourAgo = new Date(now - 60 * 60 * 1000).toISOString()
    listArtifactRevisions.mockResolvedValue({
      revisions: [
        {
          revision: {
            ref: { artifactId: 'family', revisionId: 'rev-3' },
            ordinal: 3n,
            title: 'Rollout Plan',
            summary: 'Added rollback checklist',
            createdAt: twoMinAgo,
          },
          source: address.source,
        },
        {
          revision: {
            ref: { artifactId: 'family', revisionId: 'rev-2' },
            ordinal: 2n,
            title: 'Rollout Plan',
            summary: '',
            createdAt: oneHourAgo,
          },
          source: address.source,
        },
        {
          revision: {
            ref: { artifactId: 'family', revisionId: 'rev-1' },
            ordinal: 1n,
            title: 'Draft Migration Plan',
            summary: 'Initial outline',
            createdAt: 'not-a-timestamp',
          },
          source: address.source,
        },
      ],
      nextBeforeOrdinal: 0n,
    })

    render(() => (
      <ArtifactVersionMenu
        workerId="worker"
        address={address}
        current={3n}
        currentTitle="Rollout Plan"
        visible
        open={vi.fn()}
      />
    ))

    const v3 = await screen.findByRole('button', { name: /Version 3/ })
    expect(v3).toBeDisabled()
    expect(v3).toHaveAttribute('aria-current', 'true')
    expect(v3).toHaveTextContent('2m ago')
    expect(v3).toHaveTextContent('Added rollback checklist')
    expect(v3).not.toHaveTextContent('Rollout Plan')

    const v2 = screen.getByRole('button', { name: /Version 2/ })
    expect(v2).toBeEnabled()
    expect(v2).toHaveTextContent('1h ago')
    expect(v2).not.toHaveTextContent('Rollout Plan')

    const v1 = screen.getByRole('button', { name: /Version 1/ })
    expect(v1).toHaveTextContent('Draft Migration Plan')
    expect(v1).toHaveTextContent('Initial outline')
    expect(v1).not.toHaveTextContent('ago')
  })

  it('derives the active title when currentTitle is omitted, ignores blank summary, and closes the menu on selection', async () => {
    const rev1Ref = { artifactId: 'family', revisionId: 'rev-1' }
    listArtifactRevisions.mockResolvedValue({
      revisions: [
        {
          revision: {
            ref: { artifactId: 'family', revisionId: 'rev-2' },
            ordinal: 2n,
            title: '  Queue Report  ',
            summary: '   ',
            createdAt: '',
          },
          source: address.source,
        },
        {
          revision: {
            ref: rev1Ref,
            ordinal: 1n,
            title: 'Queue Report',
            summary: '',
            createdAt: '',
          },
          source: address.source,
        },
      ],
      nextBeforeOrdinal: 0n,
    })

    const open = vi.fn()
    const { container } = render(() => (
      <ArtifactVersionMenu
        workerId="worker"
        address={address}
        current={2n}
        visible
        open={open}
      />
    ))

    const details = container.querySelector('details')!
    details.open = true
    const v2 = await screen.findByRole('button', { name: 'Version 2' })
    expect(v2).toBeDisabled()
    expect(v2).not.toHaveTextContent('Queue Report')

    const v1 = screen.getByRole('button', { name: 'Version 1' })
    expect(v1).not.toHaveTextContent('Queue Report')
    fireEvent.click(v1)
    expect(details.open).toBe(false)
    expect(open).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      ref: expect.objectContaining(rev1Ref),
    }))
  })
})
