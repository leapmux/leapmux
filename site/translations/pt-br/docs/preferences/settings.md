---
title: "Preferências"
description: "Veja o que faz cada configuração em Preferences no LeapMux, o valor padrão e se a configuração vale para a conta ou para um só dispositivo."
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

Em **Preferences**, você encontra todas as configurações pessoais do LeapMux. Esta página explica como mudar uma configuração e depois lista cada uma com o valor padrão.

## Abrir Preferences e encontrar uma configuração {#open-preferences-and-find-a-setting}

1. Pressione `⌘,` / `Ctrl+,`. Você também pode clicar no botão **Menu** (☰), no canto superior esquerdo, e escolher **Preferences…**.
2. Escolha uma categoria à esquerda. Para pesquisar em todas as categorias, pressione `/` e digite uma palavra, como `font`.
3. Mude a configuração. O LeapMux aplica a alteração imediatamente. Um formulário com um botão próprio, como **Save Profile**, espera até você clicar nesse botão.

{{< screenshot src="preferences-dialog" alt="Aba Preferences com a caixa de pesquisa e a lista de categorias à esquerda e as configurações de Appearance à direita. Cada configuração tem um menu Account default ao lado do nome." caption="O menu ao lado de cada configuração mostra onde o valor se aplica." >}}

A aba **Preferences** pertence à janela atual. Ela continua disponível mesmo quando nenhum Worker está online. Para usar a janela inteira, clique em **Maximize Preferences**. Em seguida, clique em **Show Beside Workspace** para ver o efeito de uma configuração ao lado do seu trabalho. No celular, a aba Preferences ocupa a tela inteira.

## Usar um valor em todos os lugares ou outro valor neste dispositivo {#use-one-value-everywhere-or-another-value-on-this-device}

O LeapMux armazena a maioria das configurações em um de dois lugares. As tabelas abaixo mostram o lugar na coluna “Aplica-se a”.

- **Conta:** O LeapMux salva o valor na sua conta. Esse valor se aplica a todos os navegadores e a todos os aplicativos para desktop em que você faz login.
- **Este dispositivo:** O LeapMux salva o valor neste navegador ou nesta instalação do LeapMux Desktop. Nenhum outro dispositivo o vê.

