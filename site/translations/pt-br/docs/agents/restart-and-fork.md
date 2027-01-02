---
title: "Reiniciar, retomar e bifurcar"
description: "Reinicie um agente na aba após uma atualização ou um novo login, retome uma sessão antiga, bifurque uma conversa e corrija um agente que não inicia."
type: docs
weight: 6
source_blob: 5989879c168e70379886a66919cce6e0e292e339
---

Esta página mostra como carregar uma nova versão de um agente, como continuar uma conversa antiga e como experimentar uma segunda direção a partir da mesma conversa.

| O que você quer fazer | Faça isto | Resultado |
| --- | --- | --- |
| Carregar uma nova versão, um novo login ou uma configuração de MCP alterada | [Reiniciar](#restart-an-agent) | A mesma aba e a mesma conversa |
| Continuar uma conversa que não tem uma aba no momento | [Retomar](#resume-an-old-session) | Uma nova aba com a conversa antiga |
| Experimentar outra direção e manter a primeira | [Bifurcar](#fork-a-conversation) | Uma nova aba com uma cópia da conversa |
| Esquecer a conversa e começar de novo | Envie `/clear` | A mesma aba com um contexto vazio |

O LeapMux também retoma agentes por conta própria. Quando ele inicia novamente depois de ter sido encerrado, cada aba de agente mostra o chat, e o agente continua a conversa com a sua próxima mensagem — exceto o agente de uma [execução de automação](/docs/automations/runs/) encerrada, que o LeapMux não retoma automaticamente. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) explica o que encerra um agente.

## Reiniciar um agente {#restart-an-agent}

Uma reinicialização encerra o programa do agente e o inicia novamente na mesma aba. Isso interrompe o turno e o trabalho em segundo plano do agente. A aba mantém a posição, as pastas, as configurações, o chat, o rascunho e a fila.

1. Clique com o botão direito na aba, ou abra o menu **+** do composer, e escolha **Restart Agent…**. Uma caixa de diálogo é aberta com **This tab** selecionado.
2. Clique em **Restart Tab**. Se o agente estiver ocupado, a caixa de diálogo informa isso, e o botão é **Stop Work and Restart**. Para deixar o agente terminar antes, clique em **Cancel**.

O LeapMux pede ao agente que retome a conversa. Alguns agentes verificam isso somente quando você envia a próxima mensagem.

Uma aba do Hermes mostra **Restart Hermes Gateway…** no lugar dessa opção, porque todas as abas do Hermes usam um único serviço em segundo plano. Consulte [Reiniciar o gateway do Hermes](/docs/agents/hermes-gateway/).

Atualize um agente enquanto ele está ocioso, porque uma atualização pode substituir um programa que uma conversa usa. O LeapMux desativa as atualizações automáticas de alguns agentes enquanto eles estão em execução, e a [página do agente](/agents/) informa isso. Os outros agentes podem se atualizar a qualquer momento.

### Reiniciar vários agentes {#restart-several-agents}

Na caixa de diálogo, escolha **This Worker** para todas as abas do mesmo agente nesta máquina ou **All Workers** para todas as suas máquinas. Um Worker é o programa que roda os seus agentes em uma máquina. Depois:

1. Abra **View Affected Tabs** e desmarque a caixa de seleção de cada aba que você quer manter como está.
2. Clique no botão com o número de abas, como **Restart 3 Tabs**, ou em **Stop Work and Restart**.
3. Quando uma mensagem oferecer **View Results**, clique nesse botão para ver o resultado de cada aba.

A caixa de diálogo lista somente agentes do mesmo tipo. Ela deixa de fora os workspaces arquivados e as máquinas que estão offline. Também deixa de fora os subagentes, porque um subagente roda dentro do programa do agente principal dele.

Na linha de comando, liste os agentes que você quer reiniciar:

```sh
leapmux agent restart <agent> <agent>
```

O comando recusa um agente ocupado, a menos que você adicione `--allow-busy`. Ele reinicia um agente após o outro e para na primeira falha. Nesse caso, o erro informa quais agentes foram reiniciados e quais não foram.

## Trocar de agente com failover {#switch-agents-with-failover}

Abra o menu da aba de agente e selecione **Failover to Another Agent…**. Escolha o novo agente. Se precisar, adicione uma nota para passar o trabalho ao novo agente. Clique em **Fail Over**. Se um turno falhar, a opção **Failover…** também aparece acima do composer.

O LeapMux inicia o novo agente antes de parar o agente anterior. O novo agente assume o tile, a worktree, a função e as mensagens da fila que podem ser transferidas. Entradas vinculadas a uma aprovação ou a uma pergunta da sessão nativa ficam na tentativa anterior. O LeapMux informa que essas entradas não foram entregues.

Abra **Info** e clique em **Previous Attempt** para ler o histórico da conversa anterior. Para ver esse histórico em modo somente leitura ao lado da conversa com o novo agente, clique em **Open in Tab**. Se você fechar o histórico, o novo agente continuará em execução. Enquanto o LeapMux mantiver o vínculo entre as tentativas, uma busca pelo ID do agente anterior entre as abas abertas encontrará o novo agente. Bifurcar uma conversa cria uma aba separada, com sessão própria.

{{< screenshot src="agent-failover" alt="Caixa de diálogo Failover to Another Agent com a aba atual, as opções de substituição, a nota para passar o trabalho ao novo agente e o botão Fail Over." >}}

Para trocar de provedor pela linha de comando, rode `leapmux agent failover <agent> --provider codex`.

## Retomar uma sessão antiga {#resume-an-old-session}

Uma sessão é uma conversa nos arquivos do agente. Você pode continuar uma sessão que fechou no LeapMux e também uma que iniciou em um terminal.

1. [Abra o launcher](/docs/agents/start-an-agent/) e escolha a máquina, a pasta e o agente da sessão antiga.
2. Clique em **Options** acima da caixa de mensagem.
3. Em **Resume an existing session**, selecione a sessão. A lista mostra o título das últimas sessões nesta pasta e o tempo decorrido desde cada uma.
4. Digite uma mensagem e clique em **Send**, ou clique em **Open Without Sending**.

Se a sessão vier de um terminal, encerre o agente ali antes de retomá-la. Dois programas na mesma sessão podem danificá-la. O novo chat pode começar sem as mensagens antigas, mas o agente se lembra delas.

A lista contém no máximo as 50 sessões mais recentes e deixa de fora as sessões em uso em uma aba aberta. Para outra sessão, escolha **Enter a session ID…**. Quando o LeapMux não encontra nenhuma sessão, ele mostra um campo para o ID em vez da lista. Para um agente que mantém uma sessão em um arquivo, como o Pi, você também pode informar o caminho do arquivo.

Uma sessão retomada nem sempre começa no modo de um novo agente. O Claude Code começa em **Default**, que pergunta a você com mais frequência do que **Auto Mode**. Confira o modo abaixo do composer.

## Bifurcar uma conversa {#fork-a-conversation}

Uma bifurcação abre um segundo agente que conhece a mesma conversa. Depois disso, os dois agentes são independentes.

1. Espere até o agente terminar o turno.
2. Clique com o botão direito na aba dele e escolha **Fork Agent…**. O launcher é aberto com as configurações do agente.
3. Escolha o que copiar:
   - **Conversation history** copia a conversa e as configurações. A bifurcação roda na mesma máquina.
   - **Settings only** copia o agente, o modelo, as opções e a pasta e inicia uma conversa vazia. Você pode escolher essa opção mesmo enquanto o agente está ocupado e também para outra máquina.
4. Para que a bifurcação tenha os próprios arquivos, clique no botão com o modo do Git e escolha **Create New Worktree**.
5. Digite a primeira mensagem e envie-a.

A bifurcação mantém o contexto e a [função](/docs/workspace/shared-memory/#give-an-agent-a-role) do agente e pode usar o cache de prompts do serviço do modelo. Ela não herda as pastas que você adicionou ao primeiro agente. Adicione-as novamente no launcher.

Alguns agentes podem copiar uma conversa somente para a mesma pasta. O launcher informa isso quando você escolhe outra pasta ou uma nova worktree. Para começar ali, escolha **Settings only**.

Pela linha de comando:

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

O primeiro comando copia a conversa para uma nova worktree. `--fresh` copia somente as configurações. Consulte [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork).

## Se algo der errado {#if-something-goes-wrong}

### O agente não inicia {#the-agent-does-not-start}

A aba mostra o nome do agente e “failed to start” (falha ao iniciar), com o erro.

1. Leia o erro. Muitas vezes, ele diz que o programa não foi encontrado ou que o agente precisa de um login.
2. Corrija o problema na máquina que roda o agente.
3. Clique em **Restart Agent…** abaixo do erro.

Se o agente não consegue retomar a conversa, o LeapMux mantém o chat e não o substitui por uma sessão vazia. Envie `/clear` quando quiser iniciar uma nova sessão na mesma aba. A página [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/) ajuda quando você não encontra a causa.

Se a aba mostrar **Review Instructions**, o agente precisa de uma resposta sua antes de iniciar.

### O agente está em execução, mas não lê as suas mensagens {#the-agent-runs-but-it-does-not-read-your-messages}

Uma falha ao iniciar pausa a fila. Confira as mensagens em espera e clique em **Resume** acima do composer. Uma pausa feita por você também é mantida após uma reinicialização. Quando o resultado de uma reinicialização informar que a entrada de um subagente continua pausada, abra a aba dele e clique em **Resume** ali. Consulte [Pausar e retomar a fila](/docs/agents/input-queue/#pause-and-resume-the-queue).

### A reinicialização não alcançou todas as abas {#the-restart-did-not-reach-every-tab}

| Resultado | O que fazer |
| --- | --- |
| **Skipped** | A aba mudou depois da verificação. Inicie a reinicialização novamente. |
| **Refused** | O LeapMux não reiniciou essa aba, por exemplo, porque não conseguiu acessar a máquina. O texto abaixo do resultado informa o motivo. |
| **Failed** | Abra a aba e leia o erro. |
| **Unconfirmed** | O LeapMux não sabe o resultado, por exemplo, porque a conexão foi encerrada. Verifique primeiro essa aba, porque a reinicialização ainda pode acontecer. |
| **Not attempted** | O LeapMux parou depois de um resultado não confirmado. Inicie a reinicialização novamente para essas abas. |

Na caixa de diálogo, **Retry Checks** procura novamente as abas que o LeapMux não conseguiu verificar. Você também pode reiniciar as outras sem elas.

## Páginas relacionadas {#related}

- [Iniciar um agente](/docs/agents/start-an-agent/): o launcher e as opções dele.
- [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/): o que acontece com as mensagens em espera.
- [Suas máquinas (Workers)](/docs/machines/workers/): reinicie tudo em uma máquina, e não somente um agente.
