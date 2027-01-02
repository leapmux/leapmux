import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'bun:test'
import { fontCharacters } from './opentype-cmap.mjs'
import { blobId, consistencyErrors, dataStrings, formatCatalog, headings, languageErrors, loadSite, pageErrors, pageStates, parseCatalog, run, sharedErrors, sourceBody, stampPage, stringErrors } from './site-translations.mjs'

const ROOT = resolve(import.meta.dirname, '..')
const LIVE_GLOSSARY = Bun.YAML.parse(readFileSync(join(ROOT, 'site/translations/glossary.yaml'), 'utf8'))
const GLOSSARY = {
  product_terms: [
    {
      term: 'Hub',
      avoid: {
        ko: ['허브'],
        de: ['Knotenpunkt'],
      },
    },
    {
      term: 'workspace',
      avoid: {
        ko: ['워크스페이스'],
        de: ['Arbeitsbereich'],
      },
    },
    {
      term: 'Worker',
      avoid: {
        de: ['Arbeiter'],
      },
    },
    {
      term: 'tile',
      avoid: {
        ko: ['타일'],
        ja: ['タイル'],
      },
    },
  ],
  terms: [],
  system: [
    { en: 'System Settings', ko: '시스템 설정' },
  ],
  phrases: [],
  register: LIVE_GLOSSARY.register,
}

const page = (body, fields = '') => `---\ntitle: "Tabs"\ndescription: "All about tabs."\ntype: docs\nweight: 3\n${fields}---\n\n${body}`
const errorsOf = (english, translated, language = 'ko') => pageErrors(page(english), page(translated), language, GLOSSARY)

describe('blobId', () => {
  it('gives the ID that Git gives the same file', () => {
    const file = 'site/content/docs/_index.md'
    const git = spawnSync('git', ['hash-object', file], { cwd: ROOT, encoding: 'utf8' }).stdout.trim()
    expect(blobId(readFileSync(join(ROOT, file), 'utf8'))).toBe(git)
  })
})

describe('headings', () => {
  it('gives each heading the anchor of Hugo, with a number for a repeated text', () => {
    expect(headings('## Close & open\n### Close & open\n```sh\n# no heading\n```\n## Named {#other}').map(({ level, anchor }) => [level, anchor]))
      .toEqual([
        [2, 'close--open'],
        [3, 'close--open-1'],
        [2, 'other'],
      ])
  })
})

describe('sourceBody', () => {
  it('states each anchor, removes the tips, and leaves code alone', () => {
    const body = '## Open a tab\n\n{{< tip-of-the-day >}}\nA tip.\n{{< /tip-of-the-day >}}\n\nText.\n\n```sh\n## a comment\n```\n\n## Open a tab\n'
    expect(sourceBody(body)).toBe('## Open a tab {#open-a-tab}\n\nText.\n\n```sh\n## a comment\n```\n\n## Open a tab {#open-a-tab-1}\n')
  })
})

