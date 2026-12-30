/**
 * What the composer makes of typed keys, and what the agent then receives.
 *
 * Two test files run these scenarios. `editorSetup.scenarios.test.ts` runs in CI and skips
 * the ones with `browser`, whose keys the browser itself handles.
 * `tests/e2e/markdown-editor-typing.spec.ts` runs all of them in a real browser.
 */
export interface ComposerScenario {
  /**
   * The typed text. A sign stands for a key: ⏎ Enter, ↵ Shift+Enter, ⇥ Tab, ⌫ Backspace,
   * ⌦ Delete, ▣ select all, ⎌ undo, and the arrows ← ↑ → ↓.
   */
  keys: string
  /**
   * The blocks and formats: `ul(li(p(a)))`. The names are those of HTML, with `b`, `i`,
   * `s`, `c` for inline formats, `|` between blocks, `↵` for a hard break, and `[…]` for
   * the language of a code block or the state of a task.
   */
  outline: string
  /** The text that leaves the editor. */
  sent: string
  /** The browser handles one of the keys, such as an arrow inside a line. */
  browser?: true
}

export const COMPOSER_KEYS: Record<string, string> = {
  '⏎': 'Enter',
  '↵': 'Shift+Enter',
  '⇥': 'Tab',
  '⌫': 'Backspace',
  '⌦': 'Delete',
  '▣': 'Mod+a',
  '⎌': 'Mod+z',
  '←': 'ArrowLeft',
  '↑': 'ArrowUp',
  '→': 'ArrowRight',
  '↓': 'ArrowDown',
}

/** The keys of a scenario in order: a text to type, or one key to press. */
export function composerSteps(keys: string): ({ type: string } | { press: string })[] {
  return keys.split(/([⏎↵⇥⌫⌦▣⎌←↑→↓])/u).filter(Boolean).map((part) => {
    const press = COMPOSER_KEYS[part]
    return press
      ? { press }
      : { type: part }
  })
}

const asTyped = (text: string): ComposerScenario => ({ keys: text, outline: `p(${text})`, sent: text })

/** Commands and code: the text stays as typed, and the agent gets the same characters. */
export const PLAIN_TEXT: ComposerScenario[] = [
  'cp ~/a ~/b',
  'rm -r ~/a ~/b',
  '-v ~/a:~/b',
  '~5 and ~6 ok',
  'a~b~c',
  '~word~ x',
  'src/*.ts and *.js',
  '*.ts,*.js',
  'find . -name *test* -print',
  'kernel*.c foo*.h',
  '2*3*4',
  'a * b * c',
  'x = a ** b ** c',
  'a**b**c',
  'f(*args, **kwargs)',
  'f(**args)**2',
  'src/**/*.ts and **/x/**',
  '/* a */ b */',
  '__init__.py and __main__',
  '_private and _other_ x',
  'foo_ bar',
  'a ~~ b ~~ c',
  'foo --- bar',
  'a----b',
  'git log --- file',
  '--flag -x',
  'arr[0] = b[i]',
  'Vec<T> and Map<K, V>',
  'wrap it in a <div>',
  '<script>x</script>',
  '#5 fix',
  '=== a',
  'a | b || c',
  '[x] done',
  'C:\\dir\\new',
  '$HOME && echo "$a"',
  'http://localhost:5173/a_b_c?d=1',
  'www.example.com and ops@example.com',
  'blank-new.txt',
  'x^2 % 3',
  'why? because!',
].map(asTyped)

