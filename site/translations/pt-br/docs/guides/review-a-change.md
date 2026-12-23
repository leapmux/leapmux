---
title: "Revisar uma alteração e enviar comentários"
description: "Leia o diff da alteração de um agente, envie linhas de volta com um comentário e acompanhe a correção. Depois, faça commit e push e abra um pull request."
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

Este guia mostra como revisar o trabalho de um agente da mesma forma que o trabalho de um colega: leia o diff, deixe comentários nas linhas, verifique a correção e faça push do resultado.

{{< video-clip src="review-and-fix" alt="Diff de uma alteração ao lado do chat. O revisor arrasta o mouse sobre os números de três linhas e as cita no composer do agente com uma observação. O agente corrige a comparação, e o diff acompanha o arquivo." caption="Arraste o mouse sobre os números das linhas, cite as linhas com uma observação e veja o diff acompanhar a correção." >}}

## Antes de começar {#before-you-begin}

- Um agente alterou arquivos em um repositório Git e terminou o turno.
- A alteração ainda não está em um commit. O LeapMux compara os arquivos com o último commit, portanto uma alteração que já está em um commit não mostra um diff. Para esse caso, consulte [O agente já fez commit](#the-agent-already-committed).

## Revisar a alteração no aplicativo {#review-the-change-in-the-app}

1. Selecione a aba do agente. A seção **Files**, à direita, mostra a pasta desse agente. Se a barra lateral direita estiver oculta, pressione `⇧⌘]` / `Ctrl+Shift+]`.
2. Escolha **Changed**. A lista mostra cada arquivo alterado e cada arquivo novo.
3. Clique em um arquivo. O diff dele é aberto em uma aba. Para ver o chat ao mesmo tempo, clique em **Split Vertically** na barra de abas e arraste a aba do arquivo para a barra de abas do novo tile.
4. Arraste o mouse sobre os números das linhas que você quer discutir e clique em **Quote**. O caminho, os números das linhas e o código são inseridos no composer, que é a caixa de mensagem do agente.
5. Escreva o seu comentário abaixo das linhas citadas, por exemplo:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. Repita as etapas 3 a 5 para outras linhas. Depois, clique em **Send**.
7. Observe o diff. Ele acompanha o arquivo, portanto você vê a correção assim que o agente a salva.
8. Clique em **New Terminal**, abra o terminal na mesma pasta e rode a verificação do seu projeto, por exemplo, `npm test`.

Repita esse processo até concordar com a alteração.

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

## O agente já fez commit {#the-agent-already-committed}

Nesse caso, a lista **Changed** fica vazia. Abra uma aba de terminal na pasta do agente e compare o branch com `main`:

```sh
leapmux git diff --base main
```

A saída também contém as alterações sem commit. Envie os seus comentários com o caminho e o número da linha. Para ver a próxima alteração na lista **Changed**, diga ao agente que não faça commit antes da sua revisão.

## Pela linha de comando {#from-the-command-line}

Abra uma aba de terminal do LeapMux na pasta do agente. Leia o diff e liste os seus agentes:

```sh
leapmux git diff --base main
leapmux agent list
```

Envie um comentário. Substitua `rate-limit` pelo título do seu agente. A opção `--wait` exibe a resposta quando o agente termina:

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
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
- [Verificar o trabalho paralelo antes do merge](/docs/guides/verify-parallel-work/): verifique em conjunto as alterações de vários agentes.
