export interface MockXtermDom {
  element: HTMLDivElement
  screen: HTMLDivElement
  helpers: HTMLDivElement
  textarea: HTMLTextAreaElement
}

/**
 * The DOM shape xterm builds inside `open()`:
 * `.xterm > .xterm-screen > .xterm-helpers > textarea.xterm-helper-textarea`.
 */
export function createMockXtermDom(): MockXtermDom {
  const element = document.createElement('div')
  element.className = 'xterm'
  const screen = document.createElement('div')
  screen.className = 'xterm-screen'
  const helpers = document.createElement('div')
  helpers.className = 'xterm-helpers'
  const textarea = document.createElement('textarea')
  textarea.className = 'xterm-helper-textarea'
  helpers.appendChild(textarea)
  screen.appendChild(helpers)
  element.appendChild(screen)
  return { element, screen, helpers, textarea }
}