describe('pageErrors', () => {
  it('accepts a faithful translation, with its words in another order', () => {
    const english = '## Open it\n\nClick **New Agent** and run `leapmux up` in a workspace. See [Tabs](/docs/tabs/).\n\n- One\n- Two\n\n```sh\n# Start it\nleapmux up\n```\n'
    const korean = '## 열기 {#open-it}\n\nworkspace에서 `leapmux up`을 실행하고 **New Agent**(새 에이전트)를 클릭합니다. [탭](/docs/tabs/)을 참고하세요.\n\n- 하나\n- 둘\n\n```sh\n# 시작하기\nleapmux up\n```\n'
    expect(errorsOf(english, korean)).toEqual([])
  })

  it('reports each kind of difference', () => {
    const cases = [
      ['## Open it', '## 열기', /heading 1 must be "## \{#open-it\}"/],
      ['## A\n\n## B', '## 가 {#a}', /heading 2 must be/],
      ['Click **Send**.', '**보내기**를 클릭합니다.', /UI label in bold missing.*"Send"/],
      ['Run `leapmux up`.', '`leapmux start`를 실행합니다.', /code missing.*leapmux up/],
      ['See [Tabs](/docs/tabs/).', '[탭](/ko/docs/tabs/)을 참고하세요.', /link target missing.*"\/docs\/tabs\/"/],
      ['A\n\nB', '가', /1 blocks of text, and English has 2/],
      ['- A\n- B', '- 가', /1 list items, and English has 2/],
      ['| A |\n| --- |\n| B |', '| 가 |\n| --- |', /2 table rows, and English has 3/],
      ['```sh\nleapmux up <worker>\n```', '```sh\nleapmux up <작업자>\n```', /code block 1 differs in line 1/],
      ['```sh\na\n```', '```bash\na\n```', /code block 1 has another language/],
      ['{{< screenshot src="a" alt="A" >}}', '{{< screenshot src="b" alt="가" >}}', /shortcode missing.*src=/],
      ['The Hub starts.', '허브가 시작합니다.', /write "Hub", not "허브"/],
      ['The Hub starts.', '서버가 시작합니다.', /the product term "Hub" must stay in English/],
      ['Text.', '{{< tip-of-the-day >}}\n팁\n{{< /tip-of-the-day >}}\n\n글.', /holds no tip-of-the-day/],
    ]
    for (const [english, korean, error] of cases)
      expect(errorsOf(english, korean).join('\n'), korean).toMatch(error)
  })

  it('accepts a translated caption, a translated diagram label, and a missing tip', () => {
    expect(errorsOf(
      '{{< tip-of-the-day >}}\nTip.\n{{< /tip-of-the-day >}}\n\n{{< screenshot src="a" alt="A tab" >}}\n\n```mermaid\nflowchart LR\n  A["One"]\n```',
      '{{< screenshot src="a" alt="탭" >}}\n\n```mermaid\nflowchart LR\n  A["하나"]\n```',
    )).toEqual([])
  })

  it('leaves a lead-in and an emphasized word to the translator', () => {
    expect(errorsOf('**A provider,** such as this one.', '이와 같은 **제공자,**')).toEqual([])
    expect(errorsOf('**Worker:** It runs.', '**Worker：**\\ 运行。', 'zh-cn')).toEqual([])
    expect(errorsOf('**On a phone:** Tap it, **not** twice.', '**휴대폰에서:** 두 번 **말고** 누릅니다.')).toEqual([])
  })

  it('finds bold text that Markdown does not close beside a letter', () => {
    const errors = korean => errorsOf('Click **New Agent…** and `**/*.md`.', korean).filter(error => error.includes('does not render'))
    expect(errors('**New Agent…**를 클릭하고 `**/*.md`')).toEqual(['Markdown does not render the bold text **New Agent…**. Write "\\ " between it and the letter beside it'])
    expect(errors('**New Agent…**\\ 를 클릭하고 `**/*.md`')).toEqual([])
    expect(errorsOf('Click **Send**.', '**Send**를 클릭합니다.')).toEqual([])
  })

  it('finds a word in a language without spaces', () => {
    expect(errorsOf('Host a Hub in a workspace.', '自分のサーバーでHubをworkspaceに置きます。', 'ja')).toEqual([])
    expect(errorsOf('A tile.', 'スタイルとtileです。', 'ja')).toEqual([])
    expect(errorsOf('A tile.', '스타일과 tile입니다.')).toEqual([])
    expect(errorsOf('A tile.', '이 타일은 tile입니다.').join(',')).toMatch(/not "타일"/)
    expect(errorsOf('A tile.', 'そのタイルとtileです。', 'ja').join(',')).toMatch(/not "タイル"/)
  })

  it('tells a label at the start of a line from the bold start of a sentence', () => {
    expect(errorsOf('- **An administrator** can do it.\n- **Stable releases** have a tag.', '- **관리자**는 할 수 있습니다.\n- **안정 버전**에는 태그가 있습니다.')).toEqual([])
    expect(errorsOf('- **Create New Worktree** makes one.', '- **새 worktree 만들기**는 하나를 만듭니다.').join(',')).toMatch(/missing.*Create New Worktree/)
  })

  it('keeps a text of the app that the page quotes or puts into a table cell', () => {
    const english = 'The start fails with "No agents available".\n\n| Action | Key |\n| --- | --- |\n| Split Tile Vertically | None |'
    const korean = (quote, cell) => `"${quote}" 오류로 시작에 실패합니다.\n\n| 동작 | 키 |\n| --- | --- |\n| ${cell} | 없음 |`
    expect(errorsOf(english, korean('No agents available', 'Split Tile Vertically (tile을 좌우로 나누기)'))).toEqual([])
    expect(errorsOf(english, korean('사용 가능한 에이전트 없음', 'tile 나누기')).join(',')).toMatch(/must stay in English.*"Split Tile Vertically", "No agents available"/)
  })

  it('finds a label that the translation moves to the start of a line', () => {
    expect(errorsOf('Turn on **When you close the window**.', '**When you close the window**를 켭니다.')).toEqual([])
  })

  it('takes a German noun for no label, and accepts its dative plural', () => {
    expect(errorsOf('A **workspace** holds tabs.', 'Ein **Workspace** enthält Tabs.', 'de')).toEqual([])
    expect(errorsOf('A **workspace** has a **Close** button.', 'Ein **Workspace** hat **Schließen**.', 'de').join(',')).toMatch(/missing.*"Close"/)
    expect(errorsOf('A **workspace** holds tabs.', 'Ein **Workspace** enthält **Tabs**.', 'de').join(',')).toMatch(/2 bold phrases, and English has 1/)
    expect(errorsOf('With the Workers.', 'Mit den Workern.', 'de')).toEqual([])
  })

  it('finds an avoided form as a whole word only', () => {
    expect(errorsOf('Edit the Worker.', 'Der Bearbeiter ändert den Worker.', 'de')).toEqual([])
    expect(errorsOf('Edit the Worker.', 'Der Arbeiter Worker.', 'de').join(',')).toMatch(/not "Arbeiter"/)
  })

  it('requires the name that the operating system shows, but not inside a button of the app', () => {
    expect(errorsOf('Open System Settings.', '시스템 설정(System Settings)을 여세요.')).toEqual([])
    expect(errorsOf('Open System Settings.', 'System Settings를 여세요.')).toEqual(['the operating system shows "System Settings" as "시스템 설정"'])
    expect(errorsOf('Click **Open System Settings**.', '**Open System Settings**를 클릭하세요.')).toEqual([])
  })

  it('finds a capital letter of a product term at the start of a sentence in a language without capital letters', () => {
    const english = 'It opens. The workspace holds tabs.\n\n## Workspace'
    expect(errorsOf(english, '열립니다. workspace에 탭이 있습니다.\n\n## Workspace {#workspace}')).toEqual([])
    expect(errorsOf(english, '열립니다. Workspace에 탭이 있습니다.\n\n## Workspace {#workspace}')).toEqual(['"workspace" keeps its small letter at the start of a sentence'])
    expect(errorsOf('Text.\n\nThe workspace.', 'Text.\n\nWorkspace입니다.').join(',')).toMatch(/small letter/)
    expect(errorsOf(english, 'Er öffnet. Workspace.\n\n## Workspace {#workspace}', 'de')).toEqual([])
  })

  it('does not take the anchor of a heading for a word', () => {
    const glossary = {
      ...GLOSSARY,
      terms: [
        {
          'en': 'email',
          'pt-br': 'e-mail',
          'avoid': {
            'pt-br': ['email'],
          },
        },
      ],
    }
    expect(pageErrors(page('## Email settings'), page('## Configurações de e-mail {#email-settings}'), 'pt-br', glossary)).toEqual([])
  })

  it('finds an avoided form of an ordinary term', () => {
    const glossary = {
      ...GLOSSARY,
      terms: [
        {
          en: 'key file',
          es: 'archivo de claves',
          avoid: {
            es: ['archivo de clave'],
          },
        },
      ],
    }
    const errors = translated => pageErrors(page('Keep the key file.'), page(translated), 'es', glossary)
    expect(errors('Guarde el archivo de claves.')).toEqual([])
    expect(errors('Guarde el archivo de clave.')).toEqual(['write "archivo de claves", not "archivo de clave"'])
    // A label and a quoted text of the app stay in English, also with such a word.
    const email = {
      ...GLOSSARY,
      terms: [
        {
          en: 'email',
          es: 'correo',
          avoid: {
            es: ['email'],
          },
        },
      ],
    }
    const message = 'The screen "Verify Your Email" shows **Change Email**.'
    expect(pageErrors(page(message), page('La pantalla “Verify Your Email” muestra **Change Email**.'), 'es', email)).toEqual([])
    const picture = quoted => `{{< screenshot src="x" alt="${quoted}" >}}`
    expect(pageErrors(page(picture('The page “Your Email” of the app')), page(picture('La página “Your Email” de la aplicación')), 'es', email)).toEqual([])
    expect(pageErrors(page('| Read your email address. |'), page('| Read your email address. (Leer su correo.) |'), 'es', email)).toEqual([])
    expect(pageErrors(page('Send an email.'), page('Envíe un email.'), 'es', email)).toEqual(['write "correo", not "email"'])
  })

  it('leaves the spaces of a label of the operating system as they are', () => {
    const glossary = { ...GLOSSARY, system: [{ 'en': 'Choose Apps', 'zh-cn': '选取App' }] }
    const errors = chinese => pageErrors(page('Click Choose Apps for the app.'), page(chinese), 'zh-cn', glossary)
    expect(errors('为该 App 点击“选取App”（Choose Apps）。')).toEqual([])
    expect(errors('为该App 点击“选取App”（Choose Apps）。')).toEqual([expect.stringContaining('directly beside a Chinese character')])
  })

  it('lets a prompt to an agent use the casual form, and no other text', () => {
    const errors = (english, german) => pageErrors(page(english), page(german), 'de', GLOSSARY)
    const prompt = (label, text) => `{{< copy-prompt label="${label}" >}}\n${text}\n{{< /copy-prompt >}}`
    const tone = expect.stringContaining('breaks the style of the language: do not write du')
    // The reader writes this text to an agent: in a `copy-prompt`, or quoted in a sentence.
    expect(errors(prompt('Ask', 'Read it.'), prompt('Fragen', 'Lies es.'))).toEqual([])
    expect(errors('Send “Go on.”', 'Senden Sie „Mach weiter, wo du aufgehört hast.“')).toEqual([])
    // The label of the prompt and the text around it speak to the reader, also between two prompts.
    expect(errors(prompt('Ask', 'Read it.'), prompt('Lies es', 'Lies es.'))).toEqual([tone])
    expect(errors(`${prompt('Ask', 'Read it.')}\n\nStart it.`, `${prompt('Fragen', 'Lies es.')}\n\nStarte es.`)).toEqual([tone])
    const twice = (label, text, between) => `${prompt(label, text)}\n\n${between}\n\n${prompt(label, text)}`
    expect(errors(twice('Ask', 'Read it.', 'Start it.'), twice('Fragen', 'Lies es.', 'Starten Sie es.'))).toEqual([])
    expect(errors(twice('Ask', 'Read it.', 'Start it.'), twice('Fragen', 'Lies es.', 'Starte es.'))).toEqual([tone])
    // The other rules of the tone hold for a prompt too.
    expect(errors('Start “the agents”.', 'Starten Sie „die Agenten“.')).toEqual([
      expect.stringContaining('do not write Agenten'),
    ])
  })

  it('wants a space between Chinese and a number or a Latin letter', () => {
    for (const language of ['zh-cn', 'zh-tw']) {
      const errors = text => pageErrors(page('Text.'), page(text), language, GLOSSARY).filter(error => error.includes('style of the language'))
      // A full-width mark needs no space, and code is no Latin text of the sentence.
      for (const text of ['在 3 台 Mac 上，用 `leapmux`命令。', '（Hub）、Worker。', '安装 [Hub](/a/) 之后，[安装](/a/)它。'])
        expect(errors(text), `${language}: ${text}`).toEqual([])
      for (const text of [
        '在3 台机器上。',
        '共 3台机器。',
        '一台Mac。',
        '用 Mac工作。',
        '安装[Hub](/a/)。',
        '[安装 Hub](/a/)之后。',
      ])
        expect(errors(text).join(','), `${language}: ${text}`).toMatch(/put a space between them/)
    }
  })

  it('wants a no-break space before a high mark in French', () => {
    const errors = text => pageErrors(page('Text.'), page(text), 'fr', GLOSSARY).filter(error => error.includes('style of the language'))
    for (const text of [
      'Exécutez-le\u00A0: «\u00A0oui\u00A0».',
      'Exécutez `a ; b`\u00A0: à 10:30, 50\u00A0% est fait.',
      '| Oui |\n| :--- |\n| Non |',
    ])
      expect(errors(text), text).toEqual([])
    for (const text of [
      'Exécutez-le : maintenant.',
      'Exécutez `a` : maintenant.',
      'Consultez [la page](/a/) : elle aide.',
      'Est-ce fini ?',
      'Il reste 50 %.',
      '« oui\u00A0»',
      '«\u00A0oui ».',
    ])
      expect(errors(text).join(','), text).toMatch(/no-break space/)
  })

  it('uses 새로고침하다 instead of 새로 고치다 in Korean', () => {
    const errors = text => pageErrors(page('Reload the page.'), page(text), 'ko', GLOSSARY).filter(error => error.includes('style of the language'))
    for (const text of [
      '페이지를 새로고침하세요.',
      '새로고침 버튼을 클릭하세요.',
      '새로고침하지 않아도 변경 사항이 표시됩니다.',
    ])
      expect(errors(text), text).toEqual([])
    for (const text of [
      '페이지를 새로 고치세요.',
      '새로 고침 버튼을 클릭하세요.',
      '페이지를 새로 고쳐도 유지됩니다.',
      '페이지를 새로 고칠 때까지만 보관합니다.',
      '파일을 새로 고칩니다.',
    ])
      expect(errors(text).join(','), text).toMatch(/새로고침하다/)
  })

  it('recognizes a bilingual definition even when the term contains another product term', () => {
    const errors = translated => pageErrors(page('Artifact group'), page(translated), 'es', LIVE_GLOSSARY)
    expect(errors('Artifact group (grupo de artefactos)')).toEqual([])
    expect(errors('grupo de artefactos（artifact group）')).toEqual([])
    expect(errors('Artifact group (grupo de artefactos) y otro artifact.')).toEqual(['write "artefacto", not "artifact"'])
    expect(errors('Artifact group (grupo)')).toContain('write "grupo de artefactos", not "artifact group"')
  })

  it('wants the form of the language for a product term that has one, and else the English word', () => {
    const glossary = {
      ...GLOSSARY,
      product_terms: [
        {
          term: 'workspace',
          ko: '워크스페이스',
          fr: 'espace de travail',
          avoid: {
            ko: ['작업 공간'],
          },
        },
      ],
    }
    const errors = (english, translated, language = 'ko') => pageErrors(page(english), page(translated), language, glossary)
    expect(errors('Open a workspace.', '워크스페이스를 여세요.')).toEqual([])
    expect(errors('Open a workspace.', 'workspace를 여세요.')).toEqual(['write "워크스페이스", not "workspace"'])
    expect(errors('Workspaces hold tabs.', 'Workspaces에 탭이 있습니다.')).toEqual(['write "워크스페이스", not "workspace"'])
    expect(errors('Open a workspace.', '작업 공간을 여세요.')).toEqual(['write "워크스페이스", not "작업 공간"'])
    expect(errors('Open the workspaces.', 'Ouvrez les espaces de travail.', 'fr')).toEqual([])
    expect(errors('Open the workspaces.', 'Ouvrez les workspaces.', 'fr')).toEqual(['write "espace de travail", not "workspace"'])
    // A language without a form keeps the English word.
    expect(errors('Open a workspace.', 'Öffnen Sie einen Workspace.', 'de')).toEqual([])
    expect(errors('Open a workspace.', 'Öffnen Sie einen Arbeitsbereich.', 'de')).toEqual(['the product term "workspace" must stay in English'])
    // A label, code, and a quoted text of the app stay in English.
    expect(errors('Click **New Workspace** or run `leapmux workspace`.', '**New Workspace**를 클릭하거나 `leapmux workspace`를 실행하세요.')).toEqual([])
    expect(errors('It says "This workspace is archived."', '"This workspace is archived."라고 나옵니다.')).toEqual([])
    expect(errors('| Read your workspaces, and close them. |', '| Read your workspaces, and close them. (워크스페이스를 읽고 닫습니다.) |')).toEqual([])
    expect(errors('Turn on the Workspace Library of Git workspaces.', 'Git workspace의 Workspace Library를 켜세요.')).toEqual(['write "워크스페이스", not "workspace"'])
    expect(errors('Turn on the Workspace Library.', 'Workspace Library를 켜세요.')).toEqual([])
    // A label without bold, as in an alt text: English writes it with a capital letter in the middle of a sentence.
    expect(errors('The menu of the Workspaces section.', 'Workspaces 섹션의 메뉴입니다.')).toEqual([])
    expect(errors('The form Start a Workspace.', 'Start a Workspace 양식입니다.')).toEqual([])
    expect(errors('Image, Workspace, and Usage & Workspace are types.', 'Image, Workspace, Usage & Workspace 유형이 있습니다.')).toEqual([])
    expect(errors('The checkbox Pin workspace in this tab.', 'Pin workspace in this tab 확인란입니다.')).toEqual([])
    // A title has capital letters too, and is no label.
    expect(errors('## Close and Delete Workspaces', '## Workspace 닫기와 삭제 {#close-and-delete-workspaces}')).toEqual(['write "워크스페이스", not "workspace"'])
    // The pages that define the term put the two words side by side.
    expect(errors('A workspace holds tabs.', '워크스페이스(workspace)에 탭이 있습니다.')).toEqual([])
    expect(errors('A workspace holds tabs.', 'Un espace de travail (workspace) contient des onglets.', 'fr')).toEqual([])
    expect(errors('## Workspace', '## Workspace(워크스페이스) {#workspace}')).toEqual([])
  })

  it('compares the front matter, and limits the description', () => {
    const long = '가'.repeat(161)
    const translated = page('Text.').replace('weight: 3', 'weight: 4').replace('"All about tabs."', `"${long}"`).replace('type: docs\n', '')
    expect(pageErrors(page('Text.'), translated, 'ko', GLOSSARY)).toEqual([
      'front matter field missing or used less often than in English: "type"',
      'the front matter field "weight" must be the same as in English',
      'the description has 161 characters, and at most 160 are allowed',
    ])
  })
})

