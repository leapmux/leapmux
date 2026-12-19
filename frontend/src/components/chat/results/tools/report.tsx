import ClipboardList from 'lucide-solid/icons/clipboard-list'
import { proseRenderer } from './proseResult'

export const reportRenderer = proseRenderer<'report'>({
  icon: ClipboardList,
  label: 'Report',
  title(call) {
    return call.title ?? 'Report'
  },
})
