---
title: "Memória compartilhada e funções"
description: "Dê uma só memória aos agentes de todos os fornecedores: salve fatos, decida o que um agente pode adicionar, atribua funções e importe anotações existentes."
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

A memória compartilhada contém fatos e instruções que todos os agentes no LeapMux leem, qualquer que seja o fornecedor deles. Esta página mostra como ativá-la, como trabalhar com as entradas dela e onde o LeapMux as armazena.

Uma **entrada** é um único fato, como “O banco de dados de teste precisa da porta 5433”. Os agentes salvam a maioria das entradas, e você pode adicionar as suas. As **instruções** são as regras que somente você escreve, como “Nunca faça push para o branch main”.

## Ativar a memória compartilhada {#turn-the-shared-memory-on}

A memória compartilhada vem desativada em uma nova conta.

1. Abra **Preferences → Memory**.
2. Ative **Shared memory**.

O texto da opção explica o que muda:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. (Os agentes que o LeapMux inicia compartilham uma única memória. Enquanto ela está ativada, o Claude Code, o Codex, o GitHub Copilot e o Muse Code são iniciados no LeapMux sem a memória nativa deles. Fora do LeapMux, nada muda. No caso de um agente que já está em execução, a mudança na memória nativa dele vale a partir da próxima inicialização.)

Todos os outros agentes mantêm as próprias configurações. Por exemplo, se você ativou a memória do Grok Build ou do Oh My Pi, ela continua ativada também no LeapMux.

Se você desativar a memória compartilhada mais tarde, o LeapMux mantém as entradas.

{{< screenshot src="memory-preferences" alt="Seção Memory com a opção Shared memory, a escolha entre Smart e Bypass, a importação e as máquinas que guardam a memória" caption="Esta é a seção Preferences → Memory." >}}

## Ler e alterar as entradas {#read-and-change-the-entries}

Abra o menu **`⋯`** ao lado de **Workspaces** e escolha **Memory…**. Você também pode escolher **Open Memory** na [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="Níveis da memória à esquerda e, à direita, as instruções e as entradas de um repositório" caption="Estas são as entradas de um repositório." >}}

A lista à esquerda mostra os níveis. O **nível** define quais agentes recebem uma entrada:

