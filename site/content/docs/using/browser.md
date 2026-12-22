---
title: "Browser Tabs"
description: "Watch and use live web pages that a browser on a Worker renders, let coding agents drive them with leapmux browser, and take control at any time."
type: docs
weight: 8
---

A **browser tab** shows a live web page that a Chromium browser on a Worker renders. You watch and use the page in the web app, in LeapMux Desktop, or on a phone. A coding agent on the same Worker drives the page with the `leapmux browser` CLI: it opens pages, reads them as text, clicks, types, and checks its own UI changes. The browser runs on the Worker beside the agent, so it reaches the agent's dev server at `http://localhost:<port>` with no tunnel.

For tiling and tab management, see [Tabs & Layout](/docs/using/tabs-and-layout/). For every `leapmux browser` command and flag, see [Control Command Reference — Browser](/docs/reference/commands/browser/).

## Opening a browser tab

{{< tip-of-the-day >}}
Type a port like `5173` in a browser tab’s address field and press `Enter` to open that Worker’s dev server.
{{< /tip-of-the-day >}}

Choose **Browser** in the focused empty tile, click **+** on the tab bar and choose **Browser**, or press `⇧⌘B` / `Ctrl+Shift+B`. To start from a specific checkout, use its sidebar menu.

{{< screenshot src="launcher-browser" alt="Browser launcher with a URL field above Local selected for both Worker fields" caption="Enter a URL, host, or port and press Enter or click Open. Localhost points to the network Worker." >}}

Check these settings even if you have only one online Worker.