describe('the formal tone', () => {
  const formalTexts = {
    'ko': '아니요. 탭을 클릭하세요. 창이 열립니다. 확인이 필요합니다.',
    'ja': 'タブをクリックしてください。ウィンドウが開きます。変更しました。保存しません。設定できるでしょう。',
    'zh-cn': '请打开您的设置。',
    'zh-tw': '請開啟您的設定。用戶端可以執行。',
    'es': 'Haga clic y abra su cuenta. LeapMux instala el Worker, y el formulario abre una pestaña.',
    'pt-br': 'Clique e abra o arquivo do usuário.',
    'fr': 'Cliquez et ouvrez votre compte. Le bouton est actif.',
    'de': 'Klicken Sie und öffnen Sie Ihr Konto. Der Worker startet mit 1 GiB in LEAPMUX_DIR. Siehe auch: Wie öffne ich einen Pull Request?',
  }
  const wrongTexts = [
    ['ko', '탭을 클릭해요.'],
    ['ko', '창이 열린다.'],
    ['ja', 'ウィンドウが開く。'],
    ['ja', '安全である。'],
    ['ja', '変更した。'],
    ['ja', '保存しない。'],
    ['zh-cn', '打开你的设置。'],
    ['zh-tw', '開啟你的設定。'],
    ['zh-tw', '連線到服務器。'],
    ['es', 'Haz clic.'],
    ['es', 'Puedes cerrar tu cuenta.'],
    ['pt-br', 'Abra o ficheiro.'],
    ['pt-br', 'Abra a tua conta.'],
    ['fr', 'Ouvre ton compte.'],
    ['fr', 'Ce bouton t’aide.'],
    ['de', 'Klicke auf die Taste.'],
    ['de', 'Öffne dein Konto.'],
    ['de', 'Erstelle einen Branch.'],
    ['de', 'Die Agenten arbeiten.'],
  ]
  const toneErrors = (text, language) => errorsOf('Text.', text, language).filter(error => error.includes('style of the language'))

  it('accepts formal text in each language', () => {
    for (const [language, text] of Object.entries(formalTexts))
      expect(toneErrors(text, language), language).toEqual([])
  })

  it('rejects each casual or wrong form', () => {
    for (const [language, text] of wrongTexts)
      expect(toneErrors(text, language), text).toHaveLength(1)
  })

  it('leaves a label of the app alone', () => {
    expect(errorsOf('Click **Open Dir**.', 'Klicken Sie auf **Open Dir**.', 'de')).toEqual([])
  })
})

