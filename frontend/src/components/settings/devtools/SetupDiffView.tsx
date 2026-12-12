import type { ComputedDiff } from '~/components/chat/diff/diffCompute'
import { createMemo, Show } from 'solid-js'
import { DiffView, parseUnifiedDiff } from '~/components/chat/diff'
import { diffTruncationNotice } from '~/components/chat/diff/diffStyles.css'
import * as styles from './Devtools.css'

export function SetupDiffView(props: { filePath?: string, diff: string, truncated?: boolean }) {
  const computed = createMemo((): ComputedDiff | null => {
    const parsed = parseUnifiedDiff(props.diff)
    if (!parsed)
      return null
    return {
      hunks: parsed.hunks,
      wholeReplacement: null,
      drawnLineLimit: Number.POSITIVE_INFINITY,
    }
  })

  return (
    <div class={styles.diffSurface} role="region" aria-label={`File diff for ${props.filePath ?? 'skill'}`}>
      <Show
        when={computed()}
        fallback={<pre class={styles.diffFallback}>{props.diff}</pre>}
      >
        {diff => (
          <DiffView
            diff={diff()}
            view="unified"
            {...(props.filePath !== undefined
              ? { filePath: props.filePath }
              : {})}
            showFileHeader
          />
        )}
      </Show>
      <Show when={props.truncated}>
        <div class={diffTruncationNotice}>This comparison was truncated.</div>
      </Show>
    </div>
  )
}
