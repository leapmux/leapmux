import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserActivityPanelProps } from './BrowserActivityPanel'
import type { BrowserActivityEntrySchema, BrowserRecordingSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flush } from '~/test-support/async'

type EntryInit = MessageInitShape<typeof BrowserActivityEntrySchema>
type RecordingInit = MessageInitShape<typeof BrowserRecordingSchema>

const rpc = vi.hoisted(() => ({
  inspectBrowser: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerBrowser: {
    inspectBrowser: rpc.inspectBrowser,
  },
}))

const { BrowserActivityPanel, formatClockTime } = await import('./BrowserActivityPanel')
const styles = await import('./BrowserPane.css')

/** A local time on a fixed day, in unix ms, so a test reads the clock it states. */
function at(hours: number, minutes: number, seconds: number): bigint {
  return BigInt(new Date(2026, 11, 3, hours, minutes, seconds).getTime())
}

let entries: EntryInit[]
let recordings: RecordingInit[]

beforeEach(() => {
  entries = []
  recordings = []
  rpc.inspectBrowser.mockImplementation(async (_workerId: string, request: { query: { case: string } }) => {
    switch (request.query.case) {
      case 'activity':
        return {
          result: {
            case: 'activity',
            value: {
              entries: [...entries],
            },
          },
        }
      case 'recordings':
        return {
          result: {
            case: 'recordings',
            value: {
              recordings: [...recordings],
            },
          },
        }
      default:
        throw new Error(`unexpected query ${request.query.case}`)
    }
  })
})

afterEach(() => {
  vi.clearAllMocks()
})

/** The calls that read one kind of the tab's evidence. */
function readsOf(kind: 'activity' | 'recordings') {
  return rpc.inspectBrowser.mock.calls.filter(call => (call[1] as { query: { case: string } }).query.case === kind)
}

function renderPanel(overrides: Partial<BrowserActivityPanelProps> = {}) {
  const [activitySeq, setActivitySeq] = createSignal(overrides.activitySeq ?? 0n)
  const [recordingId, setRecordingId] = createSignal(overrides.recordingId ?? '')
  const props: BrowserActivityPanelProps = {
    workerId: 'w-1',
    tabId: 'b1',
    activitySeq: 0n,
    recordingId: '',
    agentName: id => id === 'agent-1'
      ? 'Claude Code · fix-auth'
      : undefined,
    onPlay: vi.fn(),
    onClose: vi.fn(),
    ...overrides,
  }
  render(() => <BrowserActivityPanel {...props} activitySeq={activitySeq()} recordingId={recordingId()} />)
  return { props, setActivitySeq, setRecordingId }
}

describe('formatClockTime', () => {
  it('states a time of day on a 24-hour clock, with two digits each', () => {
    expect(formatClockTime(at(10, 42, 3))).toBe('10:42:03')
    expect(formatClockTime(at(0, 5, 9))).toBe('00:05:09')
    expect(formatClockTime(at(23, 59, 59))).toBe('23:59:59')
  })
})

