---
title: "Rodar agentes a partir da CI"
description: "Compile e teste um commit na sua própria máquina a partir de um job de CI, peça uma revisão a um agente e faça o job falhar se a compilação ou a revisão falhar."
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

Neste guia, você cria um job do GitHub Actions que usa uma das suas próprias máquinas. O job compila e testa um commit nela e, depois, um agente revisa a alteração. O job falha quando os testes falham ou quando o agente encontra um bug grave.

Você pode usar os mesmos comandos em qualquer outro sistema de CI. Se você quiser apenas que um agente rode em um horário programado ou quando um comando de verificação falhar na sua própria máquina, use uma [automação](/docs/automations/) em vez de um executor de CI externo.

## Antes de começar {#before-you-begin}

- Um [Hub que o runner da CI possa acessar](/docs/guides/host-a-hub/) por HTTPS. Os exemplos usam `https://hub.example.com`.
- Um administrador desse Hub, que cria um token na etapa 1.
- Uma das suas máquinas, conectada a esse Hub como um [Worker](/docs/machines/workers/). O Worker é o programa que roda os agentes nela. Os exemplos chamam a máquina de `build-box`. Ela tem:
  - O Claude Code, instalado e com o login feito
  - Um clone do repositório em `/srv/app`, em que `git fetch` funciona sem senha
  - Uma pasta `/srv/ci`, na qual a conta que roda o LeapMux pode gravar
- Um workspace com o título `CI`, que você cria no aplicativo com a conta proprietária de `build-box`.

{{< callout type="warning" >}}
O job roda comandos na sua máquina com as suas permissões. Use-o apenas para commits de pessoas em quem você confia, e nunca para pull requests de forks.
{{< /callout >}}

## 1. Criar um token {#1-create-a-token}

Um token pertence a uma única conta e acessa apenas os Workers e os workspaces dessa conta. Um administrador do Hub o cria para a conta proprietária de `build-box`. Neste exemplo, essa conta é `alice`.

Em um computador com um navegador web, o comando `leapmux` e o `jq`, o administrador roda estes comandos em uma nova janela de terminal, fora do LeapMux:

```sh
export LEAPMUX_CONTROL_CONFIG_DIR="$(mktemp -d)"
leapmux auth login --hub https://hub.example.com \
  --scope "admin:users workspace:write agent:write worker:exec git:read"
leapmux admin api-token issue alice --hub https://hub.example.com \
  --installation-name "CI of app" --ttl 7776000 \
  --scope "workspace:write agent:write worker:exec git:read" --json |
  jq -r '.data.access_token // .error.message'
leapmux auth logout --hub https://hub.example.com
```

O terceiro comando pode abrir o navegador novamente para verificar quem você é. Depois, ele exibe o token uma única vez, ou o motivo da falha. O último comando encerra o login do administrador, e o token continua válido.

- A primeira linha cria uma pasta nova e vazia para esse login. Sem ela, esse login substitui o seu login normal.
- O login precisa de cada uma das permissões do token, porque ninguém pode conceder mais do que tem.
- A opção `--ttl 7776000` torna o token válido por 90 dias, e o máximo é {{< duration absolute-cap >}}. O token não se renova sozinho, portanto crie um novo antes que ele expire.

Salve o token como o segredo `LEAPMUX_TOKEN` do repositório no GitHub.

## 2. Adicionar o job {#2-add-the-job}

Salve este arquivo como `.github/workflows/check.yaml`. Altere os valores em `env`, o comando de compilação e o texto para o agente:

