import type { ArtifactPreviewDialogProps } from './ArtifactPreviewDialog'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { fakeArtifactGroupWorker, fakeGroupId } from '~/test-support/artifactGroupTree'
import { clearArtifactBodyCache } from './artifactData'
import { artifactGroupAddress } from './artifactGroupData'
import { ArtifactPreviewDialog } from './ArtifactPreviewDialog'

const FILES = {
  'summary.md': { kind: ArtifactKind.MARKDOWN, text: '# Audit result\n\nSee [the source](src/app.ts).', workingDir: '/repo' },
  'desktop/cart.png': { kind: ArtifactKind.IMAGE },
}

function renderDialog(overrides: Partial<ArtifactPreviewDialogProps> = {}) {
  const onClose = vi.fn()
  render(() => (
    <ArtifactPreviewDialog
      workerId="worker-1"
      workspaceId="archived"
      target={{ kind: 'group', address: artifactGroupAddress(fakeGroupId(''), { case: 'messageId', value: 'agent-1:7' }) }}
      onClose={onClose}
      {...overrides}
    />
  ))
  return { onClose }
}

const viewer = () => document.querySelector<HTMLElement>('[data-artifact-revision]')

afterEach(() => {
  cleanup()
  clearArtifactBodyCache()
  vi.restoreAllMocks()
})

describe('ArtifactPreviewDialog', () => {
  describe('for an artifact group', () => {
    it('shows the gallery of the group without an action that changes the workspace', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderDialog()
      expect(await screen.findByTestId('artifact-group-overview')).toBeInTheDocument()
      expect(screen.getAllByRole('heading', { name: 'Checkout Flow Verification' }).length).toBeGreaterThan(0)
      expect(screen.queryByRole('button', { name: 'Open Group in Tab' })).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Download Archive' })).toBeInTheDocument()

      fireEvent.click(document.querySelector('[data-artifact-group-leaf="summary-md"]')!)
      expect(await screen.findByText('Audit result')).toBeInTheDocument()
      expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v1')
      expect(screen.queryByRole('button', { name: 'Open in Tab' })).not.toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'More Artifact Actions' }))
      expect(screen.queryByText('Save as Version…')).not.toBeInTheDocument()
      expect(screen.getByText('Unarchive this workspace to save versions.')).toBeInTheDocument()
    })

    it('starts at the requested artifact', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderDialog({
        target: {
          kind: 'group',
          address: artifactGroupAddress(fakeGroupId(''), { case: 'messageId', value: 'agent-1:7' }),
          initialSelection: { artifactId: 'desktop-cart-png', revisionId: 'desktop-cart-png-v1', relativePath: 'desktop/cart.png' },
        },
      })
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v1'))
      // The request counts once. The way back to the gallery must not lead to the artifact again.
      fireEvent.click(screen.getByRole('button', { name: 'Gallery' }))
      expect(screen.getByTestId('artifact-group-overview')).toBeInTheDocument()
    })

    it('closes when the message of the group shows, and stays open when it is gone', async () => {
      fakeArtifactGroupWorker({ files: FILES, origin: { agentId: 'agent-1', messageId: 'agent-1:7', messageSeq: 7n } })
      const onRevealOrigin = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true)
      const { onClose } = renderDialog({ onRevealOrigin })
      const button = await screen.findByRole('button', { name: 'Back to Message' })
      fireEvent.click(button)
      expect(await screen.findByText(/^The source message is unavailable/u)).toBeInTheDocument()
      expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'agent-1', 7n, 'agent-1:7', expect.any(AbortSignal))
      expect(onClose).not.toHaveBeenCalled()
      fireEvent.click(button)
      await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    })

    it('resolves a relative link against the directory of the version', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const onActivateLocalLink = vi.fn()
      renderDialog({ onActivateLocalLink })
      await screen.findByTestId('artifact-group-overview')
      fireEvent.click(document.querySelector('[data-artifact-group-leaf="summary-md"]')!)
      fireEvent.click(await screen.findByText('the source'))
      expect(onActivateLocalLink).toHaveBeenCalledWith('src/app.ts', expect.objectContaining({ workerId: 'worker-1', workingDir: '/repo' }))
    })
  })
})