/** Formats, and the code around which nothing formats. */
export const FORMATS: ComposerScenario[] = [
  { keys: '**bold** x', outline: 'p(b(bold) x)', sent: '**bold** x' },
  { keys: '**two words** x', outline: 'p(b(two words) x)', sent: '**two words** x' },
  { keys: 'see **a (b)!** x', outline: 'p(see b(a (b)!) x)', sent: 'see **a (b)!** x' },
  { keys: '(**a**) "**b**"', outline: 'p((b(a)) "b(b)")', sent: '(**a**) "**b**"' },
  { keys: '한글**굵게** 씀', outline: 'p(한글b(굵게) 씀)', sent: '한글**굵게** 씀' },
  // A letter can follow a sign directly in the scripts that write no space there.
  { keys: '**굵게(bold)**은 좋다', outline: 'p(b(굵게(bold))은 좋다)', sent: '**굵게(bold)**은 좋다' },
  { keys: '**"인용"**이라고', outline: 'p(b("인용")이라고)', sent: '**"인용"**이라고' },
  { keys: '~~취소(x)~~는', outline: 'p(s(취소(x))는)', sent: '~~취소(x)~~는' },
  { keys: '日本**太字（ふとじ）**です', outline: 'p(日本b(太字（ふとじ）)です)', sent: '日本**太字（ふとじ）**です' },
  { keys: '**「引用」**です', outline: 'p(b(「引用」)です)', sent: '**「引用」**です' },
  { keys: '이것은**(중요)**합니다', outline: 'p(이것은b((중요))합니다)', sent: '이것은**(중요)**합니다' },
  { keys: '이것은~~(취소)~~합니다', outline: 'p(이것은s((취소))합니다)', sent: '이것은~~(취소)~~합니다' },
  { keys: '~~gone~~ x', outline: 'p(s(gone) x)', sent: '~~gone~~ x' },
  { keys: '`a_b` x', outline: 'p(c(a_b) x)', sent: '`a_b` x' },
  { keys: '`find -name **a**` x', outline: 'p(c(find -name **a**) x)', sent: '`find -name **a**` x' },
  { keys: '`cp ~~a~~ [b](c)` x', outline: 'p(c(cp ~~a~~ [b](c)) x)', sent: '`cp ~~a~~ [b](c)` x' },
  { keys: '[docs](http://x.test) y', outline: 'p(a(docs) y)', sent: '[docs](http://x.test) y' },
  // Markdown makes a link of a URL by itself, but not of a path or of a name.
  { keys: '[a.md](a.md) y', outline: 'p(a(a.md) y)', sent: '[a.md](a.md) y' },
  { keys: '[docs/가이드.md](docs/가이드.md) y', outline: 'p(a(docs/가이드.md) y)', sent: '[docs/가이드.md](docs/가이드.md) y' },
  { keys: '[x.test](http://x.test) y', outline: 'p(a(x.test) y)', sent: '[x.test](http://x.test) y' },
]

