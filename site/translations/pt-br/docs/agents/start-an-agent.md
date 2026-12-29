---
title: "Iniciar um agente"
description: "Inicie um agente de programação ou vários de uma vez no LeapMux: escolha a pasta, a worktree do Git, o modelo e as permissões e envie a primeira mensagem."
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

Inicie um agente de programação em uma pasta à sua escolha, com ou sem uma primeira mensagem.

## Antes de começar {#before-you-begin}

Você precisa de:

- O programa de linha de comando do agente na máquina em que ele roda. Inicie o programa uma vez em um terminal e faça login. O LeapMux usa esse login. As [páginas dos agentes](/agents/) mostram a instalação de cada agente.
- Uma pasta para o agente, como um repositório Git. Para uma tarefa sem projeto, use uma [pasta Scratch](#work-without-a-project).

## Iniciar um agente {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="Launcher com os modos Agent, Terminal e Browser, uma linha de botões para a máquina, a pasta, o modo do Git e as opções, uma caixa de mensagem com uma primeira tarefa e um rodapé com o agente, o nível de esforço, o modo de permissão, Keep Draft e Send" caption="O launcher: os controles acima da caixa de mensagem definem onde o agente trabalha, e os controles abaixo dela definem como." >}}

1. Clique em **New Agent** na barra de abas. Um tile estreito e um celular mostram um único botão **+** no lugar dele. No LeapMux Desktop, você também pode pressionar `⌘N` / `Ctrl+N`. O launcher é aberto. Um tile vazio que está em foco já o mostra.
2. Observe a linha de botões acima da caixa de mensagem. O primeiro botão mostra o nome da máquina que roda o agente. No caso do seu próprio computador, esse é o nome de host dele. Para escolher outra máquina, clique no botão.
3. O segundo botão mostra [a pasta da aba atual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Para mudá-la, clique no botão e selecione uma pasta. Clique em uma pasta em **Pinned** ou **Recent**, ou encontre-a na árvore e clique em **Use Folder**.
4. No caso de um repositório Git, o botão seguinte mostra o branch e o modo do Git, como `main · Use Current State`. Clique nele e escolha onde o agente trabalha:
   - **Use Current State** trabalha na pasta que você selecionou.
   - **Create New Worktree** cria uma cópia separada do repositório em um novo branch. Use essa opção quando dois agentes trabalham em um mesmo repositório. A página [Worktrees e branches](/docs/workspace/worktrees-and-branches/) explica todos os modos do Git.
5. Abaixo da caixa de mensagem, clique no controle que mostra um agente e um modelo, como `Claude Code · Sonnet`. Selecione o agente e o modelo dele.
6. Digite a tarefa e clique em **Send**. Para adicionar arquivos, clique no botão com o clipe de papel ou cole-os na caixa. Para iniciar o agente sem uma tarefa, deixe a caixa vazia e clique em **Open Without Sending**.

O launcher se transforma em um chat. Você vê a sua mensagem, e o agente começa a trabalhar.

Se a lista da etapa 5 não contiver o seu agente, instale o programa dele nessa máquina e clique no botão de atualização ao lado do campo de pesquisa da lista. A página [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/) explica o que mais pode ocultar um agente.

{{< screenshot src="launcher-model-picker" alt="Lista aberta abaixo da caixa de mensagem do launcher. Ela tem o campo Search agent or model, com um botão de atualização ao lado, e uma linha para cada agente. A linha do Claude Code está aberta e mostra cinco modelos, e uma marca de seleção mostra que Sonnet está selecionado." caption="O botão ao lado do campo de pesquisa procura novamente os agentes na máquina e pergunta a cada agente quais modelos ele oferece no momento." >}}

Na etapa 3, o ícone de olho acima da árvore de pastas mostra os arquivos ocultos, e o ícone de casa abre a sua pasta pessoal. No Windows, um menu ao lado do caminho seleciona a unidade.

Para iniciar um agente imediatamente com as configurações padrão, abra o menu da seta ao lado de **New Agent** (**More Options**) e clique no ícone do agente. Ele também inicia na pasta da aba atual.

## Escolher o modelo, o nível de esforço e as permissões {#choose-the-model-the-effort-and-the-permissions}

Os controles abaixo da caixa de mensagem definem como o agente trabalha. Eles dependem do agente e do modelo:

- **Agente e modelo:** Pesquise na lista ou selecione um modelo recente no topo dela. Se você definir um agente e um modelo padrão nos [padrões de inicialização](/docs/agents/permissions/#launch-defaults), um novo launcher seleciona esse agente e esse modelo automaticamente quando estiverem instalados no Worker de destino.
- **Nível de esforço:** o quanto o modelo pensa antes de responder. Um novo agente usa o nível de esforço dos seus padrões de inicialização quando estiver definido, ou a própria configuração caso contrário. Consulte [nível de esforço](/docs/agents/chat/#effort).
- **Modo:** como o agente trabalha, por exemplo, no modo Plan. Na maioria dos agentes, o modo também decide o que o agente faz sem perguntar. Um novo agente começa com as permissões dos seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults).
- **More Agent Options** (o botão **…**): **Smart permissions**, **Bypass permissions** e as outras configurações do agente. Em um tile estreito, e no caso de alguns agentes, o modo também fica aqui.

O botão **No Role** (sem função), acima da caixa de mensagem, dá ao agente uma [função](/docs/workspace/shared-memory/#give-an-agent-a-role), como “Reviewer” (revisor), da sua conta ou de `.leapmux/conf/roles.yaml` no repositório. O botão aparece quando existe pelo menos uma função ou enquanto a memória compartilhada está ativada. Uma função tem instruções para o agente e escolhe o primeiro agente da lista que funciona na máquina; clique em um item em **Agents of** `<role>` no menu da função para escolher outro agente da função.

Você pode mudar tudo isso depois, exceto o próprio agente. A função fica no menu da aba, e as outras configurações ficam no chat.

## Iniciar vários agentes a partir de um rascunho {#start-several-agents-from-one-draft}

**Keep Draft** precisa de um workspace. O launcher que cria um workspace, com o título **Start Working**, não mostra essa opção. O launcher de uma [bifurcação](/docs/agents/restart-and-fork/#fork-a-conversation) também não a mostra.

1. Selecione **Keep Draft** antes de enviar.
2. Digite a primeira tarefa e clique em **Send**. O agente inicia em uma aba em segundo plano. O launcher permanece aberto com uma caixa de mensagem vazia e mantém a pasta, o agente e as configurações.
3. Digite a próxima tarefa e envie-a.

Com **Create New Worktree**, o launcher sugere um novo nome de branch para cada agente, para que cada um tenha a própria worktree. Para manter o rascunho por apenas uma inicialização, pressione `⌥⌘Enter` / `Ctrl+Alt+Enter`.

## Dar mais pastas ao agente {#give-the-agent-more-folders}

Um agente pode trabalhar em mais de uma pasta, por exemplo, em uma API e no cliente dela.

1. Clique no **+** ao lado da pasta (**Add Folder**), selecione uma segunda pasta e clique em **Use Folder**.
2. Confira o caminho completo na nova linha. **Remove** retira a pasta da lista.

{{< screenshot src="agent-directories" alt="Launcher com a pasta payments-api e, em uma linha abaixo, uma segunda pasta, telemetry-store, com os botões Make Primary e Remove" caption="A pasta na primeira linha é a pasta principal. As linhas abaixo mostram as outras pastas." >}}

A pasta na primeira linha é a pasta principal. O agente inicia nela, e o modo do Git se aplica a ela. **Make Primary** troca as duas pastas de lugar. Você pode adicionar até 32 pastas.

As permissões do agente continuam valendo; por isso, ele pode perguntar antes de ler ou alterar um arquivo em uma pasta adicionada.

O Hermes, o Pi e o Grok Build trabalham com apenas uma pasta. Se você selecionar o Hermes ou o Pi depois de adicionar uma pasta, clique em **Use Primary Only**. O Grok Build falha ao iniciar com mais de uma pasta.

## Trabalhar sem um projeto {#work-without-a-project}

Uma pasta Scratch é uma pasta nova que o LeapMux cria para um único agente ou um único terminal. No launcher, clique em **Scratch** ao lado da pasta. Isso desfaz a sua seleção de pastas. Se você tiver adicionado pastas ou mudado o modo do Git, uma mensagem oferece **Undo**. Para voltar a usar uma pasta sua, clique em **Scratch** outra vez.

Os arquivos permanecem nessa máquina depois que você fecha a aba. Para encontrá-los novamente, clique em **View Folders** na mensagem que aparece quando você fecha a aba ou escolha **Previous Scratch Folders** na lista de pastas. A lista mostra há quanto tempo cada pasta existe.

Para abas que você mesmo abre, o LeapMux exclui uma pasta Scratch somente quando você pede. Clique em **Delete** ao lado da pasta em **Previous Scratch Folders** ou marque a caixa de seleção ao [excluir o workspace](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it). Nos dois casos, todos os arquivos da pasta são excluídos, e não é possível desfazer a exclusão. Para uma pasta Scratch criada por uma [execução de automação](/docs/automations/runs/#cleanup-of-old-runs), a limpeza automática exclui a pasta junto com a execução, a menos que você tenha assumido ou fixado a aba.

A nova pasta contém uma subpasta chamada `.leapmux`. O LeapMux usa essa subpasta para reconhecer a pasta Scratch quando você a reabre. Se uma ferramenta precisar de uma pasta vazia, crie uma subpasta para essa ferramenta.

**Mantenha `.leapmux` se quiser reabrir a pasta Scratch.** Ao excluir essa subpasta, você também remove os planos e os arquivos enviados que estiverem armazenados nela. Para limpar os arquivos temporários, exclua apenas `.leapmux/tmp`.

Uma pasta Scratch não tem modo do Git, e não é possível retomar nem bifurcar uma conversa nela.

## Definir o título ou abrir o agente sob outra aba {#set-the-title-or-open-the-agent-under-another-tab}

Clique em **Options**, na linha acima da caixa de mensagem, para ver as configurações de que a maioria das inicializações não precisa:

- **Placement:** **Top-level** ou, para abrir o agente sob outra aba, **Child tab**.
- **Title:** o nome da aba. O LeapMux sugere um.
- **Resume an existing session:** Continue uma conversa anterior. Consulte [Retomar uma sessão antiga](/docs/agents/restart-and-fork/#resume-an-old-session).
- **Start without the memory of the workspace:** O agente não recebe nem as instruções nem as entradas deste workspace. Use essa opção para obter uma opinião independente. O agente ainda recebe as instruções e as entradas do repositório, da função dele e do nível **You** e pode ler as outras com um comando. A caixa de seleção aparece enquanto a [memória compartilhada](/docs/workspace/shared-memory/) está ativada, mas não no launcher de um novo workspace.

O Muse Code acrescenta aqui **Folder trust**, que decide se ele carrega a configuração do projeto.

## Iniciar um agente pela linha de comando {#start-an-agent-from-the-command-line}

Para ver quais agentes uma máquina oferece, junto com os modelos, os fornecedores e os valores padrão das opções de cada um, rode:

```sh
leapmux agent providers --options
```

Passe o nome de um provedor (como `leapmux agent providers claude --options`) para inspecionar um único agente ou adicione `--refresh` para consultar o agente diretamente.

Este comando cria uma worktree do repositório `~/src/shop` para o branch `fix-login`, inicia o Claude Code nela e envia a primeira mensagem:

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

Acrescente `--role <role>` para dar uma função ao agente e `--role-agent <number>` para escolher um agente específico da lista da função. `leapmux agent open --role <role>` exibe uma nota em stderr com o programa, o modelo, o nível de esforço, as permissões, as opções e a máquina usados na inicialização. O resultado mostra o ID do agente. Outros comandos, como `leapmux agent send`, recebem esse ID. Consulte [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open) para ver todas as opções.

## Páginas relacionadas {#related}

- [Conversar com um agente](/docs/agents/chat/): o que você pode fazer quando o agente está em execução.
- [Permissões e aprovações](/docs/agents/permissions/): o que o agente faz sem perguntar.
- [Rodar agentes em paralelo](/docs/guides/parallel-agents/): divida uma tarefa entre vários agentes.
- [Abrir uma aba](/docs/workspace/open-a-tab/): rascunhos, abas filhas e uma inicialização que não foi concluída.
