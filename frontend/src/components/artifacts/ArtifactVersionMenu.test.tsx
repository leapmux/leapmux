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
  it.each([false, true])('opens a revision without a transcript origin using the returned access source (compact=%s)', (compact) => {
    const onOpen = vi.fn()
    render(() => (
      <ArtifactVersionMenu
        compact={compact}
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
    expect(screen.getByRole('button', { name: 'Version 1' })).toHaveTextContent(compact ? 'v1' : 'Version 1')
    const update = screen.getByRole('button', { name: 'View Version 2' })
    expect(update).toHaveTextContent(compact ? 'v2' : 'View Version 2')
    fireEvent.click(update)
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

    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    expect(screen.getByText('Versions')).toBeInTheDocument()
    const v3 = screen.getByRole('menuitemradio', { name: /Version 3/ })
    expect(v3).toBeDisabled()
    expect(v3).toHaveAttribute('aria-checked', 'true')
    expect(v3).toHaveAttribute('data-selected', 'true')
    expect(v3).toHaveAttribute('aria-current', 'true')
    expect(v3).toHaveTextContent('2m ago')
    expect(v3).toHaveTextContent('Added rollback checklist')
    expect(v3).not.toHaveTextContent('Rollout Plan')

    const v2 = screen.getByRole('menuitemradio', { name: /Version 2/ })
    expect(v2).toBeEnabled()
    expect(v2).toHaveAttribute('aria-checked', 'false')
    expect(v2).toHaveTextContent('1h ago')
    expect(v2).not.toHaveTextContent('Rollout Plan')

    const v1 = screen.getByRole('menuitemradio', { name: /Version 1/ })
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

    expect(container.querySelector('details')).toBeNull()
    const trigger = screen.getByTestId('artifact-version-trigger')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')

    const v2 = screen.getByRole('menuitemradio', { name: 'Version 2' })
    expect(v2).toBeDisabled()
    expect(v2).not.toHaveTextContent('Queue Report')

    const v1 = screen.getByRole('menuitemradio', { name: 'Version 1' })
    expect(v1).not.toHaveTextContent('Queue Report')
    fireEvent.click(v1)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      ref: expect.objectContaining({ artifactId: 'family', revisionId: 'rev-1' }),
    }))
  })

  it('dismisses the top-layer version menu on Escape and outside click', () => {
    render(() => (
      <ArtifactVersionMenu
        versions={[
          revisionView({ revisionId: 'rev-2', ordinal: 2n, title: 'V2' }),
          revisionView({ revisionId: 'rev-1', ordinal: 1n, title: 'V1' }),
        ]}
        current={2n}
        earlier={0n}
        loading={false}
        failed={false}
        onOpen={vi.fn()}
        onLoadMore={vi.fn()}
        onRetry={vi.fn()}
      />
    ))

    const trigger = screen.getByTestId('artifact-version-trigger')
    const menu = screen.getByTestId('artifact-version-menu')
    expect(menu).toHaveAttribute('popover', 'auto')

    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    fireEvent.keyDown(menu, { key: 'Escape' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')

    // Native popover="auto" light-dismiss hides the popover on outside pointer interaction.
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    menu.hidePopover()
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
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

    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    expect(container.querySelector('[aria-busy="false"]')).not.toBeNull()
    const loadMoreBtn = screen.getByRole('menuitem', { name: 'Earlier Versions' })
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
    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    expect(loadingContainer.querySelector('[aria-busy="true"]')).not.toBeNull()
    expect(screen.getByRole('menuitem', { name: 'Earlier Versions' })).toBeDisabled()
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

    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    expect(screen.getByText('The earlier versions are unavailable.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('menuitem', { name: 'Retry' }))
    expect(onRetry).toHaveBeenCalledOnce()
  })
})
