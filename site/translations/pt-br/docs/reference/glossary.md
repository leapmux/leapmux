---
title: "Glossário"
description: "O significado dos termos do LeapMux e da documentação, de agent a worktree. Cada verbete tem uma definição curta e um link para a página que o explica."
type: docs
weight: 6
source_blob: 215f29a95ac1fbcf8297f9ac09294519ddc8ac5d
---

Esta página define os termos usados no LeapMux e na documentação. Cada verbete contém um link para a página com os detalhes.

## A {#a}

### Active client (cliente ativo) {#active-client}

A janela ou a aba do navegador que você usou por último, uma só entre todos os seus dispositivos. Somente o cliente ativo reproduz o som quando um agente termina um turno. Consulte [Ouvir quando um turno termina](/docs/workspace/attention/#hear-when-a-turn-ends).

### Agent (agente) {#agent}

Um programa que escreve código e roda comandos para você, como o Claude Code ou o Codex. O LeapMux roda {{< agent-provider-count >}} agentes diferentes, cada um na própria aba de agente, e usa o comando que você instalou na máquina. Consulte [Conversar com um agente](/docs/agents/chat/).

### Agent Skill {#agent-skill}

Um arquivo de instruções que ensina uma tarefa a um agente, por exemplo, como dividir o trabalho entre vários agentes. O LeapMux inclui um conjunto de Agent Skills. Consulte [Agent Skills](/docs/cli/agent-skills/).

### App (aplicativo) {#app}

Um programa que solicita acesso à sua conta do LeapMux, como o comando `leapmux` ou uma ferramenta que você escreveu. Você permite ou recusa as permissões dele em uma [página de consentimento](#consent-page). Consulte [Conta e aplicativos conectados](/docs/preferences/account/).

### App registration (registro de aplicativo) {#app-registration}

A entrada em um Hub que descreve um [aplicativo](#app): o nome dele, os endereços aos quais ele pode retornar e as permissões que ele pode solicitar. Um aplicativo seu é visível somente para você, e um aplicativo para todo o Hub, registrado por um administrador, é visível para todas as pessoas. Consulte [Autorização de aplicativos](/docs/self-hosting/app-authorization/).

### Approval prompt (solicitação de aprovação) {#approval-prompt}

A mensagem acima do composer em que um agente pergunta se pode fazer algo, como rodar um comando. O agente espera até que você responda. Consulte [Permissões e aprovações](/docs/agents/permissions/#answer-an-approval-prompt).

### Artifact (artefato) {#artifact}

Um documento que um agente ou um script salva no LeapMux, como um relatório, um diagrama, uma tabela, uma imagem ou uma página da web. Cada alteração cria uma nova versão. Consulte [Artefatos](/docs/workspace/artifacts/).

### Artifact group (grupo de artefatos) {#artifact-group}

Uma pasta de [artefatos](#artifact) relacionados, como as capturas de tela e o relatório de uma execução de testes. Ela pode conter subgrupos, e cada artefato nela mantém as próprias versões. Consulte [Grupos de artefatos](/docs/workspace/artifact-groups/).

### Automation (automação) {#automation}

Uma tarefa recorrente em um dos seus Workers que inicia um agente de programação em um horário programado ou quando um comando de verificação falha. Cada automação tem o próprio workspace e mantém uma lista das execuções dela. Consulte [Automações](/docs/automations/).

## B {#b}

### Branch prefix (prefixo do branch) {#branch-prefix}

O início fixo dos nomes de branch que uma [automação](#automation) gera para cada execução quando usa **Create New Worktree** ou **Create New Branch**, como `automation/ci`. Consulte [Criar uma automação](/docs/automations/create-an-automation/).

### Browser tab (aba de navegador) {#browser-tab}

Uma aba que mostra uma página da web. O navegador roda em uma das suas máquinas; portanto, a página pode vir do `localhost` dessa máquina, e tanto você quanto um agente podem usá-la. Consulte [Abas de navegador](/docs/workspace/browser/).

## C {#c}

### Channel (canal) {#channel}

A conexão criptografada entre o seu aplicativo e um Worker. O Hub retransmite os dados dela, mas não consegue lê-los. Consulte [Criptografia](/docs/security/cryptography/).

### Checkout {#checkout}

Um diretório com uma cópia de trabalho de um repositório Git. Ele é o checkout principal, criado por `git clone`, ou uma [worktree](#worktree) vinculada. Consulte [Worktrees e branches](/docs/workspace/worktrees-and-branches/).

### Child tab (aba filha) {#child-tab}

Uma aba que pertence a outra aba, por exemplo, um segundo agente que o primeiro agente abriu. A barra lateral a mostra abaixo da aba pai dela, e fechar a aba pai também fecha a aba filha. Consulte [Abrir uma aba](/docs/workspace/open-a-tab/#open-a-child-tab).

### Composer {#composer}

A caixa de mensagem abaixo de um chat, com o menu **+**, o botão **Send** e a barra de status. Consulte [Conversar com um agente](/docs/agents/chat/).

### Condition (condição) {#condition}

Um comando de shell opcional em **Only if** de uma [automação](#automation) que roda antes de cada execução programada ou disparada por verificação. O código de saída `0` permite a execução, `1` a pula e `2` ou superior indica um erro. Consulte [Verificações e condições](/docs/automations/checks/).

### Connected app (aplicativo conectado) {#connected-app}

Um [aplicativo](#app) ao qual você permitiu o uso da sua conta. Ele tem uma credencial separada para cada máquina em que roda; assim, você pode encerrar o acesso de uma única máquina. Consulte [Conta e aplicativos conectados](/docs/preferences/account/#connected-apps).

### Consent page (página de consentimento) {#consent-page}

A página em que o seu Hub mostra o que um [aplicativo](#app) solicita, com os botões **Deny** e **Allow**. Consulte [Conta e aplicativos conectados](/docs/preferences/account/#decide-whether-to-allow-an-app).

## D {#d}

### Delegation token (token de delegação) {#delegation-token}

A credencial com a qual o comando `leapmux` funciona sem login nas abas de um Worker. O Worker tem um único token para todos os agentes e terminais dele. O token age como você em todos os seus Workers e workspaces, mas não pode alterar a sua conta nem administrar o Hub ou um Worker. Ele deixa de ser válido quando o último agente ou terminal no Worker é fechado. Consulte [Login e elevação](/docs/security/authentication/).

### Distributed mode (modo Distributed) {#distributed-mode}

A forma de rodar o LeapMux com um Hub em um computador e Workers em outros. O oposto é o [modo Solo](#solo-mode). Consulte [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/).

### Draft (rascunho) {#draft}

Uma nova aba que você ainda não iniciou. O LeapMux mantém o texto e as escolhas dela neste navegador por até 30 dias. Consulte [Abrir uma aba](/docs/workspace/open-a-tab/#drafts).

## E {#e}

### Effort (nível de esforço) {#effort}

A configuração que define o quanto um agente pensa antes de agir. Os níveis possíveis dependem do modelo. Consulte [Conversar com um agente](/docs/agents/chat/#effort).

### Elevation (elevação) {#elevation}

O período de {{< duration elevation-window >}} após a confirmação da sua identidade, em que o LeapMux permite alterações sensíveis, como uma nova senha. Você confirma com a sua senha ou com a sua chave de acesso. Uma conta que não tem nenhuma das duas faz login novamente no provedor vinculado a ela. A confirmação também é chamada de step-up. Consulte [Login e elevação](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

### End-to-end encryption (criptografia de ponta a ponta) {#end-to-end-encryption}

A criptografia do seu aplicativo até o seu Worker, para que o Hub entre os dois não consiga ler seus chats, terminais e arquivos. Ela usa algoritmos que também resistem a computadores quânticos. Consulte [Modelo de confiança](/docs/security/trust-model/).

### Event (evento) {#event}

Uma programação ou um comando de verificação em **Starts on** que inicia uma [execução](#run) de uma [automação](#automation). Vários eventos em uma mesma automação funcionam como OU (OR). Consulte [Criar uma automação](/docs/automations/create-an-automation/).

## F {#f}

### Floating window (janela flutuante) {#floating-window}

Uma janela dentro do LeapMux que fica sobre os tiles e que você pode mover e redimensionar. Ela contém abas e pode ter os próprios tiles. Consulte [Tiles e janelas flutuantes](/docs/workspace/layout/#float-a-tab-above-the-tiles).

### Frontend {#frontend}

A parte do LeapMux que você vê: a página da web no seu navegador ou a janela do LeapMux Desktop. Consulte [Como o LeapMux funciona](/docs/getting-started/how-it-works/).

## G {#g}

### Gateway Worker (gateway SSH) {#gateway-worker}

O Worker que abre a conexão SSH com outra máquina. Ele usa as chaves SSH e a configuração de SSH do próprio computador. Consulte [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

### Git mode (modo do Git) {#git-mode}

A escolha no launcher que determina onde uma nova aba trabalha: na pasta que você selecionou, em outro branch ou em uma [worktree](#worktree). **Use Current State** é o padrão. Consulte [Worktrees e branches](/docs/workspace/worktrees-and-branches/#the-five-git-modes).

### Grid (grade) {#grid}

Um tile dividido em linhas e colunas, até o máximo de 20 por 20. Consulte [Tiles e janelas flutuantes](/docs/workspace/layout/#make-a-grid).

## H {#h}

### Hub {#hub}

O servidor que conecta os seus navegadores aos seus Workers. Ele armazena as contas, os workspaces e o layout. O Hub vê os seus chats, os seus arquivos, os títulos dos seus workspaces e a memória compartilhada somente em formato criptografado. Consulte [Como o LeapMux funciona](/docs/getting-started/how-it-works/).

## I {#i}

### Input queue (fila de entrada) {#input-queue}

A lista de mensagens que esperam por um agente. Você pode mudar a ordem delas, editá-las, agendá-las e pausar a fila. Consulte [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/).

## L {#l}

### Landmark (ponto de referência) {#landmark}

Um ponto em um chat para o qual você pode ir diretamente, como uma das suas mensagens, um erro ou o fim de um turno. Consulte [Encontrar um ponto em um chat longo](/docs/agents/transcript-navigation/).

### Launch defaults (padrões de inicialização) {#launch-defaults}

As configurações iniciais de agente, modelo, nível de esforço e permissão da sua conta inteira em **Preferences → Agents** para novas abas de agente, agentes abertos por outros agentes e novas automações. Consulte [Padrões de inicialização](/docs/agents/permissions/#launch-defaults).

### Launcher {#launcher}

O formulário que abre um agente, um terminal ou uma aba de navegador. Nele, você escolhe a máquina, a pasta e as opções. Consulte [Iniciar um agente](/docs/agents/start-an-agent/).

### `leapmux` command (comando) {#leapmux-command}

A linha de comando do LeapMux. Ela faz em um shell o que você faz no aplicativo, e `lmx` é o nome curto dela. Uma aba no LeapMux já tem o comando, exceto com o arquivo `.AppImage` do LeapMux Desktop. Consulte [Usar a linha de comando](/docs/cli/cli-guide/).

### LeapMux Desktop {#leapmux-desktop}

O aplicativo para macOS, Windows e Linux. Ele pode rodar tudo no seu computador ou se conectar a um Hub em outro computador. Consulte [Instalar o LeapMux](/docs/getting-started/installation/).

### Local Worker (Worker local) {#local-worker}

O Worker que o LeapMux Desktop pode rodar no seu computador enquanto você usa um Hub remoto. Você o ativa com **Run local Worker on this device**. Consulte [Preferências](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub).

## N {#n}

### Network Worker (Worker de rede) {#network-worker}

Um segundo Worker cuja rede uma aba de navegador usa, enquanto o próprio navegador roda em outro Worker. Consulte [Abas de navegador](/docs/workspace/browser/#use-the-network-of-another-machine).

## P {#p}

### Permission (permissão) {#permission}

Uma ação que um [aplicativo](#app) pode realizar com a sua conta, como `file:read` ou `terminal:write`. O termo técnico é “scope” (escopo). Uma permissão nunca dá a um aplicativo mais privilégios do que você tem. Consulte [Autorização de aplicativos](/docs/self-hosting/app-authorization/#permissions).

### Permission mode (modo de permissão) {#permission-mode}

A configuração de um agente que determina quando ele pergunta a você antes de agir. Cada agente tem os próprios modos. Consulte [Permissões e aprovações](/docs/agents/permissions/).

### Permission preset (predefinição de permissões) {#permission-preset}

Uma escolha que define de uma só vez todas as configurações de permissão de um agente, qualquer que seja o nome que o agente dá a elas. **Smart permissions** e **Bypass permissions** são exemplos. Consulte [Permissões e aprovações](/docs/agents/permissions/).

### Pin (fixação) {#pin}

Uma marca que mantém algo no lugar. Uma aba fixada fica no início da lista, e você não pode fechá-la antes de desafixá-la: consulte [Abas](/docs/workspace/tabs/#pin-a-tab). Um workspace fixado fica acima dos outros workspaces: consulte [Workspaces](/docs/workspace/workspaces/#find-your-way-in-the-sidebar). Um checkout fixado permanece na barra lateral depois que a última aba dele é fechada: consulte [Workspaces](/docs/workspace/workspaces/#pin-a-repository-or-a-folder). Uma chave fixada é a chave de um Worker em que o seu dispositivo confia: consulte [Suas máquinas (Workers)](/docs/machines/workers/).

### Primary folder (pasta principal) {#primary-folder}

A pasta em que um agente é iniciado quando você dá mais de uma pasta a ele. O modo do Git se aplica somente a essa pasta. Consulte [Iniciar um agente](/docs/agents/start-an-agent/#give-the-agent-more-folders).

### Provider (provedor) {#provider}

O tipo de um agente, como Claude Code ou Codex. Um provedor de login é outra coisa: um serviço, como o GitHub, cuja conta você usa para fazer login em um Hub. Consulte a [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) e [Provedores de login](/docs/self-hosting/sign-in-providers/).

### PTY {#pty}

Um pseudoterminal, a parte do sistema operacional que permite que um programa como o LeapMux rode um shell real. Cada aba de terminal usa um. Consulte [Terminais](/docs/workspace/terminals/).

## Q {#q}

### Quake terminal (terminal Quake) {#quake-terminal}

Um shell que você abre e fecha sobre qualquer aba com ``⌃` `` / ``Ctrl+` ``. Todas as abas que trabalham na mesma pasta de uma máquina compartilham um único terminal Quake. Consulte [Terminais](/docs/workspace/terminals/#quake-terminal).

## R {#r}

### Random delay (atraso aleatório) {#random-delay}

Uma janela opcional após o horário programado de um evento de [automação](#automation), durante a qual o LeapMux escolhe um momento aleatório para iniciar cada execução. Consulte [Distribuir execuções com Start (atraso aleatório)](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay).

### Registration key (chave de registro) {#registration-key}

Uma chave que permite que uma única máquina ingresse em um Hub sem aprovação no navegador. Ela se destina a scripts, funciona uma única vez e é válida por {{< duration registration-key-ttl >}}. Consulte [Registrar a partir de um script](/docs/self-hosting/managing-workers/#register-from-a-script).

### Role (função) {#role}

Um papel que você define para agentes, como “Reviewer” (revisor), na sua conta ou em `.leapmux/conf/roles.yaml` dentro de um repositório. Uma função reúne instruções, uma descrição opcional **When to use it** e uma lista ordenada de agentes (programa, modelo, nível de esforço, permissões, opções, máquinas e sistemas operacionais). Funções da conta também têm memória compartilhada no nível de função; funções de repositório não têm. Consulte [Dar uma função a um agente](/docs/workspace/shared-memory/#give-an-agent-a-role).

### Run (execução) {#run}

Uma execução de uma [automação](#automation), incluindo a aba de agente principal dela, todas as abas filhas que ela abre no mesmo Worker e a worktree temporária ou a pasta Scratch que ela cria. Consulte [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/).

## S {#s}

### Scratch folder (pasta Scratch) {#scratch-folder}

Uma pasta nova que o LeapMux cria para um experimento fora de um repositório. Os arquivos dela permanecem na máquina depois que você fecha a aba, até que você opte por excluir a pasta. Consulte [Iniciar um agente](/docs/agents/start-an-agent/#work-without-a-project).

### Scroll rail (trilho de rolagem) {#scroll-rail}

A borda direita de um chat longo, com pequenas marcas para os [pontos de referência](#landmark). Consulte [Encontrar um ponto em um chat longo](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail).

### Service (serviço) {#service}

Um programa que o sistema operacional inicia automaticamente, quando você faz login ou quando o computador é ligado. O LeapMux pode rodar como um serviço. Consulte [Rodar como serviço](/docs/self-hosting/services/).

### Session (sessão) {#session}

A conversa salva de um agente. Ela permanece na máquina do agente, e você pode continuá-la após uma reinicialização. Consulte [Reiniciar, retomar e bifurcar](/docs/agents/restart-and-fork/).

No caso da sua conta, uma sessão é o login de um navegador ou do LeapMux Desktop em um computador. Consulte [Encerrar a sessão de outro dispositivo](/docs/preferences/account/#sign-out-another-device).

### Shared memory (memória compartilhada) {#shared-memory}

Os fatos e as instruções que todos os seus agentes leem, qualquer que seja o fornecedor deles. Cada fato é uma entrada. Cada uma das suas máquinas contém a memória completa. Consulte [Memória compartilhada e funções](/docs/workspace/shared-memory/).

### Side chat (chat paralelo) {#side-chat}

Uma pergunta a um agente que fica fora da conversa dele, com a resposta e as perguntas de acompanhamento. Consulte [Perguntar em um chat paralelo](/docs/agents/side-chats/).

### Snapshot {#snapshot}

Um estado salvo em um determinado momento. No caso das worktrees, é o resultado combinado de vários branches que você quer testar: consulte [Verificar o trabalho paralelo antes do merge](/docs/guides/verify-parallel-work/). No caso de uma aba de navegador, é a descrição em texto da página que um agente lê: consulte [Permitir que um agente use o navegador](/docs/cli/agent-browser/).

### Solo mode (modo Solo) {#solo-mode}

A forma de rodar o LeapMux para uma única pessoa, com o Hub e um Worker juntos em um único programa, em um único computador. Tanto o LeapMux Desktop quanto o `leapmux up` podem fazer isso. Consulte [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/).

### SSH bridge (ponte SSH) {#ssh-bridge}

A conexão pela qual uma máquina que você adicionou por SSH alcança o Hub. Ela passa por dentro da conexão SSH; portanto, a máquina não precisa de uma conexão própria com o Hub. Consulte [Opções de SSH e chaves de host](/docs/machines/ssh-options/#transport).

### SSH host (host SSH) {#ssh-host}

Uma máquina que o LeapMux acessa por SSH. O LeapMux instala automaticamente o próprio Worker nela. Consulte [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/).

### Start screen (tela inicial) {#start-screen}

A primeira tela do LeapMux Desktop, na qual você escolhe **Solo** ou **Distributed**. Consulte [Instalar o LeapMux](/docs/getting-started/installation/).

### Steer (orientar) {#steer}

Enviar uma mensagem para o turno em andamento de um agente, para que ele a leia antes do fim do turno. Consulte [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/).

### Subagent (subagente) {#subagent}

Um auxiliar que um agente inicia por conta própria para uma parte do trabalho dele. O subagente roda dentro do agente. Você pode ler o chat do subagente e, com alguns agentes, também enviar uma mensagem a ele. Consulte [Conversar com um agente](/docs/agents/chat/#follow-goals-to-dos-and-subagents).

## T {#t}

### Tab (aba) {#tab}

Um item em um tile, de um destes dez tipos: agente, terminal, navegador, arquivo, imagem, artefato, grupo de artefatos, Artifacts Library (biblioteca de artefatos), Usage (uso) ou Side Chats (chats paralelos). Consulte [Abas](/docs/workspace/tabs/).

### Tile {#tile}

Uma área da janela, com a própria barra de abas. O tile mostra uma aba por vez. Você pode dividir um tile em dois tiles ou em uma [grade](#grid). Consulte [Tiles e janelas flutuantes](/docs/workspace/layout/).

### Trust on first use (confiança no primeiro uso) {#trust-on-first-use}

A regra segundo a qual o seu dispositivo confia na chave de uma máquina na primeira conexão e recusa uma chave diferente depois disso. Ela é frequentemente abreviada como TOFU. O LeapMux a usa para os Workers, e o SSH a usa para os hosts SSH. Consulte [Suas máquinas (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed).

### Tunnel (túnel) {#tunnel}

Uma conexão que permite que um programa no seu computador acesse um serviço de rede em outra máquina, como um banco de dados ou um servidor de desenvolvimento. Consulte [Acessar um serviço em outra máquina](/docs/machines/tunnels/).

### Turn (turno) {#turn}

O trabalho de um agente, da sua mensagem até a última resposta dele. Consulte [Conversar com um agente](/docs/agents/chat/).

## W {#w}

### Worker {#worker}

O programa que roda os seus agentes e terminais em uma máquina. Ele mantém os chats e lê os arquivos dessa máquina. Consulte [Suas máquinas (Workers)](/docs/machines/workers/).

### Working folder (pasta de trabalho) {#working-folder}

A pasta em que um agente ou um terminal trabalha. Cada aba tem a própria pasta, portanto um único workspace pode usar várias. Consulte [Abrir uma aba](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).

### Workspace {#workspace}

Um conjunto de abas de um mesmo trabalho, com título e layout próprios. As abas dele podem usar qualquer pasta em qualquer uma das suas máquinas. Os seus Workers guardam o título dele, e o Hub não consegue lê-lo. Seus workspaces têm a mesma aparência em cada dispositivo em que você faz login. Consulte [Workspaces](/docs/workspace/workspaces/).

### Worktree {#worktree}

Um segundo diretório de trabalho do mesmo repositório Git, com o próprio branch. Com uma worktree para cada agente, vários agentes podem alterar o mesmo projeto sem alterar os arquivos uns dos outros. Consulte [Worktrees e branches](/docs/workspace/worktrees-and-branches/).