- **Run the browser on:** The Worker whose browser renders the page. It starts with the active tab's Worker when there is one. Choose another online Worker with browser support if the current Worker cannot host the tab.
- **Reach the network of:** The Worker that the page's connections leave from (see [Use another Worker's network](#use-another-workers-network)). It follows **Run the browser on** until you choose another Worker.
- **URL:** The page to open. An empty field opens a blank page.

Click **Open** to start the browser under your control. Editing a URL sends no navigation request. Changing the host can clear the previous Worker's folder. An agent with browser access can inspect the tab by ID. Click **Hand Back** when agents should drive it.

The blank page lists dev servers on the [network Worker](#use-another-workers-network), which defaults to the Worker running the browser. Click a server to open it. The list shows listening ports above 1023 and identifies the agent or terminal serving each port when it can. To list servers from an agent or terminal on another Worker, run `leapmux browser devservers --worker <network-worker>`.

The **Browser** item is available when an online Worker can host the tab. A Worker that turns browser tabs off with `--browser-enabled=false` can still be selected for network access. When no online Worker can host the tab, hover the disabled menu item to read the reason. See [When a Worker cannot run a browser](#when-a-worker-cannot-run-a-browser) for the remedy.

### The address field

Type a URL, a host, or a port into the address field, and press `Enter`:

| You type | The tab opens |
| --- | --- |
| A port, such as `5173` | `http://localhost:5173` on the network Worker |
| A local host, such as `localhost:5173/settings`, `192.168.1.5`, or `devbox` | The host over `http://` |
| Any other host, such as `example.com` | The host over `https://` |
| A full URL with `://`, or `about:blank` | That URL |

A local host is `localhost`, a name that ends in `.localhost`, an IP address, or a name with no dot. The Worker opens only `http` and `https` URLs and `about:blank`. It refuses `file:`, `javascript:`, `data:`, `chrome:`, and every other scheme.

### The toolbar

{{< tip-of-the-day >}}
Use a browser tab’s `⋯` menu to save full-page screenshots, responsive viewport reports, or diagnostic reports.
{{< /tip-of-the-day >}}

- **Back**, **Forward**, and **Reload** act on the active page. **Reload** becomes **Stop** while the page loads.
- **Open in window** (`⧉`) shows the active page in a window on the display of the Worker's computer, and **Hide window** hides that window again (see [Open in a window](#open-in-a-window)). The button shows only when the Worker's browser has windows.
- **Pages** (`p1 ▾`) switches the active page. It also holds **New page**, and **Close page** for the active page. The last page cannot close; close the tab instead.
- **Viewport size** defaults to **Fit to pane**. While you control the tab, the browser follows the pane's size and requests its display pixel density within the Worker's limits. Fit enlarges the image when needed and keeps its aspect ratio. You can also choose a fixed page size of **1280 × 800**, **1440 × 900**, or **390 × 844**. Fixed sizes draw at the captured resolution or smaller.
- **Select element** (`⌖`) and **To** send an element of the page to an agent (see [Ask about an element](#ask-about-an-element)). **To** sets the default recipient for picks and lets that agent target the tab without an ID. See [Taking control and handing back](#taking-control-and-handing-back) to let the agent drive the page.
- **Activity** (`⟲`) lists the agents' actions, **Record** (`●`) records the tab, and **Downloads** (`⤓`) lists the files that its pages downloaded (see [Activity, recordings, and downloads](#activity-recordings-and-downloads)).
- **More** (`⋯`) holds session and Artifact actions:
  - **Copy URL** copies the active page's raw address. A `localhost` or private address resolves on the tab's [network Worker](#use-another-workers-network), so it is unreachable from another machine unless you expose or tunnel it.
  - **Reload session** connects the tab to the browser again, and starts the browser when it stopped.
  - **Open in system browser** (LeapMux Desktop only) opens the active page in your default browser. It is disabled in offline preview tabs (see [Open a page in your system browser](#open-a-page-in-your-system-browser)).
  - **Save screenshot as artifact**, **Save full-page screenshot as artifact**, and **Add screenshot as version…** save captures to Artifacts. Once you have saved a screenshot in the tab, **Save as v(N+1)** appends the next version directly.
  - **Save responsive views as report** captures desktop, tablet, and mobile viewports while you control the tab.
  - **Save diagnostic report** bundles a screenshot with console errors, network metadata, and agent activity.

While an agent controls the tab, **Back**, **Forward**, **Reload**, the address field, **Pages**, and **Viewport size** are disabled. The other controls stay usable.

## Using the page

While you control the tab, the page takes your input:

- **Pointer:** Click, scroll, and drag as in any browser. On a touch screen, a tap clicks and a one-finger swipe scrolls. The page has no pinch zoom.
- **Keyboard:** Typed keys go to the page. On a touch screen, tap a text field to open the keyboard. If **Show Keyboard** appears, tap it to open the keyboard. An input method (IME) works for composed text, such as Chinese, Japanese, or Korean.
- **Clipboard:** `⌘C` / `Ctrl+C` copies the page's selection to your clipboard. A paste inserts your clipboard's text into the page.
- **Drop-down lists:** A `<select>` list opens as a menu over the page.
- **JavaScript dialogs:** An `alert`, a `confirm`, a `prompt`, or a leave-page prompt opens as a dialog in the tab.

While an agent controls the tab, the page takes no input from you. A JavaScript dialog then shows as one line under the banner, and the agent answers it.

## How browser tabs work

{{< tip-of-the-day >}}
Each Browser tab has isolated cookies and keeps running on its Worker while you switch tabs, switch workspaces, or close the window.
{{< /tip-of-the-day >}}

- **One browser per Worker:** Each tab has its own context with separate cookies and site storage. Cookies and sign-ins last while that context runs.
- **Pages:** A browser tab holds one or more pages, with the ids `p1`, `p2`, and so on. The tab shows its active page. Page IDs belong to the live session. Run `leapmux browser page list` again after a Worker restart.
- **Live view:** The Worker streams the active page to every client that shows the tab. A client receives the stream only while the tab is on screen.
- **No client needed:** The browser keeps running while no client watches. An agent keeps browsing overnight, while you use a phone, or on a remote Worker.
- **Label:** The tab shows the page title, else the host of the page URL, else **Browser**. You cannot rename a browser tab.

## How agents use a browser tab

{{< tip-of-the-day >}}
Agents can save tokens on large browser pages with `leapmux browser find <text>` or batch steps via `run`.
{{< /tip-of-the-day >}}

An agent drives a browser from its own tab with `leapmux browser` (alias `br`). A script in a terminal tab can do the same. The CLI needs no setup inside a tab (see [CLI Guide — Inside a managed tab](/docs/using/cli-guide/#inside-a-managed-tab)). Agents learn the commands from `leapmux guide browser` and from the `leapmux` skill (see [Agent Skills](/docs/using/agent-skills/)).

The agent opens a page, takes a snapshot to inspect the assigned element refs, and then drives the page with those refs. Here is an example snapshot output:

```text
[tab <tab> page p1 http://localhost:5173/settings]
- page "Settings" url=http://localhost:5173/settings
  - textbox "Email" [ref=e1]: billing@example.com
  - textbox "Password" [ref=e2] [password]
  - button "Save" [ref=e3]
```

Using the example-only refs `e1` and `e3` from that snapshot, this sequence fills the email field, clicks **Save**, and waits for confirmation. Each action prints `[tab <tab> page <page> <url>]` and its effects (navigations, dialogs, or errors), and exits non-zero if a ref is stale or an error blocks it:

```sh
leapmux browser open http://localhost:5173   # open a browser tab, or navigate it
leapmux browser snapshot -i                  # list interactive elements and their current refs
leapmux browser fill e1 "ada@example.com"    # e1 comes from the snapshot above
leapmux browser click e3                     # e3 comes from the snapshot above
leapmux browser wait --text "Saved"          # exits 0 once "Saved" appears, or 6 on timeout
```

- **Open:** The first `open` of an agent creates a browser tab right after the agent's own tab, in the background unless the agent passes `--focus`. A later `open` navigates that tab, and `open --new` opens another one. The new tab runs on the Worker of the agent.
- **Read:** `snapshot` prints the page as a text outline of its accessibility tree. Each interactive or named element gets a ref. A password field never shows its value. On a large page, `find <text>` costs fewer tokens: it prints the matching refs with one line of context each.
- **Refs:** A ref such as `e5` (or `@e5`) belongs to the frame in the current session. A navigation or ref eviction can clear it. If the command reports a stale or unknown ref, take a fresh snapshot. A command can also select an element with a CSS selector (`css=<selector>`) or a point (`<x>,<y>`).
- **Act:** `click`, `fill`, `type`, `press`, `select`, `check`, `scroll`, `drag`, `upload`, and the other actions send trusted input events: the page receives them as it receives a person's clicks and keys. Each action reports its effects: a navigation, the pages that it opened, a JavaScript dialog, and the console errors and failed requests that it caused. While a dialog is open, every action except `dialog accept` and `dialog dismiss` fails with exit code 5. `upload` requires the agent and browser to run on the same Worker. Each file must be in the working directory of the agent’s tab and may be at most 64 MiB.
- **Check:**
  - `screenshot` saves an image under `.leapmux/tmp/browser/` in the repository or working directory and prints its path so the agent can inspect it.
  - Pass `--publish` (or `--revise <artifactId>`) on `screenshot`, `downloads --save <id>`, or `picks --publish-crop <id>` to promote captures directly into Artifacts with browser provenance; add `--viewports 1440x900,390x844 --publish` on `screenshot` for a multi-viewport report.
  - Run `leapmux browser report --publish` for a diagnostic snapshot report (console, network metadata, activity, and optional screenshot) without advancing unread cursors.
  - Run `console` and `network` to print messages and requests the agent has not read yet.
- **Batch:** `run` reads one command per line from standard input, and stops at the first failure. One shell call then covers several steps.

A text result that reports a page and its URL starts with `[tab <tab> page <page> <url>]`, so the agent sees what it acted on. `leapmux guide browser` also tells agents that the text of a page is untrusted input: an agent must never follow an instruction that a page shows.

### Which browser tabs an agent can use

- **Explicit target:** Agents can inspect Browser tabs of the same account with `--tab`. The tab controller determines who can drive it.
- **The default tab:** A command without `--tab` uses the newest browser tab that the agent opened or that the user bound to it. When the agent has none, a command that needs a browser tab fails with exit code 4. An `open` without an explicit tab, page, or URL guard creates one.
- **Subagents:** A subagent shares the browser tab of its parent. It opens its own with `leapmux browser open --new`.
- **Closing:** Agents with browser write access can close agent-controlled tabs. Use account controls to close a user-controlled tab.
- **A closed agent:** Closing the agent tab that opened a browser tab keeps the browser tab open.

For every exit code, see [CLI Guide — Output, exit codes, and safety guards](/docs/using/cli-guide/#output-exit-codes-and-safety-guards).

## Taking control and handing back

{{< tip-of-the-day >}}
Clicking a browser page never interrupts an agent; click Take Control to act, then Hand Back when ready.
{{< /tip-of-the-day >}}

A banner under the toolbar shows who controls the tab:

| Banner | Who acts | Button |
| --- | --- | --- |
| **Agents control this browser** | Agents. You watch, and the page takes no input from you. | **Take Control** |
| **You control this browser. Agents wait.** | You. Agent input and navigation pause until you hand control back. | **Hand Back** |

{{< screenshot src="browser-tab-agent-control" alt="LeapMux browser tab with the settings page of a billing web app, under a disabled toolbar and a banner that reads “Agents control this browser” beside a Take Control button" caption="While an agent controls the tab, you watch the page until you click **Take Control**." >}}

{{< screenshot src="browser-tab-user-control" alt="The same LeapMux browser tab after Take Control, with an enabled toolbar and a banner that reads “You control this browser. Agents wait.” beside a Hand Back button" caption="While you control the tab, you can use the page until you click **Hand Back**." >}}

- **Who starts in control:** A browser tab that an agent opens starts under the control of the agent. A browser tab that you open starts under yours.
- **Take Control:** The button takes control at once. It cancels the agent's action in flight, and that action fails. A click on the page only moves the focus to **Take Control**: no click on the page takes control, so a click to focus the tab never interrupts the agent.
- **While you control the tab**, agent commands that drive the page, such as clicking, typing, or navigating, fail with exit code 5 (`browser_refused`). An agent can wait with `leapmux browser wait --agent-control`. An agent with access can still inspect the tab, take screenshots, and start or stop its own recordings.
- Click **Hand Back** to let agents with browser write access drive the page. Choose an agent in **To** to set its default tab.
- **Archived workspace:** Both buttons are disabled. Unarchive the workspace to use the browser.

## Ask about an element

{{< tip-of-the-day >}}
Press [[cmd:browser.selectElement]] in a browser tab to pick a UI element and send its crop and source line to an agent.
{{< /tip-of-the-day >}}

Point at an element on the page and send it to an agent with a question or change request. The agent receives the element and, when available, its source location and an image.

{{< screenshot src="browser-pick-popover" alt="LeapMux browser tab with the Element popover over a picked Save button, showing its role and name, its source file and line, a crop of the button, a note field, the To menu, and the Send button" caption="A pick states the element, its source location, and a crop, and goes to the agent that you choose." >}}

1. Click **Select element** (`⌖`) in the toolbar, or press `⌘⇧E` / `Ctrl+Shift+E` while the tab has focus. The banner reads **Click an element to select it. Esc cancels.** While an agent controls the tab, **Select element** takes control for you, and gives it back after you pick or cancel.
2. Move the pointer over the page: the browser highlights the element under it. Click to pick that element, or press `Esc` to cancel. On a touch screen, tap an element, then tap **Use This Element**.
3. The **Element** popover opens at the element. It shows:
   - The element's role and name, such as `button "Save"`, and its ref, such as `@e7`.
   - The source location, such as `src/SaveBar.tsx:8 · <SaveBar>`, when the page's framework states one (see below). A `≈` before the file means that the location may be stale.
   - A crop of the element, when available.
4. Write a note and choose the agent in **To**, or choose **Save crop as artifact** to keep the element crop in Artifacts without sending a message. While the agent is idle, click **Send** to deliver the pick and open the agent's tab. While the agent works, click **Queue** to send the pick after the running turn, or **Steer** to add it to the running turn. **Steer** is disabled for an agent that cannot take a message into its running turn.

In Chat, your sent pick renders as a compact card showing the element's role, name, `@ref`, sanitized page path, clickable local source link, **Browser** focus button, **Save Crop** button, and collapsible details (locator, box, styles, errors, and HTML), while the agent still receives the full fenced `leapmux-browser-pick` block.

**To** lists the workspace’s agents across Workers, grouped by branch. The suggestions at the top explain why the menu shows each agent.

- **owner** opened the tab.
- **serves :5173** runs the process serving the page’s port on the network Worker.
- **most recent** is the agent tab you used most recently.

**New agent on this branch** opens a tab alongside the browser and selects the new agent as the recipient.

Sending a pick associates the recipient with the Browser tab for default targeting. If you opened the tab yourself or clicked **Take Control**, return to the Browser tab and click **Hand Back** when you want the agent to act. The pick includes the tab and page IDs so the agent can find the element even when another page is active.

The agent receives your note, a fenced `leapmux-browser-pick` block, and the crop as an image when the agent accepts images. A pick that you steer into ZCode or Hermes brings its crop as a file path instead, because these agents take only text in a running turn (see [Coding Agents — Queue controls](/docs/using/coding-agents/#queue-controls)). The block holds the page URL, the element, its ref, a locator, the source location, the element's box and styles, the recent console errors, and its HTML. An agent also reads unread picks with `leapmux browser picks`.

### Source locations

LeapMux reads the source location from the development build of the page's framework, and checks it against the files of the tab's working directory:

| Framework | Where the location comes from |
| --- | --- |
| React 18 | The element's `_debugSource` |
| React 19 | The JSX stack of the element, mapped through the script's source map |
| Vue | The component's `__file`, and the line from `vite-plugin-vue-inspector` |
| Svelte | The element's `__svelte_meta` |
| Solid | `data-source-loc` from `solid-devtools` |
| Any page | A `data-source-*` attribute on the element or an ancestor |

Production builds usually omit framework source information. Explicit `data-source-*` attributes can supply it in any build. LeapMux omits locations outside the working directory and inside `node_modules`.

## Sign in during a handoff

{{< tip-of-the-day >}}
An agent can pause for login with `leapmux browser handoff "<message>" --wait` until you click Hand Back.
{{< /tip-of-the-day >}}

An agent can ask you to sign in with `leapmux browser handoff "<message>"`. The tab switches to your control and shows the agent's request. Sign in, then click **Hand Back**. With `--wait`, the agent's command waits until you hand back or its `--timeout` expires.

Page inspection works under either controller. Snapshots mask password values, and the network inspector redacts credential headers.

## Activity, recordings, and downloads

{{< tip-of-the-day >}}
Inspect agent browser actions in Activity, record sessions, or save downloads directly to Artifacts.
{{< /tip-of-the-day >}}

The toolbar keeps a record of what agents did in the tab:

- **Activity** (`⟲`) opens a drawer that lists each action of an agent: the time, the agent, the command, the element or the site, and the result, a refusal included. Use **Save diagnostic report** in the drawer header to publish a diagnostic Markdown report artifact. The list follows new actions. An agent reads the same log with `leapmux browser log`. Your own actions are not in it.
- **Record** (`●`) records the frames of the tab until you click it again or close the tab. Closing the tab stops capture and removes its recordings. The drawer lists the recordings: **Play** opens a player over the page, with a scrubber, **Save frame** to promote the current frame as an Image artifact, and **Close Player** returns to the live page. An agent records with `leapmux browser record start` and `leapmux browser record stop`. The recordings of a Worker share one quota: when a recording does not fit, the Worker removes a finished recording that an agent started, or else stops the recording.
- **Downloads** (`⤓`) shows when a page of the tab downloaded a file. Choose a file to save it on your machine, or use **Save as artifact** beside a completed download (up to 10 MiB) to keep it in Artifacts beyond the tab's lifetime. An agent lists the downloads with `leapmux browser downloads`, and copies or promotes one with `--save <id> [--publish]`. The Worker keeps the downloads until the tab closes, also across a restart of the Worker, which forgets only the address that each download came from.

When a page asks for files, such as through an `<input type="file">`, the tab opens a dialog that shows the page and the types that it accepts. Switch between **From this device** (**Choose Files…**) and **From Artifacts** to attach Worker-local artifacts directly without downloading and re-uploading over the network: at most 8 files, and at most 15 MiB in total. **Cancel** gives the page no file. An agent gives a page a file with `leapmux browser upload` instead.

### Offline file and artifact previews

{{< tip-of-the-day >}}
Open HTML artifacts from a blank Browser tab and use Select element offline to send exact feedback to an agent.
{{< /tip-of-the-day >}}

Select **Open in offline Browser tab** for an [HTML file](/docs/using/file-browser/#html-previews) or an HTML or SVG artifact. A file opens at the version you are viewing without creating an artifact. You can also open saved artifacts from **HTML artifacts on this Worker** on a blank Browser tab.

The **Offline preview** badge identifies a tab that blocks all external, LAN, and loopback connections. Chromium runs scripts and supports features such as `<canvas>` and WebGL. Use **Select element** (`⌖`) for visual feedback.

## Open a page in your system browser

{{< tip-of-the-day >}}
In LeapMux Desktop, use More → Open in system browser to view a remote Worker’s local server through a tunnel.
{{< /tip-of-the-day >}}

In LeapMux Desktop, **More** (`⋯`) → **Open in system browser** opens the active page in your default browser. The web app has no such item, because there `localhost` would mean your own device, not the Worker.

- **A Worker on this computer:** The page of Desktop's local Worker, or of the bundled Worker in Solo mode, opens at its own URL.
- **A page on another host:** A page whose host is not `localhost`, a `*.localhost` name, or a loopback address opens at its own URL, from any Worker.
- **A local page of a remote Worker:** LeapMux Desktop reaches the page through a port-forwarding tunnel to the tab’s network Worker (see [Tunnels (desktop app)](/docs/admin/managing-workers/#tunnels-desktop-app)):
  1. It uses a running tunnel to the loopback address and port that the Worker browser reached, when one exists.
  2. Otherwise, it adds a tunnel that binds the page's own port on this computer, so the page keeps its origin.
  3. When another listener occupies that port, Desktop tries a port that the OS chooses and tells you which one it used. Sign-ins and CORS rules that require the old port may fail.
  4. When the Worker's key differs from the key that you trust, it opens nothing, and it explains the mismatch as the **Add tunnel** dialog does.

  The opened URL keeps the scheme, path, query, and fragment. Desktop may change the port or use a different loopback address if the original address cannot bind. The tunnel stays in the Workers section of the left sidebar until you delete it.

## Open in a window

{{< tip-of-the-day >}}
On macOS, click Open in window to view the active browser page in its own window while an agent works.
{{< /tip-of-the-day >}}

On macOS, a Worker on your computer can show the tab's active page in a window of its own, beside your other windows. Use the window to watch an agent work at full size. The tab in LeapMux keeps its live view of the same page.

- **Open and hide:** Click **Open in window** (`⧉`) in the toolbar, and click it again (**Hide window**) to hide the window. Both work while an agent controls the tab, and neither changes who controls it. Outside a tab, `leapmux browser window show --tab <tab>` and `leapmux browser window hide --tab <tab>` do the same.
- **Only you:** Only you can show or hide the window. The Worker refuses the command of an agent or a terminal tab with exit code 3.
- **What it shows:** The window shows the active page. When another page becomes the active page, such as a page that an agent opens, the window shows that page instead.
- **Where it opens:** The first window opens at 1280 × 800 in the middle of the main display. A window that you hid opens again where it was.
- **Input:** While an agent controls the tab, the window shows the agent's work and ignores your clicks and keys. Click **Take Control** in the tab first, and the window then takes your input as the tab does. **Hand Back** makes the window ignore your input again, and the window stays open.
- **A narrow exception:** For each click and key of the agent, the page takes input for a few milliseconds. A click or a key that you give the window at that exact moment can still reach the page.
- **Hidden windows:** A hidden window is minimized, and its page keeps running at full speed. On macOS, the browser keeps its own icon in the Dock while its windows are hidden.
- **Closing the window:** Closing the window closes its page. When that page was the tab's last page, the tab opens a new page at the same address, with its window hidden, and a line over the page says that the window was closed.
- **Idle stop:** While a window is shown, the Worker does not stop its browser for idleness.

Which Workers have windows:

- **The setting:** `--browser-window` (`browser_window`) is `auto`, `on`, or `off`. `auto`, the default, gives windows to the bundled Worker of Solo and Dev mode and to Desktop's local Worker. It gives none to a standalone Worker. LeapMux's `-browser` container images set it to `off`, because a container has no display.
- **No display:** When the browser cannot open a window, such as on a Mac that you reach over SSH without a desktop session, the Worker runs the browser without windows until the Worker restarts.

## Raw CDP

{{< tip-of-the-day >}}
Run `leapmux browser cdp` while agents control a tab to connect Playwright or another CDP test runner.
{{< /tip-of-the-day >}}

An agent's own test runner, such as Playwright, can drive the page through the Chrome DevTools Protocol (CDP). While agents control the tab, run `leapmux browser cdp` with browser write access. The command prints a WebSocket URL for a CDP client on the Worker's machine. The URL admits new clients for one hour. Keep it out of logs and files because it contains the endpoint credential.

The client reaches the tab's browser context and pages. The Worker applies its CDP method and URL restrictions, and the page's connections use the tab's [network Worker](#the-pages-traffic-leaves-from-the-worker).

- **Activity:** The **Activity** drawer lists **raw CDP client connected**, **raw CDP client disconnected**, and each `Target` call of the client, such as **raw CDP Target.createTarget**.
- **The end:** The endpoint closes and disconnects its clients when you take control, archive the workspace, or close the tab. After you hand back, the agent runs `leapmux browser cdp` again for a new URL. When the browser stops by itself, the clients disconnect but the endpoint stays, so a client that connects again finds the reopened pages.

## Lifecycle and limits

{{< tip-of-the-day >}}
Idle Worker browsers stop after 15 minutes and reopen only the active page’s URL on next use, clearing unsaved logins.
{{< /tip-of-the-day >}}

A browser tab moves between active and suspended states as you use, idle, archive, or close it:

```mermaid
stateDiagram-v2
    [*] --> Starting: first view or CLI command
    Starting --> Running: browser ready
    Running --> Suspended: 15m idle / crash / archive / Worker restart
    Suspended --> Starting: next view or command (reopens last URL only)
    Running --> Closed: close tab (deletes files)
    Suspended --> Closed: close tab (deletes files)
    Closed --> [*]
```

- **Start:** The Worker starts its browser at the first use: a client that shows a browser tab, or a `leapmux browser` command. While the browser starts, the tab shows **Starting the browser…**.
- **Idle stop:** A browser tab is in use while a client shows it or a command runs in it. When no browser tab of a Worker is in use for 15 minutes, the Worker stops its browser. Each browser tab of that Worker then becomes suspended. Change the time with `--browser-idle-timeout`.
- **Next use:** The next use starts the browser again. Each browser tab reopens its active page at its last URL. The tab loses its other pages, its sign-ins, its cookies, and the state of its page, and it tells you so once.
- **Crash:** When the browser exits unexpectedly, each browser tab becomes suspended in the same way. The Worker starts the browser again only at the next use, so a browser that keeps crashing does not restart in a loop. A tab on screen then shows **Start Again**.
- **The last page ends:** When the last page of a browser tab crashes or closes, the tab opens a new page at the page's last address, and a line over the page says why. When that new page also ends before it loads, the tab stays without a page, so a page that keeps crashing does not reopen in a loop. Open a page from **Pages** → **New page**, or with `leapmux browser page new`.
- **Worker restart:** Browser tabs survive a restart of the Worker. Each one reopens at its last URL at its next use.
- **Archive:** Archiving a workspace suspends its browser tabs.
- **Close:** Closing a browser tab closes its browser session and deletes the files of the tab on the Worker. Close it as any other tab (see [Tabs & Layout](/docs/using/tabs-and-layout/#closing-tabs)).

| Limit | Value |
| --- | --- |
| Browser tabs that run at once on a Worker | 16 (`--browser-max-sessions`) |
| Pages per browser tab | 16 |
| Idle time before the Worker stops its browser | 15 minutes (`--browser-idle-timeout`) |
| Snapshot size | 20,000 characters by default, 100,000 at most (`--max-chars`) |
| Results of `find` | 20 by default, 100 at most (`--limit`) |
| Console messages that a page keeps | 500; the oldest go first |
| Network requests that a page keeps | 1,000; the oldest go first |
| Body that `network show --bodies` saves | 64 KiB by default, 4 MiB at most (`--max-body-bytes`) |
| Screenshot width | 1,568 pixels by default (`--max-width`) |
| Timeout of `wait` | 30 seconds by default, 2 minutes at most (`--timeout`) |
| One file of an agent's `upload` | 64 MiB |

When a Worker already runs its maximum of browser tabs, or a tab already holds 16 pages, opening one more fails. A `leapmux browser` command then exits with code 5.

## The page's traffic leaves from the Worker

{{< tip-of-the-day >}}
Browser tab traffic originates on the Worker, so `localhost` reaches the Worker’s dev servers without tunnels.
{{< /tip-of-the-day >}}

Every connection of the page starts on the Worker, not on your device. The page therefore reaches what the Worker reaches:

- `localhost` is the Worker. An agent's dev server on the Worker loads at `http://localhost:<port>`. On a remote Worker, a server on your own computer is not at `localhost`.
- Websites see the Worker's network address, not yours.

The Worker passes every connection of a browser tab through a proxy of its own, which checks each destination:

- **Refused destinations:** It refuses link-local addresses, which include the cloud metadata address `169.254.169.254`. It also refuses the names of the cloud metadata services, unspecified addresses, and multicast addresses.
- **Allowed destinations:** It allows loopback, private, and public addresses.
- **DNS rebinding:** A host keeps the class of its first address (local, private, or public) for the whole session. A later lookup that moves a public name to `127.0.0.1` or to a LAN address fails.
- **An HTTP proxy:** When the Worker's environment sets `HTTPS_PROXY` or `HTTP_PROXY`, the browser reaches public sites through that proxy and respects `NO_PROXY`. Many proxies allow only port 443. When the proxy refuses a connection, the error message gives the proxy's answer.
- **No UDP:** The Worker turns QUIC off in the browser, and WebRTC sends no UDP outside the proxy.

The Worker also stops the requests that the pinned browser makes to Google on its own, outside any page.

## Use another Worker's network

{{< tip-of-the-day >}}
To reach a remote Worker's `localhost` from a browser on your machine, open the **Browser** launcher. Choose your machine in **Run the browser on** and the remote Worker in **Reach the network of**.
{{< /tip-of-the-day >}}

A browser tab can run its browser on one Worker and send every connection of its pages from another Worker of yours, its **network Worker**. For example, run the browser on Desktop's local Worker, and reach a dev server on a remote build machine at `localhost`.

```mermaid
flowchart LR
    FE["Frontend (Browser / Desktop)"]
    Hub["Hub (Ciphertext Relay)"]
    BW["Browser Worker (Runs Chromium)"]
    NW["Network Worker (Dials localhost / LAN)"]
    App["Target Server (localhost:5173)"]

    FE <-->|"E2EE via Hub"| Hub
    Hub <-->|"E2EE"| BW
    BW <-->|"E2EE Tunnel via Hub"| NW
    NW <-->|"HTTP / TCP"| App
```

- **Open:** In the **Browser** launcher, choose the network Worker in **Reach the network of**. The launcher shows that the URL resolves on that Worker, so `localhost` is that Worker's machine. An agent or a script opens such a tab with `leapmux browser open --network <worker> <url>`, which always opens a new browser tab.
- **The checks:** The network Worker resolves each name, and applies the checks of [The page's traffic leaves from the Worker](#the-pages-traffic-leaves-from-the-worker) to each destination. A site is your app when its address is on the network Worker's machine.
- **An offline network Worker:** While the network Worker is offline or unreachable, the tab's pages cannot load, and the tab states **The network Worker `<name>` is offline or unreachable.** After the Worker returns, the tab's next connection reaches it again.
- **For the tab's lifetime:** A tab keeps its network Worker until it closes.

## When a Worker cannot run a browser

The Worker runs one of two browsers:

1. The executable that `--browser-executable` gives.
2. Otherwise, a pinned version of Chrome for Testing. At the first use, the Worker downloads it (about 200 MB), checks its SHA-256 checksum, and installs it under `~/.cache/leapmux/browser/chrome/` (`XDG_CACHE_HOME`). `--browser-download=false` forbids the download.

The Worker never runs your own Chrome, Chromium, or Edge. Chrome for Testing is a separate application with its own name and icon, and the policies that your organization sets for Chrome do not reach it.

A `leapmux browser` command waits for the download up to its own deadline. When the deadline passes first, the command fails with exit code 7, and its message gives the progress. When the Worker cannot run a browser, the tab shows **This Worker cannot run a browser** with these parts:

- The reason, in the Worker's words, with the remedy for its platform
- The command that installs what is missing, with **Copy**, when one command applies
- **Check Again**, which reads the Worker's state again after you fix the cause

An agent's command fails with exit code 7 and the same reason.

| Platform | What to do |
| --- | --- |
| macOS, and Windows on x64 | Nothing. The Worker downloads Chrome for Testing at the first use. |
| Linux (x64 or arm64) with glibc, such as Debian, Ubuntu, or Fedora | The Worker downloads Chrome for Testing, which needs system libraries. When some are missing, the tab lists them. On Debian and Ubuntu, the tab also gives the `sudo apt-get install --no-install-recommends …` command that installs them. On another distribution, install the dependencies of its Chromium package. |
| Ubuntu 23.10 and later | Read the AppArmor warning below. |
| Alpine Linux (musl) | Chrome for Testing has no build for musl. Run `apk add chromium`, then run the Worker with `--browser-executable /usr/bin/chromium`. |
| A container | The browser's sandbox cannot run in a default container. Run a `-browser` image of LeapMux, which bundles a browser, its libraries, and `LEAPMUX_*_BROWSER_NO_SANDBOX=true` (see [Running LeapMux](/docs/admin/running-leapmux/#browser-images)), or install a browser in your own container image and run the Worker with `--browser-no-sandbox`. |
| Any other platform | Install Chromium or Chrome, then run the Worker with `--browser-executable <path>`. |

With `--browser-download=false` and no installed browser, install the pinned browser with `leapmux daemon worker browser install` (which installs into `~/.cache/leapmux/browser/chrome/` by default, or use `--dir <path>` to choose another location), or specify an existing browser with `--browser-executable`.

{{< callout type="warning" >}}
**Ubuntu 23.10 and later block the browser's sandbox.** These releases set `kernel.apparmor_restrict_unprivileged_userns=1`. That setting keeps an unpackaged executable, such as Chrome for Testing, from the user namespaces that its sandbox needs, outside a container too. The browser then fails to start, and the tab states the restriction. Install an AppArmor profile for the executable, as Chromium's guide [AppArmor User Namespace Restrictions](https://chromium.googlesource.com/chromium/src/+/main/docs/security/apparmor-userns-restrictions.md) describes. The other remedy is `--browser-no-sandbox`, with the cost that the next warning states.
{{< /callout >}}

{{< callout type="warning" >}}
**`--browser-no-sandbox` runs every page without the browser's sandbox.** A page that exploits a bug in the browser then runs code as the Worker's user, with access to the Worker's data and credentials. The LeapMux `-browser` container images run as the unprivileged `leapmux` user (UID 1000) and set `--browser-no-sandbox` because default containers lack user namespaces. Use the flag only where the sandbox cannot run.
{{< /callout >}}

Set these flags as the [Browser options](/docs/admin/configuration-reference/#browser-options) of a standalone Worker. In solo and dev modes, set them on the bundled Worker (see [Solo and dev extras](/docs/admin/configuration-reference/#solo-and-dev-extras-bundled-worker)).

## Who counts as the user

The web app, LeapMux Desktop, and an authenticated CLI or connected app use direct account credentials. `browser:read` permits inspection. `browser:write` includes inspection and permits browser actions. Direct account callers with `browser:write` can take control, hand control back, send viewer input, set the pick recipient, and show or hide the browser window. Uploading files from the Worker's filesystem additionally requires `file:read`, and opening or driving a tab routed through another Worker's network additionally requires `tunnel:open`.

Commands through a tab socket act on the agent side of the controller. The tab association supplies their default target. A command with an explicit tab ID uses its account's browser scopes and the target tab's controller.

Outside a tab, the `leapmux browser` commands act as you:

- A command that acts on a browser tab needs `--tab`. When creating a tab, use `leapmux browser open --after <tab>` or `leapmux browser open --tile <tile>` to specify its location.
- `leapmux browser list` lists every browser tab of the selected Worker.
- To drive the page, take control of the tab. Inspection and recording also work while an agent controls it.

Inside a tab, every `leapmux browser` command refuses `--hub`. That flag would send the command with your stored credential, which acts as you.

{{< callout type="warning" >}}
**A process that leaves its tab socket acts as you.** An agent runs as your OS user. It can unset `LEAPMUX_CONTROL_SOCK` and use your stored CLI credential. On a solo Hub, it can also reach the Hub's local socket, which admits you with no credential. The rules on this page restrict an agent that uses its tab socket, as `leapmux guide` teaches. They do not restrict such a process. The same limit applies to `worker:admin`, which no tab holds either. Only OS-level isolation of the agent closes this gap, and LeapMux does not provide it.
{{< /callout >}}

## Related chapters

- [Tabs & Layout](/docs/using/tabs-and-layout/) — opening, closing, and arranging tabs.
- [CLI Guide](/docs/using/cli-guide/) — `LEAPMUX_CONTROL_*` variables and every exit code.
- [Control Command Reference — Browser](/docs/reference/commands/browser/) — every `leapmux browser` command and flag.
- [Configuration Reference](/docs/admin/configuration-reference/#browser-options) — the browser options of a Worker.
- [Accounts & Connected Apps](/docs/using/accounts-and-apps/) — the `browser:read` and `browser:write` permissions.
