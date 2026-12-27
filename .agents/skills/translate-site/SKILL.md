---
name: translate-site
description: Bring the translations of the LeapMux web site (leapmux.dev) up to date with the English pages and texts. Use for /translate-site, when `task test-site` or the CI job site-translations reports an error, after a change to site/content/, site/data/, or a text of site/layouts/, or to add a language. Do not use it for the app, the CLI help, or the skills under skills/, which exist only in English.
---

# Translate the web site

`task test-site` compares every translation with English. Correct each error that it reports, and finish when it passes for every language.

## What you translate

LeapMux runs coding agents, such as Claude Code and Codex, side by side on computers that the user owns. The site is its landing page and its manual. The readers are software developers who read a page next to the app, and the app and the CLI are in English only. So a reader must find each label and each command of the page on the screen, letter for letter.

How the parts work together, because a wrong picture gives a wrong word:

- A **Worker** is a program that runs on the computer with the code. It starts the agents and the terminals.
- The **Hub** is a server between the browsers and the Workers. It signs people in and passes encrypted data on, which it cannot read. The landing page calls it the "relay server".
- The **Frontend** is what a person sees: LeapMux Desktop, or a page in a browser.
- A **workspace** holds tabs. The window shows them in **tiles**, and each tile has its own tab bar.
- An **agent** is a program and never a person. It works in **turns**, and it can ask for an approval before an action.

These files hold the rest. Read the first three before you translate:

- `site/translations/glossary.yaml`: `product_terms` lists the words for the parts of the app, such as workspace and tile. A language writes the form that the entry gives for it, and keeps the English word when the entry gives none. `terms` gives the one translation of each other fixed word in each language. `system` gives the labels of macOS and Windows in each language. `phrases` gives the headings and the column headers that many pages share. `means` says what a word means here.
- [references/languages.md](references/languages.md): the tone, the punctuation, and the traps of each language.
- `site/translations/<language>/docs/getting-started/how-it-works.md`: the model page of the language. Match its tone, its sentence length, and its forms of address.
- `site/content/docs/reference/glossary.md`: a definition of each other word of LeapMux.
- `site/WRITING.md`: how the English text is written, and what each term replaces.

## Files

| English | Translation | How the check notices a change |
| --- | --- | --- |
| A page, `site/content/<page>` | `site/translations/<language>/<page>` | `source_blob` in its front matter is the Git blob ID of the English page |
| A text of the layouts, of `site/data/`, or of the feature matrix | An entry of `site/i18n/<language>.yaml` | The English text is the key, so a changed text has no translation |
| A text of the Hextra theme, such as the search box | An entry of `site/i18n/<language>.yml`, only when the theme has none or a bad one | `task site` finds an English text of the theme on a translated page |

`site/translations/english-only.yaml` lists the pages and names that no language translates. Ask the user before you add an entry there, because each entry leaves the readers of eight languages with an English page.

`site/hugo.yaml` lists the languages. A language with `disabled: true` does not build, and `task test-site` checks it only when you name it: `task test-site -- ko`.

## Commands

Run each command as `bun scripts/site-translations.mjs <command>` from the root of the repository.

| Command | Result |
| --- | --- |
| `todo <language>` | The missing pages, the stale pages, and the number of missing texts |
| `source <page>` | The English page to translate, with the anchor of each heading and without the tips |
| `check <language> <page>...` | The errors of these pages only |
| `diff <language> <page>` | What changed in the English page since its translation, and the translated lines that belong to the change |
| `pairs <language> [<page>...]` | Each English text with its translation and the line number of the translation, for a review. Without a page: the catalog and every page. A repeated pair appears once |
| `changes <language> [<commit>]` | Each text that differs from the commit (`HEAD` without one), with its English text, the old text, and the new text |
| `stamp <language> <page>...` | Writes `source_blob`. It refuses a page with an error and prints the error |
| `strings <language>` | The missing texts as JSON, `{"English": ""}` |
| `add-strings <language> <file>` | Checks a JSON file `{"English": "translation"}` and adds it to the catalog |

## Steps

