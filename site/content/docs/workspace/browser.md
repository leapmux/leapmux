---
title: "Browser Tabs"
description: "Open a live web page beside your agents, use it yourself or watch an agent use it, ask about an element on the page, and sign in when an agent needs it."
type: docs
weight: 10
---

A **browser tab** shows a live web page beside your agents. You and your agents share the page: one side controls it, and the other side watches. The browser runs on the machine of your agent, so `localhost` is that machine. The dev server of an agent opens without a tunnel, also on a remote machine.

This page is for you at the screen. Agents use commands, which [Let an Agent Use the Browser](/docs/cli/agent-browser/) explains. To choose or restrict the browser of a machine, see [Browser Support on a Worker](/docs/self-hosting/worker-browser/).

## Open a page

{{< tip-of-the-day >}}
Type only a port, such as `5173`, in the address field of a browser tab and press `Enter` to open that dev server.
{{< /tip-of-the-day >}}

1. Select the tab of the agent whose page you want to see. The new browser tab uses the same machine and the same folder.
2. Click **New Browser** (a globe) in the [tab bar](/docs/workspace/open-a-tab/), or press `⇧⌘B` / `Ctrl+Shift+B`.
3. Enter an address in **URL**, such as `localhost:5173`.
4. Click **Open**.

The page appears in the tab. A line above it says **You control this browser. Agents wait.**

The first browser tab on a machine takes longer, because LeapMux downloads a browser of about 200 MB. It never uses your own Chrome, so a browser tab does not have your extensions or sign-ins.

If you do not know the port, leave **URL** empty. The blank page lists the dev servers that run on the machine, and the agent or terminal that runs each one. Click a server to open it.

The address can be a port, a host, or a complete URL. Without `http://` or `https://`, LeapMux uses `http://` for a port, `localhost`, a private IP address, and a name without a dot, such as `devbox`. It uses `https://` for every other host. A browser tab opens only `http://` and `https://` addresses and the blank page `about:blank`, so it cannot open a file with `file://`.

## Use the page

While you control the tab, the page takes your clicks and keys, and copy and paste use your own clipboard.

