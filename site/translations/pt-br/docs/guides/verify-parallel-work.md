---
title: "Verificar o trabalho paralelo antes do merge"
description: "Teste as alterações combinadas de vários branches em uma cópia temporária, nesta ou em outra máquina. Seus branches e suas worktrees permanecem como estão."
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

Dois branches podem passar nos testes separadamente e, mesmo assim, falhar em conjunto. Por exemplo, um agente renomeia uma função, e o outro adiciona uma nova chamada ao nome antigo. O Git mescla as duas alterações sem conflito, e os testes falham no `main`.

Este guia mostra como testar primeiro o resultado combinado. O LeapMux mescla os branches em uma cópia separada e roda os seus testes nela. Ele não altera os seus branches, as suas worktrees nem o `main`.

Os exemplos usam os branches `rate-limit` e `rate-limit-docs` do guia [Rodar agentes em paralelo](/docs/guides/parallel-agents/).

## Antes de começar {#before-you-begin}

- Duas ou mais worktrees de um mesmo repositório. Todo o trabalho de cada branch está em commits.
- Um comando que teste o seu projeto a partir de uma cópia nova. Os exemplos usam `npm ci && npm test`.
- Um repositório sem submódulos. Esta verificação não é compatível com eles.

## Pedir a um agente {#ask-an-agent}

O aplicativo não tem um botão para esta verificação. A forma mais rápida é pedir a verificação a um agente que esteja trabalhando no repositório. Altere os nomes e o comando:

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

Se você usa [`/leapmux-delegate`](/docs/cli/agent-skills/), seu agente faz esta verificação por conta própria antes que você mescle os branches.

## Verificar por conta própria {#check-it-yourself}

Abra uma aba de terminal do LeapMux no checkout principal. Assim, os comandos usam esta máquina e este repositório.

1. Procure arquivos alterados pelos dois branches e conflitos de merge:

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   O comando lista os arquivos que os dois branches alteraram. A linha com as duas worktrees começa com `clean` ou com `conflict`. Em caso de conflito, peça a um dos agentes que mescle o outro branch no próprio branch. Depois, recomece.

2. Combine os branches e salve o resultado como um snapshot. Um snapshot contém os arquivos mesclados, mas nenhum branch e nenhum histórico. A ordem dos branches é a ordem do merge:

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   Se uma worktree tiver alterações sem commit, o comando para. Peça ao agente que faça commit delas. Você também pode adicionar `--committed` para deixá-las de fora ou `--working` para incluí-las. A opção `--working` inclui um arquivo novo apenas se você adicionar `--include-untracked <path>`.

3. Rode os seus testes no snapshot:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   O LeapMux grava os arquivos em uma pasta temporária, roda o comando nela e exclui a pasta. O comando exibe `passed` e termina com 0, ou exibe `failed` com o final da saída dos testes e termina com 1. Com `--require-current`, ele termina com 5 quando um branch mudou desde a etapa 2.

A pasta temporária contém apenas os arquivos que o Git rastreia. Ela não tem `node_modules` nem `.env`, portanto o seu comando precisa criar o que for necessário. A pasta não é um sandbox: o comando roda com as suas permissões.

Quando os testes passarem, mescle os branches como de costume e rode os testes novamente no `main`. Isso é importante quando o `main` recebeu novos commits nesse intervalo ou quando um teste lê o histórico do Git.

## Verificar em outra máquina {#check-it-on-another-machine}

Use esta opção para testar no Linux quando você trabalha em um Mac ou quando o seu computador é lento demais. A outra máquina deve ser um dos seus [Workers](/docs/machines/workers/). Ela não precisa de uma cópia do repositório.

1. Veja o que o LeapMux enviaria e verifique se a máquina está pronta. Esta etapa ainda não envia nada:

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   O primeiro comando lista cada arquivo. Procure segredos que alguém tenha incluído em um commit por engano.

2. Envie o snapshot e rode os testes na outra máquina:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

Repita `--on` para usar várias máquinas ao mesmo tempo. Os testes começam quando todas as máquinas estão prontas.

`Ctrl+C` encerra apenas a exibição da saída, e os testes continuam. No início, o comando exibe o ID da execução. Use-o para ver o resultado depois ou para interromper os testes:

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## Se algo der errado {#if-something-goes-wrong}

- **`cleanup unconfirmed` no resultado:** O LeapMux não conseguiu confirmar que o programa terminou e que a pasta temporária não existe mais. Examine essa máquina antes de rodar o comando novamente.
- **A conexão é encerrada enquanto você inicia uma execução:** Use `leapmux worktree status <run>`. Se o comando mostrar `unknown`, o LeapMux não consegue determinar se os testes começaram. Cancele a execução e inicie uma nova.
- **O início demora demais:** Cada máquina precisa estar pronta em até 15 minutos, incluindo a transferência. Uma transferência de 1 GiB por uma conexão com latência de 30 ms já demora mais do que isso. O tamanho máximo possível é de 2 GiB.
- **O snapshot não existe mais:** O LeapMux exclui um snapshot depois de 24 horas. Crie um novo.
- **Faltam arquivos do Git LFS:** A pasta temporária contém apenas os pequenos arquivos de ponteiro.

## Próximos passos {#next-steps}

- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): leia a alteração de cada agente antes de mesclar os branches.
- [Rodar agentes a partir da CI](/docs/guides/run-in-ci/): teste cada push sem digitar um comando.
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify): todas as opções e a saída para scripts.
