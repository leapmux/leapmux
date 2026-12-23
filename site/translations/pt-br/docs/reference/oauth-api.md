---
title: "API OAuth"
description: "Toda solicitação OAuth 2.1 aceita por um Hub: código de autorização com PKCE, autorização de dispositivos, renovação, revogação, step-up e códigos de erro."
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

Esta página especifica como um programa obtém, renova e encerra o acesso a uma conta de um Hub do LeapMux. Para escrever o seu primeiro aplicativo, comece pela página [Criar um aplicativo integrado ao LeapMux](/docs/guides/build-an-app/). Um administrador encontra as regras para aplicativos na página [Autorização de aplicativos](/docs/self-hosting/app-authorization/).

O Hub é um servidor de autorização OAuth 2.1. Ele implementa PKCE (RFC 7636), aplicativos nativos (RFC 8252), autorização de dispositivos (RFC 8628), revogação (RFC 7009), registro dinâmico (RFC 7591) e os documentos de metadados da RFC 8414 e da RFC 9728.

Os exemplos usam o Hub `https://hub.example.com`.

## Escolher um fluxo {#choose-a-flow}

| O que você quer fazer | Fluxo |
| --- | --- |
| Obter acesso quando o programa pode abrir um navegador no mesmo computador ou roda em um servidor web | [Código de autorização com PKCE](#authorization-code-with-pkce) |
| Obter acesso em um computador sem navegador, como um servidor ou um contêiner | [Autorização de dispositivos](#device-authorization) |
| Realizar uma ação sensível com uma credencial que você já tem | [Step-up](#step-up) (confirmação adicional de identidade) |

```mermaid
sequenceDiagram
  autonumber
  participant App as Seu aplicativo
  participant Browser as Navegador do usuário
  participant Hub as Hub do LeapMux

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: Código de autorização com PKCE
    App->>Browser: Abre /oauth/authorize com um code challenge
    Browser->>Hub: O usuário faz login e permite o acesso do aplicativo
    Hub-->>Browser: Redireciona para o aplicativo com um código
    Browser-->>App: code, state
    App->>Hub: POST /oauth/token com o código e o verificador
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: Autorização de dispositivos
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: O usuário digita o código e permite o acesso do aplicativo
    loop A cada 5 segundos
      App->>Hub: POST /oauth/token com o código de dispositivo
      Hub-->>App: authorization_pending e, depois, os tokens
    end
  end
```

## Endpoints {#endpoints}

| Endpoint | Corpo | Quem o chama |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | Qualquer pessoa ou programa |
| `GET /.well-known/oauth-protected-resource` | | Qualquer pessoa ou programa |
| `POST /oauth/register` | JSON, no máximo 16 KiB | Qualquer pessoa ou programa, se o Hub permitir |
| `GET /oauth/authorize` | | O navegador do usuário |
| `POST /oauth/consent` | Formulário | A página de consentimento do Hub |
| `POST /oauth/device-authorization` | Formulário | O aplicativo |
| `GET` e `POST /oauth/device` | Formulário | O navegador do usuário |
| `POST /oauth/token` | Formulário | O aplicativo |
| `POST /oauth/step-up` | Formulário (opcional) | O aplicativo, com o token de acesso dele |
| `GET /oauth/credential` | | O aplicativo, com o token de acesso dele |
| `POST /oauth/revoke` | Formulário | O aplicativo |
| `GET /oauth/apps/<client-id>/icon` | | A página de consentimento, para um aplicativo verificado |

“Formulário” significa `application/x-www-form-urlencoded`.

**O Hub não envia cabeçalhos CORS.** O JavaScript de uma página de outra origem não pode chamar estes endpoints nem a API. No caso de um aplicativo web, chame o Hub a partir do seu próprio servidor, com um aplicativo Confidential.

Um proxy à frente do Hub precisa deixar passar `/oauth/` e `/.well-known/`.

## Descoberta {#discovery}

Leia primeiro `/.well-known/oauth-authorization-server` e obtenha desse documento o endereço de cada endpoint.

- `code_challenge_methods_supported` é sempre `["S256"]`.
- `response_types_supported` é sempre `["code"]`.
- `authorization_response_iss_parameter_supported` é `false`. A resposta no redirecionamento não tem um parâmetro `iss` (RFC 9207).
- `registration_endpoint` existe somente quando o Hub permite o [registro dinâmico](#dynamic-registration).

O Hub responde `503` quando não conhece o próprio endereço. Nesse caso, o administrador precisa definir `public_url`.

## Registro de aplicativo {#app-registration}

Toda solicitação precisa de um `client_id`. Você o recebe quando [registra o aplicativo](/docs/preferences/account/#register-your-own-app).

| Tipo | Segredo | Uso |
| --- | --- | --- |
| Public (`none`) | Nenhum. O PKCE protege o aplicativo. | Um programa que as pessoas instalam, como um comando ou um aplicativo para desktop |
| Confidential (`client_secret_basic` ou `client_secret_post`) | O Hub o mostra uma única vez, no momento do registro. | Um servidor que você opera |

Um aplicativo Confidential se autentica em cada chamada a `/oauth/token`, `/oauth/device-authorization` e `/oauth/revoke`. Ele envia o segredo com HTTP Basic ou como `client_secret` no formulário. Um aplicativo Public não deve enviar um segredo. O Hub recusa esse envio.

### Endereços de redirecionamento {#redirect-addresses}

O Hub verifica estas regras no momento do registro:

- No máximo 16 endereços, sem duplicatas.
- Cada endereço é absoluto, sem `#`, `*` nem quebras de linha.
- `https://` para todos os hosts, exceto no computador do usuário. Nele, `http://127.0.0.1` e `http://localhost` também são permitidos. Um endereço IPv6, como `http://[::1]`, não é permitido.
- Um aplicativo também pode usar um esquema próprio, como `com.example.app:/callback`. O esquema precisa conter um ponto, e o endereço não tem host.

Na autorização, o endereço precisa ser igual a um dos endereços registrados. Há uma exceção (RFC 8252): para `127.0.0.1` e `localhost`, qualquer porta é aceita. Portanto, registre `http://127.0.0.1/callback` e use uma porta livre.

### Registro dinâmico {#dynamic-registration}

`POST /oauth/register` cria um aplicativo sem a participação de um administrador. Esse recurso está desativado por padrão, e nesse caso o Hub responde `403` `access_denied`. Um aplicativo criado por esse endpoint é visível para todas as pessoas e não verificado. Ele não pode solicitar uma permissão `admin:` e não pode usar step-up até que um administrador o permita.

| Campo da solicitação | Obrigatório | Valor |
| --- | --- | --- |
| `client_name` | Sim | O nome na página de consentimento, com no máximo 128 bytes. |
| `scope` | Sim | As permissões que o aplicativo pode solicitar, separadas por espaços. |
| `redirect_uris` | Com `authorization_code` | Consulte [Endereços de redirecionamento](#redirect-addresses). |
| `grant_types` | Não | Padrão: `["authorization_code", "refresh_token"]`. O terceiro valor é `urn:ietf:params:oauth:grant-type:device_code`. |
| `token_endpoint_auth_method` | Não | `none` (padrão), `client_secret_basic` ou `client_secret_post`. |
| `client_uri` | Não | A página inicial do aplicativo, com no máximo 512 bytes. |

A resposta é `201`. Ela repete os valores aceitos e acrescenta `client_id`, `client_id_issued_at` (timestamp Unix, em segundos) e, no caso de um aplicativo Confidential, `client_secret`. Na resposta, `scope` também lista as permissões incluídas por outras.

## Código de autorização com PKCE {#authorization-code-with-pkce}

1. Crie um `code_verifier` aleatório de 43 a 128 caracteres de `A-Z a-z 0-9 - . _ ~` e um `state` aleatório.
2. Abra este endereço no navegador do usuário:

   ```text
   https://hub.example.com/oauth/authorize
     ?client_id=<client-id>
     &response_type=code
     &redirect_uri=<registered address>
     &state=<state>
     &code_challenge=<BASE64URL(SHA256(code_verifier))>
     &code_challenge_method=S256
     &scope=<permissions, separated by spaces>
     &installation_name=<name of this computer>
   ```

3. O usuário faz login, comprova a identidade, se o Hub pedir, e permite ou recusa o acesso do aplicativo. Em seguida, o navegador abre o seu endereço de redirecionamento:

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. Verifique se `state` é igual ao valor que você criou.
5. Troque o código em até {{< duration authorization-code-ttl >}}:

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   O Hub retorna [a resposta de token](#the-token-response).

Regras para os parâmetros:

- `state`, `code_challenge` e `code_challenge_method=S256` são obrigatórios.
- `scope` é opcional. Sem ele, o aplicativo solicita tudo o que consta no próprio registro, exceto as permissões `admin:` e `worker:setup`. Solicite essas permissões pelo nome.
- `installation_name` é opcional, com no máximo 128 bytes. O usuário o vê em **Preferences → Apps**.

Se o `client_id` ou o `redirect_uri` não for válido, o Hub mostra uma página de erro e não redireciona.

**Um código funciona uma única vez.** Se alguém enviar novamente um código já usado com o verificador correto, o Hub responderá `invalid_grant` e também encerrará a credencial da primeira troca. Portanto, não repita essa solicitação. Se a resposta dela se perder, recomece na etapa 1.

## Autorização de dispositivos {#device-authorization}

Este fluxo funciona somente com um aplicativo para todo o Hub. O Hub responde `400` `invalid_client` no caso de um aplicativo privado. O aplicativo precisa ter o tipo de concessão `urn:ietf:params:oauth:grant-type:device_code`.

1. Inicie o fluxo:

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | Campo da resposta | Valor |
   | --- | --- |
   | `device_code` | O segredo para as próximas solicitações. Não o mostre. |
   | `user_code` | O código para o usuário, como `ABC-DEF`. |
   | `verification_uri` | A página em que o usuário digita o código. |
   | `verification_uri_complete` | A mesma página, com o código já preenchido. |
   | `expires_in` | `600` segundos. |
   | `interval` | `5` segundos. |

2. Mostre `verification_uri` e `user_code` ao usuário.
3. Solicite o token a cada `interval` segundos:

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

Até que o aplicativo receba os tokens, o Hub responde `400` com um destes códigos:

| `error` | O que fazer |
| --- | --- |
| `authorization_pending` | Continue. |
| `slow_down` | Aumente em 5 segundos a espera entre duas solicitações e continue. |
| `access_denied` | Pare. O usuário recusou. |
| `expired_token` | Pare. Ninguém respondeu no prazo de {{< duration device-code-ttl >}}. |
| `invalid_grant` | Pare e recomece. O código já foi usado, ou o Hub não o conhece. Uma reinicialização do Hub também encerra todas as solicitações abertas. |

## A resposta de token {#the-token-response}

```json
{
  "access_token": "lmx_a...",
  "token_type": "Bearer",
  "refresh_token": "lmx_a...",
  "expires_in": 3600,
  "refresh_expires_in": 7776000,
  "scope": "workspace:read worker:read",
  "token_id": "...",
  "user_id": "...",
  "username": "alice"
}
```

- `expires_in` e `refresh_expires_in` são expressos em segundos.
- `scope` lista o que a credencial pode fazer agora: as permissões que o usuário concedeu, limitadas pelo registro do aplicativo. Um administrador pode restringir o registro a qualquer momento.

Envie o token de acesso no cabeçalho `Authorization: Bearer <access_token>`. O Hub não o aceita no endereço nem em um formulário.

## Renovar um token {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

A resposta tem os mesmos campos que a resposta de token, mas sem `user_id` e `username`. Guarde esses dois valores da primeira resposta.

- **Cada renovação dá a você um novo token de atualização.** Salve-o antes de usar o novo token de acesso. O antigo é inválido.
- **Você pode repetir uma solicitação perdida.** Durante 60 segundos, o mesmo token de atualização antigo fornece novamente os mesmos novos tokens.
- **Após 60 segundos, o uso de um token de atualização antigo parece um roubo.** Nesse caso, o Hub encerra a credencial. Portanto, nunca use um mesmo token de atualização em dois computadores.
- **`scope` só pode remover permissões.** Para obter mais permissões, inicie uma nova autorização.
- **Uma credencial tem validade limitada.** Ela expira após {{< duration refresh-token >}} sem uma renovação e, no máximo, {{< duration absolute-cap >}} depois que o usuário permitiu o acesso. A partir daí, o Hub responde `invalid_grant`.

## Descrever uma credencial {#describe-a-credential}

`GET /oauth/credential` com o token de acesso informa a um aplicativo qual é a credencial dele. Essa solicitação não precisa de nenhuma permissão.

| Campo | Valor |
| --- | --- |
| `token_id`, `client_id` | A credencial e o aplicativo que a possui. |
| `user_id` | A conta. |
| `username` | Somente com a permissão `account:read`. |
| `scope` | As permissões. |
| `expires_in` | Segundos até a expiração do token de acesso. |

## Revogar uma credencial {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

O Hub encerra a credencial; portanto, o token de acesso e o token de atualização deixam de funcionar. Ele responde `200` com um corpo vazio. O Hub também responde `200` para um token que não conhece, para que ninguém possa testar tokens.

Ele recusa a solicitação nestes casos:

- `400` `invalid_request`: Falta `token`, ou falta `client_id` no caso de um aplicativo Public.
- `400` `invalid_grant`: O token pertence a outro aplicativo Public.
- `401` `invalid_client`: O segredo está incorreto ou ausente, ou o token pertence a outro aplicativo Confidential.

## Step-up {#step-up}

Uma ação sensível exige [elevação](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): o usuário precisa comprovar novamente a identidade em um navegador. Sem ela, a API responde `400` com o código `failed_precondition` e o cabeçalho `Leapmux-Elevation-Required: 1`. Se o [registro permitir step-up](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation), o aplicativo poderá solicitá-lo. O aplicativo não recebe um novo token. A credencial que ele já tem recebe a elevação por {{< duration elevation-window >}}, e cada ação sensível prolonga esse tempo, até o máximo de {{< duration elevation-cap >}} no total.

O step-up não ajuda um aplicativo em [seis ações de administrador](/docs/security/authentication/#elevation-on-the-command-line), como criar uma conta. Nesses casos, a resposta não tem esse cabeçalho.

O procedimento depende de como o aplicativo obteve a credencial dele.

**Com um código de dispositivo ou por meio de um administrador:**

1. Envie `POST /oauth/step-up` com o token de acesso no cabeçalho `Authorization`. A resposta tem os mesmos campos que a [autorização de dispositivos](#device-authorization).
2. Mostre a página e o código ao usuário.
3. Consulte `/oauth/token` com o código de dispositivo até que a resposta seja `{"elevated": true}`.
4. Repita a ação.

**Com um código de autorização:**

1. Abra `/oauth/authorize` como em [Código de autorização com PKCE](#authorization-code-with-pkce), sem `scope` e com `step_up=token:<token_id>`.
2. Troque o código em `/oauth/token`. Envie também o token de acesso da credencial no cabeçalho `Authorization`. Aqui, um aplicativo Confidential envia o próprio segredo no formulário.
3. A resposta é `{"elevated": true}`. Repita a ação.

Respostas a um código de step-up em `/oauth/token`:

| Resposta | Significado |
| --- | --- |
| `401` `invalid_token` | O token de acesso está ausente ou é inválido. O código continua válido; portanto, você pode tentar novamente. |
| `400` `invalid_grant` | O token de acesso pertence a outra credencial, ou a credencial foi encerrada. |

Respostas de `/oauth/step-up`:

| Resposta | Significado |
| --- | --- |
| `401` `invalid_token` | O token de acesso está ausente, está incorreto ou não é mais válido. |
| `403` `unauthorized_client` | O aplicativo não pode usar step-up. |
| `400` `browser_step_up_required` | A credencial veio de um código de autorização. Use o segundo procedimento. |
| `400` `unsupported_credential` | A credencial que um Worker mantém para as abas dele não pode receber elevação. |

O LeapMux Desktop usa o mesmo procedimento para a própria sessão, com `step_up=session:<session_id>`. O código de login dele fornece um cookie de sessão e `{"signed_in": true}` em vez de tokens.

## Erros {#errors}

A maioria dos erros está em JSON, como na RFC 6749:

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| Status | Corpo | Quando |
| --- | --- | --- |
| `400` | JSON com `invalid_request`, `invalid_grant`, `invalid_scope`, `unauthorized_client`, `unsupported_grant_type` ou um código das tabelas acima | A solicitação não pode ser atendida da forma como está. |
| `400` | JSON com `invalid_client_metadata` ou `invalid_redirect_uri` | `/oauth/register` recusa um campo. |
| `400` | Texto | O formulário está corrompido, ou o código em `/oauth/device` é desconhecido. |
| `401` | JSON com `invalid_client` ou `invalid_token` e o cabeçalho `WWW-Authenticate` | O aplicativo ou o token de acesso não é aceito. |
| `401` | Texto, `not authenticated` | Um `POST` para `/oauth/consent` ou `/oauth/device` sem login. |
| `403` | JSON com `access_denied` ou `unauthorized_client` | O registro está desativado, ou o aplicativo não pode usar step-up. |
| `403` | Página ou texto | O usuário precisa confirmar a identidade antes, ou não pode conceder uma permissão `admin:`. |
| `405` | Texto, `method not allowed` | Método HTTP incorreto. |
| `413` | JSON com `invalid_client_metadata` | O registro é maior que 16 KiB. |
| `429` | JSON com `slow_down` | Solicitações demais de um mesmo endereço IP. O Hub permite 600 em 10 minutos para o conjunto de todos os endpoints `/oauth/` que não exigem login em um navegador. |
| `500` | Texto, `internal server error` | Uma falha dentro do Hub. Tente novamente. |
| `503` | JSON com `server_error` | O Hub não conhece o próprio endereço. |

Os erros em `/oauth/authorize` são enviados ao seu endereço de redirecionamento como `error` e `error_description`, exceto no caso de um `client_id` ou `redirect_uri` incorreto. Além dos códigos acima, `error` pode ser `access_denied` ou `unsupported_response_type`.

## Páginas relacionadas {#related}

- A página [Criar um aplicativo integrado ao LeapMux](/docs/guides/build-an-app/) usa essas solicitações do início ao fim.
- A página [Autorização de aplicativos](/docs/self-hosting/app-authorization/) lista todas as permissões.
- A página [Encerrar o acesso](/docs/security/end-access/) explica como um usuário encerra o acesso do seu aplicativo.
