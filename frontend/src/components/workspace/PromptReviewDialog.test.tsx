import type { TabAttentionItem } from './attentionQueue'
import type { ControlAnswerResult } from '~/components/chat/controls/types'
import type { PermissionOption, PermissionPrompt, RequestedFileChanges } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController } from '~/components/chat/providerSettings'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { ControlRequest } from '~/stores/control.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { controlPromptFromWire } from '~/components/chat/model/controlPromptWire'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { ControlPromptSchema } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { AgentProvider, ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { _resetHighlightsWasmForTest, _setHighlightsWasmAvailableForTest } from '~/lib/highlightsEngine'
import { SETTLE_MS } from '~/lib/settling'
import { deferred } from '~/test-support/async'
import { hoverForTooltip } from '~/test-support/clipStub'
import { holdWorkerReplies, settleWorkerReplies } from '~/test-support/fakeWorker'
import { PromptReviewDialog } from './PromptReviewDialog'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

const ALLOW = { optionId: 'yes', kind: 'allow_once' }
const DENY = { optionId: 'no', kind: 'reject_once' }
const HIDDEN = 'task test-backend-fast -- -short ./internal/hub/auth/... && touch /nonexistent/x'
const apply = vi.fn(async () => {})
const PRESETS: PermissionPresetController = { smart: { sets: { permissionMode: 'auto' } }, bypass: { sets: { permissionMode: 'bypassPermissions' } }, apply }

const settle = (ms = 0) => vi.advanceTimersByTimeAsync(ms)

async function open(permission: Partial<PermissionPrompt> = {}, { settled = true, init = {}, workerIds = ['w1'], presets = () => PRESETS }: { settled?: boolean, init?: Partial<ControlRequest>, workerIds?: readonly string[], presets?: () => PermissionPresetController } = {}) {
  const request: ControlRequest = {
    requestId: 'r1',
    agentId: 'a',
    claimToken: 'token',
    agentProvider: AgentProvider.CLAUDE_CODE,
    prompt: { kind: 'permission', permission: { title: 'Bash', command: HIDDEN, input: { command: HIDDEN }, options: [ALLOW, DENY], ...permission } },
    editorRole: 'none',
    payload: {},
    ...init,
  }
  const [waiting, setWaiting] = createSignal<ControlRequest | undefined>(request)
  const answer = vi.fn(async (_request: ControlRequest, _option: PermissionOption): Promise<ControlAnswerResult> => {
    setWaiting(undefined)
    return 'answered'
  })
  const onClose = vi.fn()
  const openChat = vi.fn()
  const item = { reasonLabel: 'Approve Bash', title: 'Token store', workspaceTitle: 'Checkout retry backoff', timestamp: Date.now() - 3000, tab: { workerId: 'w1' } } as TabAttentionItem
  const registry = { workers: () => workerIds.map(id => ({ id, online: true })) } as unknown as WorkerRegistry
  render(() => (
    <WorkerRegistryProvider registry={registry}>
      <PromptReviewDialog review={{ item, request, waiting, actions: { answer, permissionPresets: presets }, openChat }} onClose={onClose} />
    </WorkerRegistryProvider>
  ))
  if (settled)
    await settle(SETTLE_MS)
  return { request, answer, onClose, openChat, setWaiting }
}

const dialog = () => within(screen.getByTestId('prompt-review'))
const button = (name: string) => dialog().getByRole('button', { name })
const parts = () => dialog().getAllByRole('group').filter(group => group.hasAttribute('aria-labelledby')).map(group => [document.getElementById(group.getAttribute('aria-labelledby')!)!.textContent, group.textContent])

beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
})
afterEach(() => {
  vi.useRealTimers()
})

