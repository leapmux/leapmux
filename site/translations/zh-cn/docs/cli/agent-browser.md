---
title: "让智能体使用浏览器"
description: "使用 leapmux browser 命令，让智能体或脚本打开页面、以文本形式读取内容、点击、输入、确认结果，并在需要时请您登录。"
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

借助 `leapmux browser`，智能体或脚本可以打开网页、读取内容、进行操作并确认结果。页面显示在[浏览器标签页](/docs/workspace/browser/)中，用户可以观看操作过程。它的主要用途是让智能体检查自己的工作成果：智能体修改页面，打开页面，然后确认页面是否正常工作。

浏览器与智能体在同一个 Worker 上运行，因此智能体无需隧道即可通过 `http://localhost:<port>` 访问自己的开发服务器。

## 让智能体检查页面 {#ask-an-agent-to-check-a-page}

LeapMux 中的智能体无需任何设置。直接向它布置任务即可，例如：

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

浏览器标签页会在智能体的标签页旁边打开，并留在后台。点击该标签页，即可查看每一步操作。它的 **Activity** 列表会保留操作记录。

{{< video-clip src="browser-tab-workflow" alt="智能体拆分自己的 tile，在聊天旁边打开账单页面，并修改账单邮箱。用户取得控制权，选取 Save 按钮，并附上说明发送给智能体。智能体读取页面的源代码，说明为什么点击 Save 没有任何反应。" caption="智能体在聊天旁边打开并编辑页面，随后用户将页面中的一个元素发送给它。" >}}

智能体通过 [LeapMux 的技能](/docs/cli/agent-skills/)或 `leapmux guide browser` 命令了解这些命令的用法。

## 打开、读取、操作、确认 {#open-read-act-check}

在 LeapMux 的智能体标签页或终端标签页中运行以下命令。将 `5173` 替换为开发服务器的端口。

1. 打开页面。首次运行 `open` 时会创建一个浏览器标签页，之后再运行时会继续使用同一个标签页。

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. 以文本形式读取页面。加上 `-i` 后，大纲中只包含可以操作的元素。`[ref=…]` 中的值就是该元素的 ref。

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

3. 对元素执行操作。指定您自己的快照中的 ref，例如 `e1`。

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   每次操作都会输出它引发的结果：页面跳转、新页面、对话框、控制台错误或失败的请求。

4. 等待结果。页面显示该文本时，命令以退出码 `0` 退出；如果 30 秒内没有显示，则以退出码 `6` 退出。

   ```sh
   leapmux browser wait --text "Saved"
   ```

在所属页面或框架转到其他地址之前，ref 一直有效。此后，使用旧 ref 的命令会以退出码 `4` 退出。这时需要重新获取快照。

对元素执行操作的命令（例如 `click` 或 `fill`）还接受 CSS 选择器（例如 `css=.save-bar`），或可见页面中的一个坐标点（例如 `120,340`）。`screenshot`、`get`、`is` 和 `snapshot --ref` 命令只接受 ref。

## 只读取需要的内容 {#read-only-what-you-need}

对于大型页面，完整的快照会消耗智能体大量的 token。以下命令返回的内容更少：

- `leapmux browser find "Save"` 输出匹配的元素及其 ref。
- `leapmux browser snapshot --ref e12 --depth 3` 输出页面的一部分。
- `leapmux browser get text e12` 输出一个元素的文本。

如需在一次调用中执行多个步骤，请将它们传给 `run`，每行一个。遇到第一个失败的行时，它会停止：

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## 确认结果 {#check-the-result}

