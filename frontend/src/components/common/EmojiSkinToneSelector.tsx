import { createMemo, For } from 'solid-js'
import { setSkinTone, skinTone } from '~/lib/completion/skinTone'
import { isMac } from '~/lib/shortcuts/platform'
import * as styles from './EmojiSkinToneSelector.css'
import { Tooltip } from './Tooltip'

const SKIN_TONE_SAMPLES = ['🖐', '🖐🏻', '🖐🏼', '🖐🏽', '🖐🏾', '🖐🏿'] as const
const SKIN_TONE_LABELS = ['Default skin tone', 'Light skin tone', 'Medium-light skin tone', 'Medium skin tone', 'Medium-dark skin tone', 'Dark skin tone'] as const

export function EmojiSkinToneSelector(props: { shortcuts?: boolean }) {
  const tone = createMemo(skinTone)
  const shortcut = () => isMac() ? '⌥←/→' : 'Alt+←/→'
  return (
    <Tooltip text={props.shortcuts ? `Change skin tone with ${shortcut()}` : 'Emoji skin tone'}>
      <div
        class={styles.skinToneGroup}
        role="group"
        aria-keyshortcuts={props.shortcuts ? 'Alt+ArrowLeft Alt+ArrowRight' : undefined}
        aria-label="Emoji skin tone"
      >
        <For each={SKIN_TONE_SAMPLES}>
          {(sample, index) => (
            <button
              type="button"
              aria-label={SKIN_TONE_LABELS[index()]}
              aria-pressed={tone() === index()}
              class={styles.skinToneButton}
              classList={{ [styles.skinToneButtonActive]: tone() === index() }}
              data-testid={`completion-skin-tone-${index()}`}
              onMouseDown={event => event.preventDefault()}
              onClick={() => setSkinTone(index())}
            >
              {sample}
            </button>
          )}
        </For>
      </div>
    </Tooltip>
  )
}
