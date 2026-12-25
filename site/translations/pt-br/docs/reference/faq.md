---
title: "Perguntas frequentes"
description: "Respostas curtas sobre o LeapMux: custo, assinaturas, telemetria, computadores e agentes compatíveis, worktrees, celulares, outras máquinas e dados."
type: docs
weight: 5
source_blob: 05dda64ec972fcbce79b75706a9f100e90b42e3f
---

Esta página dá respostas curtas a perguntas comuns. Cada resposta contém um link para a página com os detalhes.

## Custo, licença e privacidade {#cost-license-and-privacy}

### O LeapMux usa a minha assinatura do Claude ou do ChatGPT? {#does-leapmux-use-my-claude-or-chatgpt-subscription}

Sim. O LeapMux roda o programa do agente que você instalou e no qual fez login; portanto, uma assinatura ou uma chave de API funciona como antes. O LeapMux em si não tem assinatura e não vende tokens. A página [Iniciar um agente](/docs/agents/start-an-agent/) mostra do que você precisa.

### O LeapMux é gratuito? Qual é a licença dele? {#is-leapmux-free-and-what-is-its-license}

O LeapMux é gratuito, inclusive para uso dentro da sua empresa. A licença dele, FSL-1.1-ALv2, é de código-fonte disponível (source-available), e não de código aberto. Você não pode oferecer o LeapMux a terceiros em um produto comercial que concorra com ele. Cada versão passa para a licença Apache 2.0 após dois anos. A página [Informações legais](/docs/reference/legal/) explica a licença.

### O LeapMux envia telemetria? {#does-leapmux-send-telemetry}

Não. O software não envia ao projeto nenhum relatório de uso, nenhum dado analítico e nenhum relatório de falhas. A página [Privacidade](/privacy/) lista as poucas solicitações que alguns recursos fazem a outras empresas.

### O Hub pode ler o meu código ou os meus chats? {#can-the-hub-read-my-code-or-my-chats}

O Hub é o servidor que retransmite as mensagens entre o seu aplicativo e a máquina do agente. Um Hub que apenas observa essas mensagens não consegue lê-las, porque elas têm criptografia de ponta a ponta. Um Hub controlado por um invasor pode agir como você, e a página [Modelo de confiança](/docs/security/trust-model/) explica o motivo.

## Instalar e configurar {#install-and-set-up}

### Preciso de um servidor? {#do-i-need-a-server}

Não. O LeapMux Desktop roda tudo em um único computador. Um servidor é útil quando várias pessoas usam o LeapMux ou quando você precisa usar uma máquina sem acesso SSH enquanto o seu próprio computador está desligado: consulte [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/).

### Quais computadores podem rodar o LeapMux? {#which-computers-can-run-leapmux}

O LeapMux roda em Macs com Apple silicon, no Windows e no Linux. Não há um download para Macs com processador Intel. A página [Instalar o LeapMux](/docs/getting-started/installation/) lista os sistemas e os processadores.

### Devo usar o aplicativo para desktop ou um navegador? {#should-i-use-the-desktop-app-or-a-browser}