describe('BrowserActivityPanel', () => {
  it('reads the newest entries of the log when it opens, and lists them newest last', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(10, 42, 3),
        agentId: 'agent-1',
        verb: 'goto',
        origin: 'http://localhost:5173',
        result: 'ok',
      },
      {
        seq: 2n,
        timeUnixMs: at(10, 42, 5),
        agentId: 'agent-1',
        verb: 'fill',
        origin: 'http://localhost:5173',
        ref: 'e3',
        element: 'textbox "Email"',
        result: 'ok',
      },
    ]
    renderPanel()
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(2))
    expect(rpc.inspectBrowser).toHaveBeenCalledWith('w-1', {
      target: { tabId: 'b1' },
      query: {
        case: 'activity',
        value: { limit: 1000 },
      },
    })

    const [first, second] = screen.getAllByTestId('browser-activity-entry')
    expect(first).toHaveAttribute('data-seq', '1')
    expect(first).toHaveTextContent('10:42:03')
    expect(first).toHaveTextContent('Claude Code · fix-auth')
    expect(first).toHaveTextContent('goto')
    // An action with no element states its site.
    expect(first).toHaveTextContent('localhost:5173')
    expect(second).toHaveAttribute('data-seq', '2')
    expect(second).toHaveTextContent('fill e3')
    expect(second).toHaveTextContent('textbox "Email"')
    expect(within(second!).getByTestId('browser-activity-result')).toHaveTextContent('ok')
  })

  it('reads the log again each time the activity seq changes', async () => {
    const { setActivitySeq } = renderPanel({ activitySeq: 1n })
    await waitFor(() => expect(readsOf('activity')).toHaveLength(1))

    entries = [
      {
        seq: 2n,
        timeUnixMs: at(10, 42, 6),
        agentId: 'agent-1',
        verb: 'click',
        ref: 'e5',
        element: 'button "Save"',
        result: 'ok',
      },
    ]
    setActivitySeq(2n)
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(1))
    expect(readsOf('activity')).toHaveLength(2)
    // An agent action changes the log, not the recordings.
    expect(readsOf('recordings')).toHaveLength(1)
  })

  // The pane passes fields of a state that it replaces on every event; an
  // event that leaves the seq and the recording equal reads nothing.
  it('reads nothing again for a new state whose seq and recording stay equal', async () => {
    const [tabState, setTabState] = createSignal({ activitySeq: 1n, recordingId: 'rec1' })
    render(() => (
      <BrowserActivityPanel
        workerId="w-1"
        tabId="b1"
        activitySeq={tabState().activitySeq}
        recordingId={tabState().recordingId}
        agentName={() => undefined}
        onPlay={vi.fn()}
        onClose={vi.fn()}
      />
    ))
    await waitFor(() => expect(readsOf('activity')).toHaveLength(1))
    await waitFor(() => expect(readsOf('recordings')).toHaveLength(1))

    setTabState({ activitySeq: 1n, recordingId: 'rec1' })
    await flush()
    await flush()
    expect(readsOf('activity')).toHaveLength(1)
    expect(readsOf('recordings')).toHaveLength(1)
  })

  it('reads the log and the recordings of another tab when the tab changes', async () => {
    const [tabId, setTabId] = createSignal('b1')
    render(() => (
      <BrowserActivityPanel
        workerId="w-1"
        tabId={tabId()}
        activitySeq={0n}
        recordingId=""
        agentName={() => undefined}
        onPlay={vi.fn()}
        onClose={vi.fn()}
      />
    ))
    await waitFor(() => expect(readsOf('activity')).toHaveLength(1))
    await waitFor(() => expect(readsOf('recordings')).toHaveLength(1))

    setTabId('b2')
    await waitFor(() => expect(readsOf('activity')).toHaveLength(2))
    await waitFor(() => expect(readsOf('recordings')).toHaveLength(2))
    expect(readsOf('activity')[1]![1]).toEqual(expect.objectContaining({
      target: { tabId: 'b2' },
    }))
    expect(readsOf('recordings')[1]![1]).toEqual(expect.objectContaining({
      target: { tabId: 'b2' },
    }))
  })

  it('keeps the newest entry in view while the user reads at the end, and leaves a log scrolled up alone', async () => {
    const goto = {
      seq: 1n,
      timeUnixMs: at(10, 42, 3),
      agentId: 'agent-1',
      verb: 'goto',
      result: 'ok',
    }
    const click = {
      seq: 2n,
      timeUnixMs: at(10, 42, 5),
      agentId: 'agent-1',
      verb: 'click',
      result: 'ok',
    }
    const fill = {
      seq: 3n,
      timeUnixMs: at(10, 42, 7),
      agentId: 'agent-1',
      verb: 'fill',
      result: 'ok',
    }
    entries = [goto]
    const { setActivitySeq } = renderPanel({ activitySeq: 1n })
    await screen.findByTestId('browser-activity-entry')
    // The test environment lays nothing out, so the test states the geometry.
    const log = screen.getByTestId('browser-activity-log')
    Object.defineProperty(log, 'scrollHeight', { configurable: true, value: 500 })
    Object.defineProperty(log, 'clientHeight', { configurable: true, value: 100 })
    Object.defineProperty(log, 'scrollTop', { configurable: true, writable: true, value: 400 })

    entries = [goto, click]
    setActivitySeq(2n)
    await waitFor(() => expect(log.scrollTop).toBe(500))

    log.scrollTop = 0
    entries = [goto, click, fill]
    setActivitySeq(3n)
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(3))
    expect(log.scrollTop).toBe(0)
  })

  // An entry never changes after the Worker appends it, so a read again
  // keeps the row of each entry that the drawer shows already.
  it('keeps the row of an entry that it read before, and adds the new one last', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(10, 42, 3),
        agentId: 'agent-1',
        verb: 'goto',
        result: 'ok',
      },
    ]
    const { setActivitySeq } = renderPanel({ activitySeq: 1n })
    const first = await screen.findByTestId('browser-activity-entry')

    entries = [
      {
        seq: 1n,
        timeUnixMs: at(10, 42, 3),
        agentId: 'agent-1',
        verb: 'goto',
        result: 'ok',
      },
      {
        seq: 2n,
        timeUnixMs: at(10, 42, 5),
        agentId: 'agent-1',
        verb: 'click',
        result: 'ok',
      },
    ]
    setActivitySeq(2n)
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(2))
    const [kept, added] = screen.getAllByTestId('browser-activity-entry')
    expect(kept).toBe(first)
    expect(added).toHaveAttribute('data-seq', '2')
  })

  // A burst of actions changes the seq several times while a read runs; the
  // drawer then reads once more, not once per change.
  it('reads once more after a read that a burst of changes overlapped', async () => {
    let release!: () => void
    rpc.inspectBrowser.mockImplementationOnce(() => new Promise((resolve) => {
      release = () => resolve({
        result: {
          case: 'activity',
          value: { entries: [] },
        },
      })
    }))
    const { setActivitySeq } = renderPanel({ activitySeq: 1n })
    await flush()
    setActivitySeq(2n)
    setActivitySeq(3n)
    setActivitySeq(4n)
    expect(readsOf('activity')).toHaveLength(1)

    release()
    await waitFor(() => expect(readsOf('activity')).toHaveLength(2))
    await flush()
    await flush()
    expect(readsOf('activity')).toHaveLength(2)
  })

  it('shows a refusal or an error as the result', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(10, 42, 9),
        agentId: 'agent-1',
        verb: 'click',
        origin: 'https://github.com',
        result: 'the user denied this action',
      },
    ]
    renderPanel()
    const result = await screen.findByTestId('browser-activity-result')
    expect(result).toHaveTextContent('the user denied this action')
    expect(result).toHaveClass(styles.activityResultFailed)
    expect(screen.getByTestId('browser-activity-entry')).toHaveTextContent('github.com')
  })

  it('does not mark an action that succeeded as failed', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(10, 42, 9),
        agentId: 'agent-1',
        verb: 'click',
        result: 'ok',
      },
    ]
    renderPanel()
    const result = await screen.findByTestId('browser-activity-result')
    expect(result).toHaveClass(styles.activityResult)
    expect(result).not.toHaveClass(styles.activityResultFailed)
  })

  it('names the user for an entry that no agent took', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(9, 0, 0),
        agentId: '',
        verb: 'goto',
        result: 'ok',
      },
    ]
    renderPanel()
    const entry = await screen.findByTestId('browser-activity-entry')
    expect(entry).toHaveTextContent('You')
    expect(entry).not.toHaveTextContent('An agent')
  })

  it('names an agent that this client does not know as an agent', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(9, 0, 0),
        agentId: 'gone',
        verb: 'goto',
        result: 'ok',
      },
    ]
    renderPanel()
    expect(await screen.findByTestId('browser-activity-entry')).toHaveTextContent('An agent')
  })

  it('says so when no agent has acted yet', async () => {
    renderPanel()
    expect(await screen.findByTestId('browser-activity-empty')).toHaveTextContent('No agent has acted in this tab yet.')
  })

  it('shows the oldest and newest retained entries in order', async () => {
    entries = Array.from({ length: 1000 }, (_, i) => ({
      seq: BigInt(i + 1),
      timeUnixMs: at(9, 0, 0),
      agentId: 'agent-1',
      verb: 'scroll',
      result: 'ok',
    }))
    renderPanel()
    expect(rpc.inspectBrowser).toHaveBeenCalledWith('w-1', expect.objectContaining({
      query: {
        case: 'activity',
        value: { limit: 1000 },
      },
    }))
    const rows = await screen.findAllByTestId('browser-activity-entry')
    expect(rows).toHaveLength(1000)
    expect(rows[0]).toHaveAttribute('data-seq', '1')
    expect(rows.at(-1)).toHaveAttribute('data-seq', '1000')
  })

  // A Worker that answers with another kind of evidence states no log.
  it('shows no log for an answer of another kind', async () => {
    rpc.inspectBrowser.mockImplementation(async () => ({
      result: {
        case: 'recordings',
        value: { recordings: [] },
      },
    }))
    renderPanel()
    await waitFor(() => expect(readsOf('activity')).toHaveLength(1))
    await flush()
    expect(screen.queryByTestId('browser-activity-entry')).toBeNull()
    expect(screen.queryByTestId('browser-activity-empty')).toBeNull()
  })

  it('states a failed read, and keeps the last entries', async () => {
    entries = [
      {
        seq: 1n,
        timeUnixMs: at(9, 0, 0),
        agentId: 'agent-1',
        verb: 'goto',
        result: 'ok',
      },
    ]
    const { setActivitySeq } = renderPanel()
    await screen.findByTestId('browser-activity-entry')
    rpc.inspectBrowser.mockRejectedValueOnce(new Error('the Worker is offline'))
    setActivitySeq(2n)
    expect(await screen.findByText('Cannot read the activity log: the Worker is offline')).toBeInTheDocument()
    expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(1)
  })

  it('clears the failure after a read that succeeds', async () => {
    rpc.inspectBrowser.mockRejectedValueOnce(new Error('the Worker is offline'))
    const { setActivitySeq } = renderPanel()
    expect(await screen.findByText('Cannot read the activity log: the Worker is offline')).toBeInTheDocument()
    expect(screen.queryByTestId('browser-activity-empty')).toBeNull()

    entries = [
      {
        seq: 1n,
        timeUnixMs: at(9, 0, 0),
        agentId: 'agent-1',
        verb: 'goto',
        result: 'ok',
      },
    ]
    setActivitySeq(1n)
    await screen.findByTestId('browser-activity-entry')
    expect(screen.queryByText('Cannot read the activity log: the Worker is offline')).toBeNull()
  })

  it('states a failed list of the recordings, and clears it after a list that succeeds', async () => {
    const serve = rpc.inspectBrowser.getMockImplementation()!
    let failRecordings = true
    rpc.inspectBrowser.mockImplementation(async (workerId: string, request: { query: { case: string } }) => {
      if (request.query.case === 'recordings' && failRecordings) {
        failRecordings = false
        throw new Error('the Worker is offline')
      }
      return serve(workerId, request)
    })
    const { setRecordingId } = renderPanel()
    await waitFor(() => expect(readsOf('recordings')).toHaveLength(1))
    const section = await screen.findByTestId('browser-recordings')
    expect(section).toHaveTextContent('Cannot list the recordings: the Worker is offline')
    expect(within(section).getByRole('alert')).toBeInTheDocument()

    recordings = [
      {
        recordingId: 'rec1',
        startUnixMs: at(10, 0, 0),
        endUnixMs: at(10, 0, 30),
        frameCount: 9,
      },
    ]
    setRecordingId('rec1')
    await screen.findByTestId('browser-recording')
    expect(screen.queryByText(/Cannot list the recordings/)).toBeNull()
  })

  it('lists the recordings, and plays a finished one', async () => {
    recordings = [
      {
        recordingId: 'rec1',
        startUnixMs: at(10, 0, 0),
        endUnixMs: at(10, 1, 57),
        frameCount: 42,
      },
    ]
    const { props } = renderPanel()
    const row = await screen.findByTestId('browser-recording')
    expect(row).toHaveAttribute('data-recording-id', 'rec1')
    expect(row).toHaveTextContent('10:00:00 · 01:57')
    fireEvent.click(within(row).getByTestId('browser-recording-play'))
    expect(props.onPlay).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ recordingId: 'rec1' }))
  })

  it.each([
    [
      'a recording in progress',
      { endUnixMs: 0n, frameCount: 3 },
      'recording now',
    ],
    [
      'a recording with no frame',
      {
        endUnixMs: at(10, 0, 5),
        frameCount: 0,
      },
      '00:05',
    ],
  ])('cannot play %s', async (_name, fields, label) => {
    recordings = [
      {
        recordingId: 'rec1',
        startUnixMs: at(10, 0, 0),
        ...fields,
      },
    ]
    const { props } = renderPanel()
    const row = await screen.findByTestId('browser-recording')
    expect(row).toHaveTextContent(label)
    const play = within(row).getByTestId('browser-recording-play')
    expect(play).toBeDisabled()
    fireEvent.click(play)
    expect(props.onPlay).not.toHaveBeenCalled()
  })

  it('lists the recordings again when a recording starts or stops', async () => {
    const { setRecordingId } = renderPanel()
    await waitFor(() => expect(readsOf('recordings')).toHaveLength(1))
    expect(screen.queryByTestId('browser-recordings')).toBeNull()

    recordings = [
      {
        recordingId: 'rec1',
        startUnixMs: at(10, 0, 0),
        endUnixMs: 0n,
        frameCount: 0,
      },
    ]
    setRecordingId('rec1')
    await screen.findByTestId('browser-recording')

    recordings = [
      {
        recordingId: 'rec1',
        startUnixMs: at(10, 0, 0),
        endUnixMs: at(10, 0, 30),
        frameCount: 9,
      },
    ]
    setRecordingId('')
    await waitFor(() => expect(screen.getByTestId('browser-recording-play')).toBeEnabled())
    expect(readsOf('recordings')).toHaveLength(3)
    // A start and a stop change the recordings, not the log.
    expect(readsOf('activity')).toHaveLength(1)
  })

  it('closes with its close button', async () => {
    const { props } = renderPanel()
    fireEvent.click(screen.getByTestId('browser-activity-close'))
    expect(props.onClose).toHaveBeenCalledOnce()
  })

  it('invokes Save diagnostic report from the panel header when enabled', () => {
    const onSaveDiagnosticReport = vi.fn()
    render(() => (
      <BrowserActivityPanel
        workerId="w-1"
        tabId="b1"
        activitySeq={0n}
        recordingId=""
        agentName={() => undefined}
        onPlay={vi.fn()}
        canSaveDiagnosticReport
        onSaveDiagnosticReport={onSaveDiagnosticReport}
        onClose={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByTestId('browser-activity-save-diagnostic-report'))
    expect(onSaveDiagnosticReport).toHaveBeenCalledOnce()
  })

  it('replaces entries with the new tab\'s own rows when tabId changes and seqs overlap', async () => {
    const [tabId, setTabId] = createSignal('b1')
    const [activitySeq, setActivitySeq] = createSignal(1n)
    rpc.inspectBrowser.mockImplementation(async (_workerId: string, request: { target: { tabId: string }, query: { case: string } }) => {
      if (request.query.case === 'recordings') {
        return {
          result: {
            case: 'recordings',
            value: { recordings: [] },
          },
        }
      }
      return {
        result: {
          case: 'activity',
          value: {
            entries: request.target.tabId === 'b1'
              ? [
                  {
                    seq: 1n,
                    timeUnixMs: at(10, 0, 1),
                    agentId: 'agent-1',
                    verb: 'goto',
                    element: 'tab-one',
                    result: 'ok',
                  },
                ]
              : [
                  {
                    seq: 1n,
                    timeUnixMs: at(10, 0, 2),
                    agentId: 'agent-1',
                    verb: 'click',
                    element: 'tab-two',
                    result: 'ok',
                  },
                ],
          },
        },
      }
    })
    render(() => (
      <BrowserActivityPanel
        workerId="w-1"
        tabId={tabId()}
        activitySeq={activitySeq()}
        recordingId=""
        agentName={() => undefined}
        onPlay={vi.fn()}
        onClose={vi.fn()}
      />
    ))
    await waitFor(() => expect(screen.getByTestId('browser-activity-entry')).toHaveTextContent('tab-one'))

    setTabId('b2')
    setActivitySeq(1n)
    await waitFor(() => expect(screen.getByTestId('browser-activity-entry')).toHaveTextContent('tab-two'))
    expect(screen.getByTestId('browser-activity-entry')).not.toHaveTextContent('tab-one')
  })

  it('ignores an in-flight read from a prior tab after tabId changes and does not fire queued reads after unmount', async () => {
    let releaseFirstLog!: () => void
    const [tabId, setTabId] = createSignal('b1')
    const [activitySeq, setActivitySeq] = createSignal(1n)
    let logCalls = 0
    rpc.inspectBrowser.mockImplementation(async (_workerId: string, request: { target: { tabId: string }, query: { case: string } }) => {
      if (request.query.case === 'recordings') {
        return {
          result: {
            case: 'recordings',
            value: { recordings: [] },
          },
        }
      }
      logCalls++
      if (logCalls === 1) {
        await new Promise<void>((resolve) => {
          releaseFirstLog = resolve
        })
        return {
          result: {
            case: 'activity',
            value: {
              entries: [
                {
                  seq: 1n,
                  timeUnixMs: at(10, 0, 1),
                  agentId: '',
                  verb: 'goto',
                  element: 'stale-b1',
                  result: 'ok',
                },
              ],
            },
          },
        }
      }
      return {
        result: {
          case: 'activity',
          value: {
            entries: [
              {
                seq: 1n,
                timeUnixMs: at(10, 0, 2),
                agentId: '',
                verb: 'click',
                element: 'fresh-b2',
                result: 'ok',
              },
            ],
          },
        },
      }
    })
    const { unmount } = render(() => (
      <BrowserActivityPanel
        workerId="w-1"
        tabId={tabId()}
        activitySeq={activitySeq()}
        recordingId=""
        agentName={() => undefined}
        onPlay={vi.fn()}
        onClose={vi.fn()}
      />
    ))
    await waitFor(() => expect(readsOf('activity')).toHaveLength(1))

    // Queue a second read on tab change, then unmount before the first resolves:
    // the queued read must never fire after unmount.
    setTabId('b2')
    setActivitySeq(2n)
    unmount()
    releaseFirstLog()
    await flush()
    await flush()
    expect(readsOf('activity')).toHaveLength(1)
  })

  it('reads only new entries incrementally when activitySeq advances, and falls back to full read on a gap', async () => {
    const allEntries: EntryInit[] = [
      {
        seq: 1n,
        timeUnixMs: at(10, 0, 1),
        agentId: 'agent-1',
        verb: 'goto',
        result: 'ok',
      },
      {
        seq: 2n,
        timeUnixMs: at(10, 0, 2),
        agentId: 'agent-1',
        verb: 'fill',
        result: 'ok',
      },
    ]
    rpc.inspectBrowser.mockImplementation(async (_workerId: string, request: { query: { case: string, value: { limit?: number } } }) => {
      if (request.query.case === 'recordings') {
        return {
          result: {
            case: 'recordings',
            value: { recordings: [] },
          },
        }
      }
      const limit = request.query.value.limit ?? 1000
      return {
        result: {
          case: 'activity',
          value: {
            entries: allEntries.slice(-limit),
          },
        },
      }
    })
    const { setActivitySeq } = renderPanel({ activitySeq: 2n })
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(2))
    const firstRow = screen.getAllByTestId('browser-activity-entry')[0]!

    // Single new entry: requests only a small window, not the full 1000-entry ring.
    allEntries.push({
      seq: 3n,
      timeUnixMs: at(10, 0, 3),
      agentId: 'agent-1',
      verb: 'click',
      result: 'ok',
    })
    setActivitySeq(3n)
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(3))
    const incrementalReq = readsOf('activity')[1]![1] as { query: { value: { limit: number } } }
    expect(incrementalReq.query.value.limit).toBeLessThan(10)
    expect(screen.getAllByTestId('browser-activity-entry')[0]).toBe(firstRow)

    // Burst beyond the requested window: falls back to full read so no entry is dropped.
    allEntries.push(
      {
        seq: 4n,
        timeUnixMs: at(10, 0, 4),
        agentId: 'agent-1',
        verb: 'click',
        result: 'ok',
      },
      {
        seq: 5n,
        timeUnixMs: at(10, 0, 5),
        agentId: 'agent-1',
        verb: 'click',
        result: 'ok',
      },
      {
        seq: 6n,
        timeUnixMs: at(10, 0, 6),
        agentId: 'agent-1',
        verb: 'click',
        result: 'ok',
      },
    )
    setActivitySeq(4n)
    await waitFor(() => expect(screen.getAllByTestId('browser-activity-entry')).toHaveLength(6))
    expect(screen.getAllByTestId('browser-activity-entry').map(el => el.dataset.seq)).toEqual(['1', '2', '3', '4', '5', '6'])
  })
})
