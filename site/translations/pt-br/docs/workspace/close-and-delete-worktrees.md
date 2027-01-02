---
title: "Fechar e excluir worktrees"
description: "Decida o que acontece com o trabalho ao fechar a última aba de uma worktree do Git, exclua uma worktree sem perder commits e limpe worktrees antigas."
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

Esta página mostra o que você pode perder ao fechar ou excluir uma [worktree](/docs/workspace/worktrees-and-branches/) e como encontrar e excluir as worktrees de que você não precisa mais.

## Fechar a última aba de um checkout {#close-the-last-tab-of-a-checkout}

Quando você fecha a última aba de uma worktree, o LeapMux pergunta o que fazer com o trabalho. Ele abre a caixa de diálogo **Close Last Tab**.

{{< screenshot src="close-last-tab-dialog" alt="Caixa de diálogo Close Last Tab de uma worktree com alterações sem commit, a caixa de seleção para uma exclusão forçada, a caixa de seleção Pin checkout in this workspace e os botões Cancel, Commit and Push, Force Delete Worktree e Close Anyway" caption="Antes que você feche a aba, a caixa de diálogo mostra o que você pode perder." >}}

No checkout principal, a caixa de diálogo é aberta somente quando você fecha a última aba de um branch e uma destas condições é verdadeira:

- O checkout tem alterações sem commit.
- O branch tem commits sem push.
- O branch upstream não existe mais.
- O LeapMux não conseguiu verificar todos os arquivos, por exemplo, em um sparse checkout.

