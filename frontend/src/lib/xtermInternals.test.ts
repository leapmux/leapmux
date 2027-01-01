import type { Terminal } from '@xterm/xterm'
import { expect, it } from 'vitest'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { reportRepeatedSelections } from './xtermInternals'

it('warns once when xterm hides the range that reportRepeatedSelections resets', () => {
  const capture = captureLoggerOutput()
  try {
    const listeners: (() => void)[] = []
    let selected = true
    reportRepeatedSelections({
      hasSelection: () => selected,
      onSelectionChange: (listener: () => void) => listeners.push(listener),
    } as unknown as Terminal)
    const change = () => listeners.forEach(listener => listener())
    change()
    expect(capture.messages('warn', 'xtermInternals')).toEqual([])
    selected = false
    change()
    change()
    expect(capture.messages('warn', 'xtermInternals')).toEqual(['xterm_selection_range_unavailable'])
  }
  finally {
    capture.restore()
  }
})
