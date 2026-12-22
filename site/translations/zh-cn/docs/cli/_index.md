---
title: "命令行与技能"
description: "使用 leapmux 命令从 shell 或脚本控制 LeapMux，在其他机器上运行命令，并让智能体学会自行使用 LeapMux。"
type: docs
weight: 7
sidebar:
  open: false
source_blob: 23bc55ef60e36e166b289b63088ebaeff948b1e8
---

`leapmux` 命令可以在 shell 中完成您在应用中进行的操作。它既可以在终端中使用，也可以在脚本中使用。智能体也会使用它，例如用来启动其他智能体。初次使用时，请先阅读[使用命令行](/docs/cli/cli-guide/)。

{{< cards >}}
  {{< card link="/docs/cli/cli-guide/" title="使用命令行" icon="terminal" subtitle="获取命令、登录、运行第一批命令，并查看输出。" >}}
  {{< card link="/docs/cli/developer-tools/" title="设置开发者工具" icon="adjustments" subtitle="在每台机器上安装命令、自动补全和技能。" >}}
  {{< card link="/docs/cli/waits-and-events/" title="等待智能体、终端和事件" icon="refresh" subtitle="在智能体就绪后继续执行脚本，以 JSON 格式获取回复，并对事件作出响应。" >}}
  {{< card link="/docs/cli/remote-commands/" title="在另一台机器上运行命令" icon="server" subtitle="运行程序、复制文件，并通过 SSH 使用机器。" >}}
  {{< card link="/docs/cli/inside-a-tab/" title="标签页内的命令" icon="template" subtitle="了解标签页为命令提供的内容，以及临时文件的存放位置。" >}}
  {{< card link="/docs/cli/agent-browser/" title="让智能体使用浏览器" icon="globe-alt" subtitle="打开页面、读取内容、点击、输入，并确认结果。" >}}
  {{< card link="/docs/cli/agent-skills/" title="Agent Skills" icon="sparkles" subtitle="让一个智能体拆分任务、请求审查，或将工作移交给另一个智能体。" >}}
{{< /cards >}}

如需查找标志、退出码或变量，请参阅[命令参考](/docs/reference/commands/)和 [CLI 参考](/docs/reference/cli-reference/)。