- **Several pages:** One browser tab holds up to 16 pages. A link that opens a new window adds a page. Switch between the pages in the **Pages** menu, which shows the current page, such as `p1`.
- **Back and forward:** While a browser tab has focus, **Go Back** and **Go Forward** walk the page’s own history first, then continue into your [LeapMux navigation history](/docs/workspace/tabs/#navigate-back-and-forward).
- **Test a phone layout:** Open **Viewport Size** and choose **390 × 844**. **Fit to Pane** makes the page follow the size of the tile again.
- **Two accounts at once:** Each ephemeral browser tab has its own cookies. Sign in with a different account in each tab, or use a persistent profile below.
- **Files:** When the page asks for a file, choose one **From this device** or **From Artifacts**. You can give at most 8 files at a time, with 15 MiB in total.
- **On a phone:** Tap a text field to type. If the keyboard does not open, tap **Show Keyboard**. The page has no pinch zoom. **Select Element**, **Activity**, and **Record** are in the **More** (`⋯`) menu.

## Take control and hand it back

{{< tip-of-the-day >}}
A click on a page that an agent controls never interrupts the agent. Click Take Control to act, then Hand Back when you are done.
{{< /tip-of-the-day >}}

The line above the page says who controls the tab.

| The line says | What you can do |
| --- | --- |
| **Agents control this browser** | Watch. The page ignores your clicks and keys. |
| **You control this browser. Agents wait.** | Use the page. An agent cannot click, type, or open an address. |

{{< screenshot src="browser-tab-agent-control" alt="A browser tab with the settings page of a billing app. The toolbar is disabled, and the line above the page reads “Agents control this browser” beside the button that takes control." caption="An agent controls this tab. You watch until you take control." >}}

A tab that an agent opens starts under the control of agents. A tab that you open starts under yours.

- **Take Control** works at once. It cancels the action that the agent runs at that moment, and the agent gets an error.
- **Hand Back** lets agents continue.
- **To:** selects an agent. Its commands use this tab by default, and it receives the elements that you pick.

While you control the page, an agent can still read it, take screenshots, and record the tab.

## Ask about an element

{{< tip-of-the-day >}}
Press [[cmd:browser.selectElement]] in a browser tab, click an element, and send it to an agent with a question and its source line.
{{< /tip-of-the-day >}}

Point at a part of the page instead of describing it. [Point at a Page Element to Fix It](/docs/guides/fix-a-page-element/) shows a complete example.

1. Click **Select Element** (a crosshair) in the toolbar, or press `⇧⌘E` / `Ctrl+Shift+E`. If an agent controls the tab, LeapMux takes control for you and gives it back after your click.
2. Click the element on the page. On a touch screen, tap the element, then tap **Use This Element**. Press `Esc` to cancel.
3. Write your question or your request in the **Element** box, and choose the agent in **To:**.
4. Click **Send**. The tab of the agent opens. While the agent works, two other buttons replace **Send**: **Queue** sends the element after the current turn, and **Steer** adds it to the current turn.
5. If you control the tab, click **Hand Back** when the agent needs the page.

{{< screenshot src="browser-pick-popover" alt="The Element box over a picked Save button. It shows the role and name of the button, its source file and line, a picture of the button, a note, the To menu, and the Send button." caption="The box shows the element, its source line, and a picture. The agent receives them with your note." >}}

The agent also receives the address of the page, the styles and the HTML of the element, and recent errors. It receives the picture only when it accepts images.

To ask about the element without a message to the agent, click **Ask in Side Chat…** at the top of the box. The box closes, and your note becomes the question. A [side chat](/docs/agents/side-chats/) does not receive the picture.

The source line needs a development build of the page, and some frameworks need a plugin. See [When the source line appears](/docs/guides/fix-a-page-element/#when-the-source-line-appears).

## Sign in for an agent

{{< tip-of-the-day >}}
Tell an agent to hand you the browser when a page needs a sign-in. You sign in, click Hand Back, and the agent continues.
{{< /tip-of-the-day >}}

An agent can ask you to do a step that it cannot do, such as a sign-in or a CAPTCHA.

{{< callout type="warning" >}}
**An agent can read the password that you send.** LeapMux hides passwords only in some places, such as the text in a password field. It does not hide the data that a request sends, and your sign-in request often holds your password. An agent can read it, also while you control the tab. After you hand the tab back, the agent uses the site as you, and it can read your session. Sign in only with an account that you trust the agent with, such as a test account.
{{< /callout >}}

1. LeapMux notifies you that the agent asks you to take over a browser tab. Open the tab. The line above the page shows the request of the agent.
2. Sign in on the page.
3. Click **Hand Back**.

## Watch, record, and save

{{< tip-of-the-day >}}
Click Activity in a browser tab to see each action that an agent took on the page, with its time and its result.
{{< /tip-of-the-day >}}

- **Activity** lists what agents did in this tab. It does not list your own actions.
- **Record** records the tab until you click it again. When you resize the page during a recording, the recording keeps the size of its first picture, with black bars. Open **Activity** to play a recording. The recordings of one machine share 500 MB. When the space is full, LeapMux deletes old recordings, those of agents first.
- **Downloads** appears after a page downloads a file. Choose a file to save it on your device.
- **More** (`⋯`) saves the page as an [artifact](/docs/workspace/artifacts/): a screenshot, a report with screenshots in three sizes, or a diagnostic report. The diagnostic report holds a screenshot, the console errors, the requests, and the activity.

When you close the browser tab, LeapMux deletes its recordings and downloads. Artifacts stay.

### Watch in a separate window

When the browser runs on your own Mac, click **Open in Window** in the toolbar to see the page in a window of its own. While an agent controls the tab, the window ignores your input. To hide the window, click **Hide Window**. Do not close the window itself, because the page then loads again. Linux and Windows do not have this window.

## Open the page in your own browser

{{< tip-of-the-day >}}
In LeapMux Desktop, choose More → Open in System Browser to open the page of a remote dev server in your own browser.
{{< /tip-of-the-day >}}

In LeapMux Desktop, choose **More** (`⋯`) → **Open in System Browser**. The web app does not have this item.

For the `localhost` page of a remote machine, LeapMux Desktop opens a [tunnel](/docs/machines/tunnels/) first. The tunnel stays open until you delete it. When the port of the page is in use on your computer, the tunnel uses another port, and LeapMux tells you which one. A sign-in that expects the first port can then fail.

## Use the network of another machine

{{< tip-of-the-day >}}
A browser on your own computer can show the `localhost` of a remote machine. In the browser launcher, choose the remote machine in Reach the network of.
{{< /tip-of-the-day >}}

A page normally uses the network of the machine that runs the browser. You can separate the two in the launcher:

- **Run the browser on** is the machine that runs the browser.
- **Reach the network of** is the machine whose network the page uses. `localhost` is that machine.

For example, run the browser on your laptop and reach the network of a build server that cannot run a browser. To change the network later, open a new tab.

## Keep sign-ins with a profile

By default, a browser tab starts with an empty profile and forgets its sign-ins when the browser stops. To keep cookies and local storage across idle stops and restarts of the machine, choose a **persistent profile**:

1. Click **New Browser** (`⇧⌘B` / `Ctrl+Shift+B`) to open the browser launcher.
2. Under **Browser profile**, choose an existing profile, or click **Manage Profiles…** to create, rename, or delete profiles on that Worker.
3. Click **Open**.

{{< screenshot src="browser-profiles" alt="The Manage Browser Profiles dialog showing persistent profiles, their idle status, and Rename and Delete buttons" caption="Create, rename, or delete persistent browser profiles on that Worker." >}}

- **One tab at a time:** Each profile belongs to one browser tab at a time on its Worker. Open a profile only when no other tab uses it.
- **Stored on the Worker:** LeapMux keeps the profile directory on the Worker that owns it. Stopping the browser or restarting the Worker keeps the profile.
- **Delete to clear:** Click **Delete** in **Manage Profiles…** (or run `leapmux browser profile delete`) to remove the profile and its saved browser data. You cannot delete a profile while a tab uses it.
- **Browser toolbar:** A tab that uses a persistent profile shows the profile name in the browser toolbar beside the address bar.

## When the browser stops

{{< tip-of-the-day >}}
An ephemeral browser tab that nobody uses for 15 minutes stops and forgets its sign-ins. Use a persistent profile when you want cookies to survive restarts.
{{< /tip-of-the-day >}}

A page keeps running while you use another tab, another workspace, or another device. It stops in these cases:

- **No browser tab on that machine was in use for 15 minutes.** A tab is in use while it is on a screen, while it records, while its separate window is open, and while an agent runs a command in it.
- **You archived the workspace.**
- **LeapMux restarted on that machine.**

When you open the tab again, or click **Start Again** in it, LeapMux loads the last address of the current page. For an ephemeral tab, the other pages, the sign-ins, and unsaved text are gone. For a tab with a persistent profile, its cookies and local storage return when the browser starts again.

## If something goes wrong

- **“This Worker cannot run a browser”:** The tab shows the reason. When one command solves the problem, the tab shows that command too. Click **Run in Terminal** to run it on that Worker, or click **Copy** to run it yourself. The terminal opens in a floating window beside the tab, and the tab checks again automatically when the command finishes. On a phone, the terminal opens in the same tile and the tab checks again when you return. See [Browser Support on a Worker](/docs/self-hosting/worker-browser/).
- **The picture of the page does not change any more:** Choose **More** (`⋯`) → **Reload Session** to connect the tab to the browser again.
- **The page crashed:** LeapMux opens the page again. If it crashes again before it loads, open a new page with **Pages** → **New Page**.
- **“at most 16 browser tabs run at once on this Worker”:** Close browser tabs that you do not need. A tab whose browser stopped also counts until you close it.
- **The address field and the buttons are disabled:** An agent controls the tab. Click **Take Control**. In an archived workspace, unarchive the workspace first.

## Related

- [Let an Agent Use the Browser](/docs/cli/agent-browser/): the commands and what an agent can read.
- [Point at a Page Element to Fix It](/docs/guides/fix-a-page-element/): one example from start to end.
- [Artifacts](/docs/workspace/artifacts/): keep, compare, and quote a screenshot.
