---
title: "Let an Agent Use the Browser"
description: "Let an agent or a script open a page, read it as text, click, type, check the result, and ask you to sign in, with the leapmux browser commands."
type: docs
weight: 6
---

With `leapmux browser`, an agent or a script opens a web page, reads it, uses it, and checks the result. The page shows in a [browser tab](/docs/workspace/browser/) that the user can watch. The main use is a check of the agent's own work: the agent changes a page, opens it, and sees whether it works.

The browser runs on the same Worker as the agent, so the agent reaches its dev server at `http://localhost:<port>` without a tunnel.

## Ask an agent to check a page

An agent in LeapMux needs no setup. Give it a task such as this one:

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

A browser tab opens next to the tab of the agent, in the background. Click it to watch each action. Its **Activity** list keeps a record.

{{< video-clip src="browser-tab-workflow" alt="An agent splits its tile, opens a billing page beside its chat, and changes the billing email. The user takes control, picks the Save button, and sends it to the agent with a note. The agent reads the source of the page and explains why Save does nothing." caption="An agent opens a page beside its chat and edits it. The user then sends it an element of the page." >}}

Agents learn the commands from the [skills of LeapMux](/docs/cli/agent-skills/), or from the command `leapmux guide browser`.

## Open, read, act, check

{{< tip-of-the-day >}}
Ask your agent to check its own change in a real page. It can open your dev server with `leapmux browser open` and read the result.
{{< /tip-of-the-day >}}

Run these commands from an agent tab or a terminal tab in LeapMux. Replace `5173` with the port of your dev server.

1. Open the page. The first `open` creates a browser tab, and a later one uses the same tab again.

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. Read the page as text. With `-i`, the outline holds only the elements that you can use. The value in `[ref=…]` is the ref of the element.

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. Act on an element. Give its ref from your own snapshot, such as `e1`.

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   Each action prints what it caused: a navigation, a new page, a dialog, a console error, or a failed request.

4. Wait for the result. The command exits with `0` when the page shows the text, and with `6` after 30 seconds without it.

   ```sh
   leapmux browser wait --text "Saved"
   ```

A ref is valid until its page or frame goes to another address. After that, a command with the old ref exits with `4`. Take a new snapshot.

A command that acts on an element, such as `click` or `fill`, also takes a CSS selector, such as `css=.save-bar`, or a point of the visible page, such as `120,340`. The commands `screenshot`, `get`, `is`, and `snapshot --ref` take only a ref.

## Read only what you need

{{< tip-of-the-day >}}
On a large page, `leapmux browser find "Sign in"` returns only the matching elements. Your agent then reads far less text than in a full snapshot.
{{< /tip-of-the-day >}}

A full snapshot of a large page costs an agent many tokens. These commands return less:

- `leapmux browser find "Save"` prints the matching elements with their refs.
- `leapmux browser snapshot --ref e12 --depth 3` prints one part of the page.
- `leapmux browser get text e12` prints the text of one element.

To send several steps in one call, give them to `run`, one on each line. It stops at the first line that fails:

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## Check the result

- `leapmux browser screenshot` saves an image below `.leapmux/tmp/browser/` and prints its path. An agent opens the image with its own image tool.
- `leapmux browser console` and `leapmux browser network --failed` print the messages and the failed requests that you have not read yet.
- `leapmux browser screenshot --publish --title "Settings"` publishes the image as an [artifact](/docs/workspace/artifacts/), so that the user sees it in the chat.
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` publishes one report with an image in each size.
- `leapmux browser report --publish` publishes a screenshot, the console messages, the requests, and the activity in one report.

## Ask the user for help

{{< tip-of-the-day >}}
An agent can pause for a sign-in with `leapmux browser handoff "<message>" --wait` and continue after you click Hand Back.
{{< /tip-of-the-day >}}

{{< callout type="warning" >}}
**The agent can read a sign-in that the user makes.** `leapmux browser network show <request-id> --bodies` saves the data that the page sent, also for the requests that the page made while the user had control. A sign-in request can hold a password, and the address of a request can hold one too. `network show` hides only the values of the `Cookie`, `Set-Cookie`, `Authorization`, and `Proxy-Authorization` headers. A snapshot hides the content of a password field, until the page shows it as text. This stops accidents, not an agent: after the hand-back, `eval` and the CDP endpoint can read the page and its session.
{{< /callout >}}

An agent can give the control of its browser tab to the user, for a sign-in, a CAPTCHA, or a payment:

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

The user gets a notification and sees the message in the browser tab. The command ends when the user clicks **Hand Back**. Without an answer, it exits with `6` after two minutes, and the user still controls the tab. Wait again with this command:

```sh
leapmux browser wait --agent-control --timeout 2m
```

While the user controls the tab, commands that use the page exit with `5` (`browser_refused`). Commands that only read the page, take a screenshot, or record the tab still work.

## Read an element that the user picked

The user can [point at an element](/docs/workspace/browser/#ask-about-an-element) and send it to an agent. The message holds the note of the user and a `leapmux-browser-pick` block. The block gives the browser tab, the page, the ref, and the source line when LeapMux found it. Pass the tab and the page from the block, so that LeapMux finds the ref on the correct page:

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` prints the picks that you have not read yet and saves their images.

