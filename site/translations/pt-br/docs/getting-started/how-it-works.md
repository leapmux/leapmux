---
title: "Como o LeapMux funciona"
description: "Conheça as três partes do LeapMux, os termos usados na documentação (Hub, Worker, Frontend, workspace, tile, aba e checkout) e onde ficam os seus dados."
type: docs
weight: 4
source_blob: b312247284aacc4755245e3857f878c6bb6e7236
---

Esta página explica as partes do LeapMux e os termos usados no restante da documentação. Você não precisa dela para começar: em um único computador, o LeapMux roda todas as partes para você.

## As três partes {#the-three-parts}

Toda instalação do LeapMux tem as mesmas três partes:

- **Frontend:** o aplicativo que você vê. É o LeapMux Desktop ou uma página no navegador.
- **Worker:** o programa que roda seus agentes e terminais, no computador em que está o seu código. Uma instalação pode ter vários Workers, um em cada computador.
- **Hub:** o servidor que fica entre eles. Ele cuida do seu login, armazena seus workspaces e layouts e retransmite as mensagens entre o Frontend e os Workers.

```mermaid
flowchart LR
  FE["Frontend (aplicativo para desktop ou navegador)"]
  Hub["Hub (login, layouts, retransmissão)"]
  W1["Worker no seu notebook (agentes, terminais, arquivos)"]
  W2["Worker em um servidor (agentes, terminais, arquivos)"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

O local em que cada parte roda depende do tipo de instalação:

- **Modo Solo:** O Hub e um Worker rodam juntos em um único computador. O LeapMux Desktop funciona assim quando você seleciona **Solo**, e o `leapmux up` também. Há uma única conta, para uma única pessoa.
- **Modo Distributed:** O Hub roda em um servidor, e cada computador com código roda o próprio Worker. Várias pessoas podem usar o mesmo Hub.

Você também pode adicionar mais computadores a uma instalação no modo Solo. A página [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/) ajuda você a decidir.

## O que aparece na janela {#what-you-see-in-the-window}

A janela tem três colunas:

- **Barra lateral esquerda:** as seções **Workspaces**, **Archived**, **Workers** e **Usage**.
- **Centro:** as abas de um workspace, organizadas em tiles.
- **Barra lateral direita:** as seções **Files**, **Artifacts**, **Goals & To-dos** e **Background tasks** da aba em uso.

Quatro termos descrevem a organização do seu trabalho:

| Termo | O que é | Quando termina |
| --- | --- | --- |
| Workspace | Reúne tudo o que faz parte de um mesmo trabalho, com abas e layout próprios. As abas podem usar qualquer pasta em qualquer máquina. | Quando você o arquiva ou exclui. |
| Tile | Uma área do centro com a própria barra de abas. Divida os tiles para ver várias abas. | Quando você o fecha. As abas dele podem ir para outro tile. |
| Aba | Um agente, um terminal, uma página da web, um arquivo, uma imagem ou um artefato (artifact). O painel de uso e a lista de artefatos também são abas. | Quando você a fecha. |
| Checkout | Uma pasta com uma cópia de trabalho de um repositório: a sua própria pasta ou uma worktree do Git. Cada agente trabalha em um checkout. | Quando você exclui a pasta. Fechar uma aba não exclui a pasta, a menos que você opte por excluir a worktree. |

Outros dois termos se referem a partes da janela. O **launcher** é o formulário que abre uma aba. O **composer** é a caixa de mensagem abaixo de um chat.

Agentes, terminais e arquivos pertencem a um único Worker, que você seleciona ao abrir a aba. Você pode usá-los apenas enquanto esse Worker estiver em execução e conectado.

Um workspace pertence a uma única conta. As outras pessoas que usam o mesmo Hub não podem abri-lo, e nenhuma configuração permite compartilhá-lo.

## Onde ficam os seus dados {#where-your-data-lives}

- **No Worker:** seus repositórios, as conversas com seus agentes, a saída dos seus terminais e seus artefatos. Cada Worker também guarda os títulos de todos os seus workspaces e a [memória compartilhada](/docs/workspace/shared-memory/) dos seus agentes.
- **No Hub:** contas, layouts e preferências.
- **No navegador ou no aplicativo para desktop:** uma cópia das mensagens que você já visualizou e os últimos títulos dos seus workspaces, para que tudo isso abra rapidamente.

Quando você usa o LeapMux em um único computador, tudo isso permanece nele. A página [Criptografia e dados](/docs/security/encryption-and-data/) lista todos os arquivos e explica como o LeapMux protege cada um deles.

## O que a criptografia protege {#what-encryption-protects}

O Frontend e o Worker criptografam tudo o que enviam um ao outro. O Hub retransmite as mensagens criptografadas, portanto um Hub que apenas observa não consegue ler seus chats, terminais ou arquivos. Também não consegue ler os títulos dos seus workspaces nem a sua memória compartilhada, dados que ele repassa de um Worker aos outros. Mesmo assim, ele vê nomes e horários, como o seu nome de usuário e o horário de cada mensagem. O Hub também verifica a sua identidade; por isso, a criptografia não protege você de um Hub controlado por um invasor. A página [Modelo de confiança](/docs/security/trust-model/) define os limites exatos.

## O que é mantido após uma reinicialização {#what-survives-a-restart}

Depois que o LeapMux é reiniciado, seus workspaces, abas e conversas reaparecem, e você continua com uma nova mensagem. O LeapMux não repete o turno que a reinicialização interrompeu. Cada terminal mostra a última tela, mas o programa que estava em execução nele foi encerrado. Pressione Enter nesse terminal para iniciar um novo shell. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) trata de todos os outros casos, como a suspensão do computador e o logout.

## Próximos passos {#next-steps}

- [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/): decida onde o Hub e os Workers vão rodar.
- [Iniciar um agente](/docs/agents/start-an-agent/): conheça cada opção do formulário de um novo agente.
- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): dê a cada agente um checkout próprio e faça push do trabalho dele.
- [Glossário](/docs/reference/glossary/): consulte qualquer outro termo.
