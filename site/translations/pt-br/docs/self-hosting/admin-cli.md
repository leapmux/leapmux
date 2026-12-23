---
title: "Administrar um Hub em execução"
description: "Tarefas do administrador de um Hub com leapmux admin: alterar configurações, criar contas, redefinir senhas, encerrar acessos e emitir um token para um script."
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

Esta página mostra as tarefas comuns de um administrador. Todas usam o `leapmux admin`, que atua em um Hub em execução a partir de qualquer computador.

O aplicativo oferece uma parte dessas tarefas: **Preferences → Administration** altera as configurações do Hub e os [aplicativos para todo o Hub](/docs/self-hosting/app-authorization/). Contas, sessões, Workers de outras pessoas, tokens e provedores de login exigem os comandos desta página.

Se o Hub não iniciar ou se nenhum administrador conseguir fazer login, use a página [Recuperar o acesso](/docs/self-hosting/recover/). Para criar o primeiro administrador em um novo Hub, consulte [Criar o primeiro administrador](/docs/self-hosting/recover/#create-the-first-administrator).

## Fazer login {#sign-in}

No computador que roda o LeapMux no modo Solo, pule esta seção. Lá, os comandos não exigem login.

{{< callout type="warning" >}}
Um novo login substitui o login salvo para o mesmo Hub, junto com as permissões dele. Se você fizer login somente com permissões `admin:`, seus outros comandos `leapmux` deixarão de funcionar. Por isso, mantenha o login de administrador em uma pasta própria, como mostrado aqui.
{{< /callout >}}

1. Em um shell fora do LeapMux, crie um segundo comando com configurações e login próprios. Para mantê-lo, adicione a linha ao arquivo de inicialização do seu shell:

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. Faça login com as permissões necessárias. Seu navegador é aberto, e você confirma o login nele:

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. Verifique o resultado:

   ```bash
   leapmux-admin admin user list
   ```

   O primeiro comando de administração abre o navegador mais uma vez, porque a administração exige [elevação](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Clique em **Verify** nele. Em seguida, o comando exibe a lista de contas.

Em um computador sem navegador, adicione `--device-code` à etapa 2. Com essa opção, o comando exibe um endereço e um código para você usar no navegador de outro dispositivo.

O restante desta página usa `leapmux admin`. Se você criou o segundo comando, use `leapmux-admin admin`.

O `leapmux admin` se recusa a rodar em uma aba do LeapMux, para que um agente não administre o Hub por acidente. Não salve um login de administrador em uma conta que roda agentes, porque um agente pode ler os arquivos dessa conta.

## Alterar uma configuração {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

Uma configuração com vários campos recebe JSON. O `set` altera somente os campos que você informa:

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

Informe um segredo com `set-secret`. O Hub o criptografa, e nenhum comando volta a exibi-lo:

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` restaura o valor padrão. A resposta de cada comando mostra se a alteração entra em vigor imediatamente (`hot`) ou após uma reinicialização (`restart`). A página [Referência de configuração](/docs/self-hosting/configuration-reference/) lista todas as chaves.

## Criar uma conta {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

O comando solicita uma senha. Informe essa senha à pessoa e peça que ela a altere em **Preferences → Account**.

- Se o Hub envia e-mails, adicione `--email-verified` quando você souber que o endereço está correto. Caso contrário, a pessoa precisará confirmá-lo no primeiro login.
- Para criar outro administrador, adicione `--admin`.

As pessoas também podem fazer login com um [provedor](/docs/self-hosting/sign-in-providers/), como o GitHub, em vez de usar essa senha.

## Alterar uma conta {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Um Hub sempre mantém pelo menos um administrador. Ele se recusa a remover o último. Para remover os seus próprios direitos de administrador, adicione `--force`.

## Redefinir uma senha {#reset-a-password}

{{< callout type="warning" >}}
Isso encerra todas as sessões e todas as credenciais de aplicativos da pessoa e exclui todas as chaves de acesso dela. Se você redefinir a sua própria senha, o seu login também será encerrado.
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

O comando solicita a nova senha. Os Workers da pessoa continuam conectados, porque têm credenciais próprias.

## Encerrar o acesso {#end-access}

| Tarefa | Comando |
| --- | --- |
| Encerrar uma sessão | `leapmux admin session revoke <session>` |
| Encerrar todas as sessões e credenciais de aplicativos de uma pessoa | `leapmux admin session revoke-user alice` |
| Encerrar uma credencial de aplicativo ou um token de serviço | `leapmux admin api-token revoke <token>` |
| Encerrar um token de delegação, a credencial das abas em um Worker | `leapmux admin delegation-token revoke <token>` |
| Remover um Worker | `leapmux admin worker deregister <worker>` |
| Cancelar uma chave de registro não utilizada | `leapmux admin worker reg-key revoke <key>` |
| Excluir uma conta | `leapmux admin user delete alice` |

Encontre o ID com o comando `list` do mesmo grupo, por exemplo, `leapmux admin session list --user alice`.

O `user delete` também exclui os workspaces da pessoa e remove do Hub todos os Workers dela. Os arquivos nessas máquinas são mantidos. Para excluir um administrador, adicione `--force`.

Em caso de roubo, siga as instruções de [Um dispositivo foi roubado](/docs/security/end-access/#a-device-was-stolen).

## Emitir um token para um script {#issue-a-token-for-a-script}

Um script, como um job de CI, não pode fazer login com um navegador. Um administrador emite um token para ele com `leapmux admin api-token issue`.

A seção [Criar um token](/docs/guides/run-in-ci/#1-create-a-token), em “Rodar agentes a partir da CI”, contém os comandos. Eles funcionam para qualquer script quando você altera a conta, o nome e as permissões. Esses comandos usam um login próprio, porque o `leapmux-admin` tem somente permissões `admin:`, e um login não pode emitir um token que permita mais do que ele próprio.

Estas regras se aplicam:

- **Conta:** Um token acessa somente os Workers e os workspaces da própria conta. Uma conta nova, como `ci-bot`, não tem nenhum Worker, portanto o token dela não acessa nada. Primeiro, registre um Worker com essa conta.
- **Validade:** Sempre defina `--ttl`, o tempo de validade em segundos. O token não se renova sozinho. Uma nova senha para a conta o encerra. Sem `--ttl`, ele é válido pelo tempo que ainda resta ao seu próprio login, até o máximo de {{< duration absolute-cap >}}. Somente no modo Solo, um token sem `--ttl` é válido por {{< duration access-token >}} e tem um token de atualização para a [API OAuth](/docs/reference/oauth-api/#refresh-a-token).
- **Permissões:** Permita somente aquilo de que o script precisa. A página [Autorização de aplicativos](/docs/self-hosting/app-authorization/) explica cada permissão. Sem `--scope`, o token recebe tudo, exceto as permissões `admin:` e `worker:setup`.
- **Uso:** O script faz login com `leapmux auth login --hub <url> --with-token`. Esse comando lê o token da entrada padrão.
- **Encerramento:** O script não deve rodar `leapmux auth logout`, porque isso encerra o token no Hub.
- **Administração:** Não conte com comandos `leapmux admin` em um script. Eles exigem elevação, e uma pessoa precisa confirmá-la em um navegador. O Hub recusa [seis deles](/docs/security/authentication/#elevation-on-the-command-line) para qualquer token de serviço.

Quando o Hub pode enviar e-mails, o proprietário da conta recebe uma mensagem sobre cada novo token.

## Consultar os Workers e a rede {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` mostra os Workers de todas as pessoas. O status `active` significa que o Worker está registrado. A coluna `ONLINE` mostra se ele está conectado agora, e `LAST SEEN` mostra o horário da última conexão dele.
- `network status` mostra cada endereço em que o Hub escuta, a origem do endereço e um erro, se o Hub não conseguiu abri-lo.

## Alterar o captcha e os limites de taxa {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` aceita `altcha` (o padrão), `recaptcha_v3` e `turnstile`. Uma troca de provedor também ativa o captcha. Se você omitir `--provider`, o `set` altera os valores do provedor atual e não ativa o captcha.

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

O `set` não ativa um limite que você desativou. Para isso, use `leapmux admin rate-limit enable <operation>`. A página [Referência de configuração](/docs/self-hosting/configuration-reference/) mostra o que cada limite conta.

## Como escrever um ID {#how-to-write-an-id}

- **Um usuário:** o nome de usuário, o ID ou pelo menos os 4 primeiros caracteres do ID. `username:<name>` e `id:<id>` aceitam somente uma dessas formas.
- **Um aplicativo, um provedor de login ou um token de API:** o ID, pelo menos os 4 primeiros caracteres dele ou o nome.
- **Um Worker, uma sessão, uma chave de registro ou um token de delegação:** o ID ou pelo menos os 4 primeiros caracteres dele. Um nome não funciona aqui.

## Páginas relacionadas {#related}

- A página [`leapmux admin`](/docs/reference/commands/admin/) lista todos os comandos e opções.
- A página [Recuperar o acesso](/docs/self-hosting/recover/) mostra comandos que funcionam sem um Hub em execução.
- A página [Login e elevação](/docs/security/authentication/) explica por que um comando abre o navegador.
- A página [Gerenciar Workers](/docs/self-hosting/managing-workers/) mostra como registrar um Worker a partir de um script e como remover um Worker.
