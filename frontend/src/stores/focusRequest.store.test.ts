import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { contentYieldsFocus, endFocusRequest, endFocusRequestOfOtherTab, keepFocusElsewhere, keepsFocusElsewhere, promptTookFocus, requestPromptFocus, wantsPromptFocus } from './focusRequest.store'

describe('the request for the focus on a prompt', () => {
  let prompt: HTMLElement
  let composer: HTMLElement

  beforeEach(() => {
    document.body.innerHTML = '<div id="prompt" tabindex="-1"><button id="allow"></button></div><textarea id="composer"></textarea>'
    prompt = document.getElementById('prompt')!
    composer = document.getElementById('composer')!
    composer.focus()
    requestPromptFocus('agent')
  })
  afterEach(() => {
    endFocusRequest()
    document.body.innerHTML = ''
  })

  it('waits for the prompt although something else has the focus before', () => {
    composer.blur()
    composer.focus()
    expect(wantsPromptFocus('agent')).toBe(true)
    expect(contentYieldsFocus('agent')).toBe(true)
  })

  it('stays while the focus moves in the prompt, and ends when it leaves', () => {
    prompt.focus()
    promptTookFocus(prompt)
    document.getElementById('allow')!.focus()
    expect(wantsPromptFocus('agent')).toBe(true)
    composer.focus()
    expect(wantsPromptFocus('agent')).toBe(false)
  })

  // Another device can answer the prompt. The next prompt must not take the focus from the text of the user.
  it('ends also when the prompt is gone before the focus moves', () => {
    prompt.focus()
    promptTookFocus(prompt)
    prompt.remove()
    expect(wantsPromptFocus('agent')).toBe(true)
    composer.focus()
    expect(wantsPromptFocus('agent')).toBe(false)
  })

  it('watches only the present request', () => {
    prompt.focus()
    promptTookFocus(prompt)
    requestPromptFocus('other')
    composer.focus()
    expect(wantsPromptFocus('other')).toBe(true)
  })
})

describe('a request for a place outside the tab', () => {
  afterEach(endFocusRequest)

  it('stays with its own tab, and ends when another one replaces it on the screen', () => {
    keepFocusElsewhere('tab')
    endFocusRequestOfOtherTab('tab')
    expect(keepsFocusElsewhere('tab')).toBe(true)
    expect(keepsFocusElsewhere('other')).toBe(false)
    endFocusRequestOfOtherTab('file')
    expect(keepsFocusElsewhere('tab')).toBe(false)
    expect(contentYieldsFocus('tab')).toBe(false)
  })
})
