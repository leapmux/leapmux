---
title: "Rodar agentes em paralelo"
description: "Divida uma tarefa entre dois agentes, cada um na própria worktree do Git. Responda às perguntas deles, revise e mescle os resultados e limpe tudo ao final."
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

Neste guia, você divide uma tarefa entre dois agentes que trabalham ao mesmo tempo. Cada agente recebe a própria worktree do Git, que é uma pasta separada com um branch próprio. Assim, os agentes não sobrescrevem os arquivos um do outro.

O exemplo adiciona um limite de taxa ao login de um serviço web. O Claude Code escreve o código, e o Codex escreve a documentação.

## Antes de começar {#before-you-begin}

- Um repositório Git com pelo menos um commit, na máquina que roda seus agentes.
- Dois agentes que funcionem no LeapMux. Você também pode iniciar o mesmo agente duas vezes.
- Duas tarefas que alterem arquivos diferentes. Agentes que alteram as mesmas linhas causam um conflito quando você mescla os branches.

## No aplicativo {#in-the-app}

1. Clique em **New Agent** na barra de abas ou pressione `⌘N` / `Ctrl+N` e escolha a pasta do seu repositório.
2. Clique no botão do branch, como `main · Use Current State`, e escolha **Create New Worktree**.
3. Digite `rate-limit` em **Branch name** e verifique se **Base branch** é `main`.
4. Selecione o Claude Code abaixo da caixa de mensagem e selecione **Keep Draft**.
5. Digite a primeira tarefa e clique em **Send**:

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   O agente é iniciado em segundo plano, e o launcher permanece aberto.
6. Digite `rate-limit-docs` em **Branch name**, selecione o Codex, digite a segunda tarefa e clique em **Send**:

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

A barra lateral esquerda agora mostra uma linha para cada branch, com a aba do agente correspondente. Você pode trabalhar em outra coisa. Pressione `⇧⌘A` / `Ctrl+Shift+A` para ir para a próxima aba que precisa de você e responda à pergunta ou à solicitação de aprovação dela.

Quando os dois agentes terminarem, conclua o trabalho:

1. Revise cada branch. O guia [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/) mostra como fazer isso.
2. Peça a cada agente que faça commit do trabalho dele.
3. Abra uma aba de terminal no checkout principal e mescle os branches. Substitua `npm test` pela verificação do seu projeto:

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. Feche a aba de cada agente e escolha **Delete Worktree** na caixa de diálogo. Isso também exclui o branch, do qual você não precisa mais depois do merge.

## Com um coordenador {#with-one-coordinator}

Um único agente pode realizar essas etapas para você. [Instale as Agent Skills](/docs/cli/agent-skills/), inicie um agente no repositório e envie esta mensagem:

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

Os novos agentes são abertos como abas filhas, abaixo do coordenador. Ele responde às perguntas de rotina deles, revisa as alterações e pergunta a você antes de fazer algo arriscado. Se você definiu uma [função](/docs/workspace/shared-memory/#give-an-agent-a-role) com vários agentes, também pode pedir a um conselho de agentes que compare abordagens com essa função:

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="Um agente divide o próprio tile em uma grade e inicia três agentes como abas filhas, cada um na própria worktree do Git. As abas filhas aparecem abaixo dele na barra lateral. Cada uma delas edita um arquivo, e o primeiro agente relata os resultados." caption="Um agente inicia outros três, aguarda que eles terminem e relata os resultados." >}}

## Pela linha de comando {#from-the-command-line}

Abra uma aba de terminal do LeapMux no checkout principal, no branch `main`. Assim, os comandos usam esta máquina e este repositório.

Inicie os dois agentes e guarde os IDs deles:

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

Cada agente começa com os seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults) (permissões **Smart** por padrão), o que reduz o número de perguntas. A página [Permissões e aprovações](/docs/agents/permissions/) explica como isso funciona.

Aguarde até que cada agente termine ou precise de uma resposta:

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

Se o segundo comando mostrar uma solicitação, responda a ela na aba do agente ou com `leapmux agent approve "$A"`. Depois, rode os dois comandos novamente.

Leia as duas alterações, mescle-as e rode a sua verificação:

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

Feche as abas e remova as worktrees com os branches delas. O comando `worktree remove` se recusa a excluir commits que não existem em nenhum outro lugar, como os de um branch que você não mesclou e do qual não fez push:

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## Próximos passos {#next-steps}

- [Verificar o trabalho paralelo antes do merge](/docs/guides/verify-parallel-work/): teste o resultado combinado antes de alterar o `main`.
- [Obter uma segunda opinião](/docs/guides/second-opinion-review/): peça a outro agente que revise o resultado.
- [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/): mantenha o trabalho ou exclua-o e encontre worktrees antigas.
