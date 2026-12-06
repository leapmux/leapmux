import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { HtmlFileView } from './HtmlFileView'

vi.mock('~/components/artifacts/ArtifactHtmlPreview', () => ({
  ArtifactHtmlPreview: (props: { bytes: Uint8Array, visible: boolean }) => (
    <output>
      {props.visible
        ? new TextDecoder().decode(props.bytes)
        : 'Hidden preview'}
    </output>
  ),
}))
vi.mock('./TextFileView', () => ({
  TextFileView: (props: { content: Uint8Array }) => <pre aria-label="File source">{new TextDecoder().decode(props.content)}</pre>,
}))

const bytes = new TextEncoder().encode('<p>Preview fixture</p>')

afterEach(cleanup)

describe('HtmlFileView', () => {
  it('starts in Source and lets the user preview the complete selected bytes', () => {
    const [visible, setVisible] = createSignal(true)
    render(() => <HtmlFileView bytes={bytes} totalSize={bytes.length} filePath="/work/report.html" visible={visible()} />)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(screen.getByLabelText('File source')).toHaveTextContent('<p>Preview fixture</p>')
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(screen.queryByLabelText('File source')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('<p>Preview fixture</p>')
    setVisible(false)
    expect(screen.getByRole('status')).toHaveTextContent('Hidden preview')
  })

  it.each([bytes.length + 1, MAX_ARTIFACT_MARKUP_BYTES + 1])('keeps Source when the selected total is %s bytes and the input is incomplete', (totalSize) => {
    render(() => <HtmlFileView bytes={bytes} totalSize={totalSize} filePath="/work/report.html" visible />)
    const preview = screen.getByRole('radio', { name: 'Preview' })
    expect(preview).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(preview)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(screen.getByLabelText('File source')).toHaveTextContent('Preview fixture')
    expect(screen.getByRole('status')).toHaveTextContent('HTML preview requires a complete file')
  })
})
