---
title: "Provedores de login"
description: "Permita o login no seu Hub do LeapMux com o GitHub, o Google, a Apple ou a conta da sua empresa (OpenID Connect) e mantenha o segredo do cliente atualizado."
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

Esta página mostra como adicionar um provedor, como o GitHub ou a conta da sua empresa, para que as pessoas façam login no seu Hub sem uma senha do LeapMux. O modo Solo tem uma única conta e nenhum provedor.

## Antes de começar {#before-you-start}

- O Hub tem um endereço com HTTPS, e a configuração `public_url` contém esse endereço. O provedor envia as pessoas de volta para ele. Consulte [Proxy reverso](/docs/self-hosting/reverse-proxy/).
- Você é administrador, e o seu comando `leapmux` [fez login com permissões de administrador](/docs/self-hosting/admin-cli/#sign-in). Você precisa de `admin:settings`. As preferências não têm uma página para provedores.
- Você pode registrar um aplicativo no provedor.

**Decida quem pode criar uma conta.** Por padrão, uma pessoa precisa de uma conta que já exista. Se qualquer pessoa com uma conta no provedor puder ter uma conta nova no Hub, abra o cadastro:

```bash
leapmux admin settings set signup_enabled true
```

Com o cadastro fechado, um provedor funciona somente para as pessoas que já têm uma conta com o mesmo endereço de e-mail verificado. Consulte [Contas e endereços de e-mail](#accounts-and-email-addresses).

## Adicionar um provedor {#add-a-provider}

O provedor precisa do endereço de callback do LeapMux, e esse endereço contém um ID que o LeapMux cria. Por isso, primeiro você cria o aplicativo com um endereço de callback temporário e o corrige no final.

1. Registre um aplicativo no provedor. Escolha um aplicativo web. Se o formulário exigir um endereço de callback, digite `https://hub.example.com/` por enquanto.
2. Copie do provedor o ID do cliente e o segredo do cliente.
3. Adicione o provedor ao seu Hub com o comando correspondente ao tipo dele. Substitua os valores.

{{< tabs >}}
{{< tab name="GitHub" >}}
```bash
leapmux admin idp add --type github \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Google" >}}
```bash
leapmux admin idp add --type google \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Apple" >}}
```bash
leapmux admin idp add --type apple \
  --client-id <services-id> --client-secret <signed-jwt>
```
{{< /tab >}}
{{< tab name="Conta corporativa (OIDC)" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. Copie o ID que o comando exibe.
5. No provedor, defina o endereço de callback como este valor, com o seu nome de host e o ID:

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. Abra a página de login do seu Hub em uma janela privada do navegador. Ela mostra um botão para o provedor. Clique nele e faça login como uma pessoa que tem uma conta no Hub ou, se o cadastro estiver aberto, como uma pessoa que ainda não tem conta.

O provedor funciona imediatamente, sem reiniciar o Hub.

Para o Google, a Apple e o OIDC, o Hub primeiro lê `<issuer-url>/.well-known/openid-configuration`. Por isso, o Hub precisa de acesso a esse endereço, inclusive mais tarde.

### Os quatro tipos {#the-four-types}

| `--type` | Para | Nome padrão | Escopos padrão | Confia no endereço de e-mail |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | Sim |
| `google` | Google | `Google` | `openid profile email` | Sim |
| `apple` | Login com a Apple | `Apple` | `openid name email` | Sim |
| `oidc` | Qualquer outro provedor OpenID Connect, como Okta, Keycloak ou Auth0 | Você precisa definir `--name` | `openid profile email` | Você precisa definir `--trust-email` |

Você pode adicionar vários provedores de um mesmo tipo. Cada um tem o próprio ID, o próprio botão e o próprio endereço de callback. Se você definir `--scopes`, mantenha o escopo do endereço de e-mail.

O Hub recusa um login sem um endereço de e-mail verificado. Um provedor OpenID Connect precisa, portanto, enviar a declaração (claim) `email_verified` com o valor `true`, mesmo com `--trust-email=false`. Nem todo provedor corporativo envia essa declaração, portanto verifique isso primeiro.

[`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add) lista todas as opções.

### Login com a Apple {#sign-in-with-apple}

- **Use `--type apple`, e não `oidc`.** A Apple envia a resposta como um formulário (`response_mode=form_post`), e somente esse tipo solicita isso por padrão. Para outro provedor que precisa de um formulário, adicione `--response-mode form_post`.
- **O HTTPS é obrigatório.** O navegador envia o cookie para esse tipo de resposta somente por HTTPS.
- **O segredo do cliente expira.** A Apple usa um token (JWT) que você mesmo assina com ES256 e que é válido por no máximo 6 meses. Antes que ele expire, [substitua o segredo](#replace-a-client-secret).

## Contas e endereços de e-mail {#accounts-and-email-addresses}

`--trust-email` determina se o LeapMux confia no endereço de e-mail enviado pelo provedor:

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| A pessoa tem uma conta com o mesmo endereço verificado | O Hub vincula o provedor a essa conta e faz o login da pessoa. | O Hub não vincula a conta. |
| A pessoa ainda não tem conta, e o cadastro está aberto | A pessoa escolhe um nome de usuário. O endereço da nova conta é considerado verificado. | A pessoa escolhe um nome de usuário. Se o Hub puder enviar e-mails, a pessoa precisará confirmar o endereço. |
| A pessoa ainda não tem conta, e o cadastro está fechado | O Hub recusa o login. | O Hub recusa o login. |

{{< callout type="warning" >}}
Use `--trust-email=true` somente para um provedor que realmente verifica os endereços de e-mail, como o da sua própria empresa. Com um provedor que não faz isso, ou em que qualquer pessoa pode criar uma organização, um estranho pode informar o endereço de outra pessoa e entrar na conta dela.
{{< /callout >}}

Uma pessoa que já fez login não pode adicionar um provedor nas preferências. **Preferences → Account → Linked accounts** mostra os vínculos e permite apenas removê-los.

## Gerenciar provedores {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

Um provedor desativado não tem botão, e ninguém pode fazer login com ele. Os vínculos são mantidos, portanto `enable` restabelece tudo.

### Substituir um segredo do cliente {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

O novo segredo funciona imediatamente. O ID, o endereço de callback e todos os vínculos são mantidos.

### Alterar outro valor {#change-another-value}

Você só pode alterar o segredo e ativar ou desativar o provedor. Para outro valor, como o nome, os escopos ou `--trust-email`, remova o provedor e adicione-o novamente. Ele passa a ter um novo ID, portanto altere também o endereço de callback no provedor.

### Remover um provedor {#remove-a-provider}

{{< callout type="warning" >}}
Isso exclui todos os vínculos entre uma conta e o provedor. Um novo provedor com as mesmas configurações não traz os vínculos de volta.
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

O Hub se recusa a remover o provedor quando uma pessoa não tem outra forma de fazer login. Primeiro, dê uma senha a cada uma dessas pessoas com [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password). Com `--force`, o comando remove o provedor mesmo assim, e essas pessoas ficam sem acesso até que recuperem a conta ou você redefina a senha delas.

## Se algo der errado {#if-something-goes-wrong}

### O provedor mostra um erro sobre o endereço de redirecionamento {#the-provider-shows-an-error-about-the-redirect-address}

O endereço de callback no provedor é diferente do que o Hub envia. Compare o esquema, o host, a porta e o ID. `leapmux admin idp list` exibe o ID.

Se o endereço começar com `http://localhost`, o Hub não conhece o próprio endereço público. Defina `public_url` e tente novamente:

```bash
leapmux admin settings set public_url https://hub.example.com
```

### O `add` exibe “issuer validation failed” {#add-says-issuer-validation-failed}

O Hub não consegue ler a configuração do provedor. Verifique `--issuer-url` e confirme que o Hub consegue acessar este endereço:

```bash
curl https://login.example.com/.well-known/openid-configuration
```

Para o Google e a Apple, omita `--issuer-url`.

### A página exibe “sign-up is disabled; no existing account linked to this identity” {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

Nenhuma conta tem o endereço de e-mail verificado dessa pessoa, e o cadastro está fechado. Escolha uma destas soluções. Para as duas últimas, o provedor precisa de `--trust-email=true`, e, com isso, o Hub vincula a conta no próximo login.

- **Para qualquer pessoa sem conta:** Abra o cadastro com `leapmux admin settings set signup_enabled true`.
- **Para uma única pessoa sem conta:** Crie uma conta com `leapmux admin user create <username> --email <address> --email-verified`.
- **Para uma conta sem endereço de e-mail,** como a do primeiro administrador criada com `leapmux recover create-admin`: Adicione o endereço com `leapmux admin user update <user> --email <address> --email-verified true`.

### A página informa que o provedor não retornou um endereço de e-mail {#the-page-says-that-the-provider-did-not-return-an-email-address}

Falta o escopo do endereço de e-mail, ou o provedor não informa um endereço verificado para essa pessoa. Mantenha `user:email` para o GitHub e `openid email` para os outros tipos. Um provedor OpenID Connect também precisa enviar a declaração (claim) `email_verified` com o valor `true`.

### O login com a Apple parou de funcionar após alguns meses {#sign-in-with-apple-stopped-after-some-months}

O segredo do cliente expirou. Assine um novo token e [substitua o segredo](#replace-a-client-secret).

### Todos os logins com um provedor falham após uma alteração da chave de criptografia {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

O Hub em execução não conhece a nova chave. Reinicie o Hub. A seção [Rotacionar a chave de criptografia](/docs/security/encryption-and-data/#rotate-the-encryption-key) contém a ordem correta.

## Páginas relacionadas {#related}

- A página [Conta e aplicativos conectados](/docs/preferences/account/) mostra o login do ponto de vista do usuário.
- A página [Administrar um Hub em execução](/docs/self-hosting/admin-cli/) contém os comandos para contas e configurações.
- A página [Autorização de aplicativos](/docs/self-hosting/app-authorization/) trata da outra direção: programas que usam uma conta do seu Hub.