/** Pairs that overlap, nest, or meet code. Only what Markdown reads as a pair formats. */
export const OVERLAPS: ComposerScenario[] = [
  // An open backtick: nothing formats before the code ends.
  asTyped('`[link](foo)'),
  { keys: '`[link](foo)`', outline: 'p(c([link](foo)))', sent: '`[link](foo)`' },
  { keys: '`[link](foo`)', outline: 'p(c([link](foo)))', sent: '`[link](foo`)' },
  { keys: '`**a**`', outline: 'p(c(**a**))', sent: '`**a**`' },
  { keys: '`**a`**', outline: 'p(c(**a)**)', sent: '`**a`**' },
  { keys: '`~~a`~~ b', outline: 'p(c(~~a)~~ b)', sent: '`~~a`~~ b' },
  { keys: '`a **b` c**', outline: 'p(c(a **b) c**)', sent: '`a **b` c**' },
  { keys: '``a **b** ` c', outline: 'p(``a **b** ` c)', sent: '``a **b** ` c' },
  // Code that starts inside another pair.
  { keys: '**a `b** c`', outline: 'p(**a c(b** c))', sent: '**a `b** c`' },
  { keys: '~~a `b~~`', outline: 'p(~~a c(b~~))', sent: '~~a `b~~`' },
  { keys: '[a `b](c)` d', outline: 'p([a c(b](c)) d)', sent: '[a `b](c)` d' },
  { keys: '[a](`b)`', outline: 'p([a](`b)`)', sent: '[a](`b)`' },
  // Code as a part of another pair.
  { keys: '**a `b` c**', outline: 'p(b(a c(b) c))', sent: '**a `b` c**' },
  { keys: '~~a `b`~~', outline: 'p(s(a )c(s(b)))', sent: '~~a `b`~~' },
  { keys: '[`a`](b) c', outline: 'p(c(a(a)) c)', sent: '[`a`](b) c' },
  { keys: '[x `a` y](b)', outline: 'p(a(x )c(a(a))a( y))', sent: '[x `a` y](b)' },
  // Nested formats.
  { keys: '**a ~~b~~ c**', outline: 'p(b(a s(b) c))', sent: '**a ~~b~~ c**' },
  { keys: '~~a **b** c~~', outline: 'p(s(a )b(s(b))s( c))', sent: '~~a **b** c~~' },
  { keys: '~~**a**~~', outline: 'p(b(s(a)))', sent: '**~~a~~**' },
  { keys: '**~~a~~**', outline: 'p(b(s(a)))', sent: '**~~a~~**' },
  { keys: '[**a**](b)', outline: 'p(b(a(a)))', sent: '**[a](b)**' },
  { keys: '**[a](b)**', outline: 'p(b(a(a)))', sent: '**[a](b)**' },
  { keys: '[a](b) **c** `d` ~~e~~', outline: 'p(a(a) b(c) c(d) s(e))', sent: '[a](b) **c** `d` ~~e~~' },
  // Crossing pairs stay as typed.
  { keys: '**a ~~b** c~~', outline: 'p(**a ~~b** c~~)', sent: '**a ~~b** c~~' },
  { keys: '~~a **b~~ c**', outline: 'p(~~a **b~~ c**)', sent: '~~a **b~~ c**' },
  { keys: '[a **b](c) d**', outline: 'p(a(a **b) d**)', sent: '[a **b](c) d**' },
  { keys: '**a [b** c](d)', outline: 'p(**a a(b** c))', sent: '**a [b** c](d)' },
  { keys: '**[a](b**)', outline: 'p(**a(a))', sent: '**[a](b**)' },
  { keys: '[a](**b**)', outline: 'p(a(a))', sent: '[a](**b**)' },
  // Brackets.
  { keys: '[a[b](c)', outline: 'p([aa(b))', sent: '[a[b](c)' },
  { keys: '[a [b] c](d)', outline: 'p(a(a [b] c))', sent: '[a [b] c](d)' },
  { keys: '[a](b(c)) d', outline: 'p(a(a) d)', sent: '[a](b(c)) d' },
  { keys: '(see [a](b)) c', outline: 'p((see a(a)) c)', sent: '(see [a](b)) c' },
  { keys: '[a](b c)', outline: 'p([a](b c))', sent: '[a](b c)' },
  { keys: '[a] (b)', outline: 'p([a] (b))', sent: '[a] (b)' },
  { keys: '![a](b)', outline: 'p(![a](b))', sent: '![a](b)' },
  // Runs of one sign.
  { keys: '***a*** b', outline: 'p(***a*** b)', sent: '***a*** b' },
  { keys: '****a**** b', outline: 'p(****a**** b)', sent: '****a**** b' },
  { keys: '~~~a~~~ b', outline: 'p(~~~a~~~ b)', sent: '\\~~~a~~~ b' },
  { keys: '**a** **b**', outline: 'p(b(a) b(b))', sent: '**a** **b**' },
  { keys: '**a**b**c**', outline: 'p(b(a)b**c**)', sent: '**a**b**c**' },
  // One pair does not take a sign of the line before it.
  { keys: 'a ` b↵**c**', outline: 'p(a ` b↵b(c))', sent: 'a ` b  \n**c**' },
  { keys: 'it`s **a** b', outline: 'p(it`s **a** b)', sent: 'it`s **a** b' },
]

