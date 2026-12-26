---
title: "Solução de problemas"
description: "Encontre o que você vê na tela, faça uma verificação que não altera nada e abra a página com a solução. Veja também onde ficam os logs e como relatar problemas."
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

Localize em uma das tabelas o que você vê na tela e faça a verificação indicada ao lado. Em seguida, clique no sintoma para abrir a solução. Nenhuma verificação altera a sua instalação.

## Os problemas mais frequentes {#the-most-frequent-problems}

Você não precisa do comando `leapmux` para fazer estas verificações.

| O que você vê | O que verificar primeiro |
| --- | --- |
| [O launcher mostra “No agents available” ou o seu agente não aparece](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | Abra uma aba de terminal no LeapMux e inicie o seu agente nela, por exemplo, com `claude`. |
| [Seus agentes pararam quando você fechou a janela](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | A opção **Menu bar icon** (macOS) ou **Tray icon** está ativada em **Preferences → Desktop**? |
| [Um agente não faz nada depois que você envia uma mensagem](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | Observe a área acima do composer, a caixa de mensagem do chat. O agente está fazendo alguma pergunta ou a fila está pausada? |
| [Uma máquina tem um ponto vermelho na seção **Workers**](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | A máquina está ligada, fora do modo de suspensão e conectada à rede? |
| [O LeapMux Desktop não se conecta](/docs/troubleshooting/desktop-app/) | Leia a mensagem abaixo do botão **Connect**. |

## Encontrar a página certa {#find-the-right-page}

```mermaid
flowchart TD
  Open{"O LeapMux abre?"}
  Open -- "Não, o aplicativo para desktop não abre" --> Desktop["LeapMux Desktop"]
  Open -- "Não, a página da web não abre" --> Services["Serviços e contêineres"]
  Open -- "Não consigo fazer login" --> Auth["Login e dados"]
  Open -- Sim --> Machine{"A máquina está conectada?"}
  Machine -- Não --> Network["Máquinas e rede"]
  Machine -- Sim --> What{"O que não funciona?"}
  What -- "Um agente ou um terminal" --> Agents["Agentes e terminais"]
  What -- "Um artefato ou a pré-visualização dele" --> Artifacts["Artefatos"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

Um ponto verde na seção **Workers** da barra lateral esquerda significa que a máquina está conectada.

## Saber qual máquina verificar {#know-which-machine-to-check}

O LeapMux tem três partes, que podem rodar em três computadores diferentes. Uma verificação ajuda somente quando é feita no computador certo.

| Parte | Função | Onde roda |
| --- | --- | --- |
| O aplicativo | Mostra suas abas | O computador ou o celular à sua frente |
| O Worker | Roda seus agentes e terminais | A máquina que contém o seu código |
| O Hub | Conecta o aplicativo aos Workers e armazena a sua conta | Um servidor |

Com o LeapMux Desktop no modo Solo ou com o `leapmux up`, as três rodam em um único computador.

Se você tem o [comando `leapmux`](/docs/cli/cli-guide/), comece rodando `leapmux doctor` no computador à sua frente. Ele verifica o Hub, o seu login, as chaves das suas máquinas e cada máquina conectada. As abas de terminal do LeapMux já incluem o comando, exceto na versão `.AppImage` do LeapMux Desktop.

O `leapmux doctor` pode mostrar “no local daemon running”. Isso é normal quando você usa o LeapMux Desktop ou quando o seu Hub roda em outro computador.

## LeapMux Desktop {#leapmux-desktop}

Faça estas verificações no computador que roda o aplicativo. A página [Resolver problemas do LeapMux Desktop](/docs/troubleshooting/desktop-app/) contém todas as soluções.

| O que você vê | O que verificar primeiro |
| --- | --- |
| [O aplicativo não abre](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | No macOS e no Linux, inicie o aplicativo em um terminal e leia a saída dele. |
| [Não é possível clicar em **Connect**, e o aplicativo solicita Acesso Total ao Disco](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | Abra Ajustes do Sistema (System Settings) → Privacidade e Segurança (Privacy & Security) → Acesso Total ao Disco (Full Disk Access). O LeapMux Desktop está ativado? |
| [“the data directory is in use by another instance”](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [“cannot reach Hub”](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | Abra o mesmo endereço em um navegador. |
| [O aplicativo abre com o Hub errado](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | Na página de login, leia o endereço depois de “Hub:”. |
| [O ícone da bandeja não aparece no Linux](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | Leia a mensagem abaixo de **Tray icon** em **Preferences → Desktop**. |
| [Seu próprio terminal não encontra o `leapmux`](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | No macOS, observe a coluna **Terminal** em **Preferences → Developer Tools**. A opção deste computador está ativada? |

## Agentes e terminais {#agents-and-terminals}

A página [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/) contém todas as soluções.

| O que você vê | O que verificar primeiro | Onde |
| --- | --- | --- |
| [Um agente não aparece no launcher](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | Qualquer computador em que você fez login |
| [Um agente não inicia](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | Inicie o mesmo agente em uma aba de terminal e leia o erro que ele mostra. | A máquina do agente |
| [A primeira mensagem para o ZCode falha](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | Abra o aplicativo para desktop do ZCode. Você fez login nele? | A máquina do agente |
| [Um comando ou uma chave de API funciona no seu terminal, mas não em um agente](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | Rode o comando em uma nova aba de terminal do LeapMux. | A máquina do agente |
| [Uma aba desapareceu](/docs/workspace/tabs/#a-tab-is-gone) | Abra o menu da seta na barra de abas. É possível clicar em **Reopen Closed Tab**? | O aplicativo |
| [Um terminal não aceita entrada e mostra “Press Enter to restart”](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | O shell foi encerrado. Leia as linhas acima da mensagem. | O aplicativo |
| [Seu shell não aparece no launcher](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | Qualquer computador em que você fez login |
| [O `leapmux` informa “no Hub selected”](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | A aba ou o terminal com o erro |
| [“This Worker cannot run a browser”](/docs/self-hosting/worker-browser/) | Leia o motivo abaixo dessa mensagem na aba. | O aplicativo |

## Máquinas e rede {#machines-and-network}

A página [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/) contém todas as soluções.

Quando uma máquina estiver offline, faça estas verificações nesta ordem. Substitua `https://hub.example.com` pelo endereço do seu Hub.

1. Em qualquer computador em que você fez login, `leapmux worker list` mostra quais máquinas o Hub vê.
2. Na máquina, `leapmux daemon worker status` mostra se o Worker está em execução e se está registrado.
3. Na máquina, `leapmux daemon worker logs -n 100` mostra por que ele não consegue se conectar.
4. Na máquina, `curl -sI https://hub.example.com/` mostra se o Hub chega a responder.

Se você adicionou a máquina por SSH, rode `leapmux ssh list` em um computador em que você fez login, em vez da segunda e da terceira verificação. Depois, consulte [Uma máquina não se conecta por SSH](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh).

| O que você vê | O que verificar primeiro | Onde |
| --- | --- | --- |
| [O Hub recusa uma chave de registro](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | O computador de um administrador |
| [“Worker public key changed”](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | O computador que mostra a mensagem |
| [“SSH host key changed”](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` mostra a chave antiga. | O computador que abre a conexão SSH |
| [“Connection interrupted” em uma máquina](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | Este computador entrou em suspensão ou mudou de rede? | O aplicativo |
| [HTTP 401 ou 403 no log de uma máquina](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | A máquina |
| [A página carrega, mas os terminais ficam vazios](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | O servidor |
| [Você precisa fazer login repetidamente atrás de um proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | O computador de um administrador |
| [Todas as sessões mostram o endereço do seu proxy](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | Verifique os proxies confiáveis em **Preferences → Administration → Network Access**. | O aplicativo, como administrador |

## Login e dados {#sign-in-and-data}

A página [Resolver problemas de login e dados](/docs/troubleshooting/auth-and-data/) contém todas as soluções.

| O que você vê | O que verificar primeiro | Onde |
| --- | --- | --- |
| [O Hub recusa a sua senha](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | O computador de um administrador |
| [O LeapMux pede que você crie o primeiro administrador](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | O Hub é novo? Se não for, ele foi iniciado com um diretório de dados vazio. | O servidor |
| [A página de login não tem o link **Sign Up**](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | O computador de um administrador |
| [Não é possível usar uma chave de acesso](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | O endereço do Hub usa HTTPS e tem um nome em vez de um endereço IP? | O aplicativo |
| [O seu navegador não oferece a sua chave de acesso](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | A chave de acesso está neste dispositivo ou em outro? | O navegador |
| [O login com um provedor falha ou o botão do provedor não aparece](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | O computador de um administrador |
| [Um comando ou um aplicativo informa `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | O computador que roda o comando |
| [Um aplicativo informa `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | Qualquer computador em que você fez login |
| [Seus workspaces desapareceram após uma reinicialização](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status` ou, para ver os volumes, `docker inspect <container>` | O servidor |
| [O Hub não inicia depois que você restaura um backup](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | O servidor |
| [O armazenamento local do navegador ou do aplicativo está corrompido](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | Abra **Menu → Troubleshooting…** e redefina o armazenamento local. | O aplicativo |

## Serviços e contêineres {#services-and-containers}

Faça estas verificações no computador em que o serviço ou o contêiner roda. `<mode>` é `solo`, `hub`, `worker` ou `dev`. A página [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/) contém todas as soluções.

| O que você vê | O que verificar primeiro |
| --- | --- |
| [“Startup wait expired”](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [“Shutdown could not be confirmed.”](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [O LeapMux não está em execução após uma reinicialização do computador ou uma falha inesperada](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [O serviço não inicia depois que você altera a sua senha do Windows](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [“the data directory … belongs to …”](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [A porta 4327 está em uso](/docs/troubleshooting/services-and-containers/#address-already-in-use) | `sudo lsof -nP -iTCP:4327` no macOS e no Linux ou `netstat -ano` no Windows |
| [Outro computador ou um celular não consegue abrir o LeapMux](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` mostra o endereço. Um endereço com `127.0.0.1` funciona somente no mesmo computador. |
| [Um contêiner para imediatamente ou não consegue gravar os dados](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artefatos {#artifacts}

A página [Resolver problemas de artefatos](/docs/troubleshooting/artifacts/) contém todas as soluções.

| O que você vê | O que verificar primeiro | Onde |
| --- | --- | --- |
| [Um agente não consegue publicar um artefato](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | Uma aba de terminal na mesma máquina |
| [Uma tabela CSV ou TSV mostra um erro](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | Leia o número do registro na mensagem. | O aplicativo |
| [“Cannot open the artifact link”](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | Você fez login com a conta que criou o link? | O aplicativo |
| [Uma pré-visualização de HTML permanece estática](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | Leia a mensagem acima da pré-visualização. | O aplicativo |

## Pedir a um agente que encontre a causa {#ask-an-agent-to-find-the-cause}

Um agente no LeapMux pode fazer estas verificações para você. Abra um agente na máquina com o problema e envie este prompt. Descreva o problema na última linha.

{{< copy-prompt label="Peça ao seu agente de programação um diagnóstico do LeapMux" >}}
Leia https://leapmux.dev/docs/troubleshooting/index.md e descubra por que o LeapMux não funciona como esperado. Rode apenas comandos de leitura e não altere nada. Informe a causa, as evidências e a solução. O problema é:
{{< /copy-prompt >}}

## Encontrar os logs {#find-the-logs}

| O que está em execução | Como ler o log |
| --- | --- |
| LeapMux Desktop | Clique no botão **Menu** (☰), escolha **About LeapMux Desktop…** e clique em **Open Log Folder**. [Quando o aplicativo não abrir](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is), abra a pasta manualmente. |
| `leapmux up` | `leapmux daemon solo logs` |
| Um Worker | `leapmux daemon worker logs` |
| Um Hub | `leapmux daemon hub logs` |
| Um contêiner | `docker logs <container>` |

Rode o comando no computador em que essa parte roda. Adicione `-n 500` para ver mais linhas ou `-f` para ver as novas linhas à medida que chegam. Os arquivos do `leapmux up`, de um Worker e de um Hub ficam em `~/.local/state/leapmux/<mode>/logs/` e, no Windows, em `%LOCALAPPDATA%\leapmux\state\<mode>\logs`.

Quando o log de um serviço em segundo plano não explicar o problema, faça o LeapMux registrar mais detalhes. Com isso, o log de um Worker passa a conter também o texto dos seus chats e o conteúdo de arquivos, portanto não o publique. Nestas etapas, `<mode>` é `solo`, `hub` ou `worker`:

1. Espere os agentes e terminais desse computador terminarem, porque a reinicialização da etapa 3 os encerra. A reinicialização de um Hub não encerra nenhum agente.
2. Adicione a linha `log_level: debug` ao [arquivo de configuração](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml`. Se o arquivo não existir, crie-o.
3. Rode `leapmux daemon <mode> restart`.
4. Repita o que você fez e leia o log novamente.
5. Remova a linha e reinicie mais uma vez. Caso contrário, o LeapMux continuará gravando logs de depuração.

## Relatar um problema {#report-a-problem}

[Abra uma issue no GitHub](https://github.com/leapmux/leapmux/issues) com estas informações:

1. O que você fez, o que esperava e o que realmente aconteceu. Copie a mensagem exata.
2. A versão. Rode `leapmux version` ou clique no botão **Menu** (☰) e escolha **About LeapMux Desktop…** ou, em um navegador, **About…**.
3. O seu sistema operacional e como você roda o LeapMux: LeapMux Desktop, `leapmux up`, um contêiner ou o seu próprio Hub.
4. A parte do log referente ao momento do problema.

Antes, remova senhas, tokens e caminhos privados, porque qualquer pessoa pode ler uma issue.
