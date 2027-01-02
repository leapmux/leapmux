---
title: "Computer Tabs"
description: "Stream the desktop of a Worker machine beside your agents, share control with an agent, enter secrets in private, and point at elements."
type: docs
weight: 11
---

A **Computer tab** shows the desktop of a Worker machine beside your agents. You and an agent share it: one side controls the desktop, and the other side watches.

{{< screenshot src="computer-agent-control" alt="A Computer tab with a desktop on which an application shows invoices. The line above the desktop says which agent controls this computer, beside the button Take Control. The cursor of the agent is on the button Export CSV of the application." caption="An agent works on the desktop. You watch until you take control." >}}

Computer Use is off by default on every Worker. To turn it on, [set up the Worker machine](/docs/workspace/computer-setup/) first.

## Open a Computer tab

1. Click **New Computer** in the [tab bar](/docs/workspace/open-a-tab/), or press `⇧⌘U` / `Ctrl+Shift+U`.
2. Choose the **Host Worker** and the **Session mode**, and click **Open Computer**.

| Session mode | What it shows | Where it works |
| --- | --- | --- |
| **Physical** | The desktop of the signed-in user. A Worker can have one such tab at a time. | macOS, Windows, and Linux with X11, not with Wayland |
| **Virtual** | An isolated desktop without a screen | Only Linux, where it is the default |