/** A backslash keeps the text plain, and goes away. */
export const ESCAPED_PAIRS: ComposerScenario[] = [
  { keys: '[link](url\\) x', outline: 'p([link](url) x)', sent: '\\[link](url) x' },
  { keys: '\\[link](url) x', outline: 'p([link](url) x)', sent: '\\[link](url) x' },
  { keys: '[link\\](url) x', outline: 'p([link](url) x)', sent: '\\[link](url) x' },
  { keys: '**a*\\* x', outline: 'p(**a** x)', sent: '\\*\\*a** x' },
  { keys: '**a\\** x', outline: 'p(**a** x)', sent: '\\*\\*a** x' },
  { keys: '\\**a** x', outline: 'p(**a** x)', sent: '\\*\\*a** x' },
  { keys: '~~a~\\~ x', outline: 'p(~~a~~ x)', sent: '\\~~a~~ x' },
  { keys: '\\~~a~~ x', outline: 'p(~~a~~ x)', sent: '\\~~a~~ x' },
  { keys: '\\`a` x', outline: 'p(`a` x)', sent: '\\`a` x' },
  // Where nothing would format, a backslash is a character of the text.
  { keys: 'sed \'s/\\(a*\\)/\\1/\'', outline: 'p(sed \'s/\\(a*\\)/\\1/\')', sent: 'sed \'s/\\(a*\\)/\\1/\'' },
  { keys: 'C:\\(x)\\*.txt', outline: 'p(C:\\(x)\\*.txt)', sent: 'C:\\(x)\\*.txt' },
  { keys: '`C:\\dir\\` x', outline: 'p(c(C:\\dir\\) x)', sent: '`C:\\dir\\` x' },
]

/** Backspace or undo right after a format brings the typed text back. */
export const TAKEN_BACK: ComposerScenario[] = [
  { keys: '[link](url)⌫', outline: 'p([link](url))', sent: '\\[link](url)' },
  { keys: '**a**⌫', outline: 'p(**a**)', sent: '\\*\\*a**' },
  { keys: '~~a~~⌫', outline: 'p(~~a~~)', sent: '\\~~a~~' },
  { keys: '`a`⌫', outline: 'p(`a`)', sent: '\\`a`' },
  { keys: '[link](url)⎌', outline: 'p([link](url))', sent: '\\[link](url)' },
  { keys: 'see **a**⎌ b', outline: 'p(see **a** b)', sent: 'see \\*\\*a** b' },
  { keys: '~~a~~⎌', outline: 'p(~~a~~)', sent: '\\~~a~~' },
  { keys: '`a`⎌', outline: 'p(`a`)', sent: '\\`a`' },
  { keys: '[link](url\\)⌫', outline: 'p([link](url\\))', sent: '[link](url\\)' },
  { keys: '- ⎌', outline: 'p(- )', sent: '\\-' },
  { keys: '# ⎌', outline: 'p(# )', sent: '\\#' },
]

/** Escapes that change the rendered result stay. */
export const NEEDED_ESCAPES: ComposerScenario[] = [
  { keys: '&amp; x', outline: 'p(&amp; x)', sent: '\\&amp; x' },
  { keys: '<b>x</b>', outline: 'p(<b>x</b>)', sent: '\\<b>x\\</b>' },
]