describe('stringErrors', () => {
  it('keeps the placeholders, the brackets, the lines, and the code', () => {
    const errors = (english, translated) => stringErrors(english, translated, 'ko', GLOSSARY)
    expect(errors('{count} of {total}', '{total}개 중 {count}개')).toEqual([])
    expect(errors('{count} of {total}', '{count}개').join(',')).toMatch(/placeholder missing.*\{total\}/)
    expect(errors('Follow the [quick start].', '빠른 시작을 따르세요.').join(',')).toMatch(/brackets differ/)
    expect(errors('One\nTwo', '하나').join(',')).toMatch(/same number of lines/)
    expect(errors('Copy', ' ').join(',')).toMatch(/empty/)
    expect(errors('January 2, 2006', '2006년 1월 2일')).toEqual([])
    expect(errors('January 2, 2006', '2 de January de 2006')).toEqual([])
    expect(errors('January 2, 2006', '2 de enero de 2006').join(',')).toMatch(/date layout/)
    expect(errors('Copy', '{{ .x }}').join(',')).toMatch(/template/)
  })

  it('lets a text that is a prompt use the casual form', () => {
    expect(stringErrors('Read it.', 'Lies es.', 'de', GLOSSARY).join(',')).toMatch(/do not write du/)
    expect(stringErrors('Read it.', 'Lies es.', 'de', GLOSSARY, { isPrompt: true })).toEqual([])
  })
})

