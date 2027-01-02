---
title: "Autorização de aplicativos"
description: "Registre um programa que solicita às pessoas acesso ao seu Hub do LeapMux, escolha o que ele pode pedir, avalize-o e descontinue-o ao deixar de confiar nele."
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

Esta página mostra a um administrador como registrar um aplicativo para todas as pessoas do Hub, como limitá-lo e como encerrar o registro dele. Um aplicativo é um programa que usa a conta de uma pessoa depois que ela permite. O comando `leapmux` e o LeapMux Desktop também funcionam assim.

- Para permitir ou desconectar um aplicativo na sua própria conta, consulte [Conta e aplicativos conectados](/docs/preferences/account/#connected-apps).
- Para escrever um aplicativo, consulte [Criar um aplicativo integrado ao LeapMux](/docs/guides/build-an-app/).
- Para permitir que as pessoas façam login com o GitHub ou uma conta corporativa, consulte [Provedores de login](/docs/self-hosting/sign-in-providers/).

## Quem pode registrar um aplicativo {#who-can-register-an-app}

| Registro | Quem pode criá-lo | Quem pode ver e permitir o aplicativo |
| --- | --- | --- |
| Privado | Qualquer pessoa, em **Preferences → Apps** | Somente a pessoa que o registrou |
| Para todo o Hub | Administradores, em **Preferences → Administration → Hub-Wide Apps** | Todas as pessoas do Hub |

Para outra pessoa, um aplicativo privado não existe. O Hub não o lista, e um link para ele mostra a mesma mensagem que um aplicativo desconhecido.

## Registrar um aplicativo para todas as pessoas {#register-an-app-for-everybody}

1. Abra **Preferences → Administration → Hub-Wide Apps** e clique em **Register a Hub-Wide App**.
2. Digite o nome que as pessoas veem quando o aplicativo solicita acesso.
3. Digite os endereços de redirecionamento, um em cada linha. O Hub envia as pessoas de volta somente para esses endereços. A página [API OAuth](/docs/reference/oauth-api/#redirect-addresses) contém as regras.
4. Escolha o tipo. **Public** se destina a um programa que as pessoas instalam. **Confidential** se destina a um servidor que consegue guardar um segredo.
5. Escolha as permissões que o aplicativo pode solicitar. Quando uma permissão inclui outra, o formulário também seleciona e bloqueia a permissão incluída. Para remover a permissão incluída, desmarque primeiro a permissão que a inclui.
6. Clique em **Register**. No caso de um aplicativo Confidential, copie o segredo agora e clique em **Done**. O Hub não pode mostrar o segredo novamente.

O aplicativo aparece na lista com o ID do cliente. Informe esse ID ao desenvolvedor. Para alterar o aplicativo mais tarde, clique em **Edit** ao lado dele.

O mesmo com um comando:

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="Categoria Apps de Preferences: uma lista vazia de aplicativos conectados e três aplicativos integrados em App registrations. Cada aplicativo mostra os selos, o ID do cliente, as permissões e os botões dele." caption="Cada registro mostra as permissões dele e se um administrador o avaliza." >}}

## Permissões {#permissions}

Uma permissão pertence ao registro e ao consentimento de cada pessoa. O registro é o limite máximo. A pessoa vê as permissões que o aplicativo solicita e concede todas ou nenhuma.