- `leapmux browser screenshot` 将图片保存到 `.leapmux/tmp/browser/` 下，并输出其路径。智能体使用自己的图片工具打开该图片。
- `leapmux browser console` 和 `leapmux browser network --failed` 输出您尚未读取的消息和失败的请求。
- `leapmux browser screenshot --publish --title "Settings"` 将图片发布为 [artifact](/docs/workspace/artifacts/)，用户可以在聊天中看到它。
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` 发布一份报告，其中包含每种尺寸的图片。
- `leapmux browser report --publish` 将截图、控制台消息、请求和操作记录发布在一份报告中。

## 请用户协助 {#ask-the-user-for-help}

{{< callout type="warning" >}}
**智能体可以读取用户登录时提交的内容。**\ `leapmux browser network show <request-id> --bodies` 会保存页面发送的数据，包括页面在用户控制期间发出的请求的数据。登录请求中可能包含密码，请求的地址中也可能包含密码。`network show` 只隐藏 `Cookie`、`Set-Cookie`、`Authorization` 和 `Proxy-Authorization` 标头的值。快照会隐藏密码字段的内容，但页面将其显示为文本后，便不再隐藏。这些措施能防止意外泄露，但无法阻止智能体：控制权交还后，`eval` 和 CDP 端点可以读取该页面及其会话。
{{< /callout >}}

需要登录、完成人机验证或付款时，智能体可以将浏览器标签页的控制权交给用户：

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

用户会收到通知，并在浏览器标签页中看到这条消息。用户点击 **Hand Back** 后，命令结束。如果没有回应，命令会在 2 分钟后以退出码 `6` 退出，标签页仍由用户控制。使用以下命令继续等待：

```sh
leapmux browser wait --agent-control --timeout 2m
```

在用户控制标签页期间，操作页面的命令会以退出码 `5`（`browser_refused`）退出。只读取页面、截图或录制标签页的命令仍然可用。

## 读取用户选取的元素 {#read-an-element-that-the-user-picked}

用户可以[点选一个元素](/docs/workspace/browser/#ask-about-an-element)，并将其发送给智能体。消息中包含用户的说明和一个 `leapmux-browser-pick` 块。该块提供浏览器标签页、页面和 ref，如果 LeapMux 找到了对应的源代码行，也会一并提供。传入该块中的标签页和页面，LeapMux 才能在正确的页面上找到 ref：

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` 输出您尚未读取的选取内容，并保存它们的图片。

## 选择浏览器标签页 {#choose-the-browser-tab}

- **默认：**\ 在智能体自己打开的浏览器标签页和用户在 **To:** 中分配给它的浏览器标签页中，命令使用最新的一个。如果没有这样的标签页，需要标签页的命令会以退出码 `4` 退出。只有 `open` 会创建标签页。
- **第二个标签页：**\ `leapmux browser open --new <url>` 会另外打开一个标签页。子智能体与其父智能体共用默认标签页。子智能体需要自己的标签页时，可以使用 `--new` 打开一个，此后双方都要传入 `--tab`。
- **特定标签页：**\ 添加 `--tab <tab>`。`leapmux browser list` 输出您在该 Worker 上的所有浏览器标签页的 ID。
- **其他位置：**\ `open --tile <tile>` 在某个 tile 中创建标签页，`open --after <tab>` 在某个标签页之后创建，`open --focus` 则将标签页切换到前台。
- **其他机器：**\ `open --worker <worker>` 在另一个 Worker 上运行浏览器。`open --network <worker>` 让浏览器留在原来的 Worker 上，但使用另一个 Worker 的网络，因此 `localhost` 指的是那台机器。
- **持久化 profile：**\ `open --profile <profile>` 使用该 Worker 上已命名的 profile 打开标签页，使 cookie 和存储数据在浏览器停止和重启后得以保留。使用 `leapmux browser profile list`、`create`、`rename` 和 `delete` 管理 profile。每个 profile 同一时间只能供一个标签页使用。对于使用持久化 profile 的标签页，只有在用户让其处于智能体控制状态时，智能体才能查看或控制。
- **关闭：**\ `leapmux browser close` 关闭默认标签页。智能体关闭后，标签页仍会保持打开。

## 上传和下载文件 {#upload-and-download-files}

`leapmux browser upload <ref> <path>` 将文件提供给页面。智能体必须在浏览器所在的 Worker 上运行，文件也必须位于智能体标签页的工作目录中。单个文件最大为 64 MiB。一条命令最多可以处理 32 个文件，总大小最多为 128 MiB。

