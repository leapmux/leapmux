---
title: "O que para e o que continua em execução"
description: "O que acontece com agentes, terminais e mensagens na fila ao fechar a janela, encerrar, suspender ou fazer logout, e duas formas de manter os agentes ativos."
type: docs
weight: 1
source_blob: 7b8598cad9b05c01810ba0322e901c4f21224ac8
---

Esta página mostra quais ações encerram seus agentes e terminais, o que reaparece depois e como mantê-los em execução.

Os agentes e os terminais rodam em um computador, e não na janela que os mostra. Eles continuam em execução enquanto o LeapMux estiver em execução nesse computador e o computador não estiver suspenso. Por padrão, fechar a janela do LeapMux Desktop também encerra o LeapMux. Você pode [mudar isso](#keep-agents-running-with-the-tray-icon).

## A janela, o aplicativo e o computador {#the-window-the-app-and-the-computer}

Esta tabela trata dos agentes e terminais no computador que está à sua frente. Nas linhas sobre o LeapMux Desktop, o aplicativo roda no modo Solo, que corresponde a **Solo** na tela inicial dele.

| O que acontece | Agentes e terminais | O que você pode fazer |
| --- | --- | --- |
| Você fecha um navegador que mostra o LeapMux | Continuam em execução | |
| Você fecha a janela do LeapMux Desktop | São encerrados | Ative o [ícone da bandeja](#keep-agents-running-with-the-tray-icon) |
| Você fecha a janela com o ícone da bandeja ativado | Continuam em execução | |
| Você encerra o LeapMux Desktop ou escolhe **Switch Mode…** | São encerrados | Use o [serviço em segundo plano](#keep-agents-running-with-leapmux-up) |
| O computador é suspenso | Ficam pausados até o fim da suspensão | [Evite a suspensão do computador](#when-the-computer-sleeps) |
| O computador perde a conexão de rede | Continuam em execução, mas um agente não consegue acessar o modelo | Envie a sua mensagem novamente quando a rede voltar |
| Você faz logout do computador | São encerrados | Use o serviço em segundo plano e escolha a inicialização com o sistema |
| Você reinicia o computador | São encerrados | Configure o serviço ou o aplicativo para ser iniciado automaticamente |
| Você atualiza o LeapMux | São encerrados, porque o LeapMux é reiniciado | Atualize quando nenhum agente estiver trabalhando |

Se um agente estiver trabalhando, um comando estiver rodando ou um [chat paralelo](/docs/agents/side-chats/) ainda estiver respondendo, o LeapMux Desktop pede confirmação antes de ser encerrado. A caixa de diálogo lista as abas com trabalho em andamento e os chats paralelos, e **Quit Anyway** encerra esse trabalho e as respostas.

Os agentes em [outra máquina](#agents-on-another-machine) não são encerrados quando você encerra o aplicativo, faz logout ou reinicia este computador.

## Ações no LeapMux {#actions-in-leapmux}

| Ação | O que é encerrado | Como continuar |
| --- | --- | --- |
| **Interrupt** | O turno em andamento. A fila do agente é pausada. | Clique em **Resume** acima do composer |
| **Pause Queue** | Nada. As novas mensagens aguardam. | Clique em **Resume Queue** |
| Mudar para outra aba ou outro workspace | Nada | |
| Fechar uma aba de agente | O agente | Escolha **Reopen Closed Tab** no menu de uma aba |
| Fechar uma aba de terminal | O shell e os comandos dele | Reabra a aba para iniciar um novo shell |
| Arquivar um workspace | Todos os agentes e terminais dele | Desarquive-o, e os agentes dele serão iniciados novamente |
| Excluir um workspace | Todos os agentes e terminais dele, de forma permanente. Os arquivos continuam no disco. | Não é possível desfazer essa ação |
| **Restart Worker…** | Tudo nessa máquina | Os agentes são reiniciados automaticamente |
| **Stop Worker…** | Tudo nessa máquina | [Inicie o Worker novamente](/docs/machines/workers/#stop-or-restart-a-machine) |

Se a máquina estiver offline quando você fechar uma aba ou arquivar ou excluir um workspace, os agentes e terminais afetados serão encerrados quando ela se conectar novamente.

Quando você fecha uma aba, o LeapMux também pode perguntar o que fazer com a worktree dela. Consulte [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/).

## O que reaparece depois de uma parada {#what-comes-back-after-a-stop}

Quando o LeapMux é iniciado novamente, ele restaura o seu trabalho:

- **Workspaces e layout:** Todos os workspaces, abas e divisões reaparecem.
- **Agentes:** Cada agente é iniciado novamente e continua a mesma conversa.
- **Um turno que foi interrompido:** O LeapMux não o repete e pausa a fila desse agente. Clique em **Resume** acima do composer e envie uma mensagem como “Continue de onde você parou”.
- **Mensagens na fila:** Elas permanecem na fila do agente. Uma fila que você pausou continua pausada.
- **Terminais:** A aba mostra a última tela. Pressione `Enter` para iniciar um novo shell. O LeapMux não roda novamente o comando anterior.
- **Abas de navegador:** A aba abre novamente o último endereço quando você a usa. As outras páginas e os logins dela são perdidos. O mesmo acontece quando ninguém usa uma aba de navegador nessa máquina durante 15 minutos. Consulte [Abas de navegador](/docs/workspace/browser/).
- **Automações:** As programações e verificações são retomadas no Worker quando ele volta a iniciar. A configuração **Missed** da automação determina se uma programação perdida inicia uma execução. Consulte [Automações](/docs/automations/).
- **Arquivos:** Uma parada não altera nenhum arquivo. O trabalho de um agente permanece na pasta ou na worktree dele.

O LeapMux não inicia um agente cuja última inicialização falhou. A aba do agente mostra o erro. Consulte [Reiniciar, retomar e bifurcar](/docs/agents/restart-and-fork/).

## Manter os agentes em execução com o ícone da bandeja {#keep-agents-running-with-the-tray-icon}

Use esta opção quando trabalhar no LeapMux Desktop e quiser fechar a janela dele.

1. Abra **Preferences → Desktop**.
2. Ative **Menu bar icon** no macOS ou **Tray icon** no Windows e no Linux.
3. Verifique se **When you close the window** está definido como **Hide to the menu bar** ou **Hide to the tray**. Esse é o padrão.
4. Feche a janela. O ícone do LeapMux permanece na barra de menus ou na bandeja, e seus agentes continuam em execução.

Para abrir a janela novamente, abra o menu do ícone e escolha **Show LeapMux**. No Windows, um clique no ícone também abre a janela. **Quit LeapMux** no mesmo menu encerra seus agentes.

Para iniciar o LeapMux quando você faz login no computador, ative também **Start at login**.

No Linux, o ícone da bandeja precisa da biblioteca `libayatana-appindicator3`. Sem ela, fechar a janela continua encerrando o LeapMux.

## Manter os agentes em execução com `leapmux up` {#keep-agents-running-with-leapmux-up}

Use esta opção quando os agentes precisarem rodar sem um aplicativo aberto, por exemplo, quando você trabalha em um navegador, em um celular ou na linha de comando. `leapmux up` roda o LeapMux como um serviço em segundo plano do seu sistema operacional. Ele precisa do comando `leapmux`. Consulte [Instalar o LeapMux](/docs/getting-started/installation/).

1. Encerre o LeapMux Desktop. O aplicativo no modo Solo e o serviço usam os mesmos dados, portanto apenas um deles pode rodar por vez. Se o aplicativo estiver aberto, `leapmux up` falha com “the data directory is in use by another instance” (outra instância está usando o diretório de dados).
2. Inicie o serviço:

   ```bash
   leapmux up
   ```

3. Escolha quando o LeapMux é iniciado:
   - `1` inicia o LeapMux quando você faz login. Ele é encerrado quando você faz logout do computador.
   - `2` inicia o LeapMux com o computador. Ele continua em execução mesmo quando ninguém fez login. No macOS e no Linux, o LeapMux pede a sua senha do `sudo`. Em uma máquina Linux sem um ambiente gráfico, somente esta opção funciona.
4. Digite `y` para aplicar a configuração. No Windows, o LeapMux também pede a senha da sua conta do Windows.
5. Abra `http://127.0.0.1:4327` em um navegador. Na primeira visita, defina uma senha para a conta `solo`. Você vê os mesmos workspaces que no aplicativo.

Para usar o LeapMux Desktop com esse serviço, abra o aplicativo. Ele pode mostrar primeiro um erro, porque tenta iniciar o LeapMux por conta própria. Na tela inicial, escolha **Distributed**, digite `http://127.0.0.1:4327` e clique em **Connect**. Depois, clique em **Sign In with Your Browser** e faça login como `solo`. Agora você pode encerrar o aplicativo a qualquer momento, e os agentes continuam em execução.

Para voltar a usar apenas o aplicativo, rode estes comandos. Depois, abra o aplicativo e escolha **Solo** na tela inicial.

```bash
leapmux down
leapmux daemon solo disable
```

Após uma falha inesperada, o serviço não é reiniciado automaticamente. A página [Rodar como serviço](/docs/self-hosting/services/) explica em detalhes o status, os logs e a inicialização.

## Quando o computador é suspenso {#when-the-computer-sleeps}

Quando o computador é suspenso, os agentes e os comandos nele ficam pausados. Eles continuam quando a suspensão termina. Um turno pode terminar com um erro, porque a conexão com o modelo caiu durante a suspensão. Nesse caso, envie a sua mensagem novamente.

O LeapMux impede a suspensão do computador nestes casos:

- **Um agente está trabalhando:** durante um turno e enquanto um subagente ou um comando em segundo plano do agente está em execução. Isso vale também para um build longo que não exibe nada.
- **Um terminal está ativo:** enquanto um programa nele exibe algo ou enquanto você digita.
- **Alguém usa a área de trabalho do computador:** enquanto ela aparece na tela de um observador em uma [aba de Computer](/docs/workspace/computer/), enquanto você a grava ou enquanto um agente age nela.

Cerca de um minuto após o fim do último desses trabalhos, o computador pode ser suspenso novamente.

{{< callout type="info" >}}
O LeapMux não impõe nenhum limite de tempo. Enquanto não for encerrado, um comando em segundo plano que nunca termina, como um servidor de desenvolvimento, impede a suspensão do computador. O mesmo vale para um turno travado. Encerre-os antes de deixar um notebook ligado na bateria.
{{< /callout >}}

O computador ainda pode ser suspenso nestes casos:

- Você fecha a tampa ou suspende o computador manualmente.
- Um agente aguarda a sua resposta. Enquanto um subagente aguarda, o computador também pode ser suspenso entre as mensagens dos outros subagentes.
- Uma mensagem agendada ou uma nova tentativa automática aguarda o horário programado.
- A única atividade em andamento é um [chat paralelo](/docs/agents/side-chats/) que responde a uma pergunta.
- Um comando em um terminal não exibe nada durante um minuto.
- O computador roda Linux sem o systemd ou com o ambiente GNOME. O GNOME decide por conta própria sobre a suspensão.
- Um notebook Windows está funcionando na bateria. Nesse caso, muitos notebooks são suspensos pouco depois do tempo definido nas configurações de energia, mesmo que um agente esteja trabalhando.

Se o trabalho precisar continuar em um desses casos, altere as configurações de energia do computador ou rode os agentes em uma máquina que não seja suspensa.

## Agentes em outra máquina {#agents-on-another-machine}

Um agente em outra máquina não depende do seu computador.

| Como a máquina se conecta | Quando o seu computador é suspenso ou o LeapMux é encerrado |
| --- | --- |
| [Por SSH](/docs/machines/ssh-hosts/) | Os agentes dela continuam em execução. Você volta a acessá-los quando o seu computador se conecta novamente. |
| [Com uma conexão própria a um Hub](/docs/machines/outbound-worker/) | Os agentes dela continuam em execução. Se o Hub estiver em um servidor, você ainda poderá acessá-los em qualquer outro dispositivo. |

## Páginas relacionadas {#related}

- [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/): acompanhe seus agentes enquanto eles estão em execução.
- [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/): o que acontece com uma mensagem que aguarda.
- [Solução de problemas](/docs/troubleshooting/): um agente ou uma aba não reapareceu.