Os dois mostram a mesma interface. O aplicativo para desktop não exige login no seu próprio computador, e um navegador funciona em qualquer dispositivo. Se outra pessoa opera o seu Hub, o aplicativo para desktop é mais seguro, porque [não roda nenhum código desse Hub](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

### Como o LeapMux se compara ao tmux e a outras ferramentas? {#how-does-leapmux-compare-with-tmux-and-other-tools}

O `tmux` mostra o terminal de cada agente. O LeapMux mostra um chat com o diff de cada edição e pode dar a cada agente a própria worktree do Git. A página [Comparação](/compare/) trata de seis ferramentas e informa quando cada uma delas é a melhor escolha.

### Quais agentes de programação funcionam com o LeapMux? {#which-coding-agents-work-with-leapmux}

O LeapMux tem uma interface de chat para {{< agent-provider-count >}} agentes. Qualquer outro agente roda em uma aba de terminal. A página [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) mostra quais recursos funcionam com cada agente.

{{< agent-logos >}}

### Como instalo um agente e faço login? {#how-do-i-install-an-agent-and-sign-in}

Instale o programa do agente na máquina em que ele roda. Inicie-o uma vez em um terminal e faça login nele; o LeapMux usa esse login. A seção [Agentes compatíveis](/agents/) tem uma página para cada agente.

### Por que o meu agente não aparece no launcher? {#why-does-my-agent-not-appear-in-the-launcher}

O LeapMux não encontrou o programa do agente na máquina que você selecionou. Verifique se o comando dele, como `claude`, funciona em um novo terminal nessa máquina (no Windows, no PowerShell, e não no WSL) e clique no botão de atualização ao lado do campo de pesquisa da lista de agentes. A página [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) explica as outras causas.

### Onde coloco uma chave de API ou outra variável de ambiente? {#where-do-i-put-an-api-key-or-another-environment-variable}

Coloque-a no arquivo de inicialização do seu shell, como `~/.zshrc`, na máquina que roda o agente. O LeapMux inicia cada agente por meio do seu shell; portanto, um novo agente recebe a variável, e um agente em execução a recebe depois de **Restart Agent…**. Se isso não acontecer, consulte [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent).

### Posso usar duas contas ou outro endpoint de API para um agente? {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

O LeapMux não tem uma configuração para isso, porque cada agente usa a conta e o endpoint do próprio programa. Defina outro endpoint na configuração desse programa ou com uma variável no arquivo de inicialização do seu shell. Para usar uma segunda conta ao mesmo tempo, rode o agente em uma [segunda máquina](/docs/machines/ssh-hosts/).

### Como atualizo ou removo o LeapMux? {#how-do-i-update-or-remove-leapmux}

O LeapMux Desktop não se atualiza sozinho. Instale a nova versão por cima da antiga ou rode `brew upgrade` se você o instalou com o Homebrew. A página [Instalar o LeapMux](/docs/getting-started/installation/) contém as etapas para cada sistema, inclusive para a remoção.

## Trabalhar com agentes {#work-with-agents}

### O que um agente pode fazer sem me perguntar? {#what-can-an-agent-do-without-asking-me}

Isso depende do agente e do modo dele, que o launcher mostra antes de você iniciar o agente. O LeapMux nunca desativa as aprovações por conta própria, mas alguns agentes, como o Pi, não têm aprovações. A página [Permissões e aprovações](/docs/agents/permissions/) explica os modos.

### Meus agentes sobrescrevem os arquivos uns dos outros? {#do-my-agents-overwrite-each-others-files}

Isso pode acontecer quando eles trabalham na mesma pasta. Escolha **Create New Worktree** no launcher para dar a um agente arquivos e um branch próprios. A página [Worktrees e branches](/docs/workspace/worktrees-and-branches/) mostra como.

### Por que a minha nova worktree não tem `.env` nem `node_modules`? {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

Uma nova worktree contém somente os arquivos dos quais você fez commit, e o LeapMux não copia os arquivos ignorados. Peça primeiro ao agente que copie `.env` e instale as dependências. A seção [Preparar uma nova worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) contém uma mensagem que você pode colar.

### Como envio ao agente comentários sobre uma alteração? {#how-do-i-send-comments-on-a-change-to-the-agent}

Abra o diff, selecione as linhas, clique em **Comment** e escreva o seu comentário. Um único botão envia todos os seus comentários ao agente. A página [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/) mostra cada etapa.

### Como mostro ao agente um botão com defeito? {#how-do-i-show-the-agent-a-broken-button}

Abra a página em uma aba de navegador do LeapMux, aponte para o botão e envie-o ao agente com uma observação. A página [Apontar um elemento da página para corrigi-lo](/docs/guides/fix-a-page-element/) mostra cada etapa.

### Como abro um pull request? {#how-do-i-open-a-pull-request}

O LeapMux não tem um recurso de pull request. Peça ao agente que o abra ou rode você mesmo uma ferramenta como `gh pr create` em uma aba de terminal. A página [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/) mostra o caminho do diff até o pull request.

### Como sei que um agente precisa de mim? {#how-do-i-know-that-an-agent-needs-me}

A barra lateral esquerda lista cada aba que espera por você, e `⇧⌘A` / `Ctrl+Shift+A` leva você à próxima. O LeapMux também reproduz um som quando um agente termina ou pergunta algo a você. Ele não envia nenhuma notificação push para um celular. Consulte [Abas que precisam de você](/docs/workspace/attention/).

### Como removo as worktrees antigas que enchem o meu disco? {#how-do-i-remove-old-worktrees-that-fill-my-disk}

Em um terminal do LeapMux, `leapmux worktree list` exibe as worktrees de um repositório, e `leapmux worktree remove <path>` exclui uma delas junto com o branch dela. O comando se recusa a excluir alterações sem commit e commits que não existem em nenhum outro lugar. A seção [Limpar worktrees antigas](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees) mostra como fazer isso no aplicativo.

## Outros dispositivos, máquinas e pessoas {#other-devices-machines-and-people}

### Meus agentes continuam em execução quando fecho o LeapMux ou quando o meu notebook entra em suspensão? {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

Quando você fecha a janela do LeapMux Desktop, os agentes dele são encerrados, a menos que você ative **Tray icon** (**Menu bar icon** em um Mac). Quando o computador que roda um agente entra em suspensão, o agente espera até que o computador seja reativado. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) trata de todos os casos.

