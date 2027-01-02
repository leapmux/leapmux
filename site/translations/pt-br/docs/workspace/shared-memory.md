---
title: "Memória compartilhada e funções"
description: "Dê uma só memória aos agentes de todos os fornecedores: salve fatos, revise o que os agentes alteram, atribua funções e importe anotações existentes."
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

A memória compartilhada contém fatos e instruções que todos os agentes no LeapMux leem, qualquer que seja o fornecedor deles. Esta página mostra como ativá-la, como trabalhar com as entradas dela e onde o LeapMux as armazena.

Uma **entrada** é um único fato, como “O banco de dados de teste precisa da porta 5433”. Os agentes salvam a maioria das entradas, e você pode adicionar as suas. As **instruções** são as regras que você aprova ou escreve, como “Nunca faça push para o branch main”.

## Ativar a memória compartilhada {#turn-the-shared-memory-on}

A memória compartilhada vem desativada em uma nova conta.

1. Abra **Preferences → Memory**.
2. Ative **Shared memory**.

O texto da opção explica o que muda:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days. (Os agentes que o LeapMux inicia compartilham uma única memória. Enquanto ela está ativada, o Claude Code, o Codex e o Muse Code são iniciados no LeapMux sem a memória nativa deles. Fora do LeapMux, nada muda. No caso de um agente que já está em execução, a mudança na memória nativa dele vale a partir da próxima inicialização. Alterações de alto impacto feitas por agentes aparecem em Abas que precisam de você, e cada alteração continua recuperável por 30 dias.)

Todos os outros agentes mantêm as próprias configurações. Por exemplo, se você ativou a memória do Grok Build ou do Oh My Pi, ela continua ativada também no LeapMux.

Se você desativar a memória compartilhada mais tarde, o LeapMux mantém as entradas.

{{< screenshot src="memory-preferences" alt="Seção Memory com a opção Shared memory, a importação e as máquinas que guardam a memória" caption="Esta é a seção Preferences → Memory." >}}

## Ler e alterar as entradas {#read-and-change-the-entries}

Abra o menu **`⋯`** ao lado de **Workspaces** e escolha **Memory…**. Você também pode escolher **Open Memory** na [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="Níveis da memória à esquerda e, à direita, as instruções e as entradas de um repositório" caption="Estas são as entradas de um repositório." >}}

O LeapMux abre **Memory** em uma aba. Para comparar as instruções com o trabalho, coloque a aba ao lado de um chat ou de um arquivo. Nessa aba, você pode ler o histórico de uma entrada, editar uma função ou revisar uma importação. Cada workspace pode mostrar uma entrada diferente da mesma memória compartilhada. Se o LeapMux não conseguir abrir uma aba, ele abre uma caixa de diálogo.

A lista à esquerda mostra os níveis. O **nível** define quais agentes recebem uma entrada:

