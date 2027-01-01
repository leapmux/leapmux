---
title: "Revisar uma alteração e enviar comentários"
description: "Leia o que um agente alterou em um branch, comente as linhas e envie todos os comentários de uma vez. Depois, faça commit e push e abra um pull request."
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

Este guia mostra como revisar o trabalho de um agente da mesma forma que o trabalho de um colega: leia o diff, deixe comentários nas linhas, verifique a correção e faça push do resultado.

{{< video-clip src="review-and-fix" alt="Diff de uma alteração ao lado do chat. O revisor arrasta o mouse sobre os números de três linhas e as cita no composer do agente com uma observação. O agente corrige a comparação, e o diff acompanha o arquivo." caption="A forma mais rápida de enviar um único comentário: cite as linhas na sua mensagem e veja o diff acompanhar a correção." >}}

## Antes de começar {#before-you-begin}

- Um agente alterou arquivos em um branch de um repositório Git e terminou o turno. Não importa se ele já fez commit da alteração.

## Revisar a alteração no aplicativo {#review-the-change-in-the-app}

1. Selecione a aba do agente. A seção **Files**, à direita, mostra a pasta desse agente. Se a barra lateral direita estiver oculta, pressione `⌥⌘]` / `Ctrl+Alt+]`.
2. Escolha **Branch**. A lista mostra cada arquivo que difere do branch base, como `main`: os commits do branch, as alterações sem commit e os arquivos novos.
3. Clique em um arquivo. O diff dele é aberto em uma aba. Para ver o chat ao mesmo tempo, clique em **Split Vertically** na barra de abas. Clique com o botão direito na aba do arquivo, escolha **Move to Tile** e selecione o tile vazio.
4. Arraste o mouse sobre os números das linhas que você quer discutir — incluindo linhas removidas e adicionadas juntas — e clique em **Comment** na pequena barra de ferramentas. Escreva o seu comentário em Markdown dentro do cartão embutido, clique em **Attach File** se quiser anexar arquivos e clique em **Add Comment**. Por exemplo:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   O comentário é um rascunho. O agente ainda não o recebe. Você também pode selecionar texto em Markdown renderizado, em uma pré-visualização de HTML, em um artefato, em uma mensagem do chat ou em um terminal para adicionar um rascunho de comentário lá.

   Se você não entender as linhas, clique em **Ask in Side Chat…** em vez de **Comment**. **Add as Comment**, abaixo da resposta, inicia um comentário com o texto da resposta. Consulte [Perguntar em um chat paralelo](/docs/agents/chat/#ask-in-a-side-chat).
5. Depois de ler o arquivo inteiro, ative **Mark Viewed** acima do diff. A lista passa a mostrar quantos arquivos você já visualizou.
6. Repita as etapas 3 a 5 para os outros arquivos.
7. Abra **Drafts** na barra de título ou abaixo de um arquivo para revisar, editar ou ir direto aos seus rascunhos a partir de qualquer aba, escolha o destinatário no menu **Target Agent** e clique no botão de envio (como **Send 3 Comments**). O agente recebe uma única mensagem com todos os comentários, cada um com a localização, o trecho citado e os anexos. Lotes grandes são divididos automaticamente em partes ordenadas.
8. Observe o diff. Ele acompanha o arquivo, portanto você vê a correção assim que o agente a salva.
9. Um arquivo que muda depois que você o marcou perde o selo **Viewed** na lista. Abra-o novamente e clique em **Since Last Review** abaixo do arquivo. Com isso, o diff mostra somente o que mudou depois da sua marcação.
10. Clique em **New Terminal**, abra o terminal na mesma pasta e rode a verificação do seu projeto, por exemplo, `npm test`.

Repita esse processo até concordar com a alteração. Se preferir enviar as linhas em uma mensagem que você mesmo escreve, clique em **Quote** em vez de **Comment**. A página [Arquivos e diffs](/docs/workspace/files-and-diffs/#send-lines-to-an-agent) explica como.

Quando três ou mais workspaces aguardam a sua revisão, a barra lateral esquerda mostra um aviso, como **127 unreviewed lines in 4 workspaces**. Clique no aviso para ver quantas linhas você ainda precisa revisar em cada workspace e escolha um deles para abrir em **Branch** a lista de arquivos alterados dele. Consulte [Ver o que você ainda não revisou](/docs/workspace/attention/#see-what-you-did-not-review).

## Escolher o branch base {#choose-the-base-branch}

O LeapMux compara o branch com o commit em que ele se separou do branch base. Portanto, uma alteração que outra pessoa fez depois em `main` não aparece.

O branch base é o branch padrão de `origin`. Sem um repositório remoto, ele é `main` ou `master`. Para escolher outro, clique no texto acima da lista, como **4 changed since main**, e selecione um branch. O LeapMux mantém a sua escolha para esse checkout nesse dispositivo.

## Fazer commit e push e abrir um pull request {#commit-push-and-open-a-pull-request}

Peça ao agente. Ele conhece a alteração, portanto pode escrever a mensagem do commit:

```text
Commit this change with a short message that says why. Then push the branch.
```

O LeapMux não tem um comando para criar um pull request. Peça ao agente que abra um ou rode você mesmo a ferramenta da sua plataforma de hospedagem Git em uma aba de terminal. Com a GitHub CLI, por exemplo:

```sh
gh pr create --fill
```

Quando você fecha a última aba de uma worktree, o LeapMux pergunta o que fazer com a pasta e o branch. A página [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/) explica cada opção.

## Pela linha de comando {#from-the-command-line}

Abra uma aba de terminal do LeapMux na pasta do agente. Liste os arquivos do branch e leia o diff. A opção `--base` seleciona o branch base:

```sh
leapmux git review status --base main
leapmux git diff --base main
```

Escreva um comentário nas linhas 12 a 14 de um arquivo e marque outro arquivo como visualizado. Os seus comentários e as suas marcações são os mesmos no aplicativo e na linha de comando:

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

Envie todos os comentários. Substitua `rate-limit` pelo título do seu agente:

```sh
leapmux git review send title:rate-limit
```

Quando um arquivo muda depois que você o marcou, este comando mostra somente a alteração posterior:

```sh
leapmux git review diff
```

Verifique o resultado, faça commit da alteração e faça push do branch:

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## Próximos passos {#next-steps}

- [Obter uma segunda opinião](/docs/guides/second-opinion-review/): peça a outro agente que revise a alteração antes de você.
- [Arquivos e diffs](/docs/workspace/files-and-diffs/): alterações preparadas (staged), a visualização dividida e outros tipos de arquivo.
- [Comandos do Git](/docs/reference/commands/git-and-files/#leapmux-git-review): todas as opções de `leapmux git review`.
- [Verificar o trabalho paralelo antes do merge](/docs/guides/verify-parallel-work/): verifique em conjunto as alterações de vários agentes.
