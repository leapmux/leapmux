// Breaks the lines of the short Japanese texts between phrases: スマートフォンから / エージェントに応答する.
//
// Japanese has no spaces between words, so a browser breaks a line after any character, also inside a word. A browser
// that supports `word-break: auto-phrase` finds the phrases itself, and custom.css asks it to. Safari and Firefox do
// not support it, so this script puts a <wbr> between two phrases there. The page loads it only in Japanese.
(function () {
  const SHORT_TEXTS = 'h1, h2, h3, h4, [role="tab"], .lm-hero p, .lm-hero li'
  // A word of hiragana, such as a particle, belongs to the word before it. So does a closing mark.
  const CONTINUES = /^[\u3041-\u309F\u30FC、。，．）」』】・：；！？)\].,:;!?]+$/
  const CLAUSE_END = /[、。，．：；！？]$/
  const OPENS = /[（「『【([]$/
  // Two words of one script are often one word, such as スマート and フォン, or 会話 and 履歴. A long one, such as
  // フローティング and ウィンドウ, can be wider than its place on a phone, so it can break in the middle.
  const COMPOUNDS = [/[\u30A0-\u30FF]+$/, /[\u4E00-\u9FFF々]+$/, /[\w.+-]+$/]
  const COMPOUND_STARTS = [/^[\u30A0-\u30FF]/, /^[\u4E00-\u9FFF々]/, /^[\w.+-]/]
  const LONG_COMPOUND = 10

  /** Whether a word belongs to the phrase before it, so that no line breaks between them. */
  function joins(before, word) {
    if (OPENS.test(before))
      return true
    if (CONTINUES.test(word) && !(CLAUSE_END.test(before) && /^[\u3041-\u309F]/.test(word)))
      return true
    // A number belongs to its counter: 15種類.
    return (/\d$/.test(before) && /^[\u30A0-\u30FF\u4E00-\u9FFF]/.test(word))
      || COMPOUNDS.some((compound, index) =>
        COMPOUND_STARTS[index].test(word) && (before.match(compound)?.[0].length ?? LONG_COMPOUND) + word.length < LONG_COMPOUND)
  }

  /** The offsets in a text at which a phrase starts, without the first one. */
  function phraseStarts(text) {
    const starts = []
    // The phrase so far, and not only its last word, so that a compound of three words counts as one long word.
    let phrase = ''
    for (const { segment, index } of new Intl.Segmenter('ja', { granularity: 'word' }).segment(text)) {
      const isNew = /\s$/.test(phrase) || /^\s/.test(segment)
      if (phrase && !isNew && !joins(phrase, segment)) {
        starts.push(index)
        phrase = segment
      }
      else {
        phrase = isNew ? segment : phrase + segment
      }
    }
    return starts
  }

  function markPhrases(element) {
    const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT)
    const nodes = []
    let text = ''
    while (walker.nextNode()) {
      nodes.push({ node: walker.currentNode, start: text.length })
      text += walker.currentNode.data
    }
    // From the end to the start, so that a split moves no offset that still comes.
    for (const offset of phraseStarts(text).reverse()) {
      const { node, start } = nodes.findLast(entry => entry.start <= offset)
      const rest = offset > start
        ? node.splitText(offset - start)
        : node
      rest.before(document.createElement('wbr'))
    }
    element.style.wordBreak = 'keep-all'
    element.style.overflowWrap = 'anywhere'
  }

  if (!CSS.supports('word-break', 'auto-phrase') && typeof Intl.Segmenter === 'function')
    document.querySelectorAll(SHORT_TEXTS).forEach(markPhrases)
})()