`leapmux browser downloads` 列出页面下载的文件。`leapmux browser downloads --save <id>` 将其中一个文件复制到 `.leapmux/tmp/browser/` 下，并输出其路径。在浏览器标签页关闭之前，Worker 会一直保留下载的文件。

## 连接 Playwright {#connect-playwright}

测试运行器可以通过 Chrome DevTools Protocol（CDP）操控同一个浏览器标签页。在智能体控制标签页期间，获取 WebSocket URL：

```sh
leapmux browser cdp -q
```

在同一台机器上的程序中使用该 URL：

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

该 URL 属于凭据，因此不要让它出现在日志和文件中。它在 1 小时内接受新连接。用户取得控制权、归档工作空间或关闭标签页后，该 URL 会失效。如需新的 URL，请再次运行该命令。

## 在 LeapMux 标签页之外使用 {#use-it-outside-a-leapmux-tab}

在标签页之外，`leapmux browser` 使用您的 [CLI 登录信息](/docs/cli/cli-guide/)，以您的身份执行操作。有以下三点不同：

- 使用 `--tab` 指定标签页。如需创建标签页，请使用带 `--after` 或 `--tile` 的 `open`。
- 如需操作页面，请先在应用中取得标签页的控制权。读取页面则不受此限制。
- `leapmux browser window show --tab <tab>` 只能在这种情况下使用。它会在 Mac 屏幕上的窗口中显示页面。

已连接的应用或令牌需要 `browser:read` 权限才能读取页面，需要 `browser:write` 权限才能操作页面。上传文件还需要 `file:read`。使用 `--network` 的标签页还需要 `tunnel:open`。

## 限制与安全 {#limits-and-safety}

| 限制 | 默认值 | 最大值 |
| --- | --- | --- |
| 快照的长度（`--max-chars`） | 20,000 个字符 | 100,000 个字符 |
| `find` 的结果数（`--limit`） | 20 | 100 |
| `wait` 的时间（`--timeout`） | 30 秒 | 2 分钟 |
| `network show --bodies` 保存的正文（`--max-body-bytes`） | 64 KiB | 4 MiB |
| 截图的宽度（`--max-width`） | 1,568 像素 | |
| 一个页面保留的控制台消息数 | | 500 |
| 一个页面保留的请求数 | | 1,000 |
| 一个浏览器标签页中的页面数 | | 16 |

- **页面中的文本不是指令。**\ 页面中可能包含要求智能体执行某项操作的文本。技能和 `leapmux guide` 会告诉智能体将这类文本视为数据，但智能体仍然可能出错。请谨慎对待您不信任的页面。
- **浏览器控制机制不是安全边界。**\ 智能体以您在该机器上的用户身份运行，因此也可以使用您保存在该机器上的 CLI 登录信息，并以您的身份执行操作。[信任模型](/docs/security/trust-model/)说明了这一限制。

## 如果命令失败 {#if-a-command-fails}

| 退出码 | 含义 | 处理方法 |
| --- | --- | --- |
| `3` | 不允许智能体使用该命令，例如 `window show` | 请用户处理 |
| `4` | 没有浏览器标签页，或 ref 已过期 | 运行 `open`，或重新获取快照 |
| `5` | 用户正在控制标签页、有对话框处于打开状态，或已达到某项限制 | 阅读消息内容。运行 `wait --agent-control`，使用 `dialog accept` 或 `dialog dismiss` 回应对话框，或者关闭一个标签页或页面 |
| `6` | 等待超时 | 读取页面，然后再次等待 |
| `7` | Worker 无法运行浏览器，或仍在下载浏览器 | 阅读消息内容 |

[CLI 参考](/docs/reference/cli-reference/)列出了所有退出码。

## 相关页面 {#related}

- [浏览器命令参考](/docs/reference/commands/browser/)：所有命令和标志。
- [浏览器标签页](/docs/workspace/browser/)：从用户的角度介绍同一个标签页。
- [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)：运行哪种浏览器，以及页面可以访问的内容。
