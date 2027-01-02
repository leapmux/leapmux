import type { SearchWorkerOption } from './SearchExperience'
import type { SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import type { SearchStore } from '~/stores/search.store'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import Search from 'lucide-solid/icons/search'
import X from 'lucide-solid/icons/x'
import { onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { searchStore } from '~/stores/search.store'
import * as styles from './DockedSearchPanel.css'
import { SearchExperience } from './SearchExperience'

export interface DockedSearchPanelProps {
  readonly store?: SearchStore | undefined
  readonly workers?: readonly SearchWorkerOption[] | undefined
  readonly onOpenTab?: (() => void) | undefined
  readonly onOpenHit: (hit: SearchHit) => void
}

export function DockedSearchPanel(props: DockedSearchPanelProps) {
  const store = () => props.store ?? searchStore

  let stopActiveResize: (() => void) | null = null
  onCleanup(() => {
    stopActiveResize?.()
    stopActiveResize = null
  })

  const startResize = (e: PointerEvent): void => {
    e.preventDefault()
    stopActiveResize?.()
    const startX = e.clientX
    const startWidth = store().dockedWidth()
    const onMove = (ev: PointerEvent): void => {
      store().setDockedWidth(startWidth + (startX - ev.clientX))
    }
    const onEnd = (): void => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onEnd)
      window.removeEventListener('pointercancel', onEnd)
      if (stopActiveResize === onEnd)
        stopActiveResize = null
    }
    stopActiveResize = onEnd
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onEnd)
    window.addEventListener('pointercancel', onEnd)
  }

  return (
    <Show when={store().dockedOpen()}>
      <aside
        class={styles.dockedContainer}
        style={{ width: `${store().dockedWidth()}px` }}
        aria-label="Docked Search"
        data-testid="docked-search-panel"
      >
        <div
          class={styles.resizeHandle}
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize Search panel"
          onPointerDown={startResize}
        />
        <div class={styles.dockedInner}>
          <div class={styles.dockedHeader}>
            <div class={styles.dockedTitleGroup}>
              <Icon icon={Search} size="xs" />
              <span>Search</span>
              <span class="badge compact" data-variant="secondary">Window-local</span>
            </div>
            <div class={styles.dockedHeaderActions}>
              <IconButton
                icon={Maximize2}
                size="sm"
                title="Pop Out"
                data-testid="docked-search-pop-out"
                onClick={() => store().popOutDockedToDialog()}
              />
              <IconButton
                icon={X}
                size="sm"
                title="Close Search"
                data-testid="docked-search-close"
                onClick={() => store().closeDocked()}
              />
            </div>
          </div>
          <div class={styles.dockedDivider} />
          <SearchExperience
            onOpenTab={props.onOpenTab}
            mode="docked"
            store={store()}
            workers={props.workers}
            onOpenHit={props.onOpenHit}
            onPopOut={() => store().popOutDockedToDialog()}
            onClose={() => store().closeDocked()}
          />
        </div>
      </aside>
    </Show>
  )
}
