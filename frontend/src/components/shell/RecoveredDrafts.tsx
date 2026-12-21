import type { DraftTabStore } from '~/stores/draftTabs.store'
import { For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { copyTextToClipboard } from '~/lib/clipboard'
import * as styles from './AppShell.css'

export function RecoveredDrafts(props: { drafts: DraftTabStore }) {
  return (
    <Show when={props.drafts.recoveredText().length}>
      <section aria-label="Recovered drafts" class={styles.recoveredDrafts}>
        <p role="status">The workspace was deleted. Copy or discard this recovered text when you no longer need it.</p>
        <For each={props.drafts.recoveredText()}>
          {row => (
            <div class={styles.recoveredDraftRow}>
              <textarea readOnly rows={3} value={row.text} aria-label="Recovered draft" />
              <div class={actionsFooter}>
                <button type="button" onClick={() => void copyTextToClipboard(row.text)}>Copy Text</button>
                <button type="button" class="outline" onClick={() => props.drafts.discardText(row.id)}>Discard</button>
              </div>
            </div>
          )}
        </For>
      </section>
    </Show>
  )
}
