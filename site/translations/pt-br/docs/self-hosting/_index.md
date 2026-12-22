---
title: "Auto-hospedagem"
description: "Rode um Hub do LeapMux para uma equipe ou para as suas máquinas: instalação, acesso por HTTPS, contas, Workers, backup e atualização."
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

Esta seção se destina a quem opera um Hub, o servidor ao qual uma equipe ou as suas próprias máquinas se conectam. Se você usa o LeapMux em um único computador, com o LeapMux Desktop ou o `leapmux up`, não precisa dela.

Comece pela página [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/). Ela parte de um servidor vazio e chega a um Hub com HTTPS e dois Workers. Depois, use a [Lista de verificação para produção](/docs/self-hosting/production-checklist/) antes que outras pessoas façam login.

## Instalar e rodar o Hub {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="Lista de verificação para produção" icon="check-circle" subtitle="O que precisa estar pronto antes que a sua equipe use o Hub." >}}
  {{< card link="/docs/self-hosting/run-modes/" title="Modos de execução" icon="server" subtitle="O que os modos hub, worker, solo e dev rodam e quem precisa fazer login." >}}
  {{< card link="/docs/self-hosting/services/" title="Rodar como serviço" icon="play" subtitle="Inicialização no login ou com o sistema, status, logs e configurações salvas." >}}
  {{< card link="/docs/self-hosting/containers/" title="Rodar em um contêiner" icon="cube" subtitle="Docker e Compose, a sua própria imagem com um agente e o usuário do contêiner." >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="Atualizar, fazer backup e remover" icon="refresh" subtitle="Salve os dados, instale uma nova versão e volte à anterior." >}}
{{< /cards >}}

## Configurar o Hub {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="Configuração" icon="cog" subtitle="Onde definir uma opção, qual valor prevalece e qual banco de dados escolher." >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="Referência de configuração" icon="document-text" subtitle="Todas as opções, configurações, métricas e endpoints de verificação de integridade." >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="Proxy reverso" icon="globe-alt" subtitle="HTTPS com Caddy, nginx, Traefik, HAProxy ou Apache." >}}
{{< /cards >}}

## Gerenciar pessoas e máquinas {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Gerenciar Workers" icon="chip" subtitle="Registre máquinas a partir de um script e mova ou remova essas máquinas." >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Navegador em um Worker" icon="desktop-computer" subtitle="Prepare uma máquina para abas de navegador." >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="Provedores de login" icon="key" subtitle="Faça login com o GitHub, o Google, a Apple ou a conta da sua empresa." >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="Autorização de aplicativos" icon="shield-check" subtitle="Decida quais aplicativos podem solicitar que os seus usuários concedam acesso." >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="Administrar um Hub em execução" icon="terminal" subtitle="Crie contas, encerre sessões e emita tokens." >}}
  {{< card link="/docs/self-hosting/recover/" title="Recuperar o acesso" icon="support" subtitle="Crie o primeiro administrador ou resolva a situação quando ninguém consegue fazer login." >}}
{{< /cards >}}

Antes de abrir o Hub para outras pessoas, leia também a página [Modelo de confiança](/docs/security/trust-model/). Ela descreve o que o Hub pode ver.

## Onde fazer cada alteração {#where-to-change-what}

O LeapMux tem três lugares para a administração. O aplicativo e o `leapmux admin` exigem um Hub em execução e um administrador que consiga fazer login. O `leapmux recover` não exige nenhum dos dois. Ele atua diretamente nos arquivos do Hub, no servidor.

| Tarefa | No aplicativo | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| Alterar as configurações do Hub, como cadastro, e-mail e limites | **Preferences → Administration** | `settings`, `captcha`, `rate-limit` | Não |
| Ver os endereços de escuta | Somente no modo `solo`: **Network Access** | `network status` | Não |
| Configurar provedores de login | Não | `idp` | Não |
| Gerenciar aplicativos para todos os usuários | **Hub-Wide Apps** | `app` | Não |
| Criar, alterar e excluir contas | Não | `user` | `create-admin` para o primeiro administrador e `reset-password` |
| Encerrar sessões e tokens de outras pessoas | Não | `session`, `api-token`, `delegation-token` | Não |
| Gerenciar Workers e chaves de registro | Os seus, na seção **Workers** | `worker`, para todos os usuários | Não |
| Alterar as chaves de criptografia | Não | Não | `encryption-key` |
| Verificar ou atualizar o esquema do banco de dados | Não | Não | `db` |

Nos modos `hub` e `dev`, você altera os endereços de escuta no [arquivo de configuração](/docs/self-hosting/configuration/).