### O que reaparece depois que reinicio o computador? {#what-comes-back-after-i-restart-the-computer}

Seus workspaces, abas e chats reaparecem, e cada agente continua a própria conversa. Um shell e os programas em execução nele são encerrados com a reinicialização, mas a aba mantém a última tela. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) contém os detalhes.

### Posso usar o LeapMux no meu celular? {#can-i-use-leapmux-from-my-phone}

Sim, no navegador do celular. O celular precisa conseguir acessar o computador que roda o LeapMux, e você precisa definir uma senha antes. A página [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/) mostra o passo a passo.

### Posso usar uma máquina atrás de NAT ou de um firewall? {#can-i-use-a-machine-behind-nat-or-a-firewall}

Sim. A máquina estabelece uma conexão de saída com um Hub que você hospeda; portanto, você não abre nenhuma porta nela. A página [Adicionar uma máquina sem acesso SSH](/docs/machines/outbound-worker/) mostra o passo a passo.

### Outras pessoas podem usar o meu LeapMux? {#can-other-people-use-my-leapmux}

O LeapMux Desktop e o `leapmux up` têm uma única conta, para uma única pessoa. Para várias pessoas, rode um Hub e crie uma conta para cada uma delas. Elas não podem ver os workspaces umas das outras: consulte [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/).

## Dados e problemas {#data-and-problems}

### Onde o LeapMux mantém os meus dados? {#where-does-leapmux-keep-my-data}

Nas suas próprias máquinas, em `~/.local/share/leapmux` no macOS e no Linux e em `%LOCALAPPDATA%\leapmux\data` no Windows. A máquina que roda os seus agentes armazena os chats e a saída dos terminais. A página [Criptografia e dados](/docs/security/encryption-and-data/) lista o que fica em cada lugar.

### O LeapMux está pronto para o trabalho diário? {#is-leapmux-ready-for-daily-work}

O LeapMux é um software em pré-lançamento, e uma nova versão pode mudar comandos e configurações. Faça backup dos seus dados antes de atualizar. A página [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) mostra como.

### O que faço quando algo não funciona? {#what-do-i-do-when-something-does-not-work}

Procure o sintoma em [Solução de problemas](/docs/troubleshooting/), que também informa onde ficam os logs. Se a página não ajudar, relate o bug em [GitHub Issues](https://github.com/leapmux/leapmux/issues) ou faça uma pergunta em [GitHub Discussions](https://github.com/leapmux/leapmux/discussions).