export const LINES: ComposerScenario[] = [
  { keys: 'a⏎b', outline: 'p(a)|p(b)', sent: 'a\n\nb' },
  { keys: 'a⏎⏎b', outline: 'p(a)|p()|p(b)', sent: 'a\n\n\nb' },
  { keys: 'a⏎⏎⏎b', outline: 'p(a)|p()|p()|p(b)', sent: 'a\n\n\n\nb' },
  { keys: 'a⏎⏎', outline: 'p(a)|p()|p()', sent: 'a' },
  { keys: ' a', outline: 'p( a)', sent: 'a' },
  { keys: 'a↵b', outline: 'p(a↵b)', sent: 'a  \nb' },
  { keys: 'a↵', outline: 'p(a↵)', sent: 'a' },
  { keys: '---x', outline: 'hr()|p(x)', sent: '---\n\nx' },
  { keys: 'a↵---x', outline: 'p(a)|hr()|p(x)', sent: 'a\n\n---\n\nx' },
  { keys: 'a↵# b', outline: 'p(a)|h1(b)', sent: 'a\n\n# b' },
  { keys: 'a↵### b', outline: 'p(a)|h3(b)', sent: 'a\n\n### b' },
  { keys: 'a↵> b', outline: 'p(a)|quote(p(b))', sent: 'a\n\n> b' },
  { keys: '> a⏎⏎b', outline: 'quote(p(a))|p(b)', sent: '> a\n\nb' },
]

export const LISTS: ComposerScenario[] = [
  { keys: '- a⏎b', outline: 'ul(li(p(a))|li(p(b)))', sent: '- a\n- b' },
  { keys: '* a⏎b', outline: 'ul(li(p(a))|li(p(b)))', sent: '* a\n* b' },
  { keys: '+ a⏎b', outline: 'ul(li(p(a))|li(p(b)))', sent: '+ a\n+ b' },
  { keys: '- a⏎⇥b', outline: 'ul(li(p(a)|ul(li(p(b)))))', sent: '- a\n  - b' },
  { keys: '1. a⏎b', outline: 'ol(li(p(a))|li(p(b)))', sent: '1. a\n2. b' },
  { keys: '1) a⏎b', outline: 'ol(li(p(a))|li(p(b)))', sent: '1) a\n2) b' },
  { keys: '3) a', outline: 'ol(li(p(a)))', sent: '3) a' },
  { keys: '- [ ] a⏎b', outline: 'ul(li[ ](p(a))|li[ ](p(b)))', sent: '- [ ] a\n- [ ] b' },
  { keys: '- a⏎', outline: 'ul(li(p(a))|li(p()))', sent: '- a\n-' },
  { keys: 'x↵- a', outline: 'p(x)|ul(li(p(a)))', sent: 'x\n\n- a' },
  { keys: 'x↵+ a', outline: 'p(x)|ul(li(p(a)))', sent: 'x\n\n+ a' },
  { keys: 'x↵2. a', outline: 'p(x)|ol(li(p(a)))', sent: 'x\n\n2. a' },
  { keys: 'x↵2) a', outline: 'p(x)|ol(li(p(a)))', sent: 'x\n\n2) a' },
  { keys: '- a↵- b', outline: 'ul(li(p(a))|li(p(b)))', sent: '- a\n- b' },
  { keys: '- a↵- b↵- c', outline: 'ul(li(p(a))|li(p(b))|li(p(c)))', sent: '- a\n- b\n- c' },
  { keys: '1. a↵2. b', outline: 'ol(li(p(a))|li(p(b)))', sent: '1. a\n2. b' },
  { keys: '1. a↵- b', outline: 'ol(li(p(a)|ul(li(p(b)))))', sent: '1. a\n   - b' },
  { keys: '- [ ] a↵- b', outline: 'ul(li[ ](p(a))|li[ ](p(b)))', sent: '- [ ] a\n- [ ] b' },
  { keys: '- a⏎⇥b↵- c', outline: 'ul(li(p(a)|ul(li(p(b))|li(p(c)))))', sent: '- a\n  - b\n  - c' },
  { keys: '- ---x', outline: 'ul(li(p()|hr()|p(x)))', sent: '- ***\n  x' },
  { keys: '- a⏎---x', outline: 'ul(li(p(a))|li(p()|hr()|p(x)))', sent: '- a\n- ***\n  x' },
]

