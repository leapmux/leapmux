---
title: "Permissões do sistema operacional"
description: "Veja qual programa precisa de acesso aos arquivos e à área de trabalho no macOS, Linux ou Windows e como conceder acesso a um serviço em segundo plano."
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

Conceda as permissões no computador que roda seus agentes. Um computador que apenas exibe um workspace remoto não precisa de nenhuma dessas permissões.

| Sistema | Arquivos | Computer Use, se você o ativar | Serviço em segundo plano |
| --- | --- | --- | --- |
| [macOS](#macos) | Acesso Total ao Disco (Full Disk Access) para o programa que roda o Worker | Permissão para o LeapMux Computer Use gravar a tela e controlar todos os aplicativos | Conceda ao LeapMux Service acesso aos arquivos antes de depender da inicialização com o sistema. |
| [Linux](#linux) | A conta precisa de acesso aos arquivos. | Apenas a área de trabalho física do X11 precisa de acesso ao teclado. | A inicialização no login usa a sua conta. Se o serviço for iniciar com o sistema, a instalação exige `sudo`. |
| [Windows](#windows) | Em geral, nenhuma permissão adicional | Use uma área de trabalho em que você tenha feito login. Em geral, nenhuma permissão adicional é necessária. | A inicialização no login usa a sua área de trabalho. A inicialização com o sistema exige uma senha e não dá acesso à área de trabalho. |

Um Hub sem Worker não roda agentes. Ele não precisa de acesso aos arquivos nem às telas dos agentes.

## macOS {#macos}

Conceda acesso apenas ao programa que precisa dele. O Acesso Total ao Disco (Full Disk Access) permite que esse programa e os agentes e shells que ele inicia leiam e alterem arquivos protegidos em todo o Mac.

- Para o modo **Solo** ou para um Worker local no modo Distributed, escolha **LeapMux Desktop**.
- Para um Worker que você roda como serviço com o comando `leapmux`, escolha **LeapMux Service**. Se você usa os dois programas para rodar agentes, conceda a permissão a cada um deles.
- Conceda as duas permissões opcionais de acesso à área de trabalho apenas ao **LeapMux Computer Use**. Um agente que está no controle pode responder às solicitações do sistema e aos pedidos de senha.

### Duas caixas de diálogo parecidas {#two-similar-dialogs}

O nome Acesso Total ao Disco (Full Disk Access) permanece o mesmo. No macOS 27.3 ou posterior, Acessibilidade (Accessibility) aparece como Ignorar Proteção do Sistema e dos Apps (System & App Protection Override) para o LeapMux Computer Use. Nenhuma das duas permissões inclui a outra.

| Permissão | Programa | Primeira opção a selecionar | Botão final |
| --- | --- | --- | --- |
| Acesso Total ao Disco (Full Disk Access) | LeapMux Desktop ou LeapMux Service | Ignorar Proteções do Sistema (**Bypass System Protections**) | Ativar Acesso Total ao Disco (**Turn On Full Disk Access**) |
| Ignorar Proteção do Sistema e dos Apps (System & App Protection Override) | LeapMux Computer Use | Ignorar Proteções do Sistema (**Override System Protections**) | Permitir Ignorar a Proteção do Sistema e dos Apps (**Allow System & App Protection Override**) |

[A Apple explica os avisos](https://support.apple.com/en-us/149699). No macOS 27.0 a 27.2, o nome da permissão de controle é Controle do Dispositivo e Acesso a Dados (Device Control and Data Access). Nas versões anteriores, abra Acessibilidade (Accessibility). Em um Mac gerenciado, o administrador pode controlar esses ajustes.

### Acesso Total ao Disco (Full Disk Access) {#full-disk-access}

No LeapMux Desktop, clique em **Solo**. Se a tela inicial solicitar permissão, clique em **Open System Settings**. Para um serviço, use o caminho que o comando mostra. Nos dois casos, o macOS abre o painel Privacidade e Segurança (Privacy & Security).

1. Abra Acesso Total ao Disco (**Full Disk Access**) e clique em **+**.
2. Na pasta Aplicativos (Applications), escolha **LeapMux Desktop**. Se for adicionar o serviço, pressione `⇧⌘G`, digite o caminho que o comando mostrou e pressione `Return`. Clique em Adicionar (**Add**).
3. Clique em Ignorar Proteções do Sistema (**Bypass System Protections**), e não em Escolher Pastas (**Choose Folders**).

{{< screenshot src="settings-fda-choice" alt="Caixa de diálogo de acesso aos arquivos com as opções Bypass System Protections e Choose Folders." >}}

4. Leia os três avisos. Role para baixo para ver todos. Clique em **OK** ao lado de cada aviso e depois em Ativar Acesso Total ao Disco (**Turn On Full Disk Access**).

{{< screenshot src="settings-fda-warnings" alt="Três avisos que aparecem antes de você ativar o Acesso Total ao Disco." >}}

Digite a senha do Mac e pressione `Return`. Se o macOS perguntar quando encerrar o aplicativo, clique em **Quit Later**. Verifique se a opção está ativada.

{{< screenshot src="settings-fda-granted" alt="Acesso Total ao Disco ativado para o LeapMux Desktop." >}}

Se você clicou em Escolher Pastas (**Choose Folders**), no painel Arquivos e Pastas (Files & Folders), clique em **Done**. Para voltar ao painel Acesso Total ao Disco, clique uma vez em **Back**. Clique em **+** e adicione o programa novamente.

Na tela inicial, você também pode ativar **Computer Use** antes de clicar em **Launch**. Quando você inicia o LeapMux Desktop, ele reinicia uma vez. Se você clicou em **Quit Now**, abra o LeapMux Desktop novamente. Com o Acesso Total ao Disco, o modo **Solo** inicia diretamente.

Se você usa o Worker local no modo Distributed, encerre o LeapMux Desktop depois de conceder acesso aos arquivos. Em seguida, abra o aplicativo novamente.

### Computer Use {#computer-use}

Os dois pacotes para macOS incluem o LeapMux Computer Use. Se você usa apenas o comando, aceite ativar o Computer Use quando o instalador do serviço perguntar ou [ative o Computer Use](/docs/workspace/computer-setup/#turn-computer-use-on) em um terminal local.

Cada Worker roda o aplicativo auxiliar incluído no próprio pacote. O Worker copia o aplicativo para o próprio diretório de dados. Se você alternar entre o LeapMux Desktop e o serviço no mesmo diretório, o próximo Worker atualizará essa cópia com a versão do próprio pacote. As duas cópias compartilham as mesmas entradas nos Ajustes do Sistema (System Settings).

#### Gravar a tela {#record-the-screen}

1. Na caixa de diálogo do macOS, clique em **Open System Settings**. Se a caixa de diálogo não aparecer, abra Privacidade e Segurança → Gravação do Áudio do Sistema e da Tela (**Privacy & Security → Screen & System Audio Recording**). Nas versões mais antigas, o nome dessa permissão é Gravação de Tela (Screen Recording).

{{< screenshot src="settings-dialog" alt="Solicitação do LeapMux Computer Use para gravar a tela." >}}

2. Ative **LeapMux Computer Use**. Se o macOS solicitar a senha do Mac, digite-a e pressione `Return`.

3. Se o macOS perguntar, escolha **Quit & Reopen**.

Quando o macOS solicitar acesso direto à tela, clique em Permitir (**Allow**). Para verificar essa permissão, o LeapMux Computer Use captura uma imagem e a descarta imediatamente. O macOS pode solicitar acesso uma vez para cada Worker e de novo após cerca de um mês. Clique em Permitir (**Allow**) ou deixe que o agente que está no controle faça isso.

#### Controlar todos os aplicativos {#control-all-apps}

1. Em Privacidade e Segurança (Privacy & Security), abra Ignorar Proteção do Sistema e dos Apps (**System & App Protection Override**).

2. Clique em **+**. Em **Recently Requested**, escolha **LeapMux Computer Use**. O ícone dele mostra uma tela e uma estrela. O LeapMux Desktop também pode aparecer nessa lista.

{{< screenshot src="settings-recent" alt="LeapMux Computer Use na seção Recently Requested." >}}

3. Clique em Ignorar Proteções do Sistema (**Override System Protections**), e não em Escolher Apps (**Choose Apps**). Se você escolheu aplicativos específicos, selecione o LeapMux Computer Use e clique em **−**. Recomece na etapa 2.

{{< screenshot src="settings-choice" alt="Opção Override System Protections para controlar todos os aplicativos." >}}

4. Leia os cinco avisos. Role para baixo e clique em **OK** ao lado de cada um deles.
5. Clique em Permitir Ignorar a Proteção do Sistema e dos Apps (**Allow System & App Protection Override**). Digite a senha do Mac e pressione `Return`.

Verifique se a entrada mostra **Control your entire Mac and all apps**. Com o Worker em execução, rode `leapmux daemon worker computer check`. Procure `Physical mode: available`.

Se o aplicativo não aparecer em uma das listas, rode `leapmux daemon worker computer check`. Acrescente `/LeapMux Computer Use.app` ao caminho do diretório de dados do Worker que o comando mostra. Clique em **+** e, se aparecer um menu, selecione **Choose App…**. Pressione `⇧⌘G`, digite o caminho e pressione `Return`. Clique em Adicionar (**Add**). No modo Solo, o caminho padrão é `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`.

## Linux {#linux}

Se o Worker precisar da sua área de trabalho, do seu chaveiro ou do áudio, escolha a inicialização no login. No Fedora, o Worker pode acessar os arquivos da sua pasta pessoal sem permissão adicional, tanto na inicialização no login quanto na inicialização com o sistema. Na inicialização com o sistema, o Worker não tem sessão gráfica nem barramento de usuário. A conexão com o chaveiro no login não o desbloqueia.

Uma área de trabalho virtual usa o Sway ou o Xvfb. Ela não precisa de acesso ao teclado físico. Para usar a área de trabalho física, rode o Worker na sessão X11 do usuário que fez login. Instale o Pango com o Cairo para exibir o indicador de controle. O LeapMux não pode controlar uma área de trabalho física do Wayland.

O LeapMux Computer Use lê o teclado para detectar o [atalho de parada](/docs/workspace/computer/#stop-control-at-the-machine). Se uma conta fizer parte do grupo `input`, os programas que rodam com essa conta poderão ler o que você digita em outros aplicativos. Apenas se o Worker não conseguir ler nenhum teclado, peça ao administrador que adicione a conta do Worker a esse grupo.

Para ver o comando para a sua conta, rode `leapmux daemon worker computer check` localmente. Faça logout de todas as sessões e faça login novamente. Se você usa a inicialização com o sistema, reinicie o computador. Rode a verificação novamente e procure `Physical mode: available`. Um shell SSH pode não ter acesso a uma tela mesmo que o Worker em execução tenha. Use o resultado do Worker em execução.

### Abas de navegador no Ubuntu {#browser-tabs-on-ubuntu}

O Chrome for Testing usa um perfil do AppArmor para o sandbox dele. O perfil também permite que qualquer outro programa cujo caminho corresponda ao padrão no diretório de navegadores do LeapMux crie namespaces de usuário. Restrinja o acesso de gravação a esse diretório.

O pacote `.deb` do LeapMux Desktop instala o perfil padrão. Nas outras instalações, rode `leapmux daemon worker browser setup` com a conta do Worker. Se você usou `browser install --dir`, informe o mesmo diretório em `browser setup --dir`. Revise os comandos antes de aprová-los. Se você recusar ou rodar o comando sem um terminal, o comando de configuração do navegador mostrará os comandos.

A remoção do pacote `.deb` também remove o perfil padrão compartilhado, mesmo que o comando tenha instalado o perfil primeiro. Se outro Worker ainda precisar do perfil, rode novamente o comando de configuração do navegador.

A remoção do perfil pode impedir que o navegador inicie. Para remover a exceção, rode estes comandos na ordem indicada. Se você usa um diretório personalizado, substitua o caminho nos dois comandos pelo que o comando de configuração do navegador mostrou.

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

Para conhecer os outros requisitos, consulte [Navegador em um Worker](/docs/self-hosting/worker-browser/).

### SELinux na inicialização com o sistema {#selinux-at-boot}

No Fedora, se você tiver uma sessão gráfica, um serviço configurado para iniciar no login pode rodar a partir de uma pasta pessoal. Se você precisa da inicialização com o sistema e o serviço falha com `203/EXEC`, verifique o log de auditoria do SELinux. Se o SELinux bloqueou a execução a partir da pasta pessoal, instale uma cópia confiável fora dessa pasta.

Os dois métodos substituem `/usr/local/bin/leapmux`. Verifique a origem e o destino antes de rodar os comandos.

Se você usa o script de instalação, rode os mesmos comandos para instalar e atualizar.

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

Se você usa o Homebrew, repita a cópia após cada atualização.

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

Use `/usr/local/bin/leapmux` para `enable`, `start` e `restart` com as mesmas opções.

## Windows {#windows}

Para usar o Computer Use, escolha a inicialização no login para que o Worker rode na sessão de área de trabalho em que você fez login. Para o modo Solo, rode `leapmux up --startup=login`. Para um Worker registrado, rode `leapmux daemon worker start --startup=login`. A inicialização no login não exige a senha da conta nem a aprovação de um administrador.

Você também pode abrir o LeapMux Desktop ou rodar um Worker em primeiro plano na sessão em que fez login. Para rodar o Worker em primeiro plano, deixe o terminal aberto.

- Para o modo Solo, rode `leapmux daemon solo run`.
- Para um Worker registrado, rode `leapmux daemon worker run`.

{{< callout type="warning" >}}
Quando você aprova a inicialização com o sistema, o Windows concede à conta selecionada o direito “Fazer logon como um serviço” (**Log on as a service**). A conta mantém esse direito mesmo depois que você remove o serviço.

Se você aprovar a inicialização com o sistema para outra pessoa, o Windows rodará a cópia do LeapMux dessa pessoa com todos os privilégios de administrador durante a instalação. Aprove a solicitação apenas se confiar nessa pessoa e na cópia do LeapMux dela.
{{< /callout >}}

Para trabalhar sem que alguém precise estar presente, escolha a inicialização com o sistema. Ela exige a senha da sua conta e a aprovação de um administrador. O serviço do Windows roda na Sessão 0, que não tem área de trabalho interativa. Nenhuma alteração de permissões pode dar ao serviço uma área de trabalho interativa.

Se o aplicativo Segurança do Windows bloquear a gravação de um arquivo, abra o aviso de bloqueio de acesso à pasta protegida no Histórico de Proteção (**Protection history → Protected folder access blocked**). Verifique qual aplicativo ou processo aparece em **App or process blocked**. Autorize apenas programas em que você confia. Escolha Ações → Permitir no dispositivo (**Actions → Allow on device**) e confirme. A autorização do LeapMux não se estende a outros programas que um agente roda.

Quando um Hub escuta em um endereço acessível a outros computadores, o aplicativo Segurança do Windows pode solicitar acesso à rede. Para uso local, clique em **Cancel**. Para uso remoto, verifique o programa e as redes em “Show more”. Autorize apenas as redes de que você precisa.
