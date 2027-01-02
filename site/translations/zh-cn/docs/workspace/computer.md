---
title: "电脑标签页"
description: "在智能体旁边实时显示 Worker 所在机器的桌面，与智能体共享控制权，私密地输入机密信息，并点选元素。"
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

电脑标签页（**Computer tab**）会在智能体旁边显示 Worker 所在机器的桌面。您和智能体共用该桌面：一方控制桌面，另一方观看。

{{< screenshot src="computer-agent-control" alt="显示桌面的电脑标签页，桌面上的应用程序列出了发票。桌面上方的文字说明哪个智能体正在控制此电脑，旁边是 Take Control 按钮。智能体的光标位于应用程序的 Export CSV 按钮上。" caption="智能体正在桌面上工作。在取得控制权之前，您只能观看。" >}}

每个 Worker 默认关闭 Computer Use。如需将其开启，请先[设置 Worker 所在的机器](/docs/workspace/computer-setup/)。

## 打开电脑标签页 {#open-a-computer-tab}

1. 点击[标签栏](/docs/workspace/open-a-tab/)中的 **New Computer**，或按 `⇧⌘U` / `Ctrl+Shift+U`。
2. 选择 Worker（**Host Worker**）和会话模式（**Session mode**），然后点击 **Open Computer**。

| 会话模式 | 显示内容 | 适用环境 |
| --- | --- | --- |
| **Physical** | 已登录用户的桌面。每个 Worker 同一时间只能有一个这样的标签页。 | macOS、Windows，以及使用 X11 的 Linux，不支持 Wayland |
| **Virtual** | 没有实体屏幕的隔离桌面 | 仅限 Linux，也是 Linux 上的默认模式 |

