---
title: "Aguardar agentes, terminais e eventos"
description: "Continue um script quando um agente responder, perguntar algo ou terminar, quando um comando de terminal acabar ou quando houver qualquer evento nos workspaces."
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

Um script precisa aguardar com frequência: a resposta de um agente, o fim de um build ou uma pergunta. Os comandos desta página aguardam sem um loop com `sleep`, porque o LeapMux avisa o comando quando algo acontece.

| O que você aguarda | O que usar |
| --- | --- |
| A resposta a uma mensagem | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| Vários agentes que trabalham ao mesmo tempo | [`leapmux agent wait`](#wait-for-several-agents) |
| Um programa em uma aba de terminal | [`leapmux terminal wait`](#wait-for-a-terminal) |
| Um programa sem terminal e o código de saída dele | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| Qualquer evento nos seus workspaces | [`leapmux events`](#follow-events) |

Rode os exemplos em uma aba no LeapMux. No seu próprio terminal, primeiro [escolha onde as novas abas são abertas](/docs/cli/cli-guide/#where-a-new-tab-opens). Substitua `npm test` pelo comando do seu projeto.

## Perguntar a um agente e aguardar a resposta {#ask-an-agent-and-wait-for-the-reply}

1. Inicie um agente e guarde o ID dele:

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. Envie uma mensagem e aguarde:

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

Se o agente já estiver trabalhando quando você enviar a mensagem, ela espera na fila até o turno em andamento terminar. O comando exibe a última resposta do agente. Com `--all`, ele exibe todas as respostas. Sempre informe um `--timeout`, porque, sem essa opção, o comando aguarda sem limite.

O código de saída informa ao script o que aconteceu:

| Código de saída | O que aconteceu | O que fazer |
| --- | --- | --- |
| 0 | O agente terminou o turno, e a resposta está na saída padrão. | Continue. |
| 5 | O agente já aguardava uma resposta, portanto o comando não enviou a sua mensagem. | Responda ao agente e envie a mensagem novamente. |
| 6 | O tempo se esgotou, o agente está perguntando algo a você, ou o turno dele falhou. | Não envie a mensagem novamente. Examine `leapmux agent requests "$A"` e `leapmux agent messages "$A"`. |

`leapmux agent open --wait "Run npm test."` executa as duas etapas em um único comando. Com `-q`, ele exibe o ID do agente em vez da resposta, depois que a espera termina.

### Receber a resposta em JSON {#get-the-reply-as-json}

Um script não pode depender de texto livre. Forneça ao comando um [JSON Schema](https://json-schema.org/), e ele aceitará apenas uma resposta que corresponda ao esquema:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

Se uma resposta não corresponder, o comando envia os erros ao agente e aguarda uma nova resposta, no máximo duas vezes. `--schema-retries` altera esse número, até 10. Se nenhuma resposta corresponder, o comando termina com 6.

`$LEAPMUX_DIR` é [uma pasta para esses arquivos](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir), que o LeapMux define em cada aba.

## Aguardar vários agentes {#wait-for-several-agents}

Inicie os agentes com as tarefas deles e aguarde o primeiro que precisar de você:

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

Veja **REASON** em cada linha com `true`:

- **`idle`:** O agente terminou. Leia a resposta dele com `leapmux agent messages <agent>` e não o inclua na próxima espera.
- **`request`** ou **`waiting_for_user`:** O agente está perguntando algo a você. Veja a pergunta com `leapmux agent requests <agent>`. Responda a ela com `leapmux agent approve`, `leapmux agent deny` ou `leapmux agent answer` e aguarde novamente. Até que você responda, a próxima espera termina imediatamente por causa da mesma solicitação.

Sem `--any`, o comando aguarda até que cada agente tenha atingido um desses estados. Para aguardar apenas um estado, adicione `--until`, por exemplo, `--until idle`. A seção [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait) lista os estados.

Em uma aba de agente, `leapmux agent wait children` aguarda todos os agentes que esse agente iniciou. Um agente não pode aguardar a si mesmo.

## Aguardar um terminal {#wait-for-a-terminal}

Use uma aba de terminal quando quiser acompanhar o programa ou quando o programa precisar de uma tela. Primeiro, abra uma:

```sh
T=$(leapmux terminal open -q)
```

Cada espera abaixo termina com 6 quando o `--timeout` dela se esgota antes.

### Aguardar uma linha de texto {#wait-for-a-line-of-text}

Este comando inicia um servidor de desenvolvimento e termina quando uma linha contém `Local:`. O servidor continua em execução:

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

A espera considera apenas a saída que vem depois do seu comando. Ela ignora o texto que o terminal mostrava antes e também a própria linha de comando. Assim, você pode rodar o mesmo comando novamente ou terminar cada comando com o mesmo marcador, como `echo DONE`. `--regex` aceita um padrão, como `'^Local:'`.

Se outro programa ainda estiver em execução no terminal, a saída dele também será considerada.

Para considerar também o texto que um terminal já mostra, use `leapmux terminal wait "$T" --text 'Local:'`.

### Aguardar o fim de um programa {#wait-for-the-end-of-a-program}

O comando deve encerrar o shell com `exit`. Em seguida, a espera exibe o código de saída do programa:

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

O código de saída do próprio `terminal wait` é 0 quando o shell foi encerrado, mesmo que os testes tenham falhado. Portanto, um script deve verificar `$CODE`. Se você não precisar de uma aba, use [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program), que retorna o código de saída do programa.

### Aguardar até que a tela mude {#wait-until-the-screen-changes}

Use este método para um programa que você controla com teclas individuais. Este exemplo digita `h`, que mostra a ajuda de muitos servidores de desenvolvimento. O deslocamento (offset) garante que você não perca a saída que surge antes do início da espera:

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## Acompanhar eventos {#follow-events}

`leapmux events` exibe uma linha para cada coisa que acontece: uma aba é aberta, um agente termina o turno ou faz uma pergunta, um programa em um terminal termina. O comando roda até que você pressione `Ctrl+C`.

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` seleciona eventos pelo nome ou por uma família, como `agent`, `terminal` ou `automation` (`automation.created`, `automation.run_started`, `automation.run_ended`, `automation.check_failed`, `automation.condition_failed`). A seção [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events) lista todos eles.
- `--workspace` limita os eventos a um workspace, que também pode estar arquivado. `--tab` limita os eventos a uma aba.
- `--limit 1` encerra o comando após o primeiro evento que `--kind` seleciona, e `--timeout` o encerra após um tempo determinado.
- `--json` exibe uma linha de JSON para cada evento. Os campos ficam em `.data`, como `.data.kind`, `.data.tab_id` e `.data.summary`.
- Eventos com um nome como `stream.ready` ou `stream.gap` informam sobre a própria conexão. Com `--kind`, eles vão para a saída de erro padrão, para que o seu script leia apenas os eventos que selecionou.

`leapmux events` mostra apenas as alterações. Para ler o estado atual, use `leapmux tree` ou `leapmux agent list`.

### Continuar após uma interrupção {#continue-after-an-interruption}

Com `--checkpoint`, o comando salva a própria posição em um arquivo. A próxima execução com o mesmo arquivo e o mesmo `--kind` começa nesse ponto e exibe o que aconteceu nesse intervalo:

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- Adicione `--snapshot` para exibir os eventos ocorridos desde a última execução e depois encerrar o comando. Isso é útil para um script que roda em horários fixos.
- O LeapMux mantém os eventos de agentes e terminais por 7 dias, com no máximo 4.096 para cada aba. Se o seu script ficar parado por mais tempo, poderá perder eventos. Nesse caso, o comando informa `stream.gap`.
- Um evento pode chegar duas vezes se o script for interrompido enquanto o comando salva a posição. Os campos `journal_id`, `tab_stream_id` e `sequence` são iguais nas duas ocorrências.

## Repetir um comando com segurança {#repeat-a-command-safely}

Quando a conexão é encerrada durante um comando, não é possível saber se o agente recebeu a sua mensagem. Com `--request-id`, você pode rodar o mesmo comando novamente. Nesse caso, o LeapMux retorna o resultado da primeira execução e não envia nada duas vezes:

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

Isso funciona para `agent send`, `agent open`, `agent fork` e `terminal run`. Três regras se aplicam:

- Use um novo ID para cada nova mensagem. O mesmo ID com outro texto falha com `conflict`.
- Repita o comando quando ele falhar com o código de saída 7. O Hub ou a máquina não estava disponível, e uma nova tentativa pode funcionar.
- Para uma mensagem que você agenda com `--at`, informe um horário absoluto, como `2026-12-24T09:00:00Z`. Um horário relativo, como `+10m`, é diferente em cada execução.

Sem `--request-id`, o LeapMux escolhe um ID e o exibe na mensagem de erro. `leapmux agent request-status <agent> <request-id>` mostra o que aconteceu com uma mensagem.

## Se algo der errado {#if-something-goes-wrong}

### Um agente talvez não tenha sido iniciado {#an-agent-possibly-did-not-start}

Quando a conexão é encerrada durante a execução de `agent open` ou `agent fork`, a mensagem mostra um comando para verificar a inicialização:

1. Rode o comando `leapmux agent launch-status …` indicado na mensagem.
2. Se ele exibir `ready`, o agente existe. Se ele exibir `pending`, o agente ainda está sendo iniciado. Se ele exibir `refused`, o agente não foi iniciado, e a saída informa o motivo.
3. Se ele exibir `unknown`, a máquina ainda não tem nenhuma informação sobre a solicitação, mas a solicitação ainda pode chegar. Rode o comando de nova tentativa indicado na mensagem. Ele usa o mesmo ID de solicitação, para que um segundo agente não seja iniciado.

A mensagem não mostra um comando de nova tentativa quando você usou `--file`, `--attach`, `--output-schema` ou a entrada padrão. Nesse caso, verifique o status novamente um pouco mais tarde.

### A espera termina imediatamente {#the-wait-ends-at-once}

- **`leapmux agent wait`:** Um agente já corresponde à condição. Por exemplo, ele ainda aguarda a resposta a uma pergunta.
- **`--text` de `leapmux terminal wait`:** A tela já mostra o texto. Para aguardar apenas a saída de um novo comando, inicie o comando com [`leapmux terminal run --wait`](#wait-for-a-line-of-text).

## Páginas relacionadas {#related}

- [Comandos dentro de uma aba](/docs/cli/inside-a-tab/): notifique o usuário e mostre o progresso em uma aba.
- [Referência da CLI](/docs/reference/cli-reference/#exit-codes): todos os códigos de saída e o que fazer.
- [Rodar agentes a partir da CI](/docs/guides/run-in-ci/): um job completo.
