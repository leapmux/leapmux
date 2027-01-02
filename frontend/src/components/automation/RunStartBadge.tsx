import { createMemo } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { formatLocalDateTime } from '~/lib/dateFormat'

/** The start of the run stays the same when its tab reopens or changes agent. */
export function RunStartBadge(props: { timestamp: string | number, compact?: boolean }) {
  const started = createMemo(() => new Date(props.timestamp))
  return (
    <span class="badge compact" data-variant="secondary" data-testid="run-start" data-tab-hover-detail>
      <RelativeTime
        timestamp={props.timestamp}
        tooltip={`Started ${formatLocalDateTime(started())}`}
        suffix={props.compact ? '' : ' ago'}
      />
    </span>
  )
}