describe('the catalog', () => {
  it('keeps each text through a write and a read, in the order of the sources', () => {
    const strings = new Map([
      ['B "quoted"\nline', 'data/home.yaml'],
      ['A: # b', 'hugo.yaml'],
    ])
    const entries = new Map([
      ['A: # b', '가'],
      ['B "quoted"\nline', '나\\n'],
      ['gone', '다'],
    ])
    const text = formatCatalog(strings, entries)
    expect([
      ...parseCatalog(text),
    ]).toEqual([
      ['B "quoted"\nline', '나\\n'],
      ['A: # b', '가'],
    ])
    expect(Bun.YAML.parse(text)).toEqual({ 'B "quoted"\nline': '나\\n', 'A: # b': '가' })
  })

  it('rejects a line that belongs to no entry', () => {
    expect(() => parseCatalog('? "A"\n: "가"\n"B": "나"\n')).toThrow(/belongs to none: "B"/)
  })
})

describe('dataStrings', () => {
  it('takes the strings below a selected key only', () => {
    expect(dataStrings({
      key: 'x',
      title: 'A',
      items: [
        {
          cells: ['B', 'C'],
          href: '/d/',
        },
      ],
      n: 3,
    }, new Set(['title', 'cells']))).toEqual(['A', 'B', 'C'])
  })
})

describe('stampPage', () => {
  it('adds or replaces the blob, and changes nothing else', () => {
    const once = stampPage('---\ntitle: "A"\n---\n\nsource_blob: text\n', 'one')
    expect(once).toBe('---\ntitle: "A"\nsource_blob: one\n---\n\nsource_blob: text\n')
    expect(stampPage(once, 'two')).toBe('---\ntitle: "A"\nsource_blob: two\n---\n\nsource_blob: text\n')
  })
})

describe('fontCharacters', () => {
  it('reads the scripts that each card font must hold', () => {
    const holds = (name, text) => {
      const characters = fontCharacters(readFileSync(join(ROOT, 'site/assets/fonts', name)))
      return [...text].every(character => characters.has(character.codePointAt(0)))
    }
    expect(holds('Inter-Bold.ttf', 'Größe ação Été ñ')).toBe(true)
    expect(holds('Inter-Bold.ttf', '한')).toBe(false)
    expect(holds('NotoSansKR-Bold-subset.otf', '연결하기 Worker & SSH')).toBe(true)
    expect(holds('NotoSansJP-Bold-subset.otf', '別のマシン「ー」。SSH')).toBe(true)
    expect(holds('NotoSansSC-Bold-subset.otf', '访问另一台机器：SSH')).toBe(true)
    expect(holds('NotoSansTC-Bold-subset.otf', '連線到另一台機器：SSH')).toBe(true)
  })
})

describe('the site of this repository', () => {
  const site = loadSite()

  it('has a complete glossary, exemptions that match pages, and a complete list of script texts', () => {
    expect(sharedErrors(site)).toEqual([])
  })

  it('finds the texts of the layouts, the configuration, the data, and the matrix', () => {
    const texts = [
      'Page not found',
      'Set up {agent}',
      site.config.params.tagline,
      'Latest updates',
      'Popular searches',
      '{agent} in LeapMux',
    ]
    for (const text of texts)
      expect(site.strings.has(text), text).toBe(true)
    expect(site.strings.has('/docs/')).toBe(false)
  })

  it('knows the prompt of the landing page as a prompt', () => {
    const { prompt } = Bun.YAML.parse(readFileSync(join(site.site, 'data/home.yaml'), 'utf8'))
    expect(site.prompts.has(prompt.text)).toBe(true)
    expect(site.strings.has(prompt.text)).toBe(true)
  })

  it('lists English first, and then the languages by their own names', () => {
    const byWeight = Object.entries(site.config.languages).sort(([, a], [, b]) => a.weight - b.weight)
    expect(byWeight.map(([language]) => language)).toEqual(['en', ...site.languages])
    expect(byWeight.map(([, { weight }]) => weight)).toEqual(byWeight.map((_, index) => index + 1))
    const labels = byWeight.slice(1).map(([, { label }]) => label)
    expect(labels).toEqual(labels.toSorted(new Intl.Collator('en').compare))
  })

  it('gives every language its own label, locale, and pages directory', () => {
    const mounts = site.config.module.mounts.filter(({ source }) => source.startsWith('translations/'))
    expect(mounts.map(({ sites }) => sites.matrix.languages[0])).toEqual(site.languages)
    expect(mounts.map(({ source }) => source)).toEqual(site.languages.map(language => `translations/${language}`))
  })

  it('has a CI job that no other job needs', () => {
    const { jobs } = Bun.YAML.parse(readFileSync(join(ROOT, '.github/workflows/ci.yaml'), 'utf8'))
    expect(jobs['site-translations'].steps.at(-1).run).toBe('task test-site')
    expect(Object.values(jobs).flatMap(job => job.needs ?? [])).not.toContain('site-translations')
  })
})