| Nível | Quais agentes a recebem |
| --- | --- |
| **You** (você) | Todos os agentes em todas as máquinas |
| Um repositório | Todos os agentes que trabalham nesse repositório, em cada uma das suas máquinas |
| Um workspace | Todos os agentes nesse workspace |
| Uma função | Todos os agentes com essa [função](#give-an-agent-a-role) |

Quando duas entradas se contradizem, o LeapMux instrui o agente a seguir a mais específica: primeiro a do workspace e, depois, a da função, a do repositório e a de **You**. `AGENTS.md` tem prioridade sobre uma entrada sem a marca **Confirmed** (confirmada).

Os níveis servem para organizar a memória. Eles não isolam os seus agentes uns dos outros: um agente que pode rodar comandos também pode ler e alterar as entradas de outro repositório. Você pode desfazer cada alteração por {{< duration account-store-retention >}}.

- **Add Entry** adiciona uma entrada ao nível que você está vendo.
- **Edit** altera uma entrada. Depois disso, a marca **Confirmed** indica que você aprovou o texto dela. O campo de texto funciona como o composer do chat, mas nele `Enter` sempre inicia uma nova linha. Para salvar, pressione `⌘Enter` / `Ctrl+Enter`.
- **Move To** move uma entrada para outro nível. Para mover várias entradas juntas, selecione-as.
- **Undo** desfaz a última alteração de uma entrada com a marca **New** (nova). Essa marca indica que um agente fez a alteração depois da última vez em que você consultou a memória.
- **History…** mostra as versões anteriores e quem escreveu cada uma delas.
- **Deleted**, no fim da lista, contém as entradas que você pode restaurar.

O LeapMux mantém as entradas excluídas e as versões anteriores por {{< duration account-store-retention >}}. Um nível contém no máximo 500 entradas, e uma entrada contém no máximo 4.096 bytes de texto.

De uma entrada longa, os outros agentes muitas vezes veem apenas o título e a primeira frase. Por isso, inclua o fato importante nos dois. Esses agentes também veem a data em que a entrada foi escrita ou confirmada pela última vez. Além disso, veem o branch em que um agente a escreveu, mas só até o merge desse branch. Uma anotação importada mantém a data em que o programa de origem a escreveu.

Um agente em execução recebe uma alteração junto com a próxima mensagem. A linha **Memory** em [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) mostra o que ele tem no momento.

## Revisar o que os agentes alteram {#review-what-agents-change}

Alterações feitas por agentes na memória compartilhada, em funções, em instruções, nas configurações da memória e nos padrões de inicialização são aplicadas imediatamente, e as versões anteriores permanecem recuperáveis por {{< duration account-store-retention >}}. O LeapMux sempre recusa um texto com uma senha, um token ou uma chave que ele reconheça e remove caracteres invisíveis para que você e os seus agentes leiam o mesmo texto.

Entradas rotineiras não confirmadas no nível **Repository** ou **Workspace** exibem a marca **New** e um botão **Undo** de um clique em **Memory…**. Alterações de alto impacto geram um cartão de revisão em [Abas que precisam de você](/docs/workspace/attention/):

- **Funções, instruções, configurações da memória e padrões de inicialização:** Toda criação, edição ou exclusão feita por um agente gera um cartão, mesmo enquanto a memória compartilhada está desativada.
- **Entradas de alto impacto:** toda alteração feita por um agente em uma entrada **You**, uma entrada **Role** ou uma entrada **Confirmed**, uma movimentação para **You** ou para uma **Role**, uma exclusão ou movimentação feita pela organização para um branch excluído ou qualquer alteração posterior em uma entrada que já tenha um cartão ativo.

{{< screenshot src="memory-question" alt="Um cartão de revisão New Entry: Token rotation em Tabs That Need You com os botões Review…, Snooze, Dismiss e Delete" caption="Alterações de alto impacto feitas por agentes geram um cartão de revisão em Tabs That Need You." >}}

Cada cartão em [Abas que precisam de você](/docs/workspace/attention/) permite agir sem interromper o agente:

- **Review…** abre uma caixa de diálogo que mostra o estado atual, as alterações acumuladas desde a versão 1 e todas as versões anteriores, cada uma com o próprio botão **Restore**. Use **Show Source** para ver o código Markdown das instruções. Clique em **Acknowledge** para manter o estado atual e remover o cartão.
- **Restore** (ou **Restore…** quando há mais de uma versão anterior) reverte o item para uma versão anterior. Restaurar uma **Deleted Role** traz de volta tanto a função quanto todas as entradas excluídas junto com ela (ignorando entradas que você já restaurou ou moveu para outro lugar).
- **Delete** remove uma entrada ou função recém-criada. No caso de uma nova função que já tenha entradas ou edições posteriores, **Delete** abre primeiro a caixa de diálogo de revisão para que nada seja perdido silenciosamente.
- **Snooze** oculta o cartão por 30 minutos, 2 horas ou até amanhã às 9:00, e **×** (Dismiss) limpa o cartão mantendo o estado atual. Somente você pode descartar ou adiar um cartão, vincular repositórios ou importar anotações.

{{< screenshot src="role-approval-dialog" alt="Caixa de diálogo de revisão para uma função Reviewer alterada, mostrando o aviso de Bypass, os campos atuais da função, Changes since version 1, Earlier versions com botões Restore por versão e Acknowledge." caption="Uma função alterada em Review… mostra o aviso de Bypass, os diffs acumulados e Restore por versão." >}}

Na linha de comando, rode `leapmux memory notices` para listar os cartões de revisão ativos, `leapmux memory notices <notice>` para inspecionar diffs e versões anteriores, `leapmux memory revert <notice>` ou `leapmux role restore <role>` para restaurar uma versão anterior, `leapmux role list --deleted` para ver funções excluídas recuperáveis e `leapmux memory dismiss <notice>` ou `leapmux memory snooze <notice>` para descartar ou adiar um cartão.

## Dar uma função a um agente {#give-an-agent-a-role}

Uma função é um papel que você define uma única vez, como “Reviewer” (revisor). Ela reúne instruções, uma descrição opcional **When to use it** e uma lista ordenada de agentes em **Starts with**. As instruções e as entradas dela chegam a todos os agentes com essa função.

1. Abra a memória e escolha **New Role…** na lista à esquerda.
2. Informe **Name**, uma descrição opcional em **When to use it** e **Instructions**.
3. Em **Starts with**, escolha um programa, um modelo, um nível de esforço e as permissões, ou deixe uma opção em **Not set** (não definida) para que o launcher use os seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults) ou a última escolha feita nele.
4. No launcher, clique em **No Role** (sem função), acima da caixa de mensagem, e escolha a função.

