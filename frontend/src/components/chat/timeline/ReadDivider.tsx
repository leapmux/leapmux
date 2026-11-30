import { formatNewSinceLabel } from './landmarkTime'
import * as styles from './ReadDivider.css'

export interface ReadDividerProps {
  topPx: number
  heightPx: number
  atMs: number
  nowMs: number
}

export function ReadDivider(props: ReadDividerProps) {
  const labelText = () => formatNewSinceLabel(props.atMs, props.nowMs)

  return (
    <div
      class={styles.divider}
      data-testid="chat-read-divider"
      style={{
        transform: `translateY(${props.topPx}px)`,
        height: `${props.heightPx}px`,
      }}
    >
      <span class={styles.line} />
      <span class={styles.label}>{labelText()}</span>
      <span class={styles.line} />
    </div>
  )
}
