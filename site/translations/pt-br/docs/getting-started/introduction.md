---
title: "O que é o LeapMux"
description: "O LeapMux roda vários agentes de programação lado a lado nos seus próprios computadores. Veja o que ele oferece, o que ele não é e do que você precisa."
type: docs
weight: 1
source_blob: b73b3fd866497ae93b4ca695c54ba916e0e5a9e3
---

O LeapMux roda vários agentes de programação lado a lado nos seus próprios computadores. Você controla todos eles em uma única janela: a do aplicativo para desktop ou a de um navegador web.

{{< screenshot src="hero-workspace" alt="Janela do LeapMux: a lista de workspaces à esquerda, o chat de um agente e um diff no centro, um terminal abaixo do diff e os arquivos alterados à direita" caption="Um workspace com vários agentes, um diff, terminais e os arquivos alterados." >}}

## O problema que ele resolve {#the-problem-that-it-solves}

Um agente de programação em um terminal funciona bem. Com três ou quatro, eles sobrescrevem os arquivos uns dos outros, e você esquece qual terminal é de qual branch. Além disso, você não percebe que um agente está esperando a sua resposta. Depois de uma reinicialização, você precisa preparar tudo de novo.

## O que o LeapMux oferece {#what-you-get}

- **Uma única interface para {{< agent-provider-count >}} agentes:** Claude Code, Codex, OpenCode e [os outros agentes compatíveis](/agents/) usam o mesmo chat, com diffs, perguntas e aprovações nos mesmos lugares.
- **Uma pasta e um branch para cada agente:** O LeapMux pode iniciar cada agente em uma worktree do Git, que é uma segunda pasta do mesmo repositório.
- **Suas ferramentas ao lado do chat:** Terminais, diffs, abas de navegador e relatórios salvos são abertos em tiles que você organiza.
- **Seu trabalho de volta:** Depois de uma reinicialização, suas abas, seu layout e suas conversas continuam lá.
- **Todas as suas máquinas em uma única janela:** Um agente também pode rodar em um servidor ou em outro computador, e você pode responder a ele pelo celular. O tráfego entre você e os seus agentes tem criptografia de ponta a ponta.
- **Automações e linha de comando:** Programe agentes ou inicie-os quando uma verificação falhar com [Automações](/docs/automations/), ou controle agentes a partir de scripts e da CI com o comando `leapmux`.

## O que o LeapMux não é {#what-leapmux-is-not}

- **Não é um modelo de IA nem uma assinatura:** O LeapMux roda os agentes que você instalou e nos quais fez login, com as suas próprias assinaturas e chaves de API.
- **Não é um serviço em nuvem:** O LeapMux mantém seu código e seus chats nos seus próprios computadores e não envia telemetria. Seus agentes ainda se comunicam com os provedores de modelos, como fazem em um terminal.
- **Não é um editor compartilhado:** Uma equipe pode usar um único servidor do LeapMux, mas cada pessoa vê apenas os próprios workspaces.
- **Não é um sandbox:** Um agente tem o mesmo acesso ao seu computador que tem no seu terminal. Uma worktree separa os arquivos de dois agentes, mas não impõe restrições a eles.

## O que esperar {#what-to-expect}

- O computador que roda um agente não pode entrar em suspensão enquanto o agente trabalha.
- Você precisa do Git para dar a cada agente uma worktree própria. Mesmo sem o Git, um agente funciona em qualquer pasta.
- O LeapMux é um software em pré-lançamento. Comandos e configurações podem mudar de uma versão para a seguinte.

## Deixar seu agente de programação fazer a instalação {#let-your-coding-agent-set-it-up}

Se um agente de programação já funciona no seu terminal, ele pode instalar e configurar o LeapMux para você. Envie este prompt a ele:

{{< copy-prompt label="Peça ao seu agente de programação que instale o LeapMux" >}}
Leia https://leapmux.dev/agent-guide.md e me ajude a escolher o tipo de instalação do LeapMux adequado à minha máquina, a instalá-lo e a iniciar minha primeira sessão com agentes de programação em paralelo.
{{< /copy-prompt >}}

## Próximos passos {#next-steps}

- [Início rápido](/docs/getting-started/quick-start/): instale o LeapMux e rode dois agentes em cerca de cinco minutos.
- [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/): veja como fazer no LeapMux o que você faz hoje.