{{< screenshot src="role-dialog" alt="Formulário Edit Role com Name, When to use it, Instructions e agentes em Starts with" caption="Edit Role mostra o nome, quando usar a função, as instruções e a lista ordenada de agentes em Starts with." >}}

O launcher preenche os controles com as escolhas da função. Para dar outra função a um agente em execução, clique com o botão direito na aba dele e escolha **Role**. O agente recebe as novas instruções junto com a próxima mensagem, mas mantém o programa e o modelo.

Uma função também funciona enquanto a memória compartilhada está desativada. Nesse caso, os agentes com essa função recebem as instruções, mas não as entradas. Com um comando, qualquer agente ainda pode ler todas as funções e as instruções delas e alterar funções, instruções, configurações da memória ou padrões de inicialização; cada alteração gera um cartão de revisão em [Abas que precisam de você](/docs/workspace/attention/).

Para uma opinião independente, um novo agente também pode [começar sem a memória do workspace](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab).

### Atribuir vários agentes a uma função {#give-a-role-several-agents}

Uma função pode listar até 10 agentes em **Starts with**, em ordem de prioridade.

- Clique em **Add Agent** para adicionar outra linha e reordene as linhas com a alça de arrastar ou com **Move Up** e **Move Down** no menu **`⋯`**.
- Abra o menu **`⋯`** de uma linha para definir **More Agent Options**, limitar quais **Machines** podem rodar o agente (nomes exatos ou padrões com `*` e `?`) ou limitar **Systems** a macOS, Linux ou Windows.
- Quando você abre um único agente com a função, o LeapMux escolhe o primeiro agente da lista que está instalado e permitido nessa máquina. No launcher, abra o menu da função e escolha um item em **Agents of** `<role>` para selecionar outro agente da função.
- Em uma função da conta, se todos os agentes da função permitirem apenas uma máquina exata, o launcher seleciona essa máquina automaticamente. Funções de repositório não alteram a máquina selecionada.
- Agent Skills como [`/leapmux-review` e `/leapmux-council`](/docs/cli/agent-skills/) leem **When to use it** e podem abrir vários agentes prontos da mesma função em ordem.

### Compartilhar funções em um repositório {#share-roles-in-a-repository}

