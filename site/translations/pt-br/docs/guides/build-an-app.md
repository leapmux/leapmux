---
title: "Criar um aplicativo integrado ao LeapMux"
description: "Registre um aplicativo, obtenha um token com a permissão de uma pessoa e faça uma chamada a um Hub com curl. Veja o que funciona e o que não funciona por HTTPS."
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

Este guia leva você do zero a uma chamada que funciona: um aplicativo que lista os workspaces de uma pessoa. Ele usa apenas o `curl` e o `openssl`, portanto você vê cada solicitação.

Você não precisa de um aplicativo para um script seu. Nesse caso, use o [comando `leapmux`](/docs/cli/cli-guide/). Você precisa de um aplicativo quando outras pessoas permitem que o seu programa use a conta delas no LeapMux.

O LeapMux ainda não tem uma versão estável. Uma nova versão pode mudar as chamadas desta página.

## Antes de começar {#before-you-start}

- Um Hub que você possa abrir em um navegador. Pode ser o seu próprio computador: rode `leapmux up` e use `http://localhost:4327` como endereço. Por padrão, o LeapMux Desktop no modo Solo não tem um endereço como esse.
- Uma conta nesse Hub.
- Um shell com `curl` e `openssl`.

## 1. Registrar o aplicativo {#1-register-the-app}

1. No LeapMux, abra **Preferences → Apps** e clique em **Register an App**.
2. Digite um nome, como `My first app`.
3. No campo de endereços de redirecionamento, digite `http://127.0.0.1/callback`. Omita a porta: para `127.0.0.1` e `localhost`, o LeapMux aceita todas as portas; assim, seu aplicativo pode usar uma porta livre a cada inicialização. Para qualquer outro host, o endereço deve corresponder exatamente, inclusive a porta.
4. Mantenha o tipo **Public** e selecione as permissões `workspace:read` e `worker:read`.
5. Clique em **Register** e confirme a sua identidade, se o LeapMux pedir.

O aplicativo aparece na lista. Abaixo do nome dele, você vê o ID do cliente, uma longa sequência de letras e dígitos. Copie-o.

## 2. Pedir permissão {#2-ask-for-permission}

Substitua os dois primeiros valores e rode isto no seu shell:

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. Abra no navegador o endereço exibido. O LeapMux pode primeiro pedir que você faça login ou confirme a sua identidade. Depois, ele mostra o nome do seu aplicativo e marca as duas permissões.
2. Clique em **Allow**.
3. O navegador agora mostra um erro, porque não há nada escutando na porta 8976. Isso é o esperado. Um aplicativo real escuta nessa porta. Observe a barra de endereço:

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. Copie o texto entre `code=` e `&state`. Você tem {{< duration authorization-code-ttl >}} para a próxima etapa.

Um aplicativo real também verifica se `state` é igual ao valor que ele enviou.

## 3. Obter um token {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

