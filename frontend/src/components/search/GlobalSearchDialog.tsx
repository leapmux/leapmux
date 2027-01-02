import type { SearchWorkerOption } from './SearchExperience'
import type { SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import type { SearchStore } from '~/stores/search.store'
import { Show } from 'solid-js'
import { Dialog } from '~/components/common/Dialog'
import { isOpenableSearchHit } from '~/components/shell/searchHitTargets'
import { searchStore } from '~/stores/search.store'
import { SearchExperience } from './SearchExperience'

export interface GlobalSearchDialogProps {
  readonly open: boolean
  readonly store?: SearchStore | undefined
  readonly workers?: readonly SearchWorkerOption[] | undefined
  readonly onOpenTab?: (() => void) | undefined
  readonly onOpenHit: (hit: SearchHit) => void
  readonly onClose: () => void
  readonly mode?: 'dialog' | 'mobile' | undefined
}

export function GlobalSearchDialog(props: GlobalSearchDialogProps) {
  const store = () => props.store ?? searchStore
  let searchInputRef: HTMLInputElement | undefined

  return (
    <Show when={props.open}>
      <Dialog
        title="Search"
        wide
        data-testid="global-search-dialog"
        initialFocus={() => searchInputRef}
        onClose={() => props.onClose()}
      >
        <SearchExperience
          onOpenTab={props.onOpenTab}
          mode={props.mode ?? 'dialog'}
          store={store()}
          workers={props.workers}
          inputRef={(el) => { searchInputRef = el }}
          onDock={() => store().dockDialogToPanel()}
          onOpenHit={(hit) => {
            if (!isOpenableSearchHit(hit))
              return
            props.onOpenHit(hit)
            props.onClose()
          }}
          onClose={() => props.onClose()}
        />
      </Dialog>
    </Show>
  )
}
