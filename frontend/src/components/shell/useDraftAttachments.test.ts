import type { DraftAttachmentMeta } from '~/stores/draftTabs.store'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  clearAttachments,
  clearAttachmentsWithPrefix,
  DRAFT_ATTACHMENT_KEY_PREFIX,
  draftAttachmentKey,
  getAttachments,
  MAX_ATTACHMENTS_PER_ITEM,
  MAX_TOTAL_ATTACHMENT_SIZE,
  setAttachments,
} from '~/components/chat/attachments'
import { showWarnToast } from '~/components/common/Toast'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { testAttachment } from '~/test-support/attachments'
import { holdFileReads } from '~/test-support/fileReads'
import { useDraftAttachments } from './useDraftAttachments'
import '~/components/chat/providers'

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
  showInfoToast: vi.fn(() => () => {}),
}))

const disposals: (() => void)[] = []

afterEach(() => {
  for (const dispose of disposals.splice(0))
    dispose()
  clearAttachmentsWithPrefix(DRAFT_ATTACHMENT_KEY_PREFIX)
  vi.mocked(showWarnToast).mockClear()
})

function setupDraftAttachments(initialProvider: AgentProvider = AgentProvider.CLAUDE_CODE) {
  const [draftId, setDraftId] = createSignal('draft-1')
  const [provider, setProvider] = createSignal<AgentProvider | undefined>(initialProvider)
  const [prompt, setPrompt] = createSignal('')
  const metaUpdates: { meta: DraftAttachmentMeta[], user: boolean }[] = []
  let dispose = () => {}
  const state = createRoot((cleanup) => {
    dispose = cleanup
    return useDraftAttachments({
      draftId,
      provider,
      prompt,
      onMetadataChange: (meta, user) => metaUpdates.push({ meta, user }),
    })
  })
  disposals.push(dispose)
  return {
    state,
    setDraftId,
    setProvider,
    setPrompt,
    metaUpdates,
  }
}