Coloque `.leapmux/conf/roles.yaml` na raiz de um checkout do Git para compartilhar funções com a sua equipe:

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **Qual pasta vale:** O LeapMux lê `.leapmux/conf/roles.yaml` da pasta de trabalho do agente antes de criar uma nova worktree ou um novo branch. Pastas fora do Git e pastas Scratch não têm funções de repositório.
- **Mesmo nome nos dois lugares:** Se você também tiver uma função na sua conta com o mesmo nome (sem diferenciar maiúsculas de minúsculas), a função da sua conta prevalece quando você se refere à função pelo nome. As duas aparecem na lista, e o ID completo `id:repository:<name>` seleciona a função de repositório.
- **Sem memória própria:** Uma função de repositório não tem memória compartilhada no nível de função. Em vez disso, salve fatos do projeto com `--level repository`.
- **Alterações valem para novos agentes:** Um agente em execução mantém as instruções com as quais começou. A edição de `.leapmux/conf/roles.yaml` se aplica a novos agentes e a agentes que receberem a função novamente.
- **Limites e erros de arquivo:** O arquivo precisa ser um arquivo regular de no máximo 256 KB. Um erro de sintaxe ou de esquema mostra a linha correspondente sem ocultar as funções da sua conta.

Funções de repositório podem definir **Bypass permissions** sem confirmação adicional. Consulte [Conteúdo que você não escreveu](/docs/security/trust-model/#content-that-you-did-not-write) antes de usar funções de um repositório não confiável.

## Importar as anotações que você já tem {#import-the-notes-that-you-have}

Muitos programas de agentes mantêm as próprias anotações. Os outros agentes as veem somente depois que você as importa.

1. Em **Memory** ou em **Preferences → Memory**, clique em **Import Memories…**.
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

## Organizar regularmente {#tidy-up-regularly}

À medida que a sua memória compartilhada cresce, você pode configurar uma automação que revisa entradas, mescla duplicatas, verifica fatos desatualizados nos seus repositórios e sinaliza entradas obsoletas.

1. Abra a memória (**`⋯`** ao lado de **Workspaces** → **Memory…**).
2. Na barra lateral de **Memory**, clique em **Tidy Up Regularly…**. O formulário **New Automation** é aberto preenchido previamente com a programação, a instrução e os direitos de organização.
3. Escolha a máquina, o agente e a programação e clique em **Create Automation**.

Para criar a automação pela linha de comando, rode `leapmux memory tidy` (`--dry-run` para pré-visualizar).

Como funciona uma automação de organização da memória:

- **Roda somente quando houve alterações suficientes:** Antes de uma execução programada, o LeapMux verifica se pelo menos 10 entradas foram alteradas desde a última organização. Com menos de 10 entradas alteradas, nenhuma execução começa.
- **O que gera um cartão de revisão:** O agente de organização edita ou exclui diretamente entradas não confirmadas, e alterações em entradas confirmadas, de nível de usuário, de nível de função ou de branch excluído são aplicadas imediatamente e geram um cartão de revisão em [Abas que precisam de você](/docs/workspace/attention/) para que você possa revisá-las ou restaurá-las por {{< duration account-store-retention >}}.
- **Custo:** Cada execução inicia uma sessão de agente de programação com a sua assinatura ou chave de API e lê os seus repositórios para verificar os fatos.
- **Visibilidade entre repositórios:** Um único agente de organização vê a memória de todos os seus repositórios nessa máquina; por isso, ele pode levar um fato de um repositório para outro.
- **Pausar ou rodar sob demanda:** Abra o menu **`⋯`** do workspace da automação na barra lateral para escolher **Pause** ou **Run Now**, ou rode `leapmux automation pause <automation>` ou `leapmux automation run <automation>` pela linha de comando.

## Escrever entradas no AGENTS.md {#write-entries-into-agentsmd}

Mova um fato para o `AGENTS.md` quando a sua equipe e os agentes fora do LeapMux também precisarem dele.

1. Abra o repositório na memória e clique em **Incorporate into AGENTS.md…** (incorporar ao AGENTS.md). O launcher é aberto com essa tarefa e com uma nova worktree.
2. Escolha o agente e clique em **Send**. O agente escreve no arquivo as entradas que continuam verdadeiras, em um branch próprio.
3. Revise o branch e mescle-o.

O LeapMux exclui uma entrada quando o branch padrão contém o texto dela. Quando foi um agente, e não você, que iniciou a tarefa, o LeapMux pergunta a você antes de excluir cada entrada com a marca **Confirmed**. Você ainda pode encontrar uma entrada excluída em **Deleted** por {{< duration account-store-retention >}}.

## Onde ficam a memória e os títulos {#where-leapmux-keeps-the-memory-and-the-titles}

Cada uma das suas máquinas mantém a memória compartilhada completa e os títulos de todos os seus workspaces, como texto legível, no arquivo `worker.db` do Worker dela. O Hub apenas repassa as alterações de uma máquina às outras, em um formato que ele não consegue ler. A página [Modelo de confiança](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) explica o que isso protege.

- **Uma máquina precisa estar online.** Caso contrário, o aplicativo mostra os últimos títulos e entradas que conhece, e você não pode alterá-los.
- **Uma nova máquina** obtém a cópia a partir de outra que esteja online. Até lá, ela pode salvar apenas novas entradas e os títulos de novos workspaces. Se as suas outras máquinas não existirem mais, [remova essas máquinas](/docs/machines/workers/#remove-a-machine). Com isso, a nova máquina continua com o que já tem.
- **Uma máquina que estava offline** recebe as alterações quando volta a ficar online. Depois de mais de {{< duration account-store-retention >}}, ela recebe uma cópia completa.
- **Uma máquina que você remove** mantém a cópia no disco dela e não recebe mais alterações. Se ela era a sua única máquina, você perde a memória e os títulos, a menos que [registre a mesma máquina novamente](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** lista as máquinas e informa quais delas estão atualizadas.

### Manter um backup {#keep-a-backup}

Uma segunda máquina é um backup de tudo. Se você tem apenas uma máquina, faça uma destas coisas de tempos em tempos:

- **Salve a memória em um arquivo.** Escolha **Export All…** no menu **`⋯`** de qualquer nível. O arquivo contém as entradas, as instruções, as funções e os repositórios vinculados. Ele não contém versões anteriores, entradas excluídas nem títulos. Para importá-lo de volta, clique em **Import Memories…** e escolha **Exported File…** na lista de programas.
- **[Faça backup do Worker](/docs/self-hosting/upgrade-backup-remove/).** Somente uma cópia de `worker.db` contém também os títulos dos seus workspaces.

## Limites de alguns agentes {#limits-of-single-agents}

- O **Command Code** recebe a memória, mas pode salvar uma entrada somente com **Bypass permissions**. No outro modo, ele recusa todos os comandos que precisam de uma permissão.
- O **Codex e o Muse Code** precisam rodar o `leapmux` fora do sandbox deles enquanto a rede do sandbox está desativada; por isso, eles pedem permissão. O próprio LeapMux [permite um comando `leapmux memory` simples](/docs/agents/permissions/#answer-an-approval-prompt), exceto em uma máquina Windows. Você vê todas as outras solicitações.
- Os **subagentes de um programa** não recebem a memória automaticamente, exceto no Codex, no Antigravity CLI e no DeepSeek Harness. Eles podem lê-la com `leapmux memory list`.

## Usar a linha de comando {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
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

- [Abas que precisam de você](/docs/workspace/attention/): revise o que os agentes alteraram e responda às perguntas deles.
- [Iniciar um agente](/docs/agents/start-an-agent/): escolha o programa, o modelo e a função.
- [Arquivar ou excluir um workspace](/docs/workspace/archive-and-delete/): decida o que acontece com as entradas de um workspace.
