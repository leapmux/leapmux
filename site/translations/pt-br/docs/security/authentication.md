---
title: "Login e elevação"
description: "Quem pode fazer login em um Hub do LeapMux, por que ele pede sua senha novamente, quais credenciais podem agir como você e quanto tempo cada uma dura."
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

Esta página responde a três perguntas: quem pode fazer login, por que o LeapMux às vezes pede sua senha novamente, e o que pode agir como você e por quanto tempo.

Alguém roubou um dispositivo? Consulte [Encerrar o acesso](/docs/security/end-access/).

## Quem pode fazer login {#who-can-sign-in}

| Como o LeapMux roda | Quem tem acesso |
| --- | --- |
| Modo Solo | Uma única conta, com o nome `solo`. Os programas da sua conta do sistema operacional não precisam fazer login. Um navegador precisa da senha. Consulte [Modo Solo](/docs/security/trust-model/#solo-mode). |
| Um Hub para várias pessoas | Todas as pessoas que têm uma conta. |

Em um Hub novo, o primeiro visitante cria a primeira conta, e ela é a conta do administrador. Por isso, [crie o administrador](/docs/self-hosting/recover/#create-the-first-administrator) antes que outras pessoas possam acessar o Hub. Depois disso, o cadastro fica fechado. Um administrador [cria cada conta](/docs/self-hosting/admin-cli/#create-an-account) ou abre o cadastro para todos.

Uma pessoa faz login com uma destas opções:

- **Uma senha:** de 8 a 128 caracteres ASCII imprimíveis.
- **Uma chave de acesso (passkey):** Funciona em um navegador, no endereço definido em `public_url`. Esse endereço precisa de um nome de domínio e de HTTPS. Um Hub sem `public_url` aceita chaves de acesso somente em `http://localhost`. As chaves de acesso não funcionam no LeapMux Desktop nem no modo Solo.
- **Um provedor de login,** como o GitHub ou a conta da sua empresa. Um administrador [adiciona o provedor](/docs/self-hosting/sign-in-providers/).

Quando o Hub pode enviar e-mails, um novo usuário precisa confirmar o endereço de e-mail para que a conta funcione. Os administradores estão isentos dessa exigência.

Um login expira quando ninguém o utiliza por 7 dias. A configuração `session_duration_seconds` altera esse prazo.

## Por que o LeapMux pede sua senha novamente {#why-leapmux-asks-for-your-password-again}

Antes de uma ação sensível, o LeapMux pede que você comprove novamente a sua identidade, mesmo que você já tenha feito login. Isso é a **elevação**. Ela limita o que alguém pode fazer com o seu navegador aberto ou com uma cópia do seu cookie de sessão. Sem uma comprovação, essa pessoa não pode alterar a sua senha nem administrar o Hub, mas ainda pode usar os seus agentes, terminais e arquivos.

Uma comprovação é válida por **{{< duration elevation-window >}}**. Cada ação sensível prolonga esse período, mas nunca além de {{< duration elevation-cap >}} após a comprovação. Um login com senha ou chave de acesso vale como comprovação por {{< duration fresh-authentication-window >}}.

{{< screenshot src="preferences-admin" alt="Página Network Access, em Administration, em Preferences. Um aviso no topo informa que a sessão está verificada até determinado horário e tem um botão End Now." caption="Clique em End Now ao deixar um computador compartilhado." >}}

### O que exige elevação {#what-needs-elevation}

- Alterar ou definir uma senha, alterar o endereço de e-mail e desvincular um provedor de login
- Adicionar, renomear e remover uma chave de acesso
- Permitir que um aplicativo use a sua conta
- Registrar um Worker: aprovar o código dele, criar uma chave de registro, conectar uma máquina SSH pela primeira vez ou ativar **Run local Worker on this device**
- Registrar um aplicativo, editá-lo, avalizá-lo e definir se ele pode solicitar elevação
- Administrar o Hub, mesmo que apenas para consultar os dados de administração

Algumas ações apenas retiram o acesso. Elas não exigem elevação, porque você precisa poder executá-las rapidamente: **Revoke**, **Disconnect** e **Retire** para um aplicativo, **Sign Out** para uma sessão, **Deny** para o código de um novo Worker e **Deregister…** para um Worker.

### Como você comprova a sua identidade {#how-you-prove-your-identity}

| Sua conta tem | Você comprova a sua identidade com |
| --- | --- |
| Uma senha | A senha |
| Uma chave de acesso | A chave de acesso |
| Apenas um provedor de login vinculado | Um novo login nesse provedor |
| Nenhuma dessas opções | Não é possível. Nos primeiros {{< duration fresh-authentication-window >}} após um login, você pode adicionar uma primeira senha ou chave de acesso se o seu endereço de e-mail estiver verificado. |

No modo Distributed, o LeapMux Desktop abre o seu navegador para isso.

Um provedor de login é uma comprovação fraca. Ele mostra apenas que o seu navegador continua com o login ativo nesse provedor. Não é possível, por exemplo, fazer com que o GitHub peça a senha novamente. Adicione uma senha ou uma chave de acesso para ter uma segunda verificação real.

### Elevação na linha de comando {#elevation-on-the-command-line}

Um comando nunca pede a sua senha no terminal. Quando precisa de elevação, ele abre o seu navegador ou exibe um endereço e um código curto, que você digita em qualquer navegador. Depois que você confirma no navegador, o comando continua.

- **Uma credencial não pode confirmar a si mesma.** Somente um navegador com login ativo pode confirmar. Portanto, quem rouba o arquivo de credenciais não pode iniciar uma nova elevação, mas pode usar uma que ainda esteja válida.
- **Um script não tem ninguém que confirme.** Um comando que exige elevação falha imediatamente quando roda sem um terminal. Planeje as tarefas automatizadas para que não precisem de elevação.
- **Uma aba do LeapMux nunca recebe elevação.** Não é possível elevar a credencial de um agente ou de um terminal.

Seis comandos de administrador aceitam apenas uma sessão do navegador ou um login feito com `leapmux auth login`, porque criam contas ou assumem o controle delas:

- `admin user create`, `reset-password`, `grant-admin` e `revoke-admin`
- `admin user update` com `--email` ou `--email-verified`
- `admin api-token issue`, porque um token de uma conta age como o proprietário dela

Nesses comandos, o Hub recusa tokens de serviço e outros aplicativos, mesmo com elevação.

## O que pode agir como você e por quanto tempo {#what-can-act-as-you-and-for-how-long}

| Credencial | Quem a possui | O que ela acessa | Quanto tempo dura |
| --- | --- | --- | --- |
| Sessão | O seu navegador ou o LeapMux Desktop. A seção [**Sessions**](/docs/preferences/account/#sign-out-another-device) mostra cada uma. | Tudo na sua conta | 7 dias sem uso |
| Credencial de aplicativo | O comando `leapmux`, após um login, ou um [aplicativo conectado](/docs/preferences/account/#connected-apps) | As [permissões](/docs/self-hosting/app-authorization/) que você concedeu | {{< duration refresh-token digits >}} sem uso e, no máximo, {{< duration absolute-cap digits >}} |
| Token de serviço | Um script. Um administrador [emite o token](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) | As permissões que o administrador escolheu | O tempo definido em `--ttl`, no máximo {{< duration absolute-cap digits >}}. Uma nova senha da conta encerra o token antes disso. |
| Token de delegação | Um Worker, para o comando `leapmux` nas abas de agente e de terminal dele | [Todos os Workers e workspaces do proprietário](/docs/security/trust-model/#what-an-agent-can-reach), sem acesso à administração | {{< duration access-token digits >}}. O Worker renova o token enquanto uma dessas abas estiver aberta. |
| Credencial do Worker | Um Worker, em `credentials.json` | A conexão desse Worker e novos tokens de delegação para o proprietário dele | Até você cancelar o registro do Worker |

Uma credencial de aplicativo tem dois segredos. O token de acesso é válido por {{< duration access-token >}}. O token de atualização obtém um novo token de acesso. Se alguém usar um token de atualização antigo mais de 60 segundos depois da substituição dele, o Hub interpretará isso como um roubo e encerrará a credencial.

Alguns segredos duram pouco tempo:

- **O código de autorização** de um aplicativo é válido por {{< duration authorization-code-ttl >}}.
- **Um código de dispositivo** é válido por {{< duration device-code-ttl >}}.
- **O código de um novo Worker** é válido por {{< duration registration-code-ttl >}}. Ele não concede nenhum acesso até que você o aprove.
- **A chave de registro** de um Worker é válida por {{< duration registration-key-ttl >}}.

### O que um aplicativo nunca pode fazer {#what-an-app-can-never-do}

Um aplicativo recebe uma parte dos direitos que você tem. Ele nunca recebe um direito que você não tem. Nenhuma permissão para a sua conta autoriza um aplicativo a executar estas ações:

- Adicionar ou remover uma chave de acesso
- Alterar o seu endereço de e-mail
- Desvincular um provedor de login
- Encerrar o acesso de outro aplicativo
- Ver as suas sessões ou encerrar uma delas. O comando `leapmux` é a exceção: depois de `leapmux auth login`, ele pode fazer as duas coisas.

Um aplicativo com uma permissão `admin:` age em nome de um administrador, portanto pode fazer mais no Hub. Por exemplo, ele pode descontinuar outros aplicativos, excluir contas ou remover um provedor de login.

A sua senha não está nesta lista. Um aplicativo com a permissão `account:write` pode alterá-la se o registro dele permitir elevação e você confirmar no navegador. Quando você encerra o acesso do aplicativo, a nova senha permanece. Conceda `account:write` e elevação juntas somente a um aplicativo ao qual você confiaria a sua conta inteira.

As permissões `memory:write` e `automation:write` exigem o mesmo cuidado. Um aplicativo com `memory:write` pode escrever as [instruções](/docs/workspace/shared-memory/) que os seus agentes seguem em todas as máquinas, e um aplicativo com `automation:write` pode programar [automações](/docs/automations/) que rodam comandos e iniciam agentes mesmo depois que o aplicativo se desconecta.

Os endpoints de entrada de webhooks de automação aceitam apenas tokens Bearer OAuth com `automation:fire` (para endpoints Doorbell) ou `automation:deposit` (para endpoints Sealed Mailbox) e sempre recusam cookies de sessão de navegador. Gerenciar inscrições de Web Push e canais de mensagens em um Worker exige uma sessão direta do proprietário com `worker:admin`; agentes dentro de abas não podem criar, modificar nem excluir canais de notificação.

Quando o Hub pode enviar e-mails e o seu endereço está verificado, ele envia uma mensagem a você sempre que um aplicativo recebe uma credencial para a sua conta e sempre que um Worker é registrado. Um Worker mantém o acesso quando você altera a sua senha; por isso, [cancele o registro](/docs/machines/workers/#remove-a-machine) de qualquer Worker que você não reconheça.

## Proteção contra tentativas de adivinhar credenciais {#protection-against-guessing}

- **Limites de taxa:** O Hub limita senhas incorretas, captchas que o reCAPTCHA v3 ou o Turnstile recusa, comprovações de identidade malsucedidas, alterações do endereço de e-mail, códigos incorretos de novos Workers e solicitações sem login. Alguns limites são contados por endereço IP. No IPv6, um limite conta cada rede /64 como um único endereço. Atrás de um proxy reverso, defina `trusted_proxy_ranges`. Caso contrário, o Hub vê um único endereço para todos os usuários, e as senhas incorretas de uma pessoa podem bloquear o acesso de todos.
- **Nomes de usuário e endereços de e-mail:** Uma tentativa de login recusada leva o mesmo tempo, exista ou não o nome de usuário. Quando o Hub pode enviar e-mails, um cadastro com um endereço que já tem uma conta recebe a mesma resposta que um cadastro com um endereço novo, e o Hub envia uma mensagem ao proprietário do endereço. Um cadastro ainda informa quando um nome de usuário já está em uso.
- **Chaves de acesso:** Um login com chave de acesso não solicita um nome de usuário; por isso, um estranho não pode usá-lo para descobrir quais contas têm uma chave de acesso. O Hub recusa com a mesma mensagem uma chave de acesso desconhecida, uma chave de acesso removida e a chave de acesso de uma conta excluída. O log do Hub contém o motivo.
- **Captcha:** Um captcha protege o login, o cadastro e a recuperação de contas. O captcha integrado precisa de HTTPS, portanto defina `public_url` com o endereço HTTPS. Sem esse endereço, o Hub aceita um login sem captcha e grava um aviso no log.

A página [Referência de configuração](/docs/self-hosting/configuration-reference/#rate-limits) apresenta os valores e as regras exatas.

## Lista de verificação para administradores {#checklist-for-administrators}

1. Disponibilize o Hub por HTTPS e defina `public_url`, `secure_cookies` e `trusted_proxy_ranges`. Consulte [Proxy reverso](/docs/self-hosting/reverse-proxy/).
2. Crie o administrador antes que outras pessoas possam acessar o Hub.
3. Faça backup do banco de dados e de `encryption.key` juntos e armazene a cópia de forma criptografada. Consulte [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/).
4. Não salve um login com permissões `admin:` em uma conta do sistema operacional que também roda agentes.
5. Trate uma chave de registro e o arquivo `credentials.json` de um Worker como senhas.
6. Rode cada Worker com uma conta que não seja `root` e que não possa usar `sudo` sem senha. Consulte [O que um agente pode acessar](/docs/security/trust-model/#what-an-agent-can-reach).
7. Mostre aos seus usuários como [verificar uma chave de Worker alterada](/docs/machines/workers/).
8. Quando uma pessoa deixar a organização, rode `leapmux admin user delete <user>`. O comando encerra todas as credenciais do usuário, cancela o registro de todos os Workers dele e exclui os workspaces dele.

## Páginas relacionadas {#related}

- A página [Encerrar o acesso](/docs/security/end-access/) mostra como encerrar cada tipo de acesso e o que fazer depois de um roubo.
- A página [Conta e aplicativos conectados](/docs/preferences/account/) mostra cada etapa no aplicativo: chaves de acesso, recuperação e permissões dos aplicativos.
- A página [Modelo de confiança](/docs/security/trust-model/) explica o que o Hub pode ver e o que a criptografia não protege.
- A página [Administrar um Hub em execução](/docs/self-hosting/admin-cli/) apresenta os comandos para contas e tokens.