A resposta está em JSON. Copie o valor de `access_token`. Ele começa com `lmx_a` e é válido por {{< duration access-token >}}. Com o `refresh_token`, você obtém um novo token, como descreve a seção [Renovar um token](/docs/reference/oauth-api/#refresh-a-token).

## 4. Fazer uma chamada {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

Você vê os seus workspaces que não estão arquivados:

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

A resposta não contém títulos, porque [somente os Workers os guardam](/docs/security/trust-model/#how-leapmux-protects-workspace-titles). Um Worker os retorna pelo canal criptografado, com o método `ListWorkspaceInfo`. O comando `leapmux workspace list` faz isso por você quando um dos seus Workers está online.

Toda chamada tem este formato ([protocolo Connect](https://connectrpc.com/docs/protocol/)):

- **Método:** sempre `POST`.
- **Caminho:** `/leapmux.v1.<Service>/<Method>`. Os arquivos em [`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) listam todos os serviços, métodos e campos.
- **Corpo:** um objeto JSON com os campos da solicitação. Envie `{}` quando não precisar de nenhum. Um corpo vazio é um erro.
- **Resposta:** um objeto JSON com nomes como `createdAt`. Um campo vazio é omitido, portanto uma conta sem workspaces retorna `{}`. Um número de 64 bits é uma string.

Você também pode gerar um cliente tipado a partir desses arquivos com uma biblioteca Connect para a sua linguagem.

## O que funciona por HTTPS {#what-works-over-https}

O Hub responde apenas às chamadas que ele mesmo pode processar. Agentes, terminais e arquivos ficam em um Worker, e um programa os acessa apenas pelo canal com criptografia de ponta a ponta.

| Permissão | Por HTTPS | Pelo canal criptografado |
| --- | --- | --- |
| `account:read`, `account:write` | O perfil e as preferências da conta | Nada |
| `workspace:read`, `workspace:write` | Os workspaces, o layout e quais abas existem | Os títulos dos workspaces, as notificações e o texto de status de uma aba |
| `worker:read` | A lista de Workers e quais deles estão online | O nome e o sistema de um Worker e o próprio canal |
| `worker:admin` | As chaves de registro e a remoção de um Worker | Um novo nome, uma reinicialização e as máquinas por SSH |
| `memory:read`, `memory:write` | Nada | A [memória compartilhada](/docs/workspace/shared-memory/) e as funções |
| `automation:read`, `automation:write` | Nada | [Automações](/docs/automations/), os eventos e as execuções delas |
| `agent:*`, `artifact:*`, `browser:*`, `file:*`, `terminal:*` | Fechar uma aba desse tipo, em conjunto com `workspace:write` e `worker:read` | Todo o restante |
| `computer:*` | Nada | Tudo |
| `git:*`, `tunnel:open`, `worker:exec`, `worker:setup` | Nada | Tudo |
| `admin:*` | Tudo, exceto [seis ações](/docs/security/authentication/#elevation-on-the-command-line), como criar uma conta. O usuário deve ser um administrador, e a maioria das chamadas precisa de [step-up](/docs/reference/oauth-api/#step-up) (confirmação adicional de identidade). | |

O LeapMux não tem uma biblioteca de cliente para o canal criptografado. Para essas chamadas, faça com que seu aplicativo inicie o [comando `leapmux`](/docs/cli/cli-guide/) com o token da pessoa. Rode este exemplo em um shell fora do LeapMux. A primeira linha dá ao aplicativo uma pasta própria para as configurações e o login dele:

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

Você vê os Workers da pessoa. Os nomes deles chegam pelo canal criptografado, e `worker:read` permite isso. Um comando como `leapmux agent list` também precisa de `agent:read`. O login expira junto com o token de acesso, portanto repita-o depois de cada renovação.

O comando [`leapmux rpc`](/docs/reference/commands/auth-and-session/) chama diretamente um método de um Worker.

## Se algo der errado {#if-something-goes-wrong}

| Resposta | Motivo |
| --- | --- |
| `401` com `unauthenticated` | O token está errado ou expirou. Renove-o. |
| `403` com `this app was not granted the ... permission` | O usuário não concedeu essa permissão, ou ela não está no registro. Recomece na etapa 2 com as permissões corretas. |
| `403` com `this app's authorization does not cover ...` | [Nenhum aplicativo pode fazer isso.](/docs/security/authentication/#what-an-app-can-never-do) |
| `200` com uma página HTML | O Hub não tem esse método. Verifique a grafia. Para um método de um Worker, use o canal criptografado. |
| `invalid_grant` na etapa 3 | O código foi gerado há mais de {{< duration authorization-code-ttl >}}, já foi usado ou pertence a outro `VERIFIER`. Recomece na etapa 2. |

## Próximos passos {#next-steps}

- A página [API OAuth](/docs/reference/oauth-api/) contém todas as solicitações e o fluxo para um computador sem navegador.
- A página [Autorização de aplicativos](/docs/self-hosting/app-authorization/) explica cada permissão e como um administrador disponibiliza o seu aplicativo para todos.
- A página [Aguardar agentes, terminais e eventos](/docs/cli/waits-and-events/) mostra como aguardar um agente com o comando `leapmux`.