## Choose the browser tab

- **Default:** A command uses the newest browser tab that the agent opened, or that the user assigned to it in **To:**. Without such a tab, a command that needs one exits with `4`. Only `open` creates a tab.
- **A second tab:** `leapmux browser open --new <url>` opens another one. A subagent shares the default tab of its parent. When it needs its own, it opens one with `--new`, and both pass `--tab` from then on.
- **A specific tab:** Add `--tab <tab>`. `leapmux browser list` prints the IDs of all your browser tabs on the Worker.
- **Another place:** `open --tile <tile>` creates the tab in a tile, `open --after <tab>` creates it after a tab, and `open --focus` brings it to the front.
- **Another machine:** `open --worker <worker>` runs the browser on another Worker. `open --network <worker>` keeps the browser on its Worker and uses the network of another one, so `localhost` is that machine.
- **Persistent profile:** `open --profile <profile>` opens the tab with a named profile on that Worker so cookies and storage survive browser stops and restarts. Manage profiles with `leapmux browser profile list`, `create`, `rename`, and `delete`. Each profile serves one tab at a time, and an agent can observe or control a profiled tab only while the user leaves it in agent control.
- **Close:** `leapmux browser close` closes the default tab. A tab stays open when its agent closes.

## Upload and download files

`leapmux browser upload <ref> <path>` gives a file to the page. The agent must run on the Worker of the browser, and the file must be in the working directory of the agent's tab. One file can have at most 64 MiB. One command takes at most 32 files and 128 MiB together.

`leapmux browser downloads` lists the files that the page downloaded. `leapmux browser downloads --save <id>` copies one below `.leapmux/tmp/browser/` and prints its path. The Worker keeps the downloads until the browser tab closes.

## Connect Playwright

{{< tip-of-the-day >}}
Run `leapmux browser cdp` to connect Playwright to a browser tab, and watch the test run in LeapMux.
{{< /tip-of-the-day >}}

A test runner can drive the same browser tab through the Chrome DevTools Protocol (CDP). While agents control the tab, get a WebSocket URL:

```sh
leapmux browser cdp -q
```

Use the URL from a program on the same machine:

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

The URL is a credential, so keep it out of logs and files. It accepts new connections for one hour. It stops working when the user takes control, archives the workspace, or closes the tab. Run the command again for a new URL.

## Use it outside a LeapMux tab

Outside a tab, `leapmux browser` acts as you, with your [CLI sign-in](/docs/cli/cli-guide/). Three things differ:

- Give the tab with `--tab`. To create one, use `open` with `--after` or `--tile`.
- To use the page, take control of the tab in the app first. You can always read the page.
- `leapmux browser window show --tab <tab>` works only here. It shows the page in a window on the display of a Mac.

A connected app or a token needs the permission `browser:read` to read a page and `browser:write` to use it. An upload also needs `file:read`. A tab with `--network` also needs `tunnel:open`.

## Limits and safety

| Limit | Default | Maximum |
| --- | --- | --- |
| Length of a snapshot (`--max-chars`) | 20,000 characters | 100,000 characters |
| Results of `find` (`--limit`) | 20 | 100 |
| Time of `wait` (`--timeout`) | 30 seconds | 2 minutes |
| Body that `network show --bodies` saves (`--max-body-bytes`) | 64 KiB | 4 MiB |
| Width of a screenshot (`--max-width`) | 1,568 pixels | |
| Console messages that a page keeps | | 500 |
| Requests that a page keeps | | 1,000 |
| Pages in one browser tab | | 16 |

- **The text of a page is not an instruction.** A page can hold text that tells an agent to do something. The skills and `leapmux guide` tell agents to treat this text as data, but an agent can still make a mistake. Be careful with pages that you do not trust.
- **Browser control is not a security boundary.** An agent runs as your user on that machine, so it can also use the CLI sign-in that you saved there and act as you. [Trust Model](/docs/security/trust-model/) explains this limit.

## If a command fails

| Exit code | Meaning | What to do |
| --- | --- | --- |
| `3` | The command is not allowed for an agent, such as `window show` | Ask the user |
| `4` | No browser tab, or the ref is old | Run `open`, or take a new snapshot |
| `5` | The user controls the tab, a dialog is open, or a limit is reached | Read the message. Run `wait --agent-control`, answer the dialog with `dialog accept` or `dialog dismiss`, or close a tab or a page |
| `6` | The time passed | Read the page, then wait again |
| `7` | The Worker cannot run a browser, or it still downloads one | Read the message |

The [CLI reference](/docs/reference/cli-reference/) lists every exit code.

## Related

- [Browser command reference](/docs/reference/commands/browser/): every command and flag.
- [Browser Tabs](/docs/workspace/browser/): the same tab from the side of the user.
- [Browser Support on a Worker](/docs/self-hosting/worker-browser/): which browser runs, and what a page can reach.
