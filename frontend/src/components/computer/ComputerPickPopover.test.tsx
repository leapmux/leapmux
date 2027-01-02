import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { ComputerPickSchema, ComputerRectSchema } from '~/generated/proto/leapmux/v1/computer_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { SideChatsContext } from '~/stores/sideChats.store'
import { fakeAgentDirectory } from '~/test-support/agentDirectory'
import { renderWithPreferences } from '~/test-support/preferencesProvider'
import { sideChatsFixture } from '~/test-support/sideChats'
import { ComputerPickPopover } from './ComputerPickPopover'

const PNG = new Uint8Array([0x89, 0x50, 0x4E, 0x47])

const createObjectURL = vi.fn(() => 'blob:computer-crop-1')
const revokeObjectURL = vi.fn()

beforeEach(() => {
  vi.stubGlobal('URL', {
    ...URL,
    createObjectURL,
    revokeObjectURL,
  })
})

afterEach(() => {
  createObjectURL.mockClear()
  revokeObjectURL.mockClear()
  setCompletionMentionsProviderForTests(undefined)
  vi.unstubAllGlobals()
})

describe('ComputerPickPopover', () => {
  function inShell(region: boolean, text: string, recognition?: 'failed' | 'pending') {
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    onTestFinished(cleanup)
    const onDismiss = vi.fn()
    const block = `Selected block ${text}`
    renderWithPreferences(() => (
      <SideChatsContext.Provider value={f.store}>
        <ComputerPickPopover
          workerId="worker"
          recognition={recognition}
          pick={create(ComputerPickSchema, {
            regionPick: region,
            appName: region ? '' : 'Mail',
            role: 'button',
            name: 'Send',
            bounds: { x: 10, y: 20, width: 100, height: 40 },
            ocrText: text,
            block,
          })}
          cropPng={PNG}
          anchor={() => ({ x: 10, y: 20, width: 100, height: 40 })}
          boundAgentId="a1"
          directory={fakeAgentDirectory()}
          suggestions={[]}
          onSend={vi.fn(async () => {})}
          onDismiss={onDismiss}
        />
      </SideChatsContext.Provider>
    ))
    return { f, onDismiss, block }
  }

  it.each([
    [true, 'Total 39', 'Region (100×40) on worker'],
    [false, '', 'button "Send" in Mail on worker'],
  ] as const)('opens a text-only side chat beside the selection with the note (region %s)', (region, text, label) => {
    const { f, block, onDismiss } = inShell(region, text)
    fireEvent.input(screen.getByTestId('computer-pick-note'), { target: { value: 'What does it mean?' } })
    const ask = screen.getByTestId('computer-pick-side-chat')
    const area = ask.closest('body > div') as HTMLElement
    vi.spyOn(area, 'getBoundingClientRect').mockReturnValue(new DOMRect(50, 60, 800, 600))
    fireEvent.click(ask)
    const [card] = f.store.floating()
    const draft = f.store.get(card!.id)
    expect(draft).toMatchObject({
      question: 'What does it mean?',
      source: {
        workerId: 'worker',
        excerpt: block,
        subject: { case: 'unanchored', value: { kind: SideChatSourceKind.COMPUTER_ELEMENT, label } },
      },
    })
    expect(card?.card?.placement).toMatchObject({ anchor: { selection: { left: 60, top: 80, width: 100, height: 40 } } })
    expect(f.ask).not.toHaveBeenCalled()
    expect(onDismiss).toHaveBeenCalledOnce()
  })

  it.each([
    ['pending', 'Reading text'],
    ['failed', 'Could not read'],
    [undefined, 'No text found'],
  ] as const)('keeps a region without text out of a side chat (%s)', (state, message) => {
    const { f, onDismiss } = inShell(true, '  ', state)
    expect(screen.getByTestId('computer-pick-recognition')).toHaveTextContent(message)
    const ask = screen.getByTestId('computer-pick-side-chat')
    expect(ask).toBeDisabled()
    fireEvent.click(ask)
    expect(f.store.floating()).toHaveLength(0)
    expect(onDismiss).not.toHaveBeenCalled()
  })

  it('renders an element pick with crop preview, saves crop as artifact, and sends to an idle agent', async () => {
    const onSend = vi.fn(async () => {})
    const onSaveCrop = vi.fn(async () => {})
    const onDismiss = vi.fn()
    const pick = create(ComputerPickSchema, {
      pickId: 'pick-1',
      displayId: 'main',
      appName: 'TextEdit',
      role: 'button',
      name: 'Save',
      refId: 'e4',
      breadcrumb: 'TextEdit > button',
      ocrText: 'Save Document',
      bounds: create(ComputerRectSchema, { x: 10, y: 20, width: 80, height: 30 }),
      regionPick: false,
      sessionGeneration: 3n,
    })

    const { unmount } = renderWithPreferences(() => (
      <ComputerPickPopover
        workerId="worker"
        pick={pick}
        cropPng={PNG}
        anchor={() => ({ x: 10, y: 20, width: 80, height: 30 })}
        boundAgentId="agent-1"
        directory={fakeAgentDirectory()}
        suggestions={[]}
        onSend={onSend}
        onSaveCrop={onSaveCrop}
        onDismiss={onDismiss}
      />
    ))

    expect(screen.getByTestId('computer-pick-element')).toHaveTextContent('Save')
    expect(screen.getByTestId('computer-pick-element')).toHaveTextContent('@e4')
    expect(screen.getByTestId('computer-pick-context')).toHaveTextContent(/^TextEdit > button$/)
    expect(screen.getByTestId('computer-pick-ocr')).toHaveTextContent('OCR: Save Document')
    expect(screen.getByTestId('computer-pick-crop')).toHaveAttribute('src', 'blob:computer-crop-1')

    fireEvent.click(screen.getByTestId('computer-pick-save-artifact'))
    await waitFor(() => expect(onSaveCrop).toHaveBeenCalledOnce())

    const note = screen.getByTestId('computer-pick-note')
    fireEvent.input(note, { target: { value: 'Click this save button' } })
    fireEvent.click(screen.getByTestId('computer-pick-send'))
    await waitFor(() => expect(onSend).toHaveBeenCalledWith({
      agentId: 'agent-1',
      note: 'Click this save button',
      mode: 'send',
    }))

    fireEvent.keyDown(screen.getByTestId('computer-pick-popover'), { key: 'Escape' })
    expect(onDismiss).toHaveBeenCalledOnce()

    unmount()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:computer-crop-1')
  })

  it('renders region pick dimensions and Steer + Queue buttons when the chosen agent is running', async () => {
    const onSend = vi.fn(async () => {})
    const pick = create(ComputerPickSchema, {
      pickId: 'pick-region',
      displayId: 'main',
      regionPick: true,
      bounds: create(ComputerRectSchema, { x: 40, y: 50, width: 240, height: 120 }),
      sessionGeneration: 4n,
    })

    renderWithPreferences(() => (
      <ComputerPickPopover
        workerId="worker"
        pick={pick}
        cropPng={PNG}
        anchor={() => ({ x: 40, y: 50, width: 240, height: 120 })}
        boundAgentId="agent-1"
        directory={fakeAgentDirectory({ isWorking: id => id === 'agent-1' })}
        suggestions={[]}
        onSend={onSend}
        onDismiss={vi.fn()}
      />
    ))

    expect(screen.getByTestId('computer-pick-element')).toHaveTextContent('Region (240×120)')
    expect(screen.getByTestId('computer-pick-steer')).toBeDisabled()
    expect(screen.getByTestId('computer-pick-queue')).toBeEnabled()

    fireEvent.click(screen.getByTestId('computer-pick-queue'))
    await waitFor(() => expect(onSend).toHaveBeenCalledWith({
      agentId: 'agent-1',
      note: '',
      mode: 'queue',
    }))
  })

  it('completes a mention in the note, and Escape closes the list before the popover', async () => {
    setCompletionMentionsProviderForTests(() => [{ kind: 'computer', id: 'cp-2', label: 'Test machine' }])
    const onDismiss = vi.fn()
    renderWithPreferences(() => (
      <ComputerPickPopover
        workerId="worker"
        pick={create(ComputerPickSchema, { pickId: 'pick-1', role: 'button', name: 'Save' })}
        cropPng={new Uint8Array(0)}
        anchor={() => null}
        boundAgentId="agent-1"
        directory={fakeAgentDirectory()}
        suggestions={[]}
        onSend={vi.fn(async () => {})}
        onDismiss={onDismiss}
      />
    ))
    const note = screen.getByTestId('computer-pick-note') as HTMLTextAreaElement
    const type = (text: string) => {
      note.value = text
      note.setSelectionRange(text.length, text.length)
      fireEvent.input(note)
    }
    type('Compare with @tab:Test')
    await screen.findByRole('option', { name: /Test machine/ })
    fireEvent.keyDown(note, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('option')).toBeNull())
    expect(onDismiss).not.toHaveBeenCalled()

    type('Compare with @tab:Test ')
    type('Compare with @tab:Test')
    await screen.findByRole('option', { name: /Test machine/ })
    note.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    expect(note.value).toBe('Compare with [Test machine](leapmux:computer/cp-2) ')
  })

  it.each([
    [{ regionPick: true }, 'Selected region', 'Region'],
    [{ role: 'button', name: 'Save' }, 'Save', 'Desktop element'],
  ])('describes the pick %j in sentence case', (fields, headline, title) => {
    renderWithPreferences(() => (
      <ComputerPickPopover
        workerId="worker"
        pick={create(ComputerPickSchema, { pickId: 'pick-1', ...fields })}
        cropPng={new Uint8Array(0)}
        anchor={() => null}
        boundAgentId="agent-1"
        directory={fakeAgentDirectory()}
        suggestions={[]}
        onSend={vi.fn(async () => {})}
        onDismiss={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-pick-element')).toHaveTextContent(headline)
    expect(screen.getByText(title)).toBeInTheDocument()
  })

  it('disables Save Crop and Send when the workspace is archived', () => {
    const pick = create(ComputerPickSchema, {
      pickId: 'pick-archived',
      displayId: 'main',
      role: 'button',
      name: 'Continue',
      sessionGeneration: 2n,
    })

    renderWithPreferences(() => (
      <ComputerPickPopover
        workerId="worker"
        pick={pick}
        cropPng={PNG}
        anchor={() => ({ x: 0, y: 0, width: 40, height: 20 })}
        boundAgentId="agent-1"
        directory={fakeAgentDirectory()}
        suggestions={[]}
        archived
        onSend={vi.fn(async () => {})}
        onSaveCrop={vi.fn(async () => {})}
        onDismiss={vi.fn()}
      />
    ))

    expect(screen.getByTestId('computer-pick-send')).toBeDisabled()
    expect(screen.getByTestId('computer-pick-save-artifact')).toBeDisabled()
  })
})