/** Backspace at the start of a block takes it out by one level. */
export const BACKSPACE: ComposerScenario[] = [
  { keys: '- ⌫a', outline: 'p(a)', sent: 'a' },
  { keys: '- a⏎⌫b', outline: 'ul(li(p(a)))|p(b)', sent: '- a\n\nb' },
  { keys: '- a⏎⇥⌫b', outline: 'ul(li(p(a))|li(p(b)))', sent: '- a\n- b' },
  { keys: '- a⏎⇥⌫⌫b', outline: 'ul(li(p(a)))|p(b)', sent: '- a\n\nb' },
  { keys: '- a⏎⌫⌫b', outline: 'ul(li(p(ab)))', sent: '- ab' },
  {
    keys: '- a⏎b←⌫',
    outline: 'ul(li(p(a)))|p(b)',
    sent: '- a\n\nb',
    browser: true,
  },
  {
    keys: '- a⏎b←⌫⌫',
    outline: 'ul(li(p(ab)))',
    sent: '- ab',
    browser: true,
  },
  {
    keys: '- a⏎b⏎c↑←⌫x',
    outline: 'ul(li(p(a)))|p(xb)|ul(li(p(c)))',
    sent: '- a\n\nxb\n\n- c',
    browser: true,
  },
  {
    keys: '- a⏎b⏎c↑←⌫⌫x',
    outline: 'ul(li(p(axb))|li(p(c)))',
    sent: '- axb\n- c',
    browser: true,
  },
  {
    keys: '- a⏎⇥b⏎c←⌫',
    outline: 'ul(li(p(a)|ul(li(p(b))))|li(p(c)))',
    sent: '- a\n  - b\n- c',
    browser: true,
  },
  {
    keys: '1. a⏎b←⌫',
    outline: 'ol(li(p(a)))|p(b)',
    sent: '1. a\n\nb',
    browser: true,
  },
  { keys: '> ⌫a', outline: 'p(a)', sent: 'a' },
  {
    keys: '> a⏎b←⌫',
    outline: 'quote(p(a))|p(b)',
    sent: '> a\n\nb',
    browser: true,
  },
  {
    keys: '> - a←⌫',
    outline: 'quote(p(a))',
    sent: '> a',
    browser: true,
  },
  { keys: '# ⇥⌫a', outline: 'h1(a)', sent: '# a' },
  { keys: '```⌫a', outline: 'p(a)', sent: 'a' },
  { keys: '```⇥⇥⌫a', outline: 'pre(  a)', sent: '```\n  a\n```' },
  {
    keys: '- 🙂a←←⌦',
    outline: 'ul(li(p(a)))',
    sent: '- a',
    browser: true,
  },
  {
    keys: '- 👨‍👩‍👧a←←⌦',
    outline: 'ul(li(p(a)))',
    sent: '- a',
    browser: true,
  },
]

