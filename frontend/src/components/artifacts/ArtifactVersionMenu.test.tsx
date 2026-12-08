import type { ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { artifactLinkAddress } from './artifactLinks'
import { ArtifactVersionMenu } from './ArtifactVersionMenu'

const address = artifactLinkAddress({
  workspaceId: 'workspace',
  workerId: 'worker',
  artifactId: 'family',
  revisionId: 'revision',
  sourceKind: 'tab',
  sourceId: 'viewer',
})

function revisionView(fields: {
  artifactId?: string
  revisionId: string
  ordinal: bigint
  title?: string
  summary?: string
  createdAt?: string
}): ArtifactRevisionView {
  return {
    revision: {
      ref: { artifactId: fields.artifactId ?? 'family', revisionId: fields.revisionId },
      ordinal: fields.ordinal,
      title: fields.title ?? '',
      summary: fields.summary ?? '',
      createdAt: fields.createdAt ?? '',
    },
    source: address.source,
  } as ArtifactRevisionView
}

describe('ArtifactVersionMenu', () => {
  it('opens a revision with the returned access source when it has no transcript origin', () => {
    const onOpen = vi.fn()
    render(() => (
      <ArtifactVersionMenu
        versions={[
          revisionView({ revisionId: 'newer', ordinal: 2n, title: 'Newer report' }),
        ]}
        current={1n}
        earlier={0n}
        loading={false}
        failed={false}
        onOpen={onOpen}
        onLoadMore={vi.fn()}
        onRetry={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'View revision 2' }))
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      ref: expect.objectContaining({ artifactId: 'family', revisionId: 'newer' }),
      source: address.source,
    }))
  })

  it('shows timestamp and summary, omits unchanged titles, and displays renamed titles', () => {
    const now = Date.now()
    const twoMinAgo = new Date(now - 2 * 60 * 1000).toISOString()
    const oneHourAgo = new Date(now - 60 * 60 * 1000).toISOString()
    render(() => (
      <ArtifactVersionMenu
        versions={[
          revisionView({
            revisionId: 'rev-3',
            ordinal: 3n,
            title: 'Rollout Plan',
            summary: 'Added rollback checklist',
            createdAt: twoMinAgo,
          }),
          revisionView({
            revisionId: 'rev-2',
            ordinal: 2n,
            title: 'Rollout Plan',
            summary: '',
            createdAt: oneHourAgo,
          }),
          revisionView({
            revisionId: 'rev-1',
            ordinal: 1n,
            title: 'Draft Migration Plan',
            summary: 'Initial outline',
            createdAt: 'not-a-timestamp',
          }),
        ]}
        current={3n}
        currentTitle="Rollout Plan"
        earlier={0n}
        loading={false}
        failed={false}
        onOpen={vi.fn()}
        onLoadMore={vi.fn()}
        onRetry={vi.fn()}
      />
    ))

    const v3 = screen.getByRole('button', { name: /Version 3/ })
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

  it('derives the active title when currentTitle is omitted, ignores blank summary, and closes the menu on selection', () => {
    const onOpen = vi.fn()
    const { container } = render(() => (
      <ArtifactVersionMenu
        versions={[
          revisionView({
            revisionId: 'rev-2',
            ordinal: 2n,
            title: '  Queue Report  ',
            summary: '   ',
          }),
          revisionView({ revisionId: 'rev-1', ordinal: 1n, title: 'Queue Report' }),
        ]}
        current={2n}
        earlier={0n}
        loading={false}
        failed={false}
        onOpen={onOpen}
        onLoadMore={vi.fn()}
        onRetry={vi.fn()}
      />
    ))

    const details = container.querySelector('details')!
    details.open = true
    const v2 = screen.getByRole('button', { name: 'Version 2' })
    expect(v2).toBeDisabled()
    expect(v2).not.toHaveTextContent('Queue Report')

    const v1 = screen.getByRole('button', { name: 'Version 1' })
    expect(v1).not.toHaveTextContent('Queue Report')
    fireEvent.click(v1)
    expect(details.open).toBe(false)
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      ref: expect.objectContaining({ artifactId: 'family', revisionId: 'rev-1' }),
    }))
  })

  it('invokes onLoadMore and reflects loading via aria-busy and disabled pagination button', () => {
    const onLoadMore = vi.fn()
    const { container, unmount } = render(() => (
      <ArtifactVersionMenu
        versions={[
          revisionView({ revisionId: 'rev-2', ordinal: 2n, title: 'V2' }),
        ]}
        current={2n}
        earlier={1n}
        loading={false}
        failed={false}
        onOpen={vi.fn()}
        onLoadMore={onLoadMore}
        onRetry={vi.fn()}
      />
    ))

    expect(container.querySelector('[aria-busy="false"]')).not.toBeNull()
    const loadMoreBtn = screen.getByRole('button', { name: 'Earlier versions' })
    expect(loadMoreBtn).toBeEnabled()
    fireEvent.click(loadMoreBtn)
    expect(onLoadMore).toHaveBeenCalledOnce()
    unmount()

    const { container: loadingContainer } = render(() => (
      <ArtifactVersionMenu
        versions={[
          revisionView({ revisionId: 'rev-2', ordinal: 2n, title: 'V2' }),
        ]}
        current={2n}
        earlier={1n}
        loading
        failed={false}
        onOpen={vi.fn()}
        onLoadMore={onLoadMore}
        onRetry={vi.fn()}
      />
    ))
    expect(loadingContainer.querySelector('[aria-busy="true"]')).not.toBeNull()
    expect(screen.getByRole('button', { name: 'Earlier versions' })).toBeDisabled()
  })

  it('renders error status and invokes onRetry when failed is true', () => {
    const onRetry = vi.fn()
    render(() => (
      <ArtifactVersionMenu
        versions={[]}
        current={1n}
        earlier={0n}
        loading={false}
        failed
        onOpen={vi.fn()}
        onLoadMore={vi.fn()}
        onRetry={onRetry}
      />
    ))

    expect(screen.getByText('Revision history is unavailable.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(onRetry).toHaveBeenCalledOnce()
  })
})