describe('the commands', () => {
  let root
  const write = (path, text) => {
    mkdirSync(dirname(join(root, path)), { recursive: true })
    writeFileSync(join(root, path), text)
  }
  const command = (...args) => run(args, loadSite(root))

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'site-translations-'))
    write('site/hugo.yaml', `defaultContentLanguage: en
languages: {en: {}, ko: {}, de: {disabled: true}}
menu: {main: [{name: Docs, identifier: Docs}, {name: Search}]}
params: {tagline: Run agents., description: Run agents., card_font: fonts/font.ttf, durations: {}, page: {contextMenu: {links: []}}}
`)
    write('site/translations/english-only.yaml', 'pages:\n  - {path: docs/commands/, reason: generated}\nstrings: [macOS]\n')
    write('site/translations/glossary.yaml', 'product_terms: []\nterms: []\nsystem: []\nphrases: [{en: Related, ko: 관련 문서, de: Verwandte Seiten}, {en: What to do, ko: 조치, de: Was zu tun ist}]\nregister: {ko: [], de: []}\n')
    for (const name of [
      'home',
      'footer',
      'download',
      'agent_command_notes',
      'agent_notes',
      'changelog',
      'script_text',
    ]) {
      write(`site/data/${name}.yaml`, name === 'home'
        ? 'hero: {headline: Mux.}\n'
        : name === 'script_text'
          ? '[]\n'
          : '{}\n')
    }
    write('site/data/compare.yaml', 'tools: []\nleapmux: {kind: A workspace, license: Source-available}\nrows: []\n')
    write('frontend/tests/e2e/feature-matrix/features.json', '{"groups":[],"features":[]}')
    write('frontend/tests/e2e/feature-matrix/checklist.json', '{"supportStates":[],"providerGroups":[],"cells":{}}')
    mkdirSync(join(root, 'site/assets/fonts'), { recursive: true })
    writeFileSync(join(root, 'site/assets/fonts/font.ttf'), readFileSync(join(ROOT, 'site/assets/fonts/NotoSansKR-Bold-subset.otf')))
    write('site/content/docs/tabs.md', page('## Open\n\nText.\n'))
    write('site/content/docs/commands/a.md', page('Generated.\n'))
  })

  afterEach(() => rmSync(root, { recursive: true, force: true }))

  it('reports a missing page and each missing text, and skips an exempt page and a disabled language', () => {
    const { out, status } = command('check')
    expect(status).toBe(1)
    expect(out).toContain('site/translations/ko/docs/tabs.md: the page has no translation')
    expect(out).toContain('site/i18n/ko.yaml: "Docs" has no translation (hugo.yaml)')
    expect(out).not.toContain('commands')
    expect(out).not.toContain('/de')
  })

  it('lets a text of the catalog use the casual form only when a page has it as a prompt', () => {
    write('site/translations/glossary.yaml', 'product_terms: []\nterms: []\nsystem: []\nphrases: []\nregister: {ko: [{not: casual, pattern: 해줘, prompts: true}], de: []}\n')
    write('site/content/docs/tabs.md', page('{{< copy-prompt label="Ask" >}}\nMux.\n{{< /copy-prompt >}}\n'))
    const add = (texts) => {
      write('new.json', JSON.stringify(texts))
      return command('add-strings', 'ko', join(root, 'new.json'))
    }
    expect(add({ 'Mux.': '해줘' })).toEqual({ out: '1 texts added to site/i18n/ko.yaml.', status: 0 })
    expect(add({ 'Run agents.': '해줘' })).toEqual({
      out: expect.stringContaining('do not write casual'),
      status: 1,
    })
    expect(command('check', 'ko').out).not.toContain('do not write casual')
    // Without the prompt on a page, the same text speaks to the reader.
    write('site/content/docs/tabs.md', page('Text.\n'))
    expect(command('check', 'ko').out).toContain('site/i18n/ko.yaml: "Mux.": "해줘" breaks the style of the language: do not write casual')
  })

  it('leads from an empty language to a passing check, and notices each later change', () => {
    const source = command('source', 'docs/tabs.md').out
    expect(source).toContain('## Open {#open}')
    write('site/translations/ko/docs/tabs.md', source.replace('"Tabs"', '"탭"').replace('## Open ', '## 열기 ').replace('Text.', '글.'))
    expect(command('stamp', 'ko', 'docs/tabs.md').status).toBe(0)
    expect(command('check', 'ko', 'docs/tabs.md')).toEqual({ out: '1 pages match English.', status: 0 })
    const strings = JSON.parse(command('strings', 'ko').out)
    expect(Object.keys(strings)).toEqual([
      'Docs',
      'Run agents.',
      'Mux.',
      'A workspace',
      'Source-available',
    ])
    write('new.json', JSON.stringify(Object.fromEntries(Object.keys(strings).map(text => [text, '가']))))
    expect(command('add-strings', 'ko', join(root, 'new.json')).status).toBe(0)
    expect(command('check')).toEqual({ out: '1 languages match English: ko.', status: 0 })

    write('site/content/docs/tabs.md', page('## Open\n\nNew text.\n'))
    expect(pageStates(loadSite(root), 'ko')[0].state).toBe('stale')
    expect(command('check').out).toContain('the English page changed after this translation')
    expect(command('todo', 'ko').out).toBe('0 missing pages\n1 stale pages\n  docs/tabs.md\n0 texts without a translation')
  })

  it('refuses to record a page or a text with an error, and writes nothing', () => {
    const bad = page('## 열기\n\n글.\n')
    write('site/translations/ko/docs/tabs.md', bad)
    expect(command('check', 'ko', 'docs/tabs.md').status).toBe(1)
    expect(command('stamp', 'ko', 'docs/tabs.md').status).toBe(1)
    expect(readFileSync(join(root, 'site/translations/ko/docs/tabs.md'), 'utf8')).toBe(bad)
    write('new.json', '{"No such text": "가"}')
    expect(command('add-strings', 'ko', join(root, 'new.json')).out).toContain('this is no English text of the site')
  })

  it('reports a translation without an English page, and a title that the card font cannot draw', () => {
    write('site/translations/ko/docs/old.md', page('글.\n'))
    write('site/translations/ko/docs/tabs.md', page('## 열기 {#open}\n\n글.\n').replace('"Tabs"', '"탭 🚀"'))
    const errors = languageErrors(loadSite(root), 'ko').map(({ file, message }) => `${file}: ${message}`)
    expect(errors).toContain('site/translations/ko/docs/old.md: no English page needs this translation (it moved, or english-only.yaml lists it)')
    expect(errors).toContain('site/assets/fonts/font.ttf: the font lacks "🚀" of the title "탭 🚀"')
  })

  it('reports the same English in two translations, and a link without the title of its page', () => {
    const write2 = (name, title, english, korean) => {
      write(`site/content/docs/${name}.md`, page(english).replace('"Tabs"', `"${title[0]}"`))
      write(`site/translations/ko/docs/${name}.md`, page(korean).replace('"Tabs"', `"${title[1]}"`))
    }
    write2('a', ['A', '가'], '## Related\n\nYou need:\n', '## 관련 문서 {#related}\n\n준비물은 다음과 같습니다.\n')
    write2('b', ['B', '나'], '## Related\n\nYou need:\n\nSee [A](/docs/a/).\n', '## 관련 자료 {#related}\n\n준비물은 다음과 같습니다.\n\n[가 페이지](/docs/a/)를 참고하세요.\n')
    write2('f', ['F', '바'], '## Open it\n\nSee [Open it](#open-it).\n\n## CLI\n\nSee [CLI](#cli).\n', '## 열기 {#open-it}\n\n[열기](#open-it)를 참고하세요.\n\n## CLI 명령 {#cli}\n\n[cli 명령](#cli)을 참고하세요.\n')
    write2('g', ['G2', '사'], 'See [Open it](/docs/f/#open-it), or [open](/docs/f/#open-it).\n', '[여는 방법](/docs/f/#open-it)이나 [열기 방법](/docs/f/#open-it)을 참고하세요.\n')
    write2('glossary', ['G', '용어집'], '## Related\n', '## Related(관련 문서) {#related}\n')
    write2('c', ['C', '다'], 'You need:\n', '필요한 것은 다음과 같습니다.\n')
    const table = (first, second) => `| ${first} | ${second} |\n| :--- | --- |\n| 1 | 2 |\n`
    write2('d', ['D', '라'], `${table('Cause', 'What to do')}\n${table('Result', 'What to do')}`, `${table('원인', '조치')}\n${table('결과', '조치')}`)
    write2('e', ['E', '마'], table('Reason', 'What to do'), table('이유', '할 일'))
    expect(command('check', 'ko', 'docs/b.md').out).toContain('"## Related" is "## 관련 문서"')
    expect(command('check', 'ko', 'docs/a.md').status).toBe(0)
    expect(consistencyErrors(loadSite(root), 'ko').map(({ file, message }) => `${file.split('/').at(-1)}: ${message}`)).toEqual([
      'b.md: "## Related" is "## 관련 문서" on the other pages, and "## 관련 자료" here',
      'c.md: "You need:" is "준비물은 다음과 같습니다." on the other pages, and "필요한 것은 다음과 같습니다." here',
      'e.md: "| What to do |" is "| 조치 |" on the other pages, and "| 할 일 |" here',
      'b.md: the link to /docs/a/ must have the title of that page or section as its text: "가"',
      'g.md: the link to /docs/f/#open-it must have the title of that page or section as its text: "열기"',
    ])
  })

  it('shows the English change since the translation, and says when Git lost the old page', () => {
    spawnSync('git', ['init', '-q'], { cwd: root })
    const blob = spawnSync('git', ['hash-object', '-w', '--stdin'], {
      cwd: root,
      input: page('## Open\n\nText.\n'),
      encoding: 'utf8',
    }).stdout.trim()
    write('site/translations/ko/docs/tabs.md', stampPage(page('## 열기 {#open}\n\n글.\n'), blob))
    write('site/content/docs/tabs.md', page('## Open\n\nNew text.\n'))
    expect(command('diff', 'ko', 'docs/tabs.md').out).toMatch(/-Text\.\n\+New text\./)
    expect(command('diff', 'ko', 'docs/tabs.md').out).toMatch(/The translation of the changed lines:\nsite.translations.ko.docs.tabs\.md:\d+: 글\./)
    write('site/translations/ko/docs/tabs.md', stampPage(page('## 열기 {#open}\n\n글.\n\n더.\n'), blob))
    expect(command('diff', 'ko', 'docs/tabs.md').out).toContain('another number of lines')
    write('site/translations/ko/docs/tabs.md', stampPage(page('## 열기 {#open}\n\n글.\n'), '0'.repeat(40)))
    expect(command('diff', 'ko', 'docs/tabs.md')).toMatchObject({
      status: 1,
      out: expect.stringContaining('Git has no blob'),
    })
  })

  it('lists each changed text with its English text for the reviewer of a rewrite', () => {
    // No hook and no signature of the developer's own configuration.
    const git = (...args) => expect(spawnSync('git', [
      '-c',
      'core.hooksPath=/dev/null',
      '-c',
      'commit.gpgsign=false',
      '-c',
      'user.name=Test',
      '-c',
      'user.email=test@example.com',
      ...args,
    ], { cwd: root }).status).toBe(0)
    const catalog = text => `? "Docs"\n: "${text}"\n`
    git('init', '-q')
    write('site/translations/ko/docs/tabs.md', stampPage(page('## 열기 {#open}\n\n글.\n'), 'one'))
    write('site/i18n/ko.yaml', catalog('문서'))
    git('add', '-A')
    git('commit', '-q', '-m', 'a')
    expect(command('changes', 'ko')).toEqual({ out: 'No text of ko differs from HEAD.', status: 0 })

    // The recorded blob is no text, so a stamp alone is no change.
    write('site/translations/ko/docs/tabs.md', stampPage(page('## 열기 {#open}\n\n새 글.\n'), 'two'))
    write('site/i18n/ko.yaml', catalog('설명서'))
    expect(command('changes', 'ko').out).toBe([
      '# site/i18n/ko.yaml',
      'EN:  Docs\nOLD: 문서\nNEW: 설명서',
      '# site/translations/ko/docs/tabs.md',
      'EN:  Text.\nOLD: 글.\nNEW: 새 글.',
      '2 texts of ko differ from HEAD.',
    ].join('\n\n'))
    git('add', '-A')
    git('commit', '-q', '-m', 'b')
    expect(command('changes', 'ko').out).toBe('No text of ko differs from HEAD.')
    expect(command('changes', 'ko', 'HEAD~1').out).toContain('2 texts of ko differ from HEAD~1.')

    // Without the same lines, no line has a sure partner, so the reviewer needs the whole page.
    write('site/translations/ko/docs/tabs.md', stampPage(page('## 열기 {#open}\n\n새 글.\n\n더.\n'), 'two'))
    expect(command('changes', 'ko').out).toContain('# site/translations/ko/docs/tabs.md\n\nThe lines do not match. Compare the whole page with `source docs/tabs.md`.')
    write('site/content/docs/new.md', page('Text.\n'))
    write('site/translations/ko/docs/new.md', page('글.\n'))
    expect(command('changes', 'ko').out).toContain('# site/translations/ko/docs/new.md\n\nThe page is new. Compare the whole page with `source docs/new.md`.')
    expect(command('changes', 'ko', 'nothing')).toEqual({ out: 'Git has no commit "nothing"', status: 2 })
  })

  describe('pairs', () => {
    const translate = (path, body) => write(`site/translations/ko/${path}`, stampPage(page(body), 'one'))

    beforeEach(() => {
      write('site/content/docs/tabs.md', page('## Open\n\nText.\n'))
      translate('docs/tabs.md', '## 열기 {#open}\n\n글.\n')
      write('site/i18n/ko.yaml', '# hugo.yaml\n? "Docs"\n: "문서"\n? "Run agents."\n: "Run agents."\n')
    })

    it('prints each English line with its translation and the line number of the translation', () => {
      expect(command('pairs', 'ko')).toEqual({
        out: [
          '# site/i18n/ko.yaml',
          'EN: Docs\nTR: 문서',
          'EN: Run agents.\nTR: Run agents.',
          '# site/translations/ko/docs/tabs.md',
          '2 EN: title: "Tabs"\n2 TR: title: "Tabs"',
          '3 EN: description: "All about tabs."\n3 TR: description: "All about tabs."',
          '9 EN: ## Open {#open}\n9 TR: ## 열기 {#open}',
          '11 EN: Text.\n11 TR: 글.',
          '6 texts of ko.',
        ].join('\n\n'),
        status: 0,
      })
    })

    it('prints only the pages that it gets, and no catalog', () => {
      write('site/content/docs/other.md', page('Other.\n'))
      translate('docs/other.md', '다른 글.\n')
      const { out } = command('pairs', 'ko', 'docs/other.md')
      expect(out).toContain('# site/translations/ko/docs/other.md')
      expect(out).toContain('EN: Other.\n')
      expect(out).not.toContain('i18n')
      expect(out).not.toContain('docs/tabs.md')
    })

    it('leaves out what no translator writes, and shows a sentence that stayed in English', () => {
      const english = [
        'Forgotten.',
        '- **New Agent**',
        '| `leapmux up` | **Send** |\n| --- | --- |',
        '{{< screenshot src="a" >}}',
        '```sh\n# Start it\nleapmux up\n```',
        '```mermaid\nflowchart LR\n  A["One"]\n```',
        '    ```sh\n    leapmux down\n    ```',
      ].join('\n\n')
      write('site/content/docs/tabs.md', page(english))
      translate('docs/tabs.md', english.replace('# Start it', '# 시작하기').replace('"One"', '"하나"'))
      const { out } = command('pairs', 'ko', 'docs/tabs.md')
      expect(out.split('\n\n').slice(3, -1).map(pair => pair.replaceAll(/^\d+ /gm, ''))).toEqual([
        'EN: Forgotten.\nTR: Forgotten.',
        'EN: # Start it\nTR: # 시작하기',
        'EN:   A["One"]\nTR:   A["하나"]',
      ])
    })

    it('prints a repeated pair once, and another translation of the same English again', () => {
      for (const [name, text] of [
        ['a', '글.'],
        ['b', '본문.'],
      ]) {
        write(`site/content/docs/${name}.md`, page('Text.\n'))
        translate(`docs/${name}.md`, `${text}\n`)
      }
      const { out } = command('pairs', 'ko')
      expect(out.match(/TR: 글\./g)).toHaveLength(1)
      expect(out.match(/TR: 본문\./g)).toHaveLength(1)
      expect(out.match(/EN: title: "Tabs"/g)).toHaveLength(1)
      // A page without a new pair needs no heading: docs/tabs.md repeats a.md, except for its own heading.
      write('site/content/docs/c.md', page('Text.\n'))
      translate('docs/c.md', '글.\n')
      expect(command('pairs', 'ko').out).not.toContain('docs/c.md')
    })

    it('says which page has no translation, or lines without a sure partner', () => {
      write('site/content/docs/new.md', page('New.\n'))
      translate('docs/tabs.md', '## 열기 {#open}\n\n글.\n\n더.\n')
      const { out, status } = command('pairs', 'ko')
      expect(status).toBe(0)
      expect(out).toContain('# site/translations/ko/docs/new.md\n\nThe page has no translation.')
      expect(out).toContain('# site/translations/ko/docs/tabs.md\n\nThe lines do not match. Compare the whole page with `source docs/tabs.md`.')
      expect(command('pairs', 'ko', 'docs/commands/a.md').status).toBe(2)
      // A new language has no catalog and no page.
      expect(command('pairs', 'de').out).toMatch(/^# site.translations.de.docs.new\.md\n\nThe page has no translation\.[\s\S]*\n\n0 texts of de\.$/)
      expect(command('pairs', 'xx').status).toBe(2)
    })
  })

  it('rejects an unknown language, page, and command', () => {
    expect(command('check', 'xx').status).toBe(2)
    expect(command('todo').status).toBe(2)
    expect(command('source', 'docs/commands/a.md').status).toBe(2)
    expect(command('nothing', 'ko').out).toContain('Usage:')
  })
})
