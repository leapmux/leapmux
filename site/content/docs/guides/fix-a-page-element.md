---
title: "Point at a Page Element to Fix It"
description: "Open your dev server beside an agent, click the button or the text that is wrong, and send it to the agent with a note, its source line, and a picture."
type: docs
weight: 3
---

You see a button on your page that does not work, and you do not know which file draws it. This guide shows how to click the button and send it to an agent. The agent receives the element, a picture of it, and in most cases the source file and the line.

## Before you begin

- A web project that starts a dev server, for example with `npm run dev`.
- An agent in the folder of that project. See [Start an Agent](/docs/agents/start-an-agent/).

## Send the element to the agent

{{< tip-of-the-day >}}
When you send a page element to an agent, write only what is wrong. LeapMux adds the page, the source line, the styles, and the recent console errors.
{{< /tip-of-the-day >}}

1. Click **New Terminal** in the tab bar, open the terminal in the folder of the project, and start the dev server. Note its port, for example `5173`.
2. Click **New Browser** in the tab bar, or press `⇧⌘B` / `Ctrl+Shift+B`. Type the port in **URL**, and click **Open**. Your page appears. The browser runs on the machine of your agent, so this also works for a remote machine.
3. Click the **Select Element** icon in the toolbar, or press `⇧⌘E` / `Ctrl+Shift+E`.
4. Click the element that is wrong. The **Element** box opens and shows its name, its source line, and a picture.
5. Write what is wrong, for example:

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. Select your agent in the **To:** menu, and click **Send**. The tab of the agent opens, and the agent starts to work. When it works already, choose **Queue** to send the element after the turn, or **Steer** to add it to the turn.

{{< screenshot src="browser-pick-popover" alt="The Element box over a Save button. It shows the name of the button, the source line src/SaveBar.tsx:8, a picture of the button, a note, the To menu, and the Send button." caption="The agent receives the element, its source line, the picture, and your note." >}}

## Check the correction

1. Go back to the browser tab. Most dev servers load the page again after a file changes. If yours does not, click **Reload**.
2. Try the element again. If it is still wrong, select it once more, and tell the agent what you see now.
3. To let the agent test the page itself, click **Hand Back**. The line above the page then says **Agents control this browser**. Ask the agent to click the element and to report the result.

## Let the agent do all of it

An agent with the [Agent Skills](/docs/cli/agent-skills/) can open the page, find the problem, and check its own correction. Send it this message:

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## From the command line

Run these commands in a terminal tab of LeapMux. Replace `5173` with your port. The first command opens the page in a new browser tab:

```sh
leapmux browser open http://localhost:5173 --focus
```

Select an element in this tab, as in steps 3 and 4. If the line above the page says that agents control it, LeapMux takes control for the selection. Then go back to the terminal tab. This command prints what you selected, and saves the picture to a file:

```sh
leapmux browser picks --all --save-crops
```

[Let an Agent Use the Browser](/docs/cli/agent-browser/) lists the commands that click, type, and check a page.

## When the source line appears

LeapMux reads the source file and line from the development build of the page:

- **React and Svelte:** No setup is necessary.
- **Vue:** LeapMux shows the file. To get the line too, add `vite-plugin-vue-inspector`.
- **Solid:** Add `solid-devtools`.
- **Any other page:** Put an attribute such as `data-source-loc="src/SaveBar.tsx:8"` on the element, or on an element around it.

The file must be in the folder of the browser tab, and not in `node_modules`. The sign `≈` before the file means that the line can be out of date.

## If something goes wrong

- **The box shows no source line:** The page is not a development build, or its framework [needs a plug-in](#when-the-source-line-appears). The agent can still find the element by its name and its HTML.
- **The page does not open:** Make sure that the dev server runs on the same machine as the browser. Leave **URL** empty, and click **Open** to see the servers on that machine.
- **The page ignores your clicks:** An agent controls it. Click **Take Control**.

## Next steps

- [Review a Change and Send Comments](/docs/guides/review-a-change/) — read the correction before you commit it.
- [Browser Tabs](/docs/workspace/browser/) — sign in, test a phone layout, and record a tab.