- **Uma permissão nunca acrescenta um direito.** Um aplicativo só pode fazer o que a pessoa que o permite pode fazer.
- **Um limite menor entra em vigor imediatamente.** Quando você remove uma permissão de um registro, todas as credenciais existentes a perdem na próxima solicitação. Quando você a adiciona novamente, as credenciais que a tinham a recuperam.
- **As permissões que começam com `admin:` exigem um administrador** nos dois lados: um que registra o aplicativo e um que o permite.
- **Há ações que um aplicativo não pode realizar com nenhuma permissão.** A seção [O que um aplicativo nunca pode fazer](/docs/security/authentication/#what-an-app-can-never-do) as lista.

Esta tabela mostra o texto que uma pessoa lê quando o aplicativo solicita acesso, com a tradução entre parênteses. A maioria dessas permissões atua em um Worker, por meio do canal criptografado. A página [Criar um aplicativo integrado ao LeapMux](/docs/guides/build-an-app/#what-works-over-https) mostra quais delas um aplicativo pode usar com uma solicitação HTTPS comum.

| Permissão | Texto na página de consentimento | Inclui |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator. (Ler o seu perfil: o seu nome de usuário, o seu endereço de e-mail e se você é administrador.) | |
| `account:write` | Change your profile and your account settings, including your password. (Alterar o seu perfil e as configurações da sua conta, inclusive a sua senha.) | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout. (Ler os seus workspaces, as suas abas e o seu layout.) | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal. (Criar, renomear, mover e fechar os seus workspaces e abas. Fechar uma aba encerra o agente ou o terminal dela.) | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one. (Listar os seus Workers, com as informações do sistema e as máquinas SSH deles, e conectar-se a um deles.) | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join. (Renomear os seus Workers, cancelar o registro deles e gerenciar as chaves que permitem que uma máquina ingresse no Hub.) | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers. (Inspecionar e atualizar ferramentas de linha de comando, arquivos de inicialização do shell e skills dos agentes nos seus Workers.) | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal. (Rodar comandos arbitrários nas suas máquinas sem abrir um terminal.) | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them. (Ler as sessões dos seus agentes de programação, inclusive todas as mensagens delas.) | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests. (Enviar prompts aos seus agentes de programação e responder às solicitações de permissão deles.) | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles. (Ler a memória compartilhada dos seus agentes, inclusive as instruções e as funções dela.) | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines. (Alterar a memória compartilhada dos seus agentes, inclusive as instruções que todos os agentes seguem em todas as suas máquinas.) | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs. (Ler as suas automações, os eventos e as execuções delas.) | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected. (Criar e alterar automações. Elas iniciam agentes e rodam comandos nas suas máquinas mais tarde, mesmo quando este aplicativo não está conectado.) | `automation:read`, `worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints. (Iniciar as suas automações pelos endpoints Doorbell delas.) | |
| `automation:deposit` | Send sealed events to your automations. (Enviar eventos selados para as suas automações.) | |
| `artifact:read` | Read your saved artifacts and their revision history. (Ler os seus artefatos salvos e o histórico de revisões deles.) | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs. (Publicar, revisar, vincular, ocultar ou restaurar os seus artefatos salvos e abrir ou fechar as abas que os exibem.) | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions. (Ler a saída das suas sessões de terminal.) | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands. (Abrir e controlar as suas sessões de terminal, inclusive rodar comandos arbitrários.) | `terminal:read`, `worker:exec` |
| `file:read` | Browse and read files on your machines. (Navegar pelos arquivos das suas máquinas e lê-los.) | `worker:read` |
| `file:write` | Create and replace files on your machines. (Criar e substituir arquivos nas suas máquinas.) | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history. (Ler o estado do Git nos seus repositórios: status, branches, diffs e histórico.) | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories. (Fazer commit e push e criar ou excluir branches nos seus repositórios.) | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach. (Abrir conexões de rede de dentro da sua rede privada para qualquer endereço que ela alcance.) | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests. (Ver as páginas nas suas abas de navegador, inclusive texto, capturas de tela, mensagens do console e solicitações de rede.) | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them. (Assumir o controle das suas abas de navegador, abrir páginas, clicar, digitar, enviar arquivos e rodar scripts nelas.) | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers. (Ver as telas da sua área de trabalho, metadados de janelas e acessibilidade, gravações e logs de auditoria do Computer Use em Workers com o recurso ativado.) | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers. (Clicar, digitar, iniciar programas e controlar aplicativos em Workers com o recurso ativado.) | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit. (Alterar configurações de política do Computer Use, como restrições de modo e o atalho de parada, dentro do seu limite de ativação local.) | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential. (Ler os dados de administração deste Hub: todas as contas, configurações, Workers e credenciais.) | |
| `admin:users` | Administer every account on this hub, including resetting passwords. (Administrar todas as contas deste Hub, inclusive redefinir senhas.) | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers. (Alterar as configurações deste Hub, inclusive a política de segurança e os provedores de login dele.) | `admin:read` |
| `admin:workers` | Administer every worker on this hub. (Administrar todos os Workers deste Hub.) | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations. (Registrar, editar, avalizar, descontinuar e excluir os registros de aplicativos do Hub.) | `admin:read` |

`worker:exec`, `terminal:write`, `agent:write`, `automation:write`, `file:write`, `browser:write`, `computer:write`, `computer:admin` e `worker:setup` permitem que um aplicativo atue em uma máquina com os direitos da conta do Worker. `file:write` é uma dessas permissões porque um aplicativo pode gravar um arquivo que o seu shell roda. `automation:write` também pode iniciar agentes e rodar comandos depois que o aplicativo se desconecta. `computer:read`, `computer:write` e `computer:admin` nunca fazem parte do conjunto padrão de permissões e exigem ativação local explícita na máquina do Worker. Para um aplicativo que só roda comandos, escolha `worker:exec`, porque essa permissão não dá acesso aos terminais. `memory:write` por si só não roda nada, mas os seus agentes seguem as instruções que um aplicativo com essa permissão escreve.

Duas ações em uma [aba de navegador](/docs/cli/agent-browser/) exigem uma segunda permissão: `file:read` para enviar um arquivo do Worker e `tunnel:open` para usar a rede de outro Worker.

## Avalizar um aplicativo {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="Página Authorize an unverified app? para um aplicativo com o nome Deploy Bot. Ela mostra um aviso vermelho, a conta, o endereço para o qual o aplicativo retorna e uma lista de permissões com marcas de seleção. Os botões são Deny e Allow." caption="Uma pessoa vê esta página quando ninguém avalizou o aplicativo." >}}

Todo registro novo começa como não verificado. Por isso, a página de consentimento mostra um aviso e não mostra o ícone do aplicativo. Quando você souber quem opera o aplicativo e o que ele faz, clique em **Vouch** ao lado dele ou rode:

```bash
leapmux admin app verify <client-id>
```

O aviso desaparece, e a lista de aplicativos mostra quem o avalizou. Para desfazer isso, clique em **Withdraw Vouch** ou rode `leapmux admin app unverify <client-id>`.

## Permitir que um aplicativo solicite elevação {#let-an-app-ask-for-elevation}

Uma ação sensível exige [elevação](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): a pessoa comprova novamente a identidade em um navegador. Por padrão, um aplicativo novo não pode solicitar isso. Se um aplicativo confiável precisar da elevação, clique em **Allow Step-Up** ou rode:

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
Depois que uma pessoa confirma, o aplicativo pode usar em ações sensíveis, por {{< duration elevation-window >}}, todas as permissões que tem. Cada uso prolonga esse tempo, até o máximo de {{< duration elevation-cap >}} no total. Em conjunto com `account:write`, isso inclui a alteração da senha.
{{< /callout >}}

**Refuse Step-Up** ou `leapmux admin app deny-elevation <client-id>` revoga essa autorização. Isso também encerra uma elevação em andamento na próxima solicitação do aplicativo.

## Encerrar o registro de um aplicativo {#end-an-app}

- **Retire** (descontinuar) encerra o registro e todas as credenciais que ele tem, para todas as pessoas do Hub. Use essa ação quando não confiar mais em um aplicativo. Ela não exige elevação, portanto você pode realizá-la imediatamente.

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete** (excluir) remove um registro por completo. Isso funciona somente como comando e somente para um aplicativo que nunca recebeu uma credencial:

  ```bash
  leapmux admin app delete <client-id>
  ```

Não é possível descontinuar, excluir nem editar os três aplicativos integrados: o comando `leapmux`, o LeapMux Desktop e o aplicativo que contém os tokens de `leapmux admin api-token issue`. Você só pode alterar se eles podem solicitar elevação.

## Permitir que os aplicativos se registrem por conta própria {#let-apps-register-themselves}

Alguns programas se registram no Hub por conta própria (RFC 7591). Esse recurso está desativado, porque qualquer pessoa que consiga se conectar ao Hub poderia criar um aplicativo com um nome que parece confiável. Se você precisar dele, ative-o:

```bash
leapmux admin settings set open_app_registration true
```

Um aplicativo que se registra por conta própria é visível para todas as pessoas. Ele começa como não verificado, não pode solicitar uma permissão `admin:` e não pode solicitar elevação até que um administrador permita.

## Modo Solo {#solo-mode}

No modo Solo, um aplicativo também recebe somente as permissões que você concede. No entanto, um programa que roda com a sua conta do sistema operacional no mesmo computador não precisa de permissão. Ele tem [acesso total](/docs/security/trust-model/#solo-mode).

## Páginas relacionadas {#related}

- A página [API OAuth](/docs/reference/oauth-api/) especifica as solicitações e as respostas.
- A página [Login e elevação](/docs/security/authentication/) explica os prazos de validade, e a página [Encerrar o acesso](/docs/security/end-access/) mostra como encerrar o acesso.
- A seção [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register) lista todas as opções.