export const CODE_BLOCKS: ComposerScenario[] = [
  { keys: '```a', outline: 'pre(a)', sent: '```\na\n```' },
  { keys: '```js⏎let a', outline: 'pre[js](let a)', sent: '```js\nlet a\n```' },
  { keys: '```typescript⏎a⏎b', outline: 'pre[typescript](a⏎b)', sent: '```typescript\na\nb\n```' },
  { keys: '```hello⏎a', outline: 'pre(hello⏎a)', sent: '```\nhello\na\n```' },
  { keys: '```a⏎js⏎b', outline: 'pre(a⏎js⏎b)', sent: '```\na\njs\nb\n```' },
  { keys: '```⏎js⏎b', outline: 'pre(⏎js⏎b)', sent: '```\n\njs\nb\n```' },
  { keys: '- ```js⏎a', outline: 'ul(li(p()|pre[js](a)))', sent: '- ```js\n  a\n  ```' },
  { keys: 'foo ```a', outline: 'p(foo )|pre(a)', sent: 'foo\n\n```\na\n```' },
  {
    keys: 'foobar←←←```a',
    outline: 'p(foo)|pre(a)|p(bar)',
    sent: 'foo\n\n```\na\n```\n\nbar',
    browser: true,
  },
  {
    keys: 'bar←←←```a',
    outline: 'pre(a)|p(bar)',
    sent: '```\na\n```\n\nbar',
    browser: true,
  },
  { keys: 'a↵```b', outline: 'p(a)|pre(b)', sent: 'a\n\n```\nb\n```' },
  { keys: '```a↓b', outline: 'pre(a)|p(b)', sent: '```\na\n```\n\nb' },
  { keys: '```a↑b', outline: 'p(b)|pre(a)', sent: 'b\n\n```\na\n```' },
  { keys: '```a↑', outline: 'p()|pre(a)', sent: '```\na\n```' },
  {
    keys: '```a↑↓',
    outline: 'pre(a)',
    sent: '```\na\n```',
    browser: true,
  },
  { keys: '```a↓```b↑x', outline: 'pre(a)|p(x)|pre(b)', sent: '```\na\n```\n\nx\n\n```\nb\n```' },
  {
    keys: '```a⏎b↑↑x',
    outline: 'p(x)|pre(a⏎b)',
    sent: 'x\n\n```\na\nb\n```',
    browser: true,
  },
]

export const TABLES: ComposerScenario[] = [
  { keys: '|2x2| a⇥b⇥c⇥d', outline: 'table(tr(a|b)|tr(c|d))', sent: '| a  | b  |\n| :- | :- |\n| c  | d  |' },
  { keys: '|2x2| a⇥b⇥c⇥d⇥e', outline: 'table(tr(a|b)|tr(c|d)|tr(e|))', sent: '| a  | b  |\n| :- | :- |\n| c  | d  |\n| e  |    |' },
  { keys: '|2x2| ⌫x', outline: 'p(x)', sent: 'x' },
  { keys: '|2x2| a▣⌫x', outline: 'p(x)', sent: 'x' },
  { keys: '|2x2| a▣x', outline: 'p(x)', sent: 'x' },
  {
    keys: '|2x2| a↓↓x',
    outline: 'table(tr(a|)|tr(|))|p(x)',
    sent: '| a  |    |\n| :- | :- |\n|    |    |\n\nx',
    browser: true,
  },
  {
    keys: '|2x2| a↑x',
    outline: 'p(x)|table(tr(a|)|tr(|))',
    sent: 'x\n\n| a  |    |\n| :- | :- |\n|    |    |',
    browser: true,
  },
]

/** A deletion of formatted text ends the format. */
export const FORMAT_RESET: ComposerScenario[] = [
  { keys: '**a**▣⌫x', outline: 'p(x)', sent: 'x' },
  { keys: '~~a~~▣⌫x', outline: 'p(x)', sent: 'x' },
  { keys: '`a` b▣⌫x', outline: 'p(x)', sent: 'x' },
  { keys: '**a** b▣⌫**c**▣⌫x', outline: 'p(x)', sent: 'x' },
  {
    keys: 'a **b**←⌦x',
    outline: 'p(a x)',
    sent: 'a x',
    browser: true,
  },
]

export const COMPOSER_SCENARIOS: Record<string, ComposerScenario[]> = {
  'plain text': PLAIN_TEXT,
  'formats': FORMATS,
  'overlapping pairs': OVERLAPS,
  'escaped pairs': ESCAPED_PAIRS,
  'formats taken back': TAKEN_BACK,
  'needed escapes': NEEDED_ESCAPES,
  'lines': LINES,
  'lists': LISTS,
  'Backspace': BACKSPACE,
  'code blocks': CODE_BLOCKS,
  'tables': TABLES,
  'the end of a format': FORMAT_RESET,
}