| Nível | Quais agentes a recebem |
| --- | --- |
| **You** (você) | Todos os agentes em todas as máquinas |
| Um repositório | Todos os agentes que trabalham nesse repositório, em cada uma das suas máquinas |
| Um workspace | Todos os agentes nesse workspace |
| Uma função | Todos os agentes com essa [função](#give-an-agent-a-role) |

Quando duas entradas se contradizem, o LeapMux instrui o agente a seguir a mais específica: primeiro a do workspace e, depois, a da função, a do repositório e a de **You**. `AGENTS.md` tem prioridade sobre uma entrada sem a marca **Confirmed** (confirmada).

- **Add Entry** adiciona uma entrada ao nível que você está vendo.
- **Edit** altera uma entrada. Depois disso, a marca **Confirmed** indica que você aprovou o texto dela. O campo de texto funciona como o composer do chat, mas nele `Enter` sempre inicia uma nova linha. Para salvar, pressione `⌘Enter` / `Ctrl+Enter`.
- **Move to** move uma entrada para outro nível. Para mover várias entradas juntas, selecione-as.
- **Undo** desfaz a última alteração de uma entrada com a marca **New** (nova). Essa marca indica que um agente fez a alteração depois da última vez em que você consultou a memória.
- **History…** mostra as versões anteriores e quem escreveu cada uma delas.
- **Deleted**, no fim da lista, contém as entradas que você pode restaurar.

O LeapMux mantém as entradas excluídas e as versões anteriores por {{< duration account-store-retention >}}. Um nível contém no máximo 500 entradas, e uma entrada contém no máximo 4.096 bytes de texto.

Um agente em execução recebe uma alteração junto com a próxima mensagem. A linha **Memory** em [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) mostra o que ele tem no momento.

## Decidir o que os agentes podem alterar {#decide-what-agents-may-change}

**Preferences → Memory → When an agent changes the memory** tem dois modos:

- **Smart** é o padrão. Um agente salva fatos sobre um repositório ou um workspace sem perguntar. Ele pergunta a você antes que uma entrada passe a valer para todos os agentes ou para uma função e antes de alterar uma entrada confirmada.
- **Bypass** permite que os agentes salvem, alterem e excluam entradas sem perguntar.

O modo não altera em nada o que um agente pode rodar. Para isso, consulte [Permissões e aprovações](/docs/agents/permissions/). Nos dois modos, o LeapMux recusa um texto que contenha uma senha, um token ou uma chave que ele reconheça. Os agentes nunca podem alterar as instruções, as funções ou essas configurações.

{{< screenshot src="memory-question" alt="Pergunta de um agente que quer adicionar uma entrada, com os botões Deny e Allow e o menu ao lado de Allow" caption="Um agente pergunta antes de adicionar uma entrada para todos os agentes." >}}

A pergunta aparece na [lista das abas que precisam de você](/docs/workspace/attention/). O agente não espera pela sua resposta. Ele continua trabalhando e recebe a resposta junto com a próxima mensagem.

- **Allow** salva a entrada e a confirma.
- **Allow for This Workspace Only** (permitir somente neste workspace), no menu ao lado de **Allow**, salva o texto como uma entrada deste workspace. Quando o agente quer alterar uma entrada existente, essa entrada permanece como está para todos os agentes fora deste workspace. Uma mensagem informa que a entrada antiga permanece, e o botão **Undo** da mensagem exclui a nova.
- **Edit Before Allowing…** (editar antes de permitir), no mesmo menu, permite que você primeiro altere o texto. Para salvar a entrada em outro nível, responda com o comando `leapmux memory approve <change> --level <level>` em vez de usar o menu. O comando `leapmux memory requests` lista as alterações que esperam a sua resposta.
- **Deny** não salva nada. Para dizer o motivo ao agente, clique na própria pergunta e escreva o motivo na caixa de diálogo.

## Dar uma função a um agente {#give-an-agent-a-role}

Uma função é um papel que você define uma única vez, como “Reviewer” (revisor). Ela pode selecionar o programa, o modelo, o nível de esforço e as permissões de um novo agente. As instruções e as entradas dela chegam a todos os agentes com essa função.

1. Abra a memória e escolha **New Role…** na lista à esquerda.
2. Digite o nome e as instruções. Cada escolha em **Starts with** pode permanecer como **Not set** (não definida). Nesse caso, o launcher mantém a última escolha feita nele.
3. No launcher, clique em **No Role** (sem função), acima da caixa de mensagem, e escolha a função.

O launcher preenche os controles com as escolhas da função. Para dar outra função a um agente em execução, clique com o botão direito na aba dele e escolha **Role**. O agente recebe as novas instruções junto com a próxima mensagem, mas mantém o programa e o modelo.

Uma função também funciona enquanto a memória compartilhada está desativada. Nesse caso, os agentes com essa função recebem as instruções, mas não as entradas. Com um comando, qualquer agente ainda pode ler todas as funções e as instruções delas, mas nenhuma outra parte da memória.

Para uma opinião independente, um novo agente também pode [começar sem a memória do workspace](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab).

## Importar as anotações que você já tem {#import-the-notes-that-you-have}

Muitos programas de agentes mantêm as próprias anotações. Os outros agentes as veem somente depois que você as importa.

1. Abra **Preferences → Memory** e clique em **Import Their Memories…**.
2. Escolha a máquina e o programa.
3. Selecione as anotações, escolha um nível para cada uma e clique em **Import**.

O LeapMux nunca altera nem exclui um arquivo do programa. Uma segunda importação reconhece as anotações que você já importou.

| Programa | Onde ele mantém as anotações |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` e `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/` e `.agents/memory/` no repositório |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `learned.md` na pasta `memories` dele |
| Command Code | `~/.commandcode/taste/` e `.commandcode/taste/` no repositório |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

O LeapMux não tem como importar as anotações do GitHub Copilot, porque esse programa as mantém no GitHub.

## Escrever entradas no AGENTS.md {#write-entries-into-agentsmd}

Mova um fato para o `AGENTS.md` quando a sua equipe e os agentes fora do LeapMux também precisarem dele.

1. Abra o repositório na memória e clique em **Incorporate into AGENTS.md…** (incorporar ao AGENTS.md). O launcher é aberto com essa tarefa e com uma nova worktree.
2. Escolha o agente e clique em **Send**. O agente escreve no arquivo as entradas que continuam verdadeiras, em um branch próprio.
3. Revise o branch e mescle-o.

O LeapMux exclui uma entrada quando o branch padrão contém o texto dela. Quando foi um agente, e não você, que iniciou a tarefa, o LeapMux pergunta a você antes de excluir cada entrada com a marca **Confirmed**, exceto no modo **Bypass**. Você ainda pode encontrar uma entrada excluída em **Deleted** por {{< duration account-store-retention >}}.

## Onde ficam a memória e os títulos {#where-leapmux-keeps-the-memory-and-the-titles}

Cada uma das suas máquinas mantém a memória compartilhada completa e os títulos de todos os seus workspaces, como texto legível, no arquivo `worker.db` do Worker dela. O Hub apenas repassa as alterações de uma máquina às outras, em um formato que ele não consegue ler. A página [Modelo de confiança](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) explica o que isso protege.

- **Uma máquina precisa estar online.** Caso contrário, o aplicativo mostra os últimos títulos e entradas que conhece, e você não pode alterá-los.
- **Uma nova máquina** obtém a cópia a partir de outra que esteja online. Até lá, ela pode salvar apenas novas entradas e os títulos de novos workspaces. Se as suas outras máquinas não existirem mais, [remova essas máquinas](/docs/machines/workers/#remove-a-machine). Com isso, a nova máquina continua com o que já tem.
- **Uma máquina que estava offline** recebe as alterações quando volta a ficar online. Depois de mais de {{< duration account-store-retention >}}, ela recebe uma cópia completa.
- **Uma máquina que você remove** mantém a cópia no disco dela e não recebe mais alterações. Se ela era a sua única máquina, você perde a memória e os títulos, a menos que [registre a mesma máquina novamente](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** lista as máquinas e informa quais delas estão atualizadas.

### Manter um backup {#keep-a-backup}

Uma segunda máquina é um backup de tudo. Se você tem apenas uma máquina, faça uma destas coisas de tempos em tempos:

- **Salve a memória em um arquivo.** Escolha **Export All…** no menu **`⋯`** de qualquer nível. O arquivo contém as entradas, as instruções, as funções e os repositórios vinculados. Ele não contém versões anteriores, entradas excluídas nem títulos. Para importá-lo de volta, clique em **Import Their Memories…** e escolha **Exported File…** na lista de programas.
- **[Faça backup do Worker](/docs/self-hosting/upgrade-backup-remove/).** Somente uma cópia de `worker.db` contém também os títulos dos seus workspaces.

## Limites de alguns agentes {#limits-of-single-agents}

- O **Command Code** recebe a memória, mas pode salvar uma entrada somente com **Bypass permissions**. No outro modo, ele recusa todos os comandos que precisam de uma permissão.
- O **Codex e o Muse Code** precisam rodar o `leapmux` fora do sandbox deles enquanto a rede do sandbox está desativada; por isso, eles pedem permissão. O próprio LeapMux [permite um comando `leapmux memory` simples](/docs/agents/permissions/#answer-an-approval-prompt), exceto em uma máquina Windows. Você vê todas as outras solicitações.
- Os **subagentes de um programa** não recebem a memória automaticamente, exceto no Codex, no Antigravity CLI e no DeepSeek Harness. Eles podem lê-la com `leapmux memory list`.

## Usar a linha de comando {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

A página [Comandos de memória e funções](/docs/reference/commands/memory/) lista todos os comandos.

## Se algo der errado {#if-something-goes-wrong}

### Dois repositórios devem compartilhar as entradas {#two-repositories-should-share-their-entries}

O LeapMux reconhece um repositório pelo repositório remoto (remote) dele. Quando você muda o repositório remoto de um checkout, o LeapMux pergunta se deve manter as entradas. Para um fork ou um espelho, escolha **Same Repository As…** (mesmo repositório que) no menu **`⋯`** do repositório. Com isso, os agentes dos dois repositórios leem as entradas de ambos.

### Uma entrada mostra “Not sent yet” {#an-entry-shows-not-sent-yet}

O texto significa “ainda não enviada”. Esta máquina não consegue acessar o Hub ou ainda espera que outra máquina envie a cópia da memória. Por isso, a entrada ainda não chegou a nenhuma outra máquina nem a nenhum agente. O LeapMux envia a entrada quando a conexão volta ou quando a cópia chega.

## Páginas relacionadas {#related}

- [Abas que precisam de você](/docs/workspace/attention/): responda às perguntas dos seus agentes.
- [Iniciar um agente](/docs/agents/start-an-agent/): escolha o programa, o modelo e a função.
- [Arquivar ou excluir um workspace](/docs/workspace/archive-and-delete/): decida o que acontece com as entradas de um workspace.
