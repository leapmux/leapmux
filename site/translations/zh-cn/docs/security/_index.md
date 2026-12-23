---
title: "安全"
description: "LeapMux 服务器能看到和不能看到的内容、登录和令牌的工作方式、每项机密信息的存储位置，以及设备被盗后应采取的措施。"
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

这些页面面向运行 Hub 的人员，以及对 Hub 进行安全审查的人员。如果只在一台电脑上使用 LeapMux，阅读 [Solo 模式](/docs/security/trust-model/#solo-mode)即可，无需继续阅读其他内容。

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="信任模型" icon="shield-check" subtitle="Hub 能看到和不能看到的内容，以及加密无法防范的风险。" >}}
  {{< card link="/docs/security/authentication/" title="登录与权限提升" icon="key" subtitle="谁可以登录、LeapMux 为什么会再次要求验证，以及访问权限的有效期。" >}}
  {{< card link="/docs/security/end-access/" title="撤销访问权限" icon="shield-exclamation" subtitle="设备被盗后应采取的措施，以及如何撤销某一类访问权限。" >}}
  {{< card link="/docs/security/encryption-and-data/" title="加密与数据" icon="database" subtitle="存储数据的每个文件和表、其保护方式，以及如何轮换密钥。" >}}
  {{< card link="/docs/security/cryptography/" title="密码学" icon="lock-closed" subtitle="加密通道的握手、算法、限制和密钥格式。" >}}
{{< /cards >}}

如需报告漏洞，请遵循[安全策略](https://github.com/leapmux/leapmux/blob/main/SECURITY.md)。请勿创建公开的 issue。
