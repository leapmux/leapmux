import type { ChatRowItem } from './chatRowItem'
import type { PreparedGeometry, SeqSpaceGeometry } from './chatScrollRailGeometry'
import type { TimelineEntry } from './timeline/landmark'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { prepareGeometry } from './chatScrollRailGeometry'

/** Build a synthetic TimelineEntry matching the landmark role mapping used by rail tests. */
export function makeTimelineEntry(
  seq: bigint,
  role: TimelineEntry['role'] = 'prompt',
  atMs = 1_700_000_000_000 + Number(seq) * 1000,
): TimelineEntry {
  const kind = role === 'prompt'
    ? LandmarkKind.USER_MESSAGE
    : role === 'answer'
      ? LandmarkKind.CONTROL_RESPONSE
      : role === 'turn-waiting' || role === 'turn-failed' || role === 'turn-interrupted' || role === 'turn-continued'
        ? LandmarkKind.TURN_END
        : role === 'agent-error'
          ? LandmarkKind.AGENT_ERROR
          : role === 'report'
            ? LandmarkKind.SUBAGENT_REPORT
            : role === 'compaction'
              ? LandmarkKind.COMPACTION
              : LandmarkKind.FAILED_ROW
  return {
    seq,
    kind,
    atMs,
    completion: role === 'turn-failed'
      ? MessageCompletion.ERROR
      : MessageCompletion.COMPLETE,
    role,
    countsAsError: role === 'turn-failed' || role === 'agent-error' || role === 'failed-row',
  }
}

/** Build raw geometry with uniform-height rows for the given sequences. */
export function geoOf(seqs: bigint[], rowPx = 100): SeqSpaceGeometry {
  const items: ChatRowItem[] = seqs.map((seq, i) => ({ id: `m${i}`, hasSpanLines: false, seq }))
  return {
    items,
    offsetOfIndex: i => i * rowPx,
    totalHeight: seqs.length * rowPx,
  }
}

/** Build a PreparedGeometry (geo + its precomputed rowStartSeqs) for the given sequences. */
export function prepOf(seqs: bigint[], rowPx = 100): PreparedGeometry {
  return prepareGeometry(geoOf(seqs, rowPx))
}