Before you open the physical desktop, close what an agent or another viewer of the tab must not see. [Protect your secrets](#protect-your-secrets) says what they can see.

A virtual desktop starts empty, and its applications have their own settings, without your sign-ins. An agent starts the programs there.

## Share control and hand it back

The line above the desktop says who has control.

| The line says | What you can do |
| --- | --- |
| **An agent controls this computer.** | Watch |
| **You control this computer. Agents wait.** | Use the desktop. An agent cannot act, but it can still read the screen. |
| **Local user controls this computer. Remote actions are paused.** | Watch, take control, or give it to an agent. |
| **Nobody controls this virtual desktop. The agent can start at any time.** | Watch, or take control. |

In a new tab, the local user controls a physical desktop. This is the person at the Worker machine. Nobody sits in front of a virtual desktop, so an agent works there without a click.

- **Take Control** works immediately, also while an agent acts.
- **Resume Agent** gives control to the agent in **To:**. On a virtual desktop, the agent needs this click only after it asked you for help.
- **Hand Back** gives control to the agent in **To:**. When you chose none, the local user has control of a physical desktop, and nobody has control of a virtual desktop.

{{< screenshot src="computer-user-control" alt="The line above the desktop says “You control this computer. Agents wait.” beside the buttons Private Entry and Hand Back." caption="After you take control, the line offers Private Entry and Hand Back." >}}

An agent that sends no request for 5 minutes loses control. On a physical desktop, click **Resume Agent** to give it back. On a virtual desktop, the agent takes control again with its next action. When you close your view while you have control, you lose control after 5 minutes. On a virtual desktop, the agent can then act again.

When you choose another agent in **To:**, the old agent loses control immediately, and the picture continues. On a physical desktop, click **Resume Agent** to start the new agent. On a virtual desktop, the new agent can start without a click.

While you have control, are in Private Entry, or record, no agent can close the tab or choose another agent for it. This also applies to a `leapmux` command in a terminal tab of LeapMux.

All views of a tab show the same display. While you have control, only the view in which you took control can select the display.

### Use the desktop

Click **Take Control** first.

- **Touch screen:** Tap to click, and swipe to scroll. When the button **1:1** shows the desktop in its real size, move the picture with two fingers. A finger cannot drag or make a right-click.
- **Shortcuts of LeapMux:** They stay in LeapMux. To send them to the desktop, choose **Send LeapMux Shortcuts to Desktop** in the menu **More Computer Options**. Shortcuts of your system and your web browser, such as `Ctrl+W`, always stay on your machine.
- **Option on a Mac:** `⌥` with a letter types the character of your keyboard, such as `€`. So from a Mac, you cannot send a shortcut that consists only of `Alt` and a letter.
- **Programs with administrator rights on Windows:** Windows refuses the input of LeapMux in such a program. The local user must use that program at the machine.

## Stop control at the machine

A person at the Worker machine can end the control of the physical desktop with the stop shortcut: `⌃⌥Esc` on macOS, and `Ctrl+Alt+Esc` on Windows and Linux. An agent or a viewer cannot press it from remote. The mouse and the other keys of the machine do not stop the control.

A teal border marks the display that you or an agent controls. The label at the top shows who has control and which shortcut stops it. During Private Entry, the border and the dot turn amber.

On Linux, screenshots and recordings of a physical desktop show the indicator, and a click on the indicator reaches the application below it.

{{< callout type="warning" >}}
**The stop shortcut does not work in every situation.** On macOS, it has no effect while a password field has the focus. Click outside of the field first. On Windows, it may have no effect while a program with administrator rights has the focus. To stop the control in any situation, run `leapmux daemon worker computer disable` at the machine.
{{< /callout >}}

## When LeapMux pauses the session

LeapMux pauses the session in these cases:

- The local user presses the stop shortcut.
- The signed-in user signs out, or the machine switches to the session of another user.
- The display that the tab shows is disconnected, or its size or its position changes. On Windows and Linux, a change of any display pauses the session.
- On a Mac, somebody stops the screen capture in the menu bar.
- On Linux, LeapMux can read no keyboard any more, so it cannot see the stop shortcut.
- LeapMux Computer Use stops, or it loses the connection to the Worker.

A pause takes control from you or from the agent, and releases each key and mouse button that is down. It also stops the sound and the recording, and no view shows the desktop any more.

The tab shows the reason. LeapMux never continues by itself after a pause:

1. Complete the step at the machine, such as signing in again.
2. Click **Hand Back / Resume**. After a pause, a virtual desktop needs this click too. Control then goes to the same side as after **Hand Back**. In the mode `observe`, the button is **Resume Viewing**.

### When the system gives no picture for a time

A lock screen and a prompt of the system do not pause the session. The side that has control can use them as any other window. But the system itself can take the picture away, or refuse the input:

- **Windows:** Windows shows its separate screen for a permission or for the lock.
- **macOS:** The display sleeps, macOS gives no picture of its lock screen, or LeapMux Computer Use lost its permission to control all applications.
- **Linux:** The lock screen of the machine runs on another console.

The tab then shows the reason over the last picture, and the session continues by itself when the system permits it. The same side keeps control. Until the session continues, a recording shows the last picture.

While somebody watches your physical desktop from remote, or records it, your display stays on, and your computer does not lock by itself. This applies to macOS, GNOME, and KDE. Lock the computer yourself when you leave it, or close the view.

## Protect your secrets

**LeapMux hides no application.** An agent, a viewer, and a recording see everything on the desktop, also an open password manager. An agent with control can also click and type in the password manager.

- **Close or lock your password manager** before you share the desktop.
- **Agents cannot read the value of a password field.** When the application shows the password on the screen, they can see it.
- **LeapMux does not read a copied password** when the application marked it as private in the clipboard. Without this mark, an agent can read it.

### Private Entry

Use Private Entry to enter a secret yourself. During this time, only your view shows the desktop, and no agent can read the screen or act.

{{< callout type="warning" >}}
**Private Entry does not cover the screen of the Worker machine.** A person in front of it still sees the desktop. After you exit, the other viewers and the agents see the desktop again too. Before you exit, close everything that they must not see.
{{< /callout >}}

1. Click **Take Control**, and then **Private Entry**. The sound and the recording stop.
2. Enter the secret.
3. Click **Exit Private Entry**. You keep control until you click **Hand Back**. To record again, start a new recording.

Private Entry also ends when your view loses its connection. You then lose control.

## Ask about an element

1. Click **Point & Ask** (a crosshair) in the toolbar, or press `⇧⌘E` / `Ctrl+Shift+E`.
2. Click an element, or drag over a region. Press `Esc` to cancel.
3. Write a note. To send the selection to the agent, choose the agent in **To:** and click **Send**. To ask privately beside the selection, click **Ask in Side Chat…**.

A [side chat](/docs/agents/side-chats/) takes your note and the text of the selection. It receives no picture and cannot control the desktop, take a screenshot, or make a recording. When you drag over a region, LeapMux Computer Use reads the text in the selected picture on the Worker. It does not save the picture for the side chat. If it finds no text or cannot read the picture, select another region.

{{< screenshot src="computer-pick-popover" alt="A box below the picked button Export CSV. It shows the role and the name of the button, its application, a picture of the button, a note, the To menu, and the button Send." caption="The box shows the element and its picture. The agent receives them with your note." >}}

To keep the picture of the element as an [artifact](/docs/workspace/artifacts/), click **Save Crop as Artifact**.

## Record and review

- **Save Screenshot as Artifact** keeps one picture of the desktop.
- **Start Recording** records the desktop without sound, until you click **Stop Recording**, until the session pauses, or until Private Entry begins. When you select another display, the recording keeps the size of its first picture, with black bars.
- **Activity & Recordings** plays the recordings, and saves a picture or a clip as an artifact. During the playback, a ring marks each click of an agent, and a box marks the area that changed.

{{< screenshot src="computer-recording-player" alt="The player with a recording. A ring marks a click on the button Export CSV, and a box marks the area that changed. The list Action timeline beside the picture shows the time of the click." caption="Click an action in the list to jump to its time." >}}

For 90 days, **Activity & Recordings** also lists who had control, each action of an agent, each pause, and each change of the policy. This list never contains the text that somebody typed.

The recordings of Computer tabs and browser tabs share 500 MB on each machine. When the space is full, LeapMux deletes old recordings, those of agents first. When you close the Computer tab, LeapMux deletes its recordings. Artifacts stay.

## Let an agent use the desktop

1. Ask the agent to open a Computer tab, or choose the agent in **To:** of a tab that you opened.
2. On a physical desktop, click **Resume Agent**.
3. The agent can ask you for help, for example with a sign-in. The tab then shows its request, and you get a notification in LeapMux and in your connected messaging channels. Click **Take Control**, do the step, and click **Hand Back**.

{{< callout type="warning" >}}
**While you have control, an agent can still see the screen.** It sees your user name, a one-time code, and the pages after the sign-in, but not the value of a password field. Start [Private Entry](#private-entry) before such a step.
{{< /callout >}}

An agent uses the commands of [`leapmux computer`](/docs/reference/commands/computer/). On a Linux desktop, it can start each program of the Worker machine with your rights, and the scope `computer:write` permits it.

Agents read the names of the buttons and the fields, which is faster and more exact than a picture. On Linux, some applications, such as Firefox, show them only when an agent starts them with `leapmux computer app open`. Run `leapmux guide computer` for the list.

Use a batch when the next steps are known. For example, on a form with a field labeled Parcel and a Submit button, run this command in a Unix shell.

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

Each line looks up its own label. An exact match wins over part of a label. If several controls match, the batch stops and lists their refs. Use a ref to select one. A diff lists the controls that appeared, disappeared or changed.

- Use `leapmux computer wait --app "System Settings" --focused` to check where typing will go. A visible background window satisfies the same wait without `--focused`.
- Use `leapmux computer find Parcel --wait 5s --context` for a label or value, its parent and position. Read the value from that result with `leapmux computer read e5 --value`. Replace `e5` with the returned ref.
- Use `leapmux computer snapshot -i` for common interactive controls. Add `--within e5` for one branch. Use a full snapshot for custom controls.
- Add `--offscreen` to `find` to include controls outside the visible area. An action on a ref marked `offscreen` asks the application to scroll to it. Some applications create controls only when they become visible.
- Drag between refs or positions, or give each endpoint a label, as in `leapmux computer drag --from-name Amber --to-name Sent`.
- Use `leapmux computer ocr --region 100,150,720,400 --plain` to read one rectangle. The numbers give its left edge, top edge, width and height in desktop coordinates. Omit `--plain` to keep the refs and desktop coordinates.

A `fill` reports `confirmed` only when LeapMux reads the requested text in the target field. A change in the picture alone cannot confirm it. LeapMux never reads a password field.

For ISO input such as `2027-01-15`, `2027-01`, `14:30` or `2027-01-15T14:30`, `fill` checks the browser and the order of the accessible parts (Y year, M month, D day, h hour, m minute, P AM/PM) against this table before typing, then reads the whole result.

| System and browser | Date | Month | Time | Local date and time | Text field pattern |
|---|---|---|---|---|---|
| macOS Safari | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| macOS Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Windows Edge | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Firefox (snap) | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

When an application has no such names, an agent can recognize the text in the picture. LeapMux Computer Use does this on the Worker machine, so the picture never leaves the machine for it.

## Related

- [Set Up Computer Use](/docs/workspace/computer-setup/): prepare a machine, and turn Computer Use on or off.
- [Browser Tabs](/docs/workspace/browser/): share one web page instead of a desktop.