```yaml
name: Build and review
on:
  push:
    branches-ignore: [main]

jobs:
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 60
    env:
      LEAPMUX_HUB: https://hub.example.com
      WORKER: name:build-box
      REPO: /srv/app
      CHECKOUT: /srv/ci/${{ github.run_id }}-${{ github.run_attempt }}
    steps:
      - name: Install LeapMux and sign in
        env:
          LEAPMUX_TOKEN: ${{ secrets.LEAPMUX_TOKEN }}
        run: |
          curl -fsSL https://leapmux.dev/install.sh | sh
          export LEAPMUX_CONTROL_CONFIG_DIR="$RUNNER_TEMP/leapmux"
          printf '%s' "$LEAPMUX_TOKEN" |
            "$HOME/.local/bin/leapmux" auth login --hub "$LEAPMUX_HUB" --with-token
          echo "LEAPMUX_CONTROL_CONFIG_DIR=$LEAPMUX_CONTROL_CONFIG_DIR" >> "$GITHUB_ENV"
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Check out the commit on the Worker
        run: |
          leapmux worker exec "$WORKER" --dir "$REPO" -- git fetch origin main "$GITHUB_SHA"
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree add --detach "$CHECKOUT" "$GITHUB_SHA"

      - name: Build and test
        run: |
          leapmux worker exec "$WORKER" --dir "$CHECKOUT" --timeout 30m -- \
            bash -lc 'npm ci && npm test'

      - name: Review the change
        run: |
          AGENT=$(leapmux agent open --provider claude --permissions smart -q \
            --worker "$WORKER" --workspace title:CI --dir "$CHECKOUT" \
            --title "Review $GITHUB_RUN_ID" \
            --request-id "open-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT")
          echo "AGENT=$AGENT" >> "$GITHUB_ENV"
          cat > schema.json <<'JSON'
          {
            "type": "object",
            "required": ["blocking", "summary"],
            "properties": {
              "blocking": { "type": "boolean" },
              "summary": { "type": "string" }
            }
          }
          JSON
          leapmux agent send "$AGENT" --wait --timeout 15m --output-schema schema.json \
            --request-id "review-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
            "Review the change from origin/main to HEAD. Do not change files. Set blocking to true only for a bug that must be fixed before the merge." \
            > review.json
          cat review.json
          jq -e '.blocking | not' review.json

      - name: Clean up
        if: always()
        run: |
          [ -z "$AGENT" ] || leapmux agent close "$AGENT" --worktree keep --allow-busy || true
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree remove --force "$CHECKOUT"
```

Faça push de um branch. O job exibe a saída dos testes e a revisão em JSON. Enquanto o agente trabalha, você também o vê como uma aba no workspace `CI`.

## Como o job funciona {#how-the-job-works}

- **O `worker exec` retorna o código de saída do programa.** Portanto, um teste que falha faz a etapa falhar.
- **O commit recebe uma pasta própria no Worker.** Dois jobs podem rodar ao mesmo tempo, e o seu clone em `/srv/app` permanece como está.
- **A resposta é verificada.** Com `--output-schema`, a resposta é um JSON no formato do esquema, ou o comando falha. O `jq -e` faz a etapa falhar quando `blocking` é `true`.
- **Ninguém responde às perguntas.** Se o agente pedir uma aprovação, o `agent send` termina com o código de saída 6. Com `--permissions smart`, o agente pergunta com menos frequência. Consulte [Permissões e aprovações](/docs/agents/permissions/).
- **O token continua válido.** O job não roda `leapmux auth logout`, porque esse comando invalida o token para todos os jobs posteriores.

Qualquer pessoa que tenha o token pode rodar programas em todos os Workers da conta à qual ele pertence. Dê a cada repositório um token próprio, para que você possa invalidar apenas um deles. Para invalidar um token, faça login no LeapMux em um navegador com a conta do token (`alice`), abra **Preferences → Apps** e clique em **Revoke** ao lado do nome do token, `CI of app`. Uma nova senha para essa conta também invalida todos os tokens dela.

## Se algo der errado {#if-something-goes-wrong}

| Código de saída | Causa | O que fazer |
| --- | --- | --- |
| 3 | O token expirou, foi revogado ou não tem uma permissão necessária. | Crie um novo token. |
| 4 | A conta do token não tem um Worker `build-box` ou não tem um workspace `CI`. | Verifique os nomes e a conta. |
| 6 | O agente perguntou algo, o tempo acabou ou nenhuma resposta correspondeu ao esquema. | Abra a aba no workspace `CI` enquanto o job está em execução ou dê ao agente uma tarefa mais clara. |
| 7 | O Worker está offline. | Inicie-o e rode o job novamente. |

- **O erro é `version_mismatch`:** O job instala a versão mais recente do LeapMux, e o seu Hub ou o `build-box` tem uma versão mais antiga. [Atualize os dois](/docs/self-hosting/upgrade-backup-remove/). Para manter o job na versão do seu Hub, defina [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command) para o script de instalação. Um pré-lançamento desaparece depois de três pré-lançamentos mais novos, portanto isso funciona a longo prazo apenas com uma versão estável.
- **O Worker não encontra o `npm`:** O `bash -lc` lê o perfil da conta. Adicione o programa ao `PATH` nesse perfil.
- **O `git fetch` falha:** A conta no Worker precisa de acesso próprio ao repositório, por exemplo, uma chave de implantação (deploy key).

## Próximos passos {#next-steps}

- [Aguardar agentes, terminais e eventos](/docs/cli/waits-and-events/): mais formas de aguardar um agente.
- [Rodar comandos em outra máquina](/docs/cli/remote-commands/): copie arquivos e diferencie um programa que falhou de uma conexão que falhou.
- [Referência da CLI](/docs/reference/cli-reference/#exit-codes): todos os códigos de saída.