1. **List the work.** Run `task test-site`, and `todo` for each language with an error. An error of `glossary.yaml`, `english-only.yaml`, or `script_text.yaml` belongs to no language, so correct it first.
2. **Move the orphans.** For the error "no English page needs this translation", find the new path of the English page with `git log -M --diff-filter=RD --name-status -- site/content`. Move the translation there with `git mv`, and treat it as stale. Delete it only when the English page is gone.
3. **Translate.**
   - A stale page: read `diff`, and change only the passages that it shows. Keep the other sentences, because a person may have corrected them. When the translation already says what the corrected English says, change nothing, but run `check` on every stale page. When `diff` cannot find the old blob, compare the whole page with `source`.
   - A missing page: translate the output of `source`, and write it to the path of the translation.
   - Missing texts: save the output of `strings` in a scratch file, fill in the values, and run `add-strings`.
4. **Review.** Give each translated page or group of texts to a second agent that did not translate it (see [Review](#review)). Correct what it finds. When feedback from one or more languages points to an ambiguous or unclear English sentence, tighten the English text directly, align every language with the tightened English, and tell the user. A rewrite needs a review too, also when only the style changed.
5. **Record each page** with `stamp` after its review. An English change without an effect on the translation, such as a corrected typo, needs only `stamp`. Stamp only a page whose diff you read.
6. **Check.** Run `task test-site`, and then `task site`, which builds the pages and finds a link without a target and Markdown that did not render. When you changed the slogan, a heading of the landing page, or a scene label, look at the page at the width of a phone, in Chromium and in WebKit.

## One voice

Many agents translate one language, and a reader must not notice it. Consistency comes from decisions that are made once, before the text is split:

- **Tone:** formal and professional in every language, as `references/languages.md` says. `register` in `glossary.yaml` lists the forms that break it, and also wrong spaces. The check rejects them.
- **Terms, shared headings, and shared column headers:** `terms` and `phrases` in `glossary.yaml`. When you replace a form of a term, add the old form to `avoid` of its entry, so that the check finds it on every page.
- **Product terms:** a term stays in English only in a language whose developers write it in English. See [Choose the form of a product term](#choose-the-form-of-a-product-term).
- **Titles:** the title of a page is also the text of each link to it, and often a label of the menu. The check compares all three.
- **Repeated sentences:** the same English line has the same translation on every page. The check reports the page that differs from the others.
- **Style:** the model page of the language. It gets its translation and its review before any other page.

When a review finds the same mistake twice, the rule is missing. Add it to `glossary.yaml` when a script can find the mistake, and otherwise to `references/languages.md` or to this file. Read the section first, and change the rule that is there when the new one contradicts or repeats it. Then correct every page that has the mistake.

### Choose the form of a product term

Labels of the app stay in English and in bold, so a sentence does not need the English word for the reader to find the label: 타일 leads to **Tile**. Decide for each term and each language, and not with one rule for all:

1. **A name stays.** Hub, Worker, and Frontend have a capital letter, like the name of a product.
2. **Look how developers of the language write the word**, in the documentation of similar tools. The answer differs: Korean writes 체크아웃, and German writes Checkout.
3. **Prefer a transliteration or a cognate**, such as 런처 or "artefacto", because the reader still recognizes the label.
4. **Reject a word that already means something else here.** 工作区 is the working tree of Git, so a workspace is 工作空间. When no good word remains, keep the English one, as Chinese does for tile.

Put the English word in parentheses only on the two pages that define the terms: 워크스페이스(workspace) in `docs/getting-started/how-it-works.md`, and the heading "### Workspace(워크스페이스)" in `docs/reference/glossary.md`. The user decides on each form.

## Ask the user

The user decides on these, also when a reviewer or another agent recommends a change:

- A slogan, and the title of a page
- A new form of a term in `glossary.yaml` that the pages already use
- An exception to the formal tone or to another rule of this skill

The user cannot read every language. So give the text of today and your proposal, each with its literal meaning in English, the reason, and the number of places that change. Recommend one. Ask about several languages at once.

## Work with several agents

For more than about ten pages, give each language to its own subagent, and split a language into parts of about ten pages. Two agents must not write the catalog of one language at the same time. Give each agent its language, its pages, and the paths of this file, `site/translations/glossary.yaml`, `references/languages.md`, and the model page. When the titles have no translation yet, decide on all of them first, and give each agent the same list. An agent needs only the section of its own language in `references/languages.md`. Do not build the site while an agent still edits, because the build reads half of a change.

## Rules

`task test-site` checks the rules of the first list, so it also tells you when you break one.

- **Labels:** Copy each label of the app exactly, in bold: **Create New Worktree**, **Preferences → Desktop → Tray icon**. A short translation in parentheses may follow the first use on a page when the label is hard to understand.
- **Quoted texts of the app:** A message, a dialog title, or a text of a screen that the page quotes stays in English too, also without bold: "No agents available", or the name of a shortcut in a table. When the reader must understand it, put the translation in parentheses behind it. A heading that is the title of a dialog, and the name of a shortcut, are such texts. A label or a folder of the operating system, such as a button of Windows or the folder Applications of macOS, has the form that the reader sees in that language, with the English behind it in parentheses. `system` in the glossary gives these forms, and never guess one.
- **Code:** Copy each inline code and each code block exactly, with placeholders such as `<worker>`. Only the words of a comment line and the labels of a Mermaid diagram may change. Quoted output of the CLI is code too.
- **Links:** Copy the target from English, such as `/docs/workspace/tabs/#rename-a-tab`. The site leads the reader to the page in the same language. When the text of a link is the title of its page or the heading of its section, use the translated title or heading. Also translate the text of a link to an English page, such as the command reference.
- **Headings:** Translate the text and keep the anchor: `## 탭 이름 바꾸기 {#rename-a-tab}`. Links from every language and from the app use the English anchor. In `docs/reference/glossary.md`, which sorts its entries by the English word, a heading keeps that word and adds the translation: `### Effort（推論強度） {#effort}`.
- **Shortcodes:** Copy each shortcode, and translate only the values that a reader sees: `alt`, `caption`, `label`, `name`, `placeholder`, `subtitle`, and `title`. Also translate the text inside `copy-prompt`, because the reader sends it to an agent, which understands every language. A prompt in a code block stays in English, as every code block does.
- **Tips:** Leave out each `tip-of-the-day` block. It shows only in the app, which is in English. `source` already removes it.
- **Front matter:** Translate `title` and `description`, with at most 160 characters for the description. Copy every other field.
- **Placeholders:** Keep `{agents}` and `[brackets]` of a catalog text. You may change their order.
- **Line breaks:** Keep the number of lines of a catalog text, such as the first sentence of the landing page. Each line is one phrase, and the page breaks only between two of them. It breaks the slogan at its comma.
- **Structure:** Keep each paragraph, list item, and table row. Do not join or split them.

The check cannot see these:

- **Say what the English says.** Keep each condition, each "only", "never", and "at most", and each number. A sentence about security, deletion, or money must not get weaker or stronger.
- **Write for the reader, not word by word.** Use the natural word order and short sentences. The result must read as if a developer of that language wrote it. See [Natural wording](#natural-wording).
- **Use one word for one thing**, the form of `terms`. When a term is missing and you need it twice, add it to `glossary.yaml` for every language.
- **Put "only" next to the word that it limits.** "It shows an agent only when…" and "it shows only an agent" are two different statements, and many languages mix them up when the word stands before the verb.
- **Keep the subject and the owner clear.** The reader, an agent, a tab, and a Worker can all be the "it" or the "its" of a sentence, and a wrong one can say that LeapMux deletes the files of the reader. When a pronoun has two readings in your language, repeat the noun.
- **"Click it twice" is no double-click.** The second click confirms. Write "click it, and click it again to confirm".
- **Text in a screenshot is English.** An `alt` text that quotes the screen keeps the quoted words in English.
- **A date layout is a pattern.** Hugo replaces its parts with the real date. Put the parts of "January 2, 2006" into the order of your language, and change no number. Keep the English word `January` or `Jan` where the language writes the name of a month, because Hugo knows only that word: `2 de January de 2006` shows "22 de diciembre de 2026". Write the number `1` where the language counts the months: `2006년 1월 2일`.
- **Translate the thing, and not the word.** One English word can mean two things. "Rate limit" is the limit of the Hub on requests in one text, and the 5-hour limit of a Claude plan in another, and most languages need two words. `means` in the glossary tells them apart.
- **An unclear English sentence is a finding.** Read the code or the related page. When the English page is wrong, ambiguous, or causes the same misunderstanding across languages, tighten the English sentence directly rather than working around it only in the translations. Update every language to match, and tell the user.

## Natural wording

A translation can be correct in each word and still read like a translation. The user corrected these texts of the landing page, and each one shows a pattern:

| English | Correct, but not natural | Better | Pattern |
| --- | --- | --- | --- |
| Run {A}, and {n} more coding agents | {A}, 그리고 그 밖의 코딩 에이전트 {n}개를 | {A} 외 {n}종류의 코딩 에이전트를 | The sentence copies the structure of the English one, although the language has a short form for it. |
| at your own pace | 원하는 속도로 | 나만의 페이스로 | The word is in the dictionary, but it has another nuance here: 속도 is the speed of a machine, and not the rhythm of a person. |
| Mux your agents, not your attention. | エージェントは束ねる、注意は散らさない | エージェントは束ね、注意は散らさず | Two complete statements are heavy. A slogan needs the rhythm of the language. |

So translate in two passes. First write what the English says. Then hide the English, read your text aloud as a developer of that language, and ask of each sentence: would somebody write this who never saw the English? Rewrite a sentence that fails, and then compare its meaning with the English again. These places need the most care, because everybody reads them:

- The slogan, the headings, and the captions of the landing page (`data/home.yaml`)
- The title and the description of each page
- The first paragraph of each page

## Review

The reviewer gets the English text, the translation, `site/translations/glossary.yaml`, and [references/languages.md](references/languages.md). For a rewrite of texts that already had a review, give it the output of `changes` instead of the whole pages, and for a new page, the output of `pairs`. A rewritten sentence reads well, so a lost condition or a new subject is easy to miss without the English line beside it. The reviewer reports only these, each with the English sentence, the translated sentence, and a correction:

- A meaning that differs: a lost condition, a wrong subject, a wrong technical concept
- A word with the wrong meaning in this product, such as an agent as a person, a turn as a rotation, or a session as a meeting
- A label that a reader cannot find on the screen, or a product term that is not in the form of the glossary
- A sentence that a native reader finds unnatural, casual, or has to read twice, also when each word is correct (see [Natural wording](#natural-wording))
- A tone, a term, or a phrase that differs from the model page or from the other pages

It does not report a matter of taste.

**To review a whole language again**, use several independent reviewers, from different model families when you can. In the review of 2026-12-23, each of three reviewers found less than 60% of the errors that they found together, and two thirds of the errors had only one finder.

1. Save the output of `pairs <language>` in a scratch file, and split it at the `# ` headings into parts of about 60,000 tokens. Split the catalog, which is longer, between two texts. Give each reviewer every part, and let it write a replacement for the exact text that is wrong.
2. Let new sessions of all reviewers vote on each proposal, without the name of its author. A change needs two of three votes.
3. Apply the texts with a script, and run the check. Shorten each description that grew past 160 characters.
4. Repeat the search on the new text. A line with several changes needs it most.

## Add a language

1. Add the language to `site/hugo.yaml` with `disabled: true`: its `languages` entry and its mount. The languages after English follow their own names (`label`), so give the later ones a new `weight`. Give it a `card_font` when Inter lacks its script. When the theme has no texts in the language, write all of them into `site/i18n/<language>.yml`. Hugo cannot combine two fonts, so the font must hold Latin letters too.
2. Add its forms to each entry of `site/translations/glossary.yaml`, also to `register`, and its section to `references/languages.md`.
3. Decide on the title of every page. Then translate the model page, `docs/getting-started/how-it-works.md`, review it, and let the user read it when they know the language.
4. Translate everything else, and run `task test-site -- <language>`.
5. Remove `disabled: true`, run `task site`, and look at the landing page, one page of the manual, and one social card in `site/public/og/`. Look at the pages also at the width of a phone (360 and 390 px), in Chromium and in WebKit, which is the engine of Safari. The two engines break the lines of Japanese and Chinese differently, and a headline that is correct in one can break inside a word in the other.
