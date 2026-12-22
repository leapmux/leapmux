---
title: "Segurança"
description: "O que um servidor do LeapMux pode e não pode ver, como funcionam o login e os tokens, onde fica cada segredo e o que fazer se um dispositivo for roubado."
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

Estas páginas se destinam a quem administra um Hub e a quem o avalia. Se você usa o LeapMux em um único computador, basta ler [Modo Solo](/docs/security/trust-model/#solo-mode).

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="Modelo de confiança" icon="shield-check" subtitle="O que o Hub pode e não pode ver, e do que a criptografia não protege você." >}}
  {{< card link="/docs/security/authentication/" title="Login e elevação" icon="key" subtitle="Quem pode fazer login, por que o LeapMux pede uma nova confirmação e quanto tempo o acesso dura." >}}
  {{< card link="/docs/security/end-access/" title="Encerrar o acesso" icon="shield-exclamation" subtitle="O que fazer depois de um roubo e como encerrar um tipo específico de acesso." >}}
  {{< card link="/docs/security/encryption-and-data/" title="Criptografia e dados" icon="database" subtitle="Todos os arquivos e tabelas com dados, como cada um é protegido e como rotacionar as chaves." >}}
  {{< card link="/docs/security/cryptography/" title="Criptografia" icon="lock-closed" subtitle="O handshake, os algoritmos, os limites e os formatos de chave do canal criptografado." >}}
{{< /cards >}}

Para relatar uma vulnerabilidade, siga a [política de segurança](https://github.com/leapmux/leapmux/blob/main/SECURITY.md). Não abra uma issue pública.