| Botão | O que faz |
| --- | --- |
| **Cancel** | Mantém a aba aberta. |
| **Commit and Push** ou **Push** | Salva o trabalho em `origin`. A caixa de diálogo permanece aberta. |
| **Close Anyway** | Fecha a aba. Os arquivos e o branch permanecem no disco. |
| **Delete Worktree** ou **Force Delete Worktree** | Fecha a aba e exclui a pasta e o branch dela. A [próxima seção](#delete-a-worktree) informa o que você perde. |

**Close Anyway** e o botão de exclusão exigem um segundo clique. Para manter a linha na barra lateral depois que a aba for fechada, selecione **Pin checkout in this workspace**.

Quando você fecha uma aba que tem abas filhas, a caixa de diálogo **Close Tabs** lista cada worktree que perde a última aba. Cada worktree é mantida, a menos que você escolha **Delete Worktree** ou **Force Delete** para ela.

A aba é fechada sem a caixa de diálogo **Close Last Tab** nestes casos. Os arquivos e o branch permanecem no disco:

- A máquina está offline.
- A aba foi iniciada em uma subpasta do checkout, e não na pasta raiz dele.
- O checkout principal não tem alterações sem commit, e o LeapMux não consegue contar os commits sem push, porque o repositório não tem nenhum branch de `origin` obtido por fetch.

## Excluir uma worktree {#delete-a-worktree}

{{< callout type="warning" >}}
A exclusão também remove os arquivos que o Git ignora, como `.env`, e o LeapMux não avisa você sobre eles.
{{< /callout >}}

1. Abra o menu **`⋯`** da worktree na barra lateral esquerda e escolha **Delete Worktree…**.
2. Leia o que a caixa de diálogo mostra: as alterações sem commit, os commits que você pode perder e as abas que serão fechadas.
3. Clique em **Delete Worktree** e clique novamente para confirmar.

O LeapMux fecha as abas da worktree, encerra todos os [chats paralelos](/docs/agents/side-chats/) que ainda estão respondendo nela e depois exclui a pasta e o branch dela.

### Quando você pode perder trabalho {#when-you-can-lose-work}

Quando a exclusão pode causar perda de trabalho, a caixa de diálogo lista os motivos, e você precisa marcar uma caixa de seleção antes de poder excluir a worktree. Isso acontece nestes casos:

- A worktree tem alterações sem commit.
- O branch tem commits que nenhum outro branch local, nenhuma tag e nenhum branch de rastreamento remoto contém. Um squash merge cria um novo commit, portanto não preserva os commits do branch.
- A worktree contém um submódulo ou outro repositório Git.
- O LeapMux não conseguiu verificar todos os arquivos ou não conseguiu verificar os commits.

{{< screenshot src="delete-branch-dialog" alt="Caixa de diálogo Delete Worktree com alterações sem commit, um aviso de que a exclusão forçada é necessária, uma caixa de seleção para confirmá-la e os botões Cancel, “Commit and Push”, “Close Tabs, Keep Worktree” e “Force Delete Worktree”" caption="O LeapMux exclui o trabalho somente depois que você marca a caixa de seleção." >}}

Escolha uma destas opções:

- **Commit and Push** ou **Push** salva o trabalho em `origin`. Depois disso, você pode excluir a worktree sem forçar a exclusão.
- **Close Tabs, Keep Worktree** fecha as abas e mantém a pasta.
- **Force Delete Worktree** exclui a pasta, com tudo o que há nela, e o branch. Antes de clicar nesse botão, marque a caixa de seleção que informa o que você perde. Não é possível recuperar uma alteração da qual você não fez commit.

### Restaurar um branch excluído {#get-a-deleted-branch-back}

Depois de uma exclusão, uma mensagem mostra o ID do último commit do branch. Com esse ID, você pode restaurar o branch e os commits dele:

1. Clique em **Copy Commit ID** na mensagem antes que ela feche.
2. Rode `git branch <branch> <commit-id>` no repositório.

Isso funciona até que o Git remova os commits, algum tempo depois da exclusão.

## Limpar worktrees antigas {#clean-up-old-worktrees}

O LeapMux não exclui worktrees antigas das suas próprias abas por conta própria. Uma worktree permanece no disco depois que você fecha as abas dela com **Close Anyway** e também depois que você exclui o workspace dela. A barra lateral mostra somente as worktrees que têm uma aba ou estão fixadas. Para [execuções de automação](/docs/automations/runs/#cleanup-of-old-runs), a limpeza automática mantém qualquer worktree com arquivos alterados ou novos ou com commits exclusivos, e exclui worktrees limpas junto com arquivos ignorados pelo Git, incluindo planos e registros em `.leapmux`.

Para excluir uma worktree antiga no aplicativo:

1. Clique em **New Terminal** e escolha a pasta do repositório.
2. Clique no botão que mostra o branch e o modo do Git e escolha **Use Existing Worktree**.
3. Escolha a worktree na lista e clique em **Open Terminal**.
4. Feche a aba, clique em **Delete Worktree** na caixa de diálogo e clique novamente para confirmar. Se o botão mostrar **Force Delete Worktree**, [você pode perder trabalho](#when-you-can-lose-work).

Para verificar e excluir várias worktrees, use os comandos. Abra uma aba de terminal no repositório e liste as worktrees dele:

```sh
leapmux worktree list
```

Depois, verifique uma worktree e remova-a. Substitua o caminho de exemplo por um caminho da lista:

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` mostra as alterações sem commit, os commits sem push e os commits que são perdidos com a exclusão. `remove` exclui a pasta e o branch dela. O comando recusa a exclusão, sem alterar nada, nestes casos:

- Uma aba usa a worktree. Uma aba de um workspace arquivado também conta.
- A worktree tem alterações sem commit.
- O branch tem commits que nenhum outro branch local, nenhuma tag e nenhum branch de rastreamento remoto contém. Um squash merge cria um novo commit, portanto não preserva os commits do branch.

Para excluir somente a pasta, adicione `--keep-branch`. Para excluir a worktree e o branch dela, junto com todo o trabalho que eles contêm, adicione `--force`. `remove` exibe o ID do commit que o branch tinha e o comando que restaura o branch. Isso funciona até que o Git remova os commits, algum tempo depois da exclusão. Consulte [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove).

## Se algo der errado {#if-something-goes-wrong}

### O LeapMux não consegue excluir a worktree {#leapmux-cannot-delete-the-worktree}

A caixa de diálogo mostra o motivo. Uma exclusão forçada não ajuda nestes casos:

| Motivo | O que fazer |
| --- | --- |
| Uma aba que a exclusão fecharia está fixada. | [Desafixe primeiro a aba](/docs/workspace/tabs/#pin-a-tab). |
| A worktree está bloqueada. | Rode `git worktree unlock <path>`. |
| Ela contém outra worktree. | Exclua primeiro a worktree interna. |
| Um agente a usa como pasta adicional. | Feche esse agente. |
| Ela não tem branch (detached HEAD). | Escolha primeiro **Switch to Branch…**. |
| O LeapMux não a rastreia. | Abra um terminal na pasta raiz dela e tente novamente. |

### A worktree ainda existe depois da exclusão {#the-worktree-is-still-there-after-the-deletion}

O LeapMux verifica a worktree novamente depois que as abas são fechadas. Se, nesse meio-tempo, um agente fez um commit ou alterou um arquivo, o LeapMux mantém a worktree e mostra o motivo. O LeapMux também mantém a worktree quando um chat paralelo na pasta não para em até 10 segundos. Siga as instruções de [Limpar worktrees antigas](#clean-up-old-worktrees).

Se houver aprovações demais em aberto, o Worker poderá recusar uma nova revisão. Conclua uma revisão em andamento ou deixe que ela expire. Em seguida, solicite uma nova revisão.

Mantenha intactos os arquivos do diretório administrativo do Git da worktree vinculada. O Worker usa `leapmux/worktree-id` para reconhecer a worktree que você selecionou. Cada arquivo `leapmux/removal-<digest>-<suffix>` identifica uma remoção. O Worker pode preparar uma remoção sem registrar a worktree para uma aba.

Se a worktree já não existir quando o Worker retomar um cancelamento que não chegou a concluir, ele manterá qualquer branch que ainda exista. Examine o branch antes de decidir se vai excluí-lo.

### A conexão falhou durante um push ou uma exclusão {#the-connection-failed-during-a-push-or-a-deletion}

O LeapMux não tem como saber se o Git concluiu o trabalho. Verifique o branch remoto ou a pasta antes de tentar novamente.

## Páginas relacionadas {#related}

- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): crie uma worktree, faça commit do trabalho e faça push dele.
- [Arquivar ou excluir um workspace](/docs/workspace/archive-and-delete/): o que um workspace mantém no disco.
- [Comandos de Git e arquivos](/docs/reference/commands/git-and-files/): inspecione e remova worktrees a partir de um script.
