// @vitest-environment jsdom
import type { WorkspaceCreationInput } from '~/components/shell/useWorkspaceCreation'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { generateSlug } from '~/lib/wordSlugs'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { NewWorkspaceDialog } from './NewWorkspaceDialog'

vi.mock('~/lib/wordSlugs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/wordSlugs')>()
  return {
    ...actual,
    generateSlug: vi.fn(actual.generateSlug),
  }
})

const mockCreate = vi.fn<(input: WorkspaceCreationInput) => Promise<boolean>>()

beforeAll(() => {
  // jsdom doesn't implement <dialog>; Dialog calls showModal()/close().
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })
})

beforeEach(() => {
  mockCreate.mockReset().mockResolvedValue(true)
})

function renderDialog(overrides: Partial<Parameters<typeof NewWorkspaceDialog>[0]> = {}) {
  const props = {
    onCreate: mockCreate,
    onClose: vi.fn(),
    onRefresh: vi.fn(),
    submitting: false,
    uncertain: false,
    error: null,
    sectionName: 'In progress',
    targetSectionId: null,
    mode: 'agent' as const,
    startPoint: { kind: 'directory' as const },
    ...overrides,
  }
  render(() => <NewWorkspaceDialog {...props} />)
  return props
}

async function submitDialog() {
  fireEvent.click(await screen.findByRole('button', { name: 'Create' }))
}

describe('NewWorkspaceDialog', () => {
  it('selects the suggestion without a Worker and ignores blur and composing or repeated Enter', async () => {
    const props = renderDialog()
    const input = screen.getByLabelText<HTMLInputElement>('Title')
    expect(document.activeElement).toBe(input)
    expect(input.selectionStart).toBe(0)
    expect(input.selectionEnd).toBe(input.value.length)
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    fireEvent.keyDown(input, { key: 'Enter', repeat: true })
    fireEvent.blur(input)
    fireEvent(screen.getByRole('dialog'), new Event('cancel', { cancelable: true }))
    await waitFor(() => expect(props.onClose).toHaveBeenCalledOnce())
    expect(mockCreate).not.toHaveBeenCalled()
  })

  it('preserves an exact checkout as an optional private suggestion', async () => {
    const startPoint = {
      kind: 'repo' as const,
      workerId: 'mac',
      gitToplevel: '/src/api',
      isWorktree: true,
    }
    const workerName = vi.spyOn(workerInfoStore, 'getName').mockReturnValue('Studio Mac')
    renderDialog({ startPoint, targetSectionId: 'custom', sectionName: 'Review' })
    expect(screen.getByTestId('new-workspace-repo-path')).toHaveTextContent('/src/api on Studio Mac')
    workerName.mockRestore()
    const checkbox = screen.getByRole('checkbox', { name: 'Pin this checkout' })
    expect(checkbox).not.toBeChecked()
    fireEvent.click(checkbox)
    await submitDialog()
    expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ startPoint, targetSectionId: 'custom', pin: true }))
  })

  it('freezes an unknown result and warns before abandoning it', () => {
    const props = renderDialog({ uncertain: true, error: 'No reply' })
    expect(screen.getByLabelText('Title')).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh list' }))
    expect(props.onRefresh).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(props.onClose).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Abandon retry' }))
    expect(props.onClose).toHaveBeenCalledOnce()
  })

  it('sends the trimmed title to the hub', async () => {
    renderDialog()

    fireEvent.input(await screen.findByLabelText('Title'), {
      target: { value: '  Spaced Out  ' },
    })
    await submitDialog()

    await waitFor(() => {
      expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ title: 'Spaced Out' }))
    })
  })

  // Workspace titles must retain their multi-word generator. They have no Agent or Terminal prefix.
  // A single pooled first name would make the label incomplete.
  // The shared field and validation must not replace this generator with the tab-name generator.
  it('pre-fills a multi-word title, not a single pooled name', async () => {
    renderDialog()

    const input = await screen.findByLabelText('Title') as HTMLInputElement
    expect(input.value.split(' ').length).toBeGreaterThan(1)
    expect(input.value).not.toMatch(/^(?:Agent|Terminal) [A-Z][A-Za-z]+$/)
  })

  it('replaces the title through the refresh button', async () => {
    renderDialog()

    const input = await screen.findByLabelText('Title') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'Original Title' },
    })
    vi.mocked(generateSlug).mockReturnValueOnce('Replacement Test Title')
    fireEvent.click(screen.getByTestId('title-regenerate'))
    expect(input.value).toBe('Replacement Test Title')
  })

  it('disables submit and creates nothing when the title is emptied', async () => {
    renderDialog()

    const createButton = await screen.findByRole('button', { name: 'Create' }) as HTMLButtonElement
    await waitFor(() => expect(createButton.disabled).toBe(false))

    fireEvent.input(screen.getByLabelText('Title'), {
      target: { value: '  ' },
    })
    await waitFor(() => expect(createButton.disabled).toBe(true))
    expect(screen.getByText('Name must not be empty')).toBeInTheDocument()

    fireEvent.click(createButton)
    expect(mockCreate).not.toHaveBeenCalled()
  })

  // Send the cleaned title so the UI agrees with the hub before a refresh.
  // The hub applies the same rule. Repeated spaces, as well as control characters, can change the stored title.
  it.each([
    ['a repeated space', 'Auth  fix', 'Auth fix'],
    ['a tab', 'Auth\tfix', 'Auth fix'],
    // A text input removes newlines before the handler reads them.
    // Newline normalization remains covered in ~/lib/validate and sidebar rename tests, which set a signal directly.
    ['a no-break space', 'Auth\u00A0fix', 'Auth fix'],
    ['an invisible format character', 'Auth\u200Bfix', 'Authfix'],
    ['a control character', 'Auth\u0000fix', 'Authfix'],
  ])('sends the cleaned title when the input carries %s', async (_label, typed, stored) => {
    renderDialog()

    fireEvent.input(await screen.findByLabelText('Title'), {
      target: { value: typed },
    })
    await submitDialog()

    await waitFor(() => {
      expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ title: stored }))
    })
  })

  // Send permitted punctuation unchanged. Client cleanup must not impose a stricter character restriction than the hub.
  it('sends visible punctuation unchanged', async () => {
    renderDialog()

    fireEvent.input(await screen.findByLabelText('Title'), {
      target: { value: '100% of $HOME "quoted"' },
    })
    await submitDialog()

    await waitFor(() => {
      expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ title: '100% of $HOME "quoted"' }))
    })
  })
})