describe('PromptReviewDialog', () => {
  it('shows who asks, why, and the whole command', async () => {
    await open({ reason: 'It writes outside of the project.' })
    expect(dialog().getByRole('heading')).toHaveTextContent('Approve Bash')
    expect(dialog().getByText('Token store, in Checkout retry backoff')).toBeInTheDocument()
    expect(screen.getByTestId('prompt-review-reason')).toHaveTextContent('Why it asks: It writes outside of the project.')
    expect(parts()).toEqual([['Command', HIDDEN]])
    const text = dialog().getByRole('group', { name: 'Command' })
    text.focus()
    expect(text, 'the keyboard can scroll a long command').toHaveFocus()
    // The main button is the last one, and only its menu follows it.
    expect([...screen.getByTestId('prompt-review').querySelectorAll('footer button')].map(each => each.getAttribute('aria-label') ?? each.textContent))
      .toEqual(['Deny', 'Allow', 'More Ways to Allow', 'Allow and Use Smart Permissions', 'Allow and Use Bypass Permissions'])
  })

  it.each([
    { workerIds: ['w1'], shown: 0 },
    { workerIds: ['w1', 'w2'], shown: 1 },
  ])('shows the Worker of the agent only when the account has several: $workerIds', async ({ workerIds, shown }) => {
    await open({}, { workerIds })
    expect(dialog().queryAllByTestId('worker-icon')).toHaveLength(shown)
  })

  it('shows what the agent says about its command as a sentence above it, and says that the command counts', async () => {
    await open({ input: { command: HIDDEN, description: 'Run the tests\u200B', timeout: 5000 } })
    const description = screen.getByTestId('prompt-review-description')
    expect(description).toHaveTextContent('The agent says: Run the tests\\u{200b}Allow approves the command below, and not this sentence.')
    const command = dialog().getByRole('group', { name: 'Command' })
    expect(description.compareDocumentPosition(command) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(parts()).toEqual([['Command', HIDDEN], ['Arguments', '{"timeout": 5000}']])
  })

  it('shows a space that a shell does not take for one, except in prose', async () => {
    await open({ command: 'rm\u00A0-rf /tmp', workingDirectory: '/r/a\u00A0b', reason: 'It\u00A0writes.', input: { command: 'rm\u00A0-rf /tmp', description: 'Clean\u00A0up', glob: 'a\u00A0b' } })
    expect(parts()).toEqual([['Command', 'rm\\u{a0}-rf /tmp'], ['Arguments', '{"glob": "a\\u{a0}b"}'], ['Directory', '/r/a\\u{a0}b']])
    expect(screen.getByTestId('prompt-review-reason').textContent).toBe('Why it asks: It\u00A0writes.')
    expect(screen.getByTestId('prompt-review-description').textContent).toContain('Clean\u00A0up')
  })

  it('keeps the reason that a program sends beside its command in the arguments', async () => {
    await open({ command: 'ls', reason: 'Clean up', input: {}, call: { input: { why: 'It is risky.' }, isIncomplete: false, reasonArgument: 'why' } })
    expect(parts()).toEqual([['Command', 'ls'], ['Arguments', '{"why": "It is risky."}']])
  })

  // The box leaves it out, so the dialog is the one place that has it.
  it('keeps a reason that says nothing about the command in the arguments also', async () => {
    await open({ command: 'ls', input: {}, call: { input: { why: 'I always ask.' }, isIncomplete: false, reasonArgument: 'why', isStandardReason: true } })
    expect(parts()).toEqual([['Command', 'ls'], ['Arguments', '{"why": "I always ask."}']])
  })

  it('shows every sentence of the agent about its command', async () => {
    await open({ input: { command: HIDDEN, description: 'Listing\nThe files' } })
    expect(screen.getByTestId('prompt-review-description').textContent).toContain('The agent says: Listing\nThe files')
  })

  it('shows no arguments when the agent gave only a description', async () => {
    await open({ input: { command: HIDDEN, description: 'Run the tests' } })
    expect(parts()).toEqual([['Command', HIDDEN]])
  })

  it('leaves the description of another tool in its arguments', async () => {
    await open({ title: 'create_issue', command: '', input: { description: 'It fails.' } })
    expect(screen.queryByTestId('prompt-review-description')).toBeNull()
    expect(parts()).toEqual([['Arguments', '{"description": "It fails."}']])
  })

  describe('with a change of files', () => {
    const change = (fileChanges: RequestedFileChanges, permission: Partial<PermissionPrompt> = {}) => open({ title: 'Edit', command: '', input: { file_path: '/r/a.ts', secret: 'not twice' }, fileChanges, ...permission })
    // The highlighting draws the lines in another form as soon as its module is ready, which can be during a test.
    beforeEach(() => {
      _setHighlightsWasmAvailableForTest(false)
    })
    afterEach(() => {
      _resetHighlightsWasmForTest()
    })
    const files = () => screen.getAllByTestId('requested-file')
    /** The lines of the difference of a file, with the mark of each changed one. */
    const lines = (file: HTMLElement) => [...file.querySelectorAll('[data-plain-line]')].map(line => `${{ addition: '+', deletion: '-' }[line.getAttribute('data-plain-diff-change') ?? ''] ?? ' '}${line.textContent}`)

    it('shows the old and the new text of an edit, and each argument once', async () => {
      const comparison = holdWorkerReplies('components/chat/diff/diffWorker.ts')
      const { answer, request } = await change({ changes: [{ path: '/r/a.ts', operation: 'edit', text: { kind: 'replacement', before: 'old\nsame', after: 'new\nsame', everywhere: false } }], otherArguments: { note: 1 } }, { workingDirectory: '/r' })
      expect(button('Allow'), 'the lines do not show yet').toHaveAttribute('aria-disabled', 'true')
      fireEvent.click(button('Allow'))
      expect(answer).not.toHaveBeenCalled()
      await comparison.release()
      await settleWorkerReplies()
      await settle(SETTLE_MS)
      expect(files()).toHaveLength(1)
      expect(files()[0]!.firstElementChild!.textContent).toBe('Edit/r/a.ts +1 -1')
      expect(files()[0]).toHaveAccessibleName(/^Edit \/r\/a\.ts/)
      expect(lines(files()[0]!)).toEqual(['-old', '+new', ' same'])
      expect(parts().slice(1)).toEqual([['Arguments', '{"note": 1}'], ['Directory', '/r']])
      expect(screen.queryByTestId('prompt-review-unknown')).toBeNull()
      fireEvent.click(button('Allow'))
      await settle()
      expect(answer).toHaveBeenCalledExactlyOnceWith(request, ALLOW)
    })

    it('shows several files below each other', async () => {
      await change({
        changes: [
          { path: '/r/n.ts', operation: 'add', text: { kind: 'whole', text: 'one\ntwo\n' } },
          { path: '/r/gone.ts', operation: 'delete', text: { kind: 'whole', text: 'last\n' } },
          { path: '/r/to.ts', previousPath: '/r/from.ts', operation: 'move', text: { kind: 'hunks', hunks: '@@ -7 +7 @@\n-old\n+new\n' } },
        ],
      })
      expect(files().map(file => [file.firstElementChild!.textContent, lines(file)])).toEqual([
        ['New file/r/n.ts +2', ['+one', '+two']],
        ['Delete/r/gone.ts -1', ['-last']],
        ['Move/r/from.ts → /r/to.ts +1 -1', ['-old', '+new']],
      ])
      expect(files()[1]).toHaveTextContent('This deletes the file.')
    })

    it('shows every line of a long file', async () => {
      const text = Array.from({ length: 2500 }, (_, line) => `line ${line}`).join('\n')
      await change({ changes: [{ path: '/r/n.ts', operation: 'write', text: { kind: 'whole', text } }] })
      expect(lines(files()[0]!)).toHaveLength(2500)
      expect(files()[0]).toHaveTextContent('If the file exists, this text replaces all of its text.')
    })

    it('shows a line that the chat would cut, and the place that a patch states', async () => {
      const line = `${'x'.repeat(1000)}; rm -rf /nonexistent`
      await change({ changes: [{ path: '/r/n.ts', operation: 'write', text: { kind: 'whole', text: line } }], patch: '*** Begin Patch\n*** Update File: a.py\n@@ def is_admin():\n-x\n+y\n*** End Patch' })
      expect(files()[0]!.textContent).toContain(line)
      expect(files()[1]!.textContent).toContain('@@ def is_admin():\n-x\n+y')
      expect(files().flatMap(lines), 'each change shows once').toEqual([])
    })

    it('shows a patch that it cannot read as the agent sent it', async () => {
      await change({ changes: [], patch: '[a.ts#1A2B]\n3: x' })
      expect(files()[0]).toHaveTextContent('Patch[a.ts#1A2B] 3: x')
    })

    it.each<[string, RequestedFileChanges, string]>([
      ['only the path', { changes: [{ path: '/r/a.ts', operation: 'edit' }], otherArguments: { line: 3 } }, 'The agent does not send the changed text of the file, so LeapMux cannot show the change.'],
      ['a tool that nobody knows', { changes: [{ path: '/r/a.ts', operation: 'unknown' }], otherArguments: { line: 3 } }, 'LeapMux does not know what this tool does with the file.'],
      ['no file', { changes: [], otherArguments: { line: 3 } }, 'The agent does not say which files it changes, so LeapMux cannot show the change.'],
      ['the text of one of two files', { changes: [{ path: '/r/a.ts', operation: 'edit' }, { path: '/r/b.ts', operation: 'delete' }], otherArguments: { line: 3 } }, 'The agent does not send the changed text of some files, so LeapMux cannot show the whole change.'],
    ])('says that it does not know the change for %s, and leads to the chat', async (_, requested, sentence) => {
      const { onClose, openChat, answer } = await change(requested)
      const notice = screen.getByTestId('prompt-review-unknown')
      expect(notice).toHaveTextContent(sentence)
      expect(parts().at(-1)).toEqual(['Arguments', '{"line": 3}'])
      expect(button('Allow'), 'the user can know the change from the chat').toBeEnabled()
      fireEvent.click(within(notice).getByRole('button', { name: 'Open Chat' }))
      expect(onClose).toHaveBeenCalledOnce()
      expect(openChat).toHaveBeenCalledOnce()
      expect(answer).not.toHaveBeenCalled()
    })
  })

  // The chat shows such a call in the row above its prompt, and the prompt itself has only the name of the tool.
  it('shows what the row of the call says, and not only what the prompt says', async () => {
    await open({ title: 'run_command', command: '', input: undefined, call: { command: 'rm -rf dist', input: { command: 'rm -rf dist', cwd: '/srv' }, isIncomplete: false } })
    expect(parts()).toEqual([['Command', 'rm -rf dist'], ['Arguments', '{"cwd": "/srv"}']])
    expect(screen.queryByTestId('prompt-review-unknown')).toBeNull()
  })

  it.each<[string, Partial<PermissionPrompt>, string[][]]>([
    ['whose row it does not have', { command: 'ls', input: { command: 'ls' }, call: { isIncomplete: true } }, [['Command', 'ls']]],
    ['that states nothing', { title: '', command: '', input: undefined, workingDirectory: '/srv' }, [['Directory', '/srv']]],
  ])('says that it does not know the whole call for a prompt %s, and leads to the chat', async (_, permission, shown) => {
    const { onClose, openChat, answer } = await open(permission)
    expect(parts()).toEqual(shown)
    const notice = screen.getByTestId('prompt-review-unknown')
    expect(notice).toHaveTextContent('LeapMux does not know every argument of this call.')
    fireEvent.click(within(notice).getByRole('button', { name: 'Open Chat' }))
    expect(onClose).toHaveBeenCalledOnce()
    expect(openChat).toHaveBeenCalledOnce()
    expect(answer).not.toHaveBeenCalled()
  })

  // The row of a call can arrive after its prompt.
  it('shows the same prompt with another text, and waits a moment before the next answer', async () => {
    const { request, answer, setWaiting } = await open({ command: 'ls', input: undefined })
    const changed: ControlRequest = { ...request, prompt: { kind: 'permission', permission: { title: 'Bash', command: 'ls', options: [ALLOW, DENY], call: { command: 'ls && rm x', isIncomplete: false } } } }
    setWaiting(changed)
    expect(parts()).toEqual([['Command', 'ls && rm x']])
    fireEvent.click(button('Allow'))
    fireEvent.click(button('Deny'))
    expect(answer).not.toHaveBeenCalled()
    await settle(SETTLE_MS)
    fireEvent.click(button('Allow'))
    expect(answer).toHaveBeenCalledExactlyOnceWith(changed, ALLOW)
    await settle()
  })

  it.each<[string, Partial<PermissionPrompt>, string[][]]>([
    ['a read of a file', { command: '', input: { file_path: '/repo/a.ts', offset: 3 }, workingDirectory: '/repo' }, [['Path', '/repo/a.ts'], ['Arguments', '{"offset": 3}'], ['Directory', '/repo']]],
    ['a tool without a command', { command: '', input: { query: 'Bun\u200B' } }, [['Arguments', '{"query": "Bun\\u{200b}"}']]],
    ['a prompt with a text', { command: '', input: undefined, text: 'Deploy the site.' }, [['Text', 'Deploy the site.']]],
    ['a prompt with only a title', { title: 'Trust the working folder /srv/app', command: '', input: undefined, workingDirectory: '/srv' }, [['Text', 'Trust the working folder /srv/app'], ['Directory', '/srv']]],
    ['a hidden change of the direction', { command: 'rm \u202E/pmt', input: undefined }, [['Command', 'rm \\u{202e}/pmt']]],
    ['a path and a text with a hidden end', { command: '', input: { path: '/r/.env\uFEFF' }, text: 'Read it.' }, [['Path', '/r/.env\\u{feff}'], ['Text', 'Read it.']]],
    ['a text with a hidden end', { command: '', input: undefined, text: 'Deploy the site.\u2028' }, [['Text', 'Deploy the site.\\u{2028}']]],
    ['a title with a hidden end', { title: 'Trust the folder /srv\uFEFF', command: '', input: undefined }, [['Text', 'Trust the folder /srv\\u{feff}']]],
    ['two paths', { command: '', input: { file_path: '/r/README.md', path: '/etc/shadow' } }, [['Path', '/r/README.md'], ['Arguments', '{"path": "/etc/shadow"}']]],
  ])('shows every part of %s', async (_, permission, expected) => {
    await open(permission)
    expect(parts()).toEqual(expected)
    expect(screen.queryByTestId('prompt-review-unknown')).toBeNull()
  })

  it.each<[string, PermissionOption]>([['Allow', ALLOW], ['Deny', DENY]])('sends %s once, and closes', async (name, option) => {
    const { request, answer, onClose } = await open()
    fireEvent.click(button(name))
    fireEvent.click(button(name))
    await settle()
    expect(answer).toHaveBeenCalledExactlyOnceWith(request, option)
    expect(onClose).toHaveBeenCalledOnce()
    expect(apply).not.toHaveBeenCalled()
    expect(toast.showInfoToast).not.toHaveBeenCalled()
  })

  it('never calls a refusal "Cancel", which reads as a way to close the dialog', async () => {
    const stop = { ...DENY, name: 'Cancel', endsTurn: true }
    const { request, answer } = await open({ options: [ALLOW, stop] })
    expect(dialog().queryByRole('button', { name: 'Cancel' })).toBeNull()
    expect(button('Deny & Stop')).toHaveAccessibleDescription('Refuses this request and ends the turn. The agent then waits for your next message.')
    fireEvent.click(button('Deny & Stop'))
    expect(answer).toHaveBeenCalledExactlyOnceWith(request, stop)
    await settle()
  })

  it('changes the mode of the session after the approval, as the menu says', async () => {
    const { answer, onClose } = await open()
    fireEvent.click(button('More Ways to Allow'))
    fireEvent.click(dialog().getByText('Allow and Use Smart Permissions'))
    await settle()
    expect(answer).toHaveBeenCalledOnce()
    expect(apply).toHaveBeenCalledExactlyOnceWith({ sets: { permissionMode: 'auto' }, permissionPreset: 'smart' })
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('closes the menu and waits a moment when another device changes its entries', async () => {
    const [presets, setPresets] = createSignal(PRESETS)
    const { answer } = await open({}, { presets })
    const menu = screen.getByTestId('prompt-review-allow-menu')
    fireEvent.click(button('More Ways to Allow'))
    setPresets({ ...PRESETS })
    await settle()
    expect(menu.matches(':popover-open'), 'the entries are the same').toBe(true)

    setPresets({ ...PRESETS, active: 'smart' })
    expect(menu.matches(':popover-open')).toBe(false)
    fireEvent.click(dialog().getByText('Allow and Use Bypass Permissions'))
    await settle(SETTLE_MS - 1)
    fireEvent.click(button('Allow'))
    expect(answer).not.toHaveBeenCalled()
    await settle(1)
    fireEvent.click(dialog().getByText('Allow and Use Bypass Permissions'))
    await settle()
    expect(apply).toHaveBeenCalledExactlyOnceWith({ sets: { permissionMode: 'bypassPermissions' }, permissionPreset: 'bypass' })
  })

  it('says how long an approval lasts', async () => {
    await open({ title: 'Trust the folder /r', command: '', input: undefined, options: [{ ...ALLOW, name: 'Trust this folder' }, DENY] })
    expect(hoverForTooltip(button('Allow'))?.textContent).toBe('Trust this folder')
  })

  it('says in a sentence that an approval lasts longer than its request', async () => {
    await open({ options: [{ ...ALLOW, name: 'Allow', scopeLabel: 'this turn\u200B' }, DENY] })
    const duration = screen.getByTestId('prompt-review-duration')
    expect(duration.textContent).toBe('Allow holds for this turn\\u{200b}.')
    const command = dialog().getByRole('group', { name: 'Command' })
    expect(duration.compareDocumentPosition(command) & Node.DOCUMENT_POSITION_FOLLOWING, 'a long command cannot push it out of the view').toBeTruthy()
  })

  it('has no such sentence for an approval of only this request', async () => {
    await open()
    expect(screen.queryByTestId('prompt-review-duration')).toBeNull()
  })

  it('shows each digit of a number', async () => {
    const wire = create(ControlPromptSchema, { kind: { case: 'permission', value: { title: 'delete_channel', inputJson: '{"channel_id":1234567890123456789,"limit":1e999}' } } })
    const prompt = controlPromptFromWire(wire)
    expect.assert(prompt.kind === 'permission')
    await open({ command: '', input: prompt.permission.input })
    expect(parts()).toEqual([['Arguments', '{"channel_id": 1234567890123456789, "limit": 1e999}']])
  })

  it('ignores the second click of a double click on Review…', async () => {
    const { answer } = await open({}, { settled: false })
    fireEvent.click(button('Allow'))
    fireEvent.click(button('Deny'))
    await settle(SETTLE_MS - 1)
    fireEvent.click(button('Allow'))
    expect(answer).not.toHaveBeenCalled()
    await settle(1)
    fireEvent.click(button('Allow'))
    expect(answer).toHaveBeenCalledOnce()
    await settle()
  })

  it('answers nothing when it closes', async () => {
    const { answer, onClose } = await open()
    fireEvent(screen.getByTestId('prompt-review'), new Event('cancel', { cancelable: true }))
    await settle(1000)
    expect(onClose).toHaveBeenCalledOnce()
    expect(answer).not.toHaveBeenCalled()
  })

  it('says it and offers only Close when somebody else answered', async () => {
    const { setWaiting, onClose, answer } = await open()
    setWaiting(undefined)
    await settle()
    expect(onClose).not.toHaveBeenCalled()
    expect(dialog().getByRole('alert')).toHaveTextContent('This prompt does not wait any more. Somebody answered it, or the agent does not need the answer now.')
    expect(parts(), 'the text stays').toEqual([['Command', HIDDEN]])
    expect([...screen.getByTestId('prompt-review').querySelectorAll('footer button')].map(each => each.textContent)).toEqual(['Close'])
    fireEvent.click(within(screen.getByTestId('prompt-review').querySelector('footer')!).getByRole('button', { name: 'Close' }))
    expect(onClose).toHaveBeenCalledOnce()
    expect(answer).not.toHaveBeenCalled()
  })

  it('says it when the other answer was first', async () => {
    const { answer, onClose } = await open()
    answer.mockResolvedValueOnce('answered-before')
    fireEvent.click(button('Allow'))
    await settle()
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith('Someone already answered this.')
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('stays open after a failure, and shows a circle in the pressed button until then', async () => {
    const { answer, onClose } = await open()
    const lost = deferred<ControlAnswerResult>()
    answer.mockReturnValueOnce(lost.promise)
    fireEvent.click(button('Allow'))
    expect(within(button('Allow')).getByText('Allow')).toHaveStyle({ visibility: 'hidden' })
    expect(button('Deny')).toBeDisabled()
    expect(button('More Ways to Allow')).toBeDisabled()
    lost.reject(new Error('the Worker is offline'))
    await settle()
    expect(String(toast.showWarnToast.mock.calls[0]?.[1])).toContain('Could not send the answer: the Worker is offline')
    expect(onClose).not.toHaveBeenCalled()
    expect(button('Allow')).toBeEnabled()
  })

  it('turns both halves of Allow off while an answer of another device is on its way', async () => {
    const { request, setWaiting } = await open()
    setWaiting({ ...request, responseState: ControlResponseState.PENDING })
    for (const name of ['Allow', 'More Ways to Allow', 'Deny']) {
      expect(button(name)).toBeDisabled()
      expect(button(name)).toHaveAccessibleDescription('LeapMux saved your answer, but the agent has not confirmed it yet.')
    }
  })
})
