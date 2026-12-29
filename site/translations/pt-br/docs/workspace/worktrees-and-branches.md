---
title: "Worktrees e branches"
description: "Dê a cada agente uma worktree Git própria, prepare-a para o trabalho, troque de branch ou crie um e faça commit e push do resultado."
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

Dois agentes que trabalham na mesma pasta sobrescrevem os arquivos um do outro. Esta página mostra como dar a cada agente uma worktree Git própria, como mudar de branch e como fazer push do trabalho. Quando o trabalho estiver concluído, consulte [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/).

Uma **worktree** é uma segunda pasta com uma cópia própria dos arquivos de um repositório, em um branch próprio. Todas as worktrees de um repositório compartilham um único histórico, portanto você pode mesclar os branches como de costume. A pasta que você clonou é o **checkout principal**.

## Dar a um agente uma worktree própria {#give-an-agent-its-own-worktree}

Você precisa de um repositório Git com pelo menos um commit.

1. Clique em **New Agent** na [barra de abas](/docs/workspace/open-a-tab/). Isso abre o launcher, o formulário de uma nova aba.
2. Escolha a pasta raiz do repositório. O launcher começa com [a pasta da aba atual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Para uma subpasta, ele não mostra nenhum botão do Git.
3. Clique no botão que mostra o branch e **Use Current State** e escolha **Create New Worktree**.
4. Mantenha o **Branch name** sugerido ou digite o seu. O novo branch começa no último commit do **Base branch**.
5. Escreva sua mensagem e inicie o agente.

A barra lateral esquerda mostra uma nova linha com o repositório e o novo branch. A aba do agente fica abaixo dela.

{{< screenshot src="launcher-git-options" alt="Launcher de um agente com o botão do Git main, Use Current State e o menu dele aberto, que lista os cinco modos do Git" caption="O botão do Git no launcher mostra o branch e o modo do Git." >}}

{{< callout type="warning" >}}
O launcher começa com **Use Current State**, que não cria nenhuma worktree. Dois agentes que você inicia dessa forma em uma mesma pasta compartilham os arquivos, o branch e as alterações preparadas (staged). Isso também vale para um segundo agente que você inicia a partir da aba de um agente em uma worktree.
{{< /callout >}}

O LeapMux coloca a worktree ao lado do repositório, em uma pasta com a terminação `-worktrees`:

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

Uma worktree separa arquivos. Ela não limita o que um agente pode fazer na máquina. Para isso, consulte [Permissões](/docs/agents/permissions/).

## Preparar uma nova worktree {#prepare-a-new-worktree}

Uma nova worktree contém somente os arquivos que estão no último commit do branch base. Ela não contém as suas alterações sem commit nem os arquivos que o Git ignora, como `.env`, `node_modules` e a saída da compilação.

O LeapMux não copia esses arquivos nem roda um comando de preparação. Antes de rodar o projeto, copie os arquivos e instale as dependências em um terminal ou envie primeiro esta mensagem ao agente:

{{< copy-prompt label="Primeira mensagem para um agente em uma nova worktree" >}}
Esta pasta é uma nova worktree do Git. Copie o arquivo .env do checkout principal, que você encontra com “git worktree list”. Depois, instale as dependências do projeto.
{{< /copy-prompt >}}

## Os cinco modos do Git {#the-five-git-modes}

O launcher de um agente e o launcher de um terminal têm os mesmos modos do Git:

| Modo | Onde a aba é aberta | O que acontece com as suas alterações sem commit |
| --- | --- | --- |
| **Use Current State** | Na pasta, no branch atual dela | A nova aba as vê. |
| **Switch to Branch** | Na pasta, em outro branch | O Git as mantém ou recusa a troca. |
| **Create New Branch** | Na pasta, em um novo branch | Elas passam para o novo branch. |
| **Create New Worktree** | Em uma nova pasta, em um novo branch | Elas permanecem na pasta antiga. |
| **Use Existing Worktree** | Em uma worktree que você já tem | Elas permanecem na pasta antiga. A nova aba vê as alterações dessa worktree. |

**Switch to Branch** e **Create New Branch** mudam o branch para todas as abas dessa pasta. Um agente que trabalha nela continua com os arquivos do novo branch.

Se você der mais de uma pasta a um agente, o modo se aplica somente à primeira.

## Mudar o branch de um checkout {#change-the-branch-of-a-checkout}

Você pode mudar o branch de uma pasta enquanto as abas dela estão abertas.

1. Abra o menu **`⋯`** do checkout na barra lateral esquerda. O nome do branch abaixo da caixa de mensagem de um agente abre o mesmo menu.
2. Escolha **Switch to Branch…**, **Create New Branch…** ou **Create New Worktree…**.
3. Escolha o branch e clique em **Apply**.

{{< screenshot src="branch-context-menu" alt="Menu de um checkout na barra lateral com New Tab Here, Pin Checkout, Switch to Branch, Create New Branch, Create New Worktree, Mention in Chat, Move Checkout to New Workspace, Archive Checkout Tabs, Delete Worktree e listas de agentes e shells" caption="Este é o menu de um checkout na barra lateral esquerda." >}}

Faça commit das suas alterações antes de trocar de branch. Se você não fizer isso, o Git recusa a troca ou leva as alterações para o outro branch.

**Create New Worktree…** não altera as abas abertas. O comando abre um novo agente ou um novo terminal na worktree. Escolha qual deles em **Open as**.

## Fazer commit e push do trabalho {#commit-and-push-the-work}

Peça ao agente que faça o commit ou rode você mesmo o `git` em uma aba de terminal. O LeapMux não tem um comando para pull requests. Peça ao agente que abra um ou rode você mesmo uma ferramenta como `gh` em uma aba de terminal.

As caixas de diálogo que fecham a última aba ou excluem uma worktree têm um botão que salva o trabalho antes:

- **Commit and Push** adiciona todas as alterações, faz commit delas com a mensagem `WIP` e faz push do branch para `origin`.
- **Push** aparece quando não há nada para incluir em um commit. O botão faz push do branch para `origin`.

A caixa de diálogo não tem nenhum desses botões nestes casos:

- Não há nada para incluir em um commit, e `origin` já tem todos os commits do branch.
- Não há um repositório remoto com o nome `origin`.
- Nenhuma aba está aberta no checkout.

O Git roda na máquina do checkout e não pode pedir uma senha a você. Para um repositório remoto privado, configure nessa máquina um agente SSH (ssh-agent) ou um auxiliar de credenciais do Git. O LeapMux interrompe um push que demora mais de 60 segundos. Para um push grande ou um repositório remoto lento, rode `git push` em uma aba de terminal.

## Excluir um branch do checkout principal {#delete-a-branch-of-the-main-checkout}

Quando você exclui o branch do checkout principal, a pasta é mantida e muda para outro branch. Suas abas permanecem abertas e continuam nesse branch.

1. Abra o menu **`⋯`** do checkout principal na barra lateral esquerda e escolha **Delete Branch…**.
2. Em **Switch this working directory to:**, escolha o branch que a pasta passará a usar.
3. Clique em **Delete Branch** e clique novamente para confirmar.

A exclusão pode causar a perda de commits que nenhum outro branch local, nenhuma tag e nenhum branch de rastreamento remoto contém. Nesse caso, a caixa de diálogo mostra quantos são, e o botão mostra **Force Delete Branch**. Faça push do branch antes ou, para excluir esses commits, marque a caixa de seleção. Para restaurar o branch mais tarde, consulte [Restaurar um branch excluído](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back).

## Se o LeapMux não conseguir criar a worktree {#if-leapmux-cannot-create-the-worktree}

- **O caminho já existe:** Já há uma pasta com esse nome. Escolha outro nome de branch ou escolha **Use Existing Worktree**.
- **O branch já existe:** Escolha outro nome. Para usar um branch que já tem uma worktree, escolha **Use Existing Worktree**.

## Páginas relacionadas {#related}

- [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/): feche a última aba, exclua uma worktree e encontre as antigas.
- [Arquivos e diffs](/docs/workspace/files-and-diffs/): leia as alterações de um checkout antes de fazer commit delas.
- [Rodar agentes em paralelo](/docs/guides/parallel-agents/): um exemplo completo com uma worktree para cada agente.
- [Comandos de Git e arquivos](/docs/reference/commands/git-and-files/): crie e inspecione worktrees a partir de um script.