打开物理桌面（Physical）之前，请关闭所有不能让智能体或该标签页的其他观看者看到的内容。如需了解他们能看到哪些内容，请参阅[保护机密信息](#protect-your-secrets)。

虚拟桌面（Virtual）启动时是空的。其中的应用程序有自己的设置，不带有您的登录状态。虚拟桌面上的程序由智能体启动。

## 共享控制权与交还控制权 {#share-control-and-hand-it-back}

桌面上方的一行文字会说明控制权在谁手中。

| 显示的文字 | 可以执行的操作 |
| --- | --- |
| **An agent controls this computer.** | 观看 |
| **You control this computer. Agents wait.** | 使用桌面。智能体无法操作，但仍可以读取屏幕。 |
| **Local user controls this computer. Remote actions are paused.** | 观看、取得控制权，或将控制权交给智能体。 |
| **Nobody controls this virtual desktop. The agent can start at any time.** | 观看，或取得控制权。 |

在新标签页中，物理桌面的控制权属于本地用户，即 Worker 所在机器前的人。虚拟桌面前没有人，因此智能体无需您点击即可在其中工作。

- **Take Control** 会立即生效，即使智能体正在操作也是如此。
- **Resume Agent** 会将控制权交给 **To:** 中的智能体。在虚拟桌面上，只有在智能体向您请求协助之后，才需要点击此按钮。
- **Hand Back** 会将控制权交给 **To:** 中的智能体。如果您没有选择智能体，物理桌面的控制权归本地用户，虚拟桌面则无人控制。

{{< screenshot src="computer-user-control" alt="桌面上方的文字为“You control this computer. Agents wait.”，旁边是 Private Entry 和 Hand Back 按钮。" caption="取得控制权后，桌面上方会显示 Private Entry 和 Hand Back。" >}}

如果智能体在 5 分钟内没有发送任何请求，就会失去控制权。在物理桌面上，点击 **Resume Agent** 可以将控制权重新交给它。在虚拟桌面上，智能体会在下一次执行操作时重新取得控制权。如果您在拥有控制权时关闭自己的视图，您会在 5 分钟后失去控制权。在虚拟桌面上，智能体此后可以再次执行操作。

当您在 **To:** 中选择另一个智能体时，原来的智能体会立即失去控制权，画面不会中断。在物理桌面上，点击 **Resume Agent** 让新的智能体开始操作。在虚拟桌面上，新的智能体无需您点击即可开始操作。

在您拥有控制权、处于 Private Entry 或正在录制期间，任何智能体都无法关闭该标签页，也无法为该标签页选择另一个智能体。在 LeapMux 的终端标签页中运行的 `leapmux` 命令同样无法执行这些操作。

同一标签页的所有视图都显示同一个显示器。在您拥有控制权期间，只能在您取得控制权时所用的那个视图中选择显示器。

### 使用桌面 {#use-the-desktop}

先点击 **Take Control**。

- **触摸屏：**\ 轻触即可点击，滑动即可滚动。当 **1:1** 按钮以实际大小显示桌面时，用两根手指移动画面。无法用手指执行拖动操作或右键点击。
- **LeapMux 的快捷键：**\ 这些快捷键只在 LeapMux 中生效。如需将其发送到桌面，请在 **More Computer Options** 菜单中选择 **Send LeapMux Shortcuts to Desktop**。您的系统和 Web 浏览器的快捷键（例如 `Ctrl+W`）始终只在您自己的机器上生效。
- **Mac 上的 Option 键：**\ `⌥` 与字母键一起按下时，会输入您的键盘上的相应字符，例如 `€`。因此，在 Mac 上无法发送仅由 `Alt` 和一个字母组成的快捷键。
- **Windows 上具有管理员权限的程序：**\ Windows 会拒绝 LeapMux 在此类程序中的输入。必须由本地用户在这台机器上操作该程序。

## 在 Worker 所在的机器上停止控制 {#stop-control-at-the-machine}

Worker 所在机器前的人可以使用停止快捷键结束对物理桌面的控制：在 macOS 上为 `⌃⌥Esc`，在 Windows 和 Linux 上为 `Ctrl+Alt+Esc`。智能体或观看者无法远程按下该快捷键。使用这台机器的鼠标或按其他按键不会停止控制。

您或智能体正在控制的显示器上会出现青绿色边框。顶部的标签显示谁在控制，以及可用哪个快捷键停止控制。使用 Private Entry 时，边框和圆点会变为琥珀色。

在 Linux 上，物理桌面的屏幕截图和录屏都会显示控制指示器。点击指示器时，下方的应用程序会收到这次点击。

{{< callout type="warning" >}}
**停止快捷键并非在所有情况下都有效。** 在 macOS 上，当密码输入框获得焦点时，该快捷键不起作用。请先点击该输入框以外的位置。在 Windows 上，当具有管理员权限的程序获得焦点时，该快捷键可能不起作用。如需在任何情况下都能停止控制，请在这台机器上运行 `leapmux daemon worker computer disable`。
{{< /callout >}}

## LeapMux 何时暂停会话 {#when-leapmux-pauses-the-session}

在以下情况下，LeapMux 会暂停会话：

- 本地用户按下停止快捷键。
- 已登录的用户注销，或这台机器切换到其他用户的会话。
- 标签页显示的显示器断开连接，或者其大小或位置发生变化。在 Windows 和 Linux 上，任何显示器发生变化都会暂停会话。
- 在 Mac 上，有人在菜单栏中停止屏幕采集。
- 在 Linux 上，LeapMux 无法再读取任何键盘的输入，因此无法识别停止快捷键。
- LeapMux Computer Use 停止运行，或失去与 Worker 的连接。

暂停时，LeapMux 会收回您或智能体的控制权，并释放所有按住的键盘按键和鼠标按键。它还会停止声音和录制，所有视图都不再显示桌面。

标签页会显示原因。暂停后，LeapMux 绝不会自动继续：

1. 在机器上完成所需的步骤，例如重新登录。
2. 点击 **Hand Back / Resume**。虚拟桌面在暂停后也需要点击此按钮。随后，控制权的归属与点击 **Hand Back** 后相同。在 `observe` 模式下，该按钮为 **Resume Viewing**。

### 系统暂时不提供画面时 {#when-the-system-gives-no-picture-for-a-time}

锁屏界面和系统提示不会暂停会话。拥有控制权的一方可以像使用其他任何窗口一样使用它们。但系统本身可能会停止提供画面，或拒绝输入：

- **Windows：**\ Windows 显示其用于权限确认或锁屏的独立屏幕。
- **macOS：**\ 显示器进入睡眠状态、macOS 不提供其锁屏界面的画面，或者 LeapMux Computer Use 失去了控制所有应用程序的权限。
- **Linux：**\ 机器的锁屏界面在另一个控制台上运行。

此时，标签页会在最后的画面上显示原因。系统允许后，会话会自动继续。控制权仍属于原来的一方。在会话继续之前，录制内容会显示最后的画面。

当有人远程观看或录制您的物理桌面时，您的显示器会保持开启，电脑也不会自动锁定。这适用于 macOS、GNOME 和 KDE。离开电脑时，请自行锁定电脑，或关闭该视图。

## 保护机密信息 {#protect-your-secrets}

**LeapMux 不会隐藏任何应用程序。** 智能体、观看者和录制内容都能看到桌面上的一切，包括已打开的密码管理器。拥有控制权的智能体还可以在密码管理器中点击和输入。

- **共享桌面之前，请关闭或锁定密码管理器。**
- **智能体无法读取密码输入框的值。** 如果应用程序在屏幕上显示密码，智能体就能看到该密码。
- **LeapMux 不会读取已复制的密码**，前提是应用程序已在剪贴板中将其标记为私密。如果没有该标记，智能体可以读取该密码。

### Private Entry {#private-entry}

使用 Private Entry 可以自行输入机密信息。在此期间，只有您的视图显示桌面，任何智能体都无法读取屏幕或执行操作。

{{< callout type="warning" >}}
**Private Entry 不会遮住 Worker 所在机器的屏幕。** 屏幕前的人仍然能看到桌面。退出后，其他观看者和智能体也会重新看到桌面。退出之前，请关闭所有不能让他们看到的内容。
{{< /callout >}}

1. 点击 **Take Control**，然后点击 **Private Entry**。声音和录制会停止。
2. 输入机密信息。
3. 点击 **Exit Private Entry**。在您点击 **Hand Back** 之前，控制权仍属于您。如需再次录制，请开始新的录制。

如果您的视图失去连接，Private Entry 也会结束。此时您会失去控制权。

## 针对元素提问 {#ask-about-an-element}

1. 点击工具栏中的 **Point & Ask**（十字准线图标），或按 `⇧⌘E` / `Ctrl+Shift+E`。
2. 点击一个元素，或拖选一个区域。按 `Esc` 可以取消。
3. 填写说明。如需将所选内容发送给智能体，请在 **To:** 中选择智能体，然后点击 **Send**。如需在所选内容旁私下提问，请点击 **Ask in Side Chat…**。

[侧边聊天](/docs/agents/side-chats/)会收到您的说明和所选内容的文本。它不会收到图片，也无法控制桌面、截屏或录制桌面。拖选区域时，LeapMux Computer Use 会在 Worker 所在的机器上识别所选区域内的图片文字，不会为侧边聊天保存图片。如果没有找到文本或无法读取图片，请选择其他区域。

{{< screenshot src="computer-pick-popover" alt="所选取的 Export CSV 按钮下方显示的框。其中有按钮的角色和名称、所属应用程序、按钮图片、说明、To 菜单，以及 Send 按钮。" caption="该框显示元素及其图片。智能体会收到这些内容以及您的说明。" >}}

如需将元素的图片保留为 [artifact](/docs/workspace/artifacts/)，请点击 **Save Crop as Artifact**。

## 录制与查看 {#record-and-review}

- **Save Screenshot as Artifact** 会保存一张桌面图片。
- **Start Recording** 会开始录制桌面，但不录制声音。您点击 **Stop Recording**、会话暂停或 Private Entry 开始时，录制会停止。如果您选择另一个显示器，录制内容会保持第一个画面的尺寸，并显示黑边。
- **Activity & Recordings** 可以播放录制内容，并将图片或片段保存为 artifact。播放时，圆环标记智能体的每次点击，方框标记发生变化的区域。

{{< screenshot src="computer-recording-player" alt="显示录制内容的播放器。圆环标记对 Export CSV 按钮的点击，方框标记发生变化的区域。画面旁边的 Action timeline 列表显示点击的时间。" caption="点击列表中的操作，即可跳转到相应的时间。" >}}

**Activity & Recordings** 还会列出 90 天内谁拥有过控制权、智能体的每次操作、每次暂停以及策略的每次更改。此列表绝不会包含任何人输入的文本。

在每台机器上，电脑标签页和浏览器标签页的录制内容共用 500 MB 空间。空间用尽时，LeapMux 会删除旧的录制内容，并优先删除智能体的录制内容。关闭电脑标签页时，LeapMux 会删除其录制内容。artifact 会保留。

## 让智能体使用桌面 {#let-an-agent-use-the-desktop}

1. 让智能体打开电脑标签页，或在您打开的标签页的 **To:** 中选择智能体。
2. 在物理桌面上，点击 **Resume Agent**。
3. 智能体可以请您协助，例如完成登录。此时标签页会显示它的请求，您也会在 LeapMux 和已连接的消息渠道中收到通知。点击 **Take Control**，执行该步骤，然后点击 **Hand Back**。

{{< callout type="warning" >}}
**在您拥有控制权期间，智能体仍可以看到屏幕。** 它能看到您的用户名、一次性验证码和登录后的页面，但看不到密码输入框的值。执行此类步骤之前，请先启动 [Private Entry](#private-entry)。
{{< /callout >}}

智能体使用 [`leapmux computer`](/docs/reference/commands/computer/) 的命令。在 Linux 桌面上，智能体只要拥有 `computer:write` 权限，就能以您的权限启动 Worker 所在机器上的任何程序。

智能体会读取按钮和输入框的名称，这比识别图片更快、更准确。在 Linux 上，某些应用程序（例如 Firefox）只有在智能体使用 `leapmux computer app open` 启动时，才会提供这些名称。如需查看应用程序列表，请运行 `leapmux guide computer`。

如果已经知道接下来要执行哪些步骤，请批量执行命令。例如，表单上有一个标签为 Parcel 的输入框和一个 Submit 按钮。在 Unix shell 中运行以下命令。

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

每行命令都会按该行指定的标签查找控件。完全匹配优先于部分匹配。如果有多个控件匹配，批处理就会停止，并列出这些控件的 ref。使用 ref 指定其中一个控件。差异中会列出新出现、消失或发生变化的控件。

- 使用 `leapmux computer wait --app "System Settings" --focused` 检查键盘输入是否会发送到“系统设置”（System Settings）。如果省略 `--focused`，可见的后台窗口也能满足等待条件。
- 使用 `leapmux computer find Parcel --wait 5s --context` 查找标签或值，同时查看控件的父元素和位置。使用 `leapmux computer read e5 --value` 读取结果中该控件的值。将 `e5` 替换为返回的 ref。
- 使用 `leapmux computer snapshot -i` 查看常见的交互式控件。加上 `--within e5` 可只查看控件树中的一个分支。如需查看自定义控件，请使用完整快照。
- 在 `find` 命令中加上 `--offscreen`，即可在结果中包含可见区域以外的控件。对标有 `offscreen` 的 ref 执行操作时，LeapMux 会请求应用程序滚动到相应的控件。有些应用程序只在控件进入可见区域时才创建该控件。
- 可以在两个 ref 或两个位置之间拖动，也可以分别指定起点和终点的标签，例如 `leapmux computer drag --from-name Amber --to-name Sent`。
- 使用 `leapmux computer ocr --region 100,150,720,400 --plain` 读取一个矩形区域内的文本。四个数字依次表示该区域在桌面坐标系中的左边缘横坐标、上边缘纵坐标、宽度和高度。省略 `--plain` 可保留 ref 和桌面坐标。

只有当 LeapMux 从目标输入框中读到指定的文本时，`fill` 才会返回 `confirmed`。仅凭画面变化无法确认输入结果。LeapMux 绝不会读取密码框中的内容。

输入 `2027-01-15`、`2027-01`、`14:30` 或 `2027-01-15T14:30` 等 ISO 格式的值之前，`fill` 会对照下表检查浏览器类型，以及无障碍接口中各日期和时间字段的排列顺序。输入完成后再读取完整结果。表中 Y 表示年，M 表示月，D 表示日，h 表示小时，m 表示分钟，P 表示上午或下午（AM/PM）。

| 系统和浏览器 | 日期 | 月份 | 时间 | 本地日期和时间 | 文本输入框格式 |
|---|---|---|---|---|---|
| macOS Safari | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| macOS Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Windows Edge | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Firefox (snap) | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

如果应用程序没有提供这些名称，智能体可以识别图片中的文本。这项识别由 LeapMux Computer Use 在 Worker 所在的机器上完成，因此图片绝不会因文本识别而离开该机器。

## 相关页面 {#related}

- [设置 Computer Use](/docs/workspace/computer-setup/)：准备机器，并开启或关闭 Computer Use。
- [浏览器标签页](/docs/workspace/browser/)：共享一个网页，而不是桌面。
