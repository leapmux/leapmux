---
title: "点选页面元素并修复"
description: "在智能体旁边打开开发服务器的页面，点击有问题的按钮或文本，并将其连同说明、源代码行和图片发送给智能体。"
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

您发现页面上有一个按钮不起作用，却不知道它由哪个文件渲染。本指南介绍如何点击该按钮并将其发送给智能体。智能体会收到该元素及其图片，在大多数情况下还会收到源文件和行号。

## 开始之前 {#before-you-begin}

- 一个可以启动开发服务器的 Web 项目，例如使用 `npm run dev` 启动。
- 一个在该项目的文件夹中工作的智能体。请参阅[启动智能体](/docs/agents/start-an-agent/)。

## 将元素发送给智能体 {#send-the-element-to-the-agent}

1. 点击标签栏中的 **New Terminal**，在项目的文件夹中打开终端，然后启动开发服务器。记下其端口，例如 `5173`。
2. 点击标签栏中的 **New Browser**，或者按 `⇧⌘B` / `Ctrl+Shift+B`。在 **URL** 中输入端口，然后点击 **Open**。您的页面随即显示。浏览器在智能体所在的机器上运行，因此这种方法也适用于远程机器。
3. 点击工具栏中的 **Select Element** 图标，或者按 `⇧⌘E` / `Ctrl+Shift+E`。
4. 点击有问题的元素。**Element** 框随即打开，显示该元素的名称、源代码行和图片。
5. 描述问题，例如：

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. 在 **To:** 菜单中选择您的智能体，然后点击 **Send**。智能体的标签页随即打开，智能体开始工作。如果智能体已经在工作，选择 **Queue** 可以在当前轮次结束后发送该元素，选择 **Steer** 可以将其插入当前轮次。

{{< screenshot src="browser-pick-popover" alt="Save 按钮上方的 Element 框，显示按钮的名称、源代码行 src/SaveBar.tsx:8、按钮的图片、说明、To 菜单和 Send 按钮" caption="智能体会收到该元素、其源代码行、图片和您的说明。" >}}

## 检查修改结果 {#check-the-correction}

1. 返回浏览器标签页。大多数开发服务器会在文件更改后重新加载页面。如果您的开发服务器不会自动重新加载，点击 **Reload**。
2. 再次操作该元素。如果仍有问题，再次选择它，并告诉智能体您现在看到的情况。
3. 如需让智能体自行测试页面，点击 **Hand Back**。页面上方的提示行随后会显示 **Agents control this browser**。让智能体点击该元素并报告结果。

## 让智能体完成全部工作 {#let-the-agent-do-all-of-it}

具备 [Agent Skills](/docs/cli/agent-skills/) 的智能体可以打开页面、查找问题并检查自己的修改。向其发送以下消息：

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## 从命令行操作 {#from-the-command-line}

在 LeapMux 的终端标签页中运行以下命令。将 `5173` 替换为您的端口。第一条命令在新的浏览器标签页中打开页面：

```sh
leapmux browser open http://localhost:5173 --focus
```

按照第 3 步和第 4 步的方法，在此标签页中选择一个元素。如果页面上方的提示行显示智能体正在控制该页面，LeapMux 会为此次选择取得控制权。然后返回终端标签页。以下命令会输出您选择的内容，并将图片保存到文件：

```sh
leapmux browser picks --all --save-crops
```

[让智能体使用浏览器](/docs/cli/agent-browser/)列出了用于在页面上点击、输入以及检查页面的命令。

## 何时显示源代码行 {#when-the-source-line-appears}

LeapMux 从页面的开发构建中读取源文件和行号：

- **React 和 Svelte：**\ 无需任何设置。
- **Vue：**\ LeapMux 会显示文件。如需同时获取行号，请添加 `vite-plugin-vue-inspector`。
- **Solid：**\ 请添加 `solid-devtools`。
- **其他任何页面：**\ 在该元素或其外层元素上添加属性，例如 `data-source-loc="src/SaveBar.tsx:8"`。

该文件必须位于浏览器标签页的文件夹中，并且不能位于 `node_modules` 中。文件前的 `≈` 符号表示行号可能已经过时。

## 如果出现问题 {#if-something-goes-wrong}

- **框中没有显示源代码行：**\ 该页面不是开发构建，或者其框架[需要插件](#when-the-source-line-appears)。智能体仍然可以通过元素的名称和 HTML 找到该元素。
- **页面无法打开：**\ 确保开发服务器与浏览器在同一台机器上运行。将 **URL** 留空，然后点击 **Open**，即可查看该机器上的服务器。
- **页面对您的点击没有反应：**\ 智能体正在控制该页面。点击 **Take Control**。

## 后续步骤 {#next-steps}

- [审查更改并发送评论](/docs/guides/review-a-change/)：在提交之前先查看修改内容。
- [浏览器标签页](/docs/workspace/browser/)：登录网站、测试手机布局，以及录制标签页。
