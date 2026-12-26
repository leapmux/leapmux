import type { Accessor, JSX } from 'solid-js'
import { useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'

type TocLayoutShiftVersion = Accessor<number>

const TocLayoutShiftContext = createStableContext<TocLayoutShiftVersion>(
  'components/chat/markdownToc/tocLayoutShiftContext',
)

/**
 * Provide a reactive layout-shift version for embedded {@link MarkdownToc}
 * instances when a scroll host repositions child content without firing a
 * scroll event (for example virtualizer row shifts, layout-shift rebases, or
 * sibling status/error banners mounting above a plan).
 */
export function TocLayoutShiftProvider(props: {
  version: Accessor<number>
  children: JSX.Element
}): JSX.Element {
  const readVersion: Accessor<number> = () => props.version()
  return (
    <TocLayoutShiftContext.Provider value={readVersion}>
      {props.children}
    </TocLayoutShiftContext.Provider>
  )
}

/** Read the enclosing scroll host's layout-shift version signal, if provided. */
export function useTocLayoutShiftVersion(): Accessor<number> | undefined {
  return useContext(TocLayoutShiftContext)
}