As duas últimas configurações em [Uso (Usage)](#usage) são diferentes. O LeapMux as armazena nas suas máquinas, embora a aba Preferences mostre **This device** ao lado delas.

Você também pode dar a uma configuração da conta um valor diferente em um dispositivo:

1. Clique em **Account default** ao lado da configuração.
2. Escolha **Override on This Device**.
3. Mude o valor.

A configuração agora mostra **Overridden on this device**. Para usar novamente o valor da sua conta, clique em **Reset** abaixo da configuração.

As categorias **Account**, **Apps**, **Agents**, **Memory** e **Keyboard Shortcuts** sempre se aplicam à conta inteira. Não é possível definir valores diferentes para elas em um único dispositivo.

Quando você exclui os dados do site em um navegador, também exclui os valores desse dispositivo. Os valores da sua conta permanecem.

## Conta e aplicativos (Account, Apps) {#account-and-apps}

**Account** contém o seu perfil, o endereço de e-mail, a senha e as chaves de acesso. **Apps** lista os programas que podem usar a sua conta. A página [Conta e aplicativos conectados](/docs/preferences/account/) explica as duas categorias.

## Aparência (Appearance) {#appearance}

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Theme** | Conta | **Default**, **System** | Define as cores do aplicativo e se ele é claro, escuro ou segue o seu sistema. |
| **Terminal theme** | Conta | **Default (Dimidium)**, **Dark** | Define as cores dos terminais. **Match UI** segue o tema do aplicativo. |
| **Syntax theme** | Conta | **Match UI** | Define as cores do código em chats, diffs e arquivos. |
| **Diff view** | Conta | **Unified** | Mostra um diff em uma coluna (**Unified**) ou em duas colunas (**Side by side**), em um chat e em uma aba de arquivo que você abre. Uma aba de arquivo que já está aberta mantém o layout. |
| **Compact indentation** | Conta | Desativada | Recua cada nível das árvores das barras laterais em 8 pixels, em vez de 16, para que os títulos longos tenham mais espaço. |
| **Custom UI fonts** | Conta | Desativada | Usa as suas próprias fontes no aplicativo. |
| **UI font stack** | Conta | Vazia | Lista essas fontes. Aparece quando **Custom UI fonts** está ativada. |
| **Custom monospace fonts** | Conta | Desativada | Usa as suas próprias fontes em terminais e código. |
| **Monospace font stack** | Conta | Vazia | Lista essas fontes. Aparece quando **Custom monospace fonts** está ativada. |

O LeapMux usa a primeira fonte de uma lista que existir no seu dispositivo. Arraste uma fonte para mudar a posição dela na lista e clique duas vezes em uma fonte para editar o nome dela. Uma lista pode conter até 32 fontes.

Depois das suas fontes monoespaçadas, o LeapMux tenta usar a fonte **Hack NF**, que vem incluída nele. Por isso, os ícones de uma Nerd Font aparecem corretamente sem que você precise configurar nada.

## Notificações (Notifications) {#notifications}

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Turn-end sound** | Conta | **Ding dong** | Reproduz um som quando um agente termina um turno, espera a sua resposta ou é encerrado. |
| **Turn-end volume** | Conta | 100% | Define o volume desse som. |
| **Desktop notifications** | Este dispositivo | Desativada | Mostra notificações do seu sistema operacional. O LeapMux pede a permissão quando você ativa essa configuração. |
| **Web Push** | Este dispositivo (por Worker) | Desativada | Envia notificações push criptografadas para o navegador diretamente de cada Worker inscrito enquanto o LeapMux está fechado. |
| **Messaging channels** | Conta | Nenhum | Conecta bots do Slack, do Discord ou do Telegram para receber alertas e responder remotamente a solicitações de aprovação e perguntas que não pedem segredos. |

O LeapMux não reproduz o som todas as vezes:

- Somente a janela que você usou por último o reproduz. Os seus outros dispositivos ficam em silêncio.
- O LeapMux o reproduz no máximo uma vez por minuto.
- Um turno em que o agente não usou nenhuma ferramenta não emite som. Um subagente ou uma aba silenciada não emite som. Uma aba delegada não emite som ao fim do turno e emite som apenas quando uma pergunta ou aprovação pendente é encaminhada a você porque a aba pai dela para ou permanece ociosa (consulte [Notificações de abas](/docs/workspace/tabs/#tab-notifications)).

Com **Desktop notifications** ativada, dois eventos geram uma notificação:

- Um alerta de terminal (OSC 9, 777 ou 99) mostra uma notificação quando esse terminal não está na tela e o modo de notificação dele é **Normal**. O sinal sonoro de um terminal (bell) não mostra.
- O comando `leapmux notify` mostra uma notificação enquanto a janela do LeapMux está oculta, a menos que a aba de origem esteja em **Muted**.

Com **Desktop notifications** desativada, o LeapMux mostra essas mensagens na própria janela.

Com **Web Push** ativada para um Worker, esse Worker envia notificações push criptografadas conforme a RFC 8291 diretamente ao serviço de push do seu navegador sempre que ocorre uma solicitação de aprovação, uma pergunta, uma automação com falha, um erro de turno ou um comando `leapmux notify`, mesmo quando o LeapMux está fechado nesse dispositivo. Clicar em uma notificação push dá foco à aba exata do LeapMux ou a abre. Inscreva-se ou cancele a inscrição por Worker em **Preferences → Notifications**, ou gerencie as inscrições com `leapmux notification push list`, `test` e `remove`.

Com **Messaging channels**, os seus Workers compartilham a configuração selada dos canais em toda a sua conta. Clique em **Add Channel…** para conectar o Slack (Socket Mode com tokens `xoxb-` e `xapp-`), o Discord (token de bot do Gateway) ou o Telegram (token de bot com long polling e ID do chat), escolha quais eventos são encaminhados ao canal e liste os IDs de usuário da plataforma autorizados a aprovar ou recusar solicitações de aprovação. Um único Worker online mantém a concessão (lease) ativa de escuta no Hub para cada canal por vez, usando o seu **Preferred listener Worker** opcional quando esse Worker está online e fazendo failover automaticamente quando ele se desconecta. Solicitações que pedem um segredo enviam apenas um link, sem botões para aprovar ou recusar. Gerencie os canais no aplicativo ou com `leapmux notification channel list`, `create`, `update`, `test` e `delete`.

{{< screenshot src="preferences-notifications" alt="Painel Notifications em Preferences mostrando Turn-end sound, Desktop notifications, inscrições de Web Push por Worker e Messaging channels para toda a conta" caption="Configure inscrições de Web Push por Worker e canais de mensagens do Slack, do Discord ou do Telegram para toda a conta." >}}

## Chat e composer (Chat & Composer) {#chat--composer}

O composer é a caixa de mensagem abaixo de um chat.

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Expand agent thoughts** | Conta | Ativada | Mostra o raciocínio de um agente expandido em vez de recolhido. |
| **Show hidden messages** | Conta | Desativada | Mostra as mensagens internas que o LeapMux normalmente oculta. |
| **Enter key behavior** | Este dispositivo | `⌘Enter` / `Ctrl+Enter` envia | Escolhe a tecla que envia uma mensagem. |
| **Send and steer** | Conta | Ativada | Envia uma mensagem para o turno em andamento, e não para a fila. |
| **Composer status bar** | Conta | Ativada | Mostra o branch, o modelo, o nível de esforço e o modo abaixo do composer. |

A página [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/#send-a-message) mostra o que cada tecla faz em cada opção.

Você também pode mudar essas configurações onde as usa:

- **Expand Agent Thoughts** e **Show Hidden Messages** ficam na barra de abas. Clique na seta ao lado dos botões de nova aba (**More Options**) e procure em **Advanced**.
- As outras três ficam no menu **+** do composer. Ali, **Enter key behavior** é **Send with ⌘⏎** no macOS e **Send with Ctrl+⏎** no Windows e no Linux, e **Composer status bar** é **Show Status Bar**.

## Agentes (Agents) {#agents}

Esta categoria define o agente, o modelo, o nível de esforço e as permissões padrão para novos agentes e verifica se cada agente de programação consegue iniciar nas suas máquinas.

{{< screenshot src="preferences-agents" alt="Painel Agents em Preferences mostrando Launch defaults na parte superior, com linhas para New agent tabs, Agents that an agent opens e New automations, seguido por Agents on your Workers com uma máquina online e uma máquina offline" caption="Defina os padrões de inicialização na parte superior e expanda uma máquina online abaixo para verificar os agentes instalados nela." >}}

### Padrões de inicialização {#launch-defaults}

**Launch defaults** define o agente, o modelo, o nível de esforço e as permissões iniciais para novos agentes em todas as suas máquinas. Suas máquinas armazenam esses valores no armazenamento compartilhado da conta; por isso, uma máquina precisa estar online para alterá-los. Consulte [Padrões de inicialização](/docs/agents/permissions/#launch-defaults).

| Configuração | Padrão | O que faz |
| --- | --- | --- |
| **New agent tabs** | Permissões **Smart** | Define o agente, o modelo, o nível de esforço e as permissões padrão dos agentes que você abre pelo launcher ou com `leapmux agent open`. |
| **Agents that an agent opens** | Permissões **Smart** | Define os padrões dos agentes filhos e revisores que outro agente abre. |
| **New automations** | Permissões **Smart** | Pré-preenche o agente, o modelo, o nível de esforço e as permissões no formulário **New Automation**. As automações existentes não mudam. |

Cada linha oferece um seletor opcional de agente e modelo, um controle opcional de nível de esforço (ativado depois que um agente é escolhido) e permissões **Agent’s Default**, **Smart** ou **Bypass**. Quando duas ou mais máquinas estão online, **Models from** permite inspecionar modelos de outra máquina. Programas sem um modo **Smart** começam no próprio padrão quando **Smart** está selecionado.

### Agentes nos seus Workers {#agents-on-your-workers}

- Expanda uma máquina online para verificar os agentes instalados nela ou clique em **Check All** para verificar todas as máquinas online.
- Cada linha de agente mostra se ele está pronto, bem como a versão, o alias do shell ou os caminhos dos executáveis, o estado de login, as variáveis de ambiente relevantes, os modelos disponíveis e uma dica quando algo o bloqueia.
- Se um agente exigir que você faça login, clique em **Run in Terminal** ao lado do comando do agente para abrir o programa nesse Worker. O terminal abre em uma janela flutuante ao lado de Preferências, e o status é verificado novamente de forma automática quando o comando termina.
- Clique em **Check Again** em uma máquina ou em um agente para executar a verificação novamente, ou em **Copy Report** para copiar um relatório com dados sensíveis ocultados, sem o nome da máquina.

Uma verificação inicia o programa de cada agente e o encerra em seguida, sem enviar nenhuma mensagem a um modelo. A verificação do Hermes pode iniciar o gateway dele, que permanece em execução depois disso.

## Memória (Memory) {#memory}

Estas configurações controlam a [memória compartilhada](/docs/workspace/shared-memory/) dos seus agentes. Elas ficam nas suas máquinas; por isso, uma máquina precisa estar online para que você possa alterá-las. Elas se aplicam à conta inteira.

| Configuração | Padrão | O que faz |
| --- | --- | --- |
| **Shared memory** | Desativada | Dá uma única memória aos agentes no LeapMux. Quando ela está ativada, o Claude Code, o Codex e o Muse Code são iniciados no LeapMux sem a memória nativa deles. |
| **Agent memories** | | Importa as anotações que os programas de agentes mantêm nas suas máquinas ou um arquivo exportado. |
| **Where LeapMux keeps it** | | Mostra cada máquina e se a cópia dela está atualizada. |
| **Entries** | | Abre a memória. |

## Pesquisa (Search) {#search}

Estes controles gerenciam os [índices de pesquisa](/docs/workspace/search/) locais em cada um dos seus Workers. Cada Worker armazena os próprios arquivos de índice descartáveis e aplica as próprias cotas.

| Controle | Padrão | O que faz |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | Define o limite máximo de disco para chats e artefatos indexados nesse Worker. |
| **Code (MiB)** | 1.024 MiB | Define o limite máximo de disco para raízes de código de workspaces indexadas nesse Worker. |
| **Save Quotas** | | Aplica os limites de disco atualizados nesse Worker. |
| **Pause Indexing** / **Resume Indexing** | Em execução | Pausa ou retoma a indexação em segundo plano nesse Worker. As exclusões continuam removendo dados do índice enquanto a indexação está pausada. |
| **Rebuild Index** | | Reconstrói os índices de documentos e de código do Worker a partir dos dados de origem. |
| **Forget** | | Remove uma raiz de código indexada e exclui as entradas de código em cache dela nesse Worker. |
| **Clear Search Data…** | | Pede confirmação e, em seguida, exclui todos os dados de pesquisa indexados nesse Worker. |

## Ferramentas de desenvolvedor (Developer Tools) {#developer-tools}

Esta categoria instala duas coisas em cada uma das suas máquinas:

- **Terminal:** o comando `leapmux` e o preenchimento automático do shell, para os seus próprios terminais. Os terminais no LeapMux têm o comando mesmo sem essa opção.
- **Coding agents:** as [Agent Skills](/docs/cli/agent-skills/), que ensinam os seus agentes a usar o LeapMux. Elas funcionam nas abas do LeapMux e nos seus próprios terminais.

A opção **Show setup reminders** vem ativada por padrão na sua conta. O LeapMux mostra um banner quando é preciso instalar ou reparar as ferramentas em uma máquina conectada. Clique no × do banner para pausar ou desativar os lembretes.

Quando você escolhe **Review…** ou confirma que quer fechar o lembrete, o banner atual também se fecha nos outros navegadores e aplicativos para desktop conectados à mesma conta. As configurações desses dispositivos permanecem inalteradas. A cada nova sessão, o LeapMux verifica novamente se há lembretes.

- **Remind Me Later** oculta o banner neste dispositivo por 24 horas, mesmo que você recarregue a página ou reinicie o aplicativo. A opção permanece inalterada.
- **Turn Off on This Device** afeta apenas este dispositivo.
- **Turn Off for Account** altera o valor padrão da conta e remove a configuração específica deste dispositivo. Os outros dispositivos mantêm as próprias configurações de lembretes.

Se você desativar os lembretes, ative **Show setup reminders** novamente para voltar a recebê-los.

Expanda um Worker conectado. Para revisar as alterações nessa máquina, clique em **Run in Terminal** ao lado de `leapmux setup`. O terminal abre em uma janela flutuante ao lado de Preferências, e o status é verificado novamente de forma automática quando o comando termina.

Um ponto ao lado de **Developer Tools** significa que algo em uma máquina precisa de um reparo. Abra a categoria para ver o que é. A página [Configurar as ferramentas de desenvolvedor](/docs/cli/developer-tools/) explica a configuração e os reparos.

## Terminal {#terminal}

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Terminal font size** | Conta | 14 px | Define o tamanho do texto de todos os terminais, de 6 a 100 px. |
| **Terminal background opacity** | Conta | 0,9 | Define a opacidade do fundo, de 0,05 a 1. O texto permanece opaco. |
| **See-through terminals** | Conta | Ativada | Mostra, através das abas de terminal, as janelas e o papel de parede atrás do LeapMux. Somente no LeapMux Desktop. |
| **Quake terminal position** | Conta | **Top** | Define a borda a partir da qual o terminal Quake é aberto. |
| **Quake terminal size** | Conta | 65% | Define o quanto da área central o terminal Quake cobre, de 20% a 100%. |
| **Quake terminal animation** | Conta | 200 ms | Define quanto tempo ele leva para abrir ou fechar, de 0 a 2.000 ms. |
| **Terminal renderer** | Este dispositivo | **Auto** | Escolhe como o aplicativo desenha o texto do terminal: com o processador gráfico (**WebGL**) ou como texto da página (**DOM**). |

Com **See-through terminals** ativada, **Terminal background opacity** define o quanto você vê através de uma aba de terminal. Reduza o valor para ver mais ou defina-o como 1 para deixar o fundo opaco. As cores de fundo que um programa aplica ao próprio texto, como em uma linha de status ou em um diff, permanecem opacas. Um navegador da web não consegue mostrar o que está atrás da própria janela; por isso, a configuração aparece somente no LeapMux Desktop. No Linux, ela aparece com o Wayland. Com o X11, ela aparece somente se um gerenciador de composição já estiver em execução quando o LeapMux Desktop for iniciado. Um gerenciador de composição é o programa que combina as janelas em uma única imagem.

O [terminal Quake](/docs/workspace/terminals/) é o shell que você abre e fecha sobre qualquer aba com ``⌃` `` / ``Ctrl+` ``. Ele abre sem animação quando a redução de movimento está ativada no seu sistema.

**Auto** usa WebGL, exceto no LeapMux Desktop no Linux, onde usa DOM. Uma alteração se aplica a um terminal quando ele é aberto; por isso, recarregue a página para mudar os terminais abertos.

## Aplicativo para desktop (Desktop) {#desktop}

Esta categoria aparece somente no LeapMux Desktop.

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Menu bar icon** (macOS), **Tray icon** (Windows e Linux) | Conta | Desativada | Mostra um ícone e mantém o LeapMux disponível quando nenhuma janela está aberta. |
| **When you close the window** | Conta | **Hide to the menu bar** ou **Hide to the tray** | Oculta a janela ou encerra o LeapMux. Aparece quando o ícone está ativado. |
| **When you minimize the window** | Conta | **Keep in the Dock** ou **Keep in the taskbar** | Escolhe para onde a janela vai. Aparece quando o ícone está ativado. |
| **Start at login** | Conta | Desativada | Inicia o LeapMux quando você faz login no computador. |
| **Window at login** | Conta | **Show the window** | Mostra ou oculta a janela nessa inicialização. Sem o ícone, uma janela oculta começa minimizada. Aparece quando **Start at login** está ativada. |
| **Run local Worker on this device** | Este dispositivo | Desativada | Roda agentes e terminais neste computador enquanto você usa um Hub remoto. Aparece somente no modo Distributed. |
| **Let agents on your other machines use this computer** | Este dispositivo | Ativada | Permite que os agentes e os terminais nas suas outras máquinas usem o Worker local deste computador. Aparece somente no modo Distributed. |
| **Interactive SSH authentication** | Este dispositivo | Ativada | Permite que o LeapMux peça frases secretas, senhas e chaves de segurança. |

{{< callout type="warning" >}}
Enquanto o ícone está desativado, fechar a janela encerra o LeapMux. Com isso, os agentes e os terminais que o LeapMux Desktop roda neste computador param. Consulte [O que para e o que continua em execução](/docs/machines/keep-agents-running/).
{{< /callout >}}

### Rodar agentes neste computador enquanto você usa um Hub remoto {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Um Worker é o programa que roda os seus agentes e terminais em uma máquina. No modo Distributed, o LeapMux Desktop se conecta a um Hub em outra máquina e não roda agentes por conta própria. Para usar também este computador:

1. Abra **Preferences → Desktop**.
2. Ative **Run local Worker on this device**. Antes disso, o LeapMux pode pedir que você [comprove a sua identidade](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
3. No macOS, se o Worker local precisar de acesso a pastas protegidas, clique em **Open Settings** e [conceda Acesso Total ao Disco (Full Disk Access)](/docs/getting-started/operating-system-permissions/#full-disk-access) ao **LeapMux Desktop**. Depois, encerre o LeapMux Desktop e abra-o novamente.

O status ao lado da opção mostra quando o Worker está conectado. A partir daí, este computador aparece na seção **Workers** da barra lateral.

O Worker local para quando você desativa a opção, faz logout do LeapMux, muda o modo ou encerra o LeapMux Desktop. O LeapMux pergunta antes quando um agente ou um terminal ainda está em execução ou quando um [chat paralelo](/docs/agents/side-chats/) ainda está respondendo. **Stop Worker…**, no menu do Worker, também desativa a opção.

Enquanto o Worker local está em execução, os agentes e os terminais nas suas outras máquinas também podem usar este computador. Eles podem ler os seus arquivos nele, abrir terminais e iniciar agentes. Para recusá-los, desative **Let agents on your other machines use this computer**. A alteração é aplicada imediatamente, e os agentes neste computador continuam em execução. Você também pode mudar essa configuração antes de ativar o Worker local. A seção [Recusar comandos dos seus outros Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) lista o que a configuração não impede.

### Escolher por quanto tempo o LeapMux mantém uma chave SSH desbloqueada {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

Estas configurações pertencem a **Interactive SSH authentication**. Elas se aplicam quando você [adiciona uma máquina por SSH](/docs/machines/ssh-hosts/) a partir deste computador.

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Idle timeout** | Este dispositivo | 4 horas | Bloqueia uma chave que nenhuma máquina conectada usou durante esse tempo. Você pode escolher 15 minutos, 1 hora, 4 horas ou até você encerrar o LeapMux. |
| **Maximum key lifetime** | Este dispositivo | 12 horas | Bloqueia uma chave depois desse tempo, mesmo quando uma máquina a usa. Você pode escolher 4, 8 ou 12 horas ou até você encerrar o LeapMux. |
| **Lock on sleep or screen lock** | Este dispositivo | Desativada | Bloqueia todas as chaves quando o computador é suspenso ou a tela dele é bloqueada. |

As mesmas regras se aplicam a uma senha que você digitou. Uma máquina conectada permanece conectada quando a chave dela é bloqueada, e o LeapMux pede novamente a frase secreta ou a senha na próxima conexão.

**Lock Now** bloqueia todas as chaves imediatamente. Esse botão não exclui uma senha que você salvou no repositório de senhas do seu sistema operacional.

As caixas de diálogo em que o LeapMux pede uma frase secreta ou uma senha exigem o OpenSSH 8.5 ou mais recente. **Diagnostics** mostra a versão que o LeapMux encontrou.

## Arquivos e aplicativos (Files & Applications) {#files--applications}

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Preferred application** | Este dispositivo | Vazia | Define o editor ou o gerenciador de arquivos que abre as suas pastas. Somente no LeapMux Desktop. |
| **Reveal after download** | Este dispositivo | Ativada | Mostra um arquivo baixado no seu gerenciador de arquivos. Somente no LeapMux Desktop. |
| **Hidden files in directory picker** | Conta | Ativada | Mostra os arquivos que começam com um ponto quando você escolhe uma pasta. |
| **Confirm before opening untrusted links** | Conta | Ativada | Pede confirmação antes de abrir links cujo texto não corresponde ao endereço ou que usam `http` sem criptografia. Esquemas diferentes de `http(s)` continuam bloqueados. |
| **Trusted link domains** | Conta | Domínios comuns de desenvolvimento | Abre diretamente sem perguntar links `https` para os domínios listados. Curingas (`*.example.com`) correspondem apenas a subdomínios. Use **Reset to Defaults** para restaurar a lista inicial ou **Clear List** para perguntar em todo link não confiável. |

### Abrir uma pasta no seu editor {#open-a-folder-in-your-editor}

1. Clique em **Open In…** na barra de título.
2. Escolha um aplicativo. O LeapMux abre a pasta da aba atual nele e memoriza a sua escolha como **Preferred application**.

A partir de agora, o botão mostra o nome desse aplicativo. Clique nele ou pressione `⇧⌘E` / `Ctrl+Shift+E` para abrir a pasta da aba atual.

- Para usar outro aplicativo, clique na seta ao lado do botão e escolha um.
- Depois de instalar um aplicativo, clique em **Refresh App List** no mesmo menu.
- Se você pressionar o atalho antes de escolher um aplicativo, o LeapMux usa o primeiro editor que encontrar.
- O campo **Preferred application** recebe um ID, como `vscode`.

A aba precisa rodar neste computador. O LeapMux Desktop não pode abrir uma pasta de outra máquina.

## Uso (Usage) {#usage}

Estas configurações controlam a seção **Usage** da barra lateral e a aba Usage. A página [Uso e limites](/docs/agents/usage/) explica os números.

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | Este dispositivo | Ativada | Mostra a seção **Usage** na barra lateral. |
| **Quota pace mode** | Este dispositivo | **Workday (Mon–Fri)** | Compara o seu uso de um limite com um ritmo uniforme nos dias úteis ou em todos os dias. |
| **Redact account identifiers** | Este dispositivo | Desativada | Oculta e-mails, organizações e nomes de pastas nas visualizações e exportações de Usage. |
| **Worker history retention & local CLI scanning** | Uma máquina | 92 dias, sem leitura | Define por quanto tempo uma máquina mantém o histórico de uso e quais históricos de agentes ela lê. |
| **Model pricing overrides** | As suas máquinas online | Nenhum | Define o seu próprio preço para um modelo, em USD por milhão de tokens, ou usa o preço de outro modelo. |

Para mudar as configurações do histórico de uma máquina:

1. Escolha a máquina.
2. Digite o número de dias. `0` mantém o histórico sem limite.
3. Selecione os agentes cujo próprio histórico o LeapMux pode ler. Com isso, ele também conta o trabalho que você fez fora do LeapMux.
4. Clique em **Save Worker** ou, para usar os mesmos valores em todos os lugares, em **Apply to All Online Workers**.

Uma máquina que está offline não recebe a alteração. O LeapMux informa quais máquinas ignorou.

## Atalhos de teclado (Keyboard Shortcuts) {#keyboard-shortcuts}

Esta categoria muda as teclas dos comandos no LeapMux. Para ver os valores padrão e as etapas, consulte [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/).

## Avançado (Advanced) {#advanced}

| Configuração | Aplica-se a | Padrão | O que faz |
| --- | --- | --- | --- |
| **Debug logging** | Conta | Desativada | Grava mensagens detalhadas no console do navegador ou do LeapMux Desktop. |
| **When you log out** | Este dispositivo | **Ask** | Quando você faz logout, mantém ou exclui os dados da sua conta neste dispositivo, como mensagens não enviadas e abas fechadas, ou pergunta a você todas as vezes. |
| **Trusted Worker keys** | Este dispositivo | Vazia | Lista as máquinas em cujas chaves este dispositivo confia, com o valor SHA-256 de cada chave. |
| **Reset all browser overrides** | Este dispositivo | Nenhum | Remove os valores que você definiu só para este dispositivo e redefine as configurações deste navegador ou aplicativo para os valores padrão. |

**When you log out** aparece somente onde você faz login e, portanto, não aparece no LeapMux Desktop no modo Solo. A caixa de seleção **Don't ask again**, na caixa de diálogo **Log Out**, também muda essa configuração. A página [Criptografia e dados](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) lista o que o LeapMux exclui e o que permanece.

Remova uma chave de **Trusted Worker keys** somente quando você souber por que ela mudou. Consulte [Suas máquinas (Workers)](/docs/machines/workers/).

**Reset Overrides** não muda estes valores:

- Os valores da sua conta
- As suas chaves confiáveis
- **Run local Worker on this device**, **Let agents on your other machines use this computer** e **Interactive SSH authentication** no LeapMux Desktop
- Os valores que o LeapMux armazena nas suas máquinas

## Administração (Administration) {#administration}

As categorias de **Administration** mudam o Hub, que é a parte do LeapMux que funciona como servidor, para todas as pessoas que o usam. Somente um administrador as vê.

- **LeapMux Desktop no modo Solo:** Você é o administrador, e as categorias estão sempre desbloqueadas.
- **Um navegador da web ou um Hub em outra máquina:** Clique em **Unlock Administration…** e confirme a sua identidade. O LeapMux bloqueia as categorias novamente quando essa confirmação expira. Com o `leapmux up`, você é o administrador.

A categoria de que você precisa depende da sua tarefa:

- Para abrir o LeapMux no seu celular, você precisa somente de **Network Access**. Consulte [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/).
- Para todas as outras categorias, consulte [Configuração](/docs/self-hosting/configuration/).

## Mudar uma configuração a partir de um script {#change-a-setting-from-a-script}

`leapmux settings list` mostra as configurações da sua conta. `leapmux settings set <key> <value>` muda uma delas. A [referência de comandos](/docs/reference/commands/auth-and-session/) lista esses comandos. Uma configuração que se aplica a este dispositivo não tem um comando.