describe('useDraftAttachments', () => {
  it('enforces combined text + attachment byte cap and 100-file cap', async () => {
    const { state, setPrompt } = setupDraftAttachments(AgentProvider.CLAUDE_CODE)

    // 101 small files: caps at MAX_ATTACHMENTS_PER_ITEM (100).
    const files = Array.from({ length: MAX_ATTACHMENTS_PER_ITEM + 1 }, (_, i) =>
      new File(['x'], `f-${i}.txt`, { type: 'text/plain' }))
    const added = await state.addFiles(files)
    expect(added).toBe(MAX_ATTACHMENTS_PER_ITEM)
    expect(state.attachments()).toHaveLength(MAX_ATTACHMENTS_PER_ITEM)
    expect(showWarnToast).toHaveBeenCalledWith(expect.stringContaining('100'))

    // Combined prompt text + attachment bytes > 10 MiB surfaces payloadError.
    state.clear()
    const big = new File([
      new Uint8Array(10),
    ], 'big.png', { type: 'image/png' })
    Object.defineProperty(big, 'size', { value: MAX_TOTAL_ATTACHMENT_SIZE - 50 })
    expect(await state.addFiles([big])).toBe(1)
    expect(state.payloadError()).toBeUndefined()
    setPrompt('x'.repeat(100))
    expect(state.payloadError()).toContain('10.0 MiB')
  })

  // Every other writer of the cache changes the list of the launcher too, such as the restore
  // of a closed draft. A file must not disappear because the hook kept a copy of its own.
  it('shows a file that another writer put into the cache, and keeps it when a file is added', async () => {
    const { state } = setupDraftAttachments()
    const direct = testAttachment({ filename: 'direct.txt' })
    setAttachments(draftAttachmentKey('draft-1'), [direct])
    expect(state.attachments()).toEqual([direct])

    await state.addFiles([new File(['own'], 'own.txt', { type: 'text/plain' })])
    expect(getAttachments(draftAttachmentKey('draft-1')).map(file => file.filename)).toEqual(['direct.txt', 'own.txt'])
    clearAttachments(draftAttachmentKey('draft-1'))
    expect(state.attachments()).toEqual([])
  })

  describe('while the launcher is off the screen', () => {
    afterEach(() => {
      vi.restoreAllMocks()
    })

    /** Mounts the launcher of one stored draft. Another tab unmounts it. */
    function mountLauncher(drafts: ReturnType<typeof createDraftTabStore>, id: string) {
      return createRoot((dispose) => {
        disposals.push(dispose)
        const state = useDraftAttachments({
          draftId: () => id,
          provider: () => AgentProvider.CLAUDE_CODE,
          prompt: () => '',
          onMetadataChange: (attachments, user) => drafts.edit(id, { attachments }, user),
        })
        return { state, dispose }
      })
    }

    it('keeps a file whose read ends after the user left', async () => {
      const drafts = createDraftTabStore()
      const { id } = drafts.openDraft({ mode: 'agent', workspaceId: 'ws-1', tileId: 'tile-1' })
      const first = mountLauncher(drafts, id)
      const reads = holdFileReads()
      const pending = first.state.addFiles([new File(['late'], 'late.txt', { type: 'text/plain' })])
      first.dispose()
      const second = mountLauncher(drafts, id)
      reads.finish(0)

      expect(await pending).toBe(1)
      expect(second.state.attachments().map(file => file.filename)).toEqual(['late.txt'])
      expect(second.state.payloadError()).toBeUndefined()
    })

    it('drops a file whose draft was removed during the read', async () => {
      const drafts = createDraftTabStore()
      const { id } = drafts.openDraft({ mode: 'agent', workspaceId: 'ws-1', tileId: 'tile-1' })
      const { state, dispose } = mountLauncher(drafts, id)
      const reads = holdFileReads()
      const pending = state.addFiles([new File(['late'], 'late.txt', { type: 'text/plain' })])
      dispose()
      drafts.deleteWorkspace('ws-1')
      reads.finish(0)

      expect(await pending).toBe(0)
      expect(getAttachments(draftAttachmentKey(id))).toEqual([])
    })
  })

  it('flags incompatible attachments after provider switch and removes only unsupported files', async () => {
    const { state, setProvider } = setupDraftAttachments(AgentProvider.CLAUDE_CODE)
    const pdf = new File([
      new Uint8Array([0x25, 0x50, 0x44, 0x46]),
    ], 'spec.pdf', { type: 'application/pdf' })
    const img = new File([
      new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
    ], 'shot.png', { type: 'image/png' })
    expect(await state.addFiles([pdf, img])).toBe(2)
    expect(state.incompatibleAttachments()).toHaveLength(0)

    // Command Code does not support PDF attachments.
    setProvider(AgentProvider.COMMAND_CODE)
    expect(state.incompatibleAttachments().map(a => a.filename)).toEqual(['spec.pdf'])

    state.removeUnsupported()
    expect(state.incompatibleAttachments()).toHaveLength(0)
    expect(state.attachments().map(a => a.filename)).toEqual(['shot.png'])
  })

  it('evicts cached attachment bytes on draft removal, deleteWorkspace, and clearAccount', async () => {
    const drafts = createDraftTabStore()
    const d1 = drafts.openDraft({ mode: 'agent', workspaceId: 'ws-1', tileId: 'tile-1' })
    const d2 = drafts.openDraft({ mode: 'agent', workspaceId: 'ws-2', tileId: 'tile-2' })

    const h1 = createRoot((dispose) => {
      disposals.push(dispose)
      return useDraftAttachments({
        draftId: () => d1.id,
        provider: () => AgentProvider.CLAUDE_CODE,
        prompt: () => '',
        onMetadataChange: (attachments, user) => drafts.edit(d1.id, { attachments }, user),
      })
    })
    const h2 = createRoot((dispose) => {
      disposals.push(dispose)
      return useDraftAttachments({
        draftId: () => d2.id,
        provider: () => AgentProvider.CLAUDE_CODE,
        prompt: () => '',
        onMetadataChange: (attachments, user) => drafts.edit(d2.id, { attachments }, user),
      })
    })

    await h1.addFiles([
      new File(['a'], 'a.txt', { type: 'text/plain' }),
    ])
    await h2.addFiles([
      new File(['b'], 'b.txt', { type: 'text/plain' }),
    ])
    expect(getAttachments(draftAttachmentKey(d1.id))).toHaveLength(1)
    expect(getAttachments(draftAttachmentKey(d2.id))).toHaveLength(1)
    expect(drafts.hasUnsavedAttachments()).toBe(true)

    drafts.deleteWorkspace('ws-1')
    expect(getAttachments(draftAttachmentKey(d1.id))).toHaveLength(0)
    expect(getAttachments(draftAttachmentKey(d2.id))).toHaveLength(1)

    drafts.clearAccount()
    expect(getAttachments(draftAttachmentKey(d2.id))).toHaveLength(0)
  })

  it('names pasted images sequentially and handles dropped DataTransfer payloads against the combined budget', async () => {
    const [prompt, setPrompt] = createSignal('')
    const state = createRoot((dispose) => {
      disposals.push(dispose)
      return useDraftAttachments({
        draftId: () => 'draft-paste-drop',
        provider: () => AgentProvider.CLAUDE_CODE,
        prompt,
        onMetadataChange: () => {},
      })
    })

    const pastedPng = new File([
      new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
    ], 'image.png', { type: 'image/png' })
    await state.addFiles([pastedPng], true)
    expect(state.attachments()).toHaveLength(1)
    expect(state.attachments()[0]?.filename).toBe('Pasted Image 1.png')
    expect(getAttachments(draftAttachmentKey('draft-paste-drop'))[0]?.filename).toBe('Pasted Image 1.png')

    const droppedFile = new File(['hello dropped'], 'notes.txt', { type: 'text/plain' })
    const dt = {
      files: [droppedFile] as unknown as FileList,
      items: [],
    } as unknown as DataTransfer
    await state.addDroppedDataTransfer(dt)
    expect(state.attachments()).toHaveLength(2)
    expect(state.attachments()[1]?.filename).toBe('notes.txt')

    // Combined prompt + dropped file size > 10 MiB must be rejected with a warning toast.
    vi.mocked(showWarnToast).mockClear()
    setPrompt('x'.repeat(200 * 1024))
    const hugeDropped = new File([
      new Uint8Array(10 * 1024 * 1024 - 100 * 1024),
    ], 'huge.png', { type: 'image/png' })
    await state.addDroppedDataTransfer({
      files: [hugeDropped] as unknown as FileList,
      items: [],
    } as unknown as DataTransfer)
    expect(state.attachments()).toHaveLength(2)
    expect(showWarnToast).toHaveBeenCalled()
  })
})
