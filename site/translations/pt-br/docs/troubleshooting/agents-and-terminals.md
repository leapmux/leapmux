---
title: "Resolver problemas de agentes e terminais"
description: "Resolva problemas com um agente que não aparece, não inicia ou não responde, um terminal encerrado, um shell ausente e o erro “no Hub selected” em uma aba."
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

Esta página ajuda quando um agente ou um terminal não inicia, não responde ou não se comporta como no seu próprio shell. Faça cada verificação na máquina que roda o agente. A maneira mais rápida é usar uma aba de terminal do LeapMux nessa máquina, exceto quando uma etapa pedir o seu próprio terminal.

## Meu agente não aparece no launcher {#my-agent-does-not-appear-in-the-launcher}

O menu do agente e do modelo mostra **No agents available** ou não lista um agente que você instalou. Quando ele mostra **Agents unavailable**, o LeapMux não conseguiu consultar a máquina: verifique se ela está online.

O LeapMux lista um agente somente quando o shell de login da máquina encontra o comando desse agente. No Windows, esse shell é, por padrão, o PowerShell; por isso, o LeapMux não encontra um agente que você instalou apenas no WSL. Instale esse agente também no Windows. A [matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for) lista o comando de cada agente.

1. Abra **Preferences → Agents** (ou escolha **Check Agents…** no menu da máquina em **Workers**) e expanda a máquina para ver o shell de login dela, o `PATH`, os executáveis encontrados e a dica. Pela linha de comando, rode `leapmux doctor --provider <provider>` (ou `leapmux doctor --provider all`).
2. No launcher, observe o primeiro botão acima da caixa de mensagem. Ele deve mostrar a máquina em que você instalou o agente.
3. Abra uma aba de terminal nessa máquina e rode o comando do agente, por exemplo, `claude --version`.
4. Se o shell não encontrar o comando, instale o agente nessa máquina. Se o agente já estiver instalado, adicione o diretório dele ao `PATH` no perfil do seu shell, como `~/.zshrc` ou `~/.bashrc`.
5. No launcher, abra o menu do agente e do modelo e clique em **Refresh Agents and Models**.

Agora o menu lista o agente. O comando `leapmux agent providers` mostra a mesma lista.

Se o menu ainda não listar o agente, verifique estas causas:

- **Um alias ou um wrapper:** Um alias, uma função ou um script pode estar no lugar do comando. Ele deve rodar o agente em primeiro plano, repassar todos os argumentos, deixar a entrada e a saída padrão para o agente e retornar o código de saída dele.
- **Prompt de Comando (Command Prompt) no Windows:** O LeapMux não consegue iniciar um agente pelo Prompt de Comando. Se você definiu `LEAPMUX_DEFAULT_SHELL` como esse shell, remova a variável ou defina-a como PowerShell para o processo que roda o LeapMux.
- **Um shell incomum:** O LeapMux lê os perfis do Bash, Zsh, Fish, POSIX sh, Dash, BusyBox ash, posh, Ksh 93, mksh, Csh, Tcsh, Elvish, Nushell, Xonsh, Yash, Windows PowerShell 5.1 e PowerShell 7. Use uma versão atual do Nushell.
- **Sem shell de login:** A opção `use_login_shell` fica ativada por padrão. Quando ela está desativada, o LeapMux não lê nenhum perfil de login. A página [Referência de configuração](/docs/self-hosting/configuration-reference/) descreve essa opção.
- **ZCode:** O LeapMux também procura o aplicativo para desktop do ZCode. A página [ZCode no LeapMux](/agents/zcode/) explica como definir outro local.

## O agente não inicia {#the-agent-fails-to-start}

A aba mostra uma mensagem como **Claude Code failed to start**, com um erro abaixo dela.

1. Abra **Preferences → Agents** (ou escolha **Check Agents…** no menu da máquina em **Workers**), ou rode `leapmux doctor --provider <provider>` pela linha de comando, para ver se o agente está pronto, bem como o estado de login, o erro e a dica.
2. Leia o erro. Na maioria dos casos, ele vem do próprio agente.
3. Abra uma aba de terminal na mesma máquina e na mesma pasta e inicie o agente nela, por exemplo, com `claude`.
4. Corrija o que o agente informar. As causas mais comuns são um login expirado e uma pasta que não existe mais.
5. Volte à aba do agente e escolha **Restart Agent…** abaixo do erro.

A aba mantém o chat e as configurações. A página [Reiniciar, retomar e bifurcar](/docs/agents/restart-and-fork/) descreve o que fazer quando o agente não consegue continuar a conversa.

Se o Worker informar que a worktree do Git selecionada mudou, preserve seus arquivos. Confira o caminho do checkout e o branch que você selecionou. O Worker verifica o arquivo `leapmux/worktree-id` no diretório administrativo do Git da worktree. Se o arquivo não existir ou o conteúdo dele tiver mudado, o Worker se recusa a reiniciar a aba. Depois de verificar o checkout, abra-o em uma nova aba.

Se uma pasta Scratch desaparecer da lista, mantenha a pasta antiga. Se um marcador estiver ausente ou tiver mudado, o Worker não conseguirá verificar a pasta. Crie uma [nova pasta Scratch](/docs/agents/start-an-agent/#work-without-a-project). Copie seus arquivos, inclusive os planos e os arquivos enviados de que precisar, sem substituir o arquivo `.leapmux/scratch-token` da nova pasta. Se você limpar apenas `.leapmux/tmp`, o token ficará intacto.

Se o arquivo [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker) estiver ausente, as pastas Scratch registradas podem não aparecer na lista. Uma lista vazia, por si só, não indica se houve registro de pastas.

Mova o diretório base para outro local apenas se você souber que o Worker parou antes de gravar o marcador na primeira tentativa de criar uma pasta Scratch e que nenhuma tentativa posterior teve sucesso. Pare o Worker. Mova todo o diretório `scratch` para outro local e preserve o conteúdo dele. Inicie o Worker e volte a criar uma pasta Scratch.

### A inicialização demora mais de cinco minutos {#the-start-takes-longer-than-five-minutes}

O LeapMux encerra um agente que não está pronto após cinco minutos. Dê mais tempo a uma máquina lenta. O novo limite passa a valer após uma reinicialização, e **uma reinicialização encerra todos os shells e todos os turnos de agentes nessa máquina**.

No LeapMux Desktop e no `leapmux up`, abra **Preferences → Administration → Limits & Timeouts** e defina **Agent startup timeout** como `600` segundos. Em seguida, reinicie o LeapMux.

Para um Worker que roda como um serviço próprio, rode este comando na máquina dele, no seu próprio terminal:

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## A primeira mensagem para o ZCode falha {#the-first-message-to-zcode-fails}

O ZCode informa que nenhum provedor de modelo está configurado ou que o LeapMux não tem nenhuma credencial. Isso significa que o ZCode não tem um login que o LeapMux possa usar nesta máquina.

1. Abra o aplicativo para desktop do ZCode na máquina que roda o agente.
2. Faça login e envie uma mensagem nele.
3. No LeapMux, escolha **Restart Agent…** no menu da aba.

## Um comando ou uma chave de API funciona no meu terminal, mas não em um agente {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

O LeapMux inicia cada agente por meio do seu shell de login. Por isso, o agente recebe as variáveis do perfil do seu shell. Ele não recebe uma variável que você definiu em apenas uma janela de terminal.

1. Coloque a variável no perfil do seu shell, por exemplo, `export MY_API_KEY=...` em `~/.zshrc`.
2. Abra uma nova aba de terminal no LeapMux e rode `printenv MY_API_KEY`. O shell mostra o valor.
3. Escolha **Restart Agent…** no menu da aba do agente. O novo processo lê o perfil novamente.

## Minha mensagem fica em espera, e o agente não faz nada {#my-message-waits-and-the-agent-does-nothing}

Observe a área acima do composer. Ela mostra um destes motivos:

- **Uma solicitação de aprovação ou uma pergunta está aberta.** O agente aguarda a sua resposta. A próxima mensagem é enviada depois que o turno termina.
- **Queue paused because the agent was interrupted.** (A fila foi pausada porque o agente foi interrompido.) Você ou outro agente o interrompeu, e o LeapMux pausa a fila após cada interrupção. Clique em **Resume** para enviar as mensagens em espera.
- **Queue paused because LeapMux restarted while the agent worked.** (A fila foi pausada porque o LeapMux foi reiniciado enquanto o agente trabalhava.) O agente não repete o turno que a reinicialização encerrou. Clique em **Resume** e envie uma mensagem como “Continue de onde você parou”.
- **Queue paused because the agent stopped.** (A fila foi pausada porque o agente parou.) Leia o erro no chat, reinicie o agente e clique em **Resume**.
- **Queue paused because an input may not have reached the agent.** (A fila foi pausada porque uma entrada pode não ter chegado ao agente.) Leia as últimas mensagens do chat antes de clicar em **Retry**, porque uma nova tentativa pode enviar a mensagem duas vezes.

A página [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/) explica cada estado da fila.

## O agente é reiniciado depois que altero uma configuração {#the-agent-restarts-after-i-change-a-setting}

Isso é normal. A maioria das configurações se aplica ao agente em execução, mas cada agente tem algumas que exigem um novo processo. Nesse caso, o LeapMux reinicia o agente na mesma aba, e a conversa continua. Se o novo processo não iniciar, consulte [O agente não inicia](#the-agent-fails-to-start).

## Não consigo copiar uma imagem do chat {#i-cannot-copy-an-image-from-the-chat}

Abra o LeapMux via HTTPS ou em localhost. Permita que o navegador grave na área de transferência. Se o navegador não conseguir copiar a imagem, clique em **Download Image**. Se o download falhar, verifique se o navegador permite downloads e se há espaço livre suficiente no destino.

## Um terminal não aceita entrada e mostra “Press Enter to restart” {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

A última linha do terminal é uma destas:

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

A primeira linha significa que o shell foi encerrado, por exemplo, após `exit`. A segunda linha significa que o LeapMux parou ou foi reiniciado nessa máquina. A saída anterior permanece na tela.

Pressione **Enter** para iniciar um novo shell no mesmo diretório. Pressione `Ctrl+D` para fechar a aba.

## Meu shell não aparece no launcher {#my-shell-does-not-appear-in-the-launcher}

O launcher não lista um shell que você instalou ou mostra **No shells available**.

O LeapMux procura `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` e `powershell` no `PATH` e adiciona o seu shell padrão. Ele faz isso uma única vez e mantém o resultado até ser reiniciado.

- **Um shell que você acabou de instalar:** Reinicie o LeapMux nessa máquina. Isso encerra os shells e os turnos de agentes em execução nela.
- **Outro shell:** Defina `LEAPMUX_DEFAULT_SHELL` com o nome ou o caminho do shell no ambiente do processo que roda o LeapMux.
- **A sua própria lista:** Defina `LEAPMUX_SHELLS` no mesmo ambiente. Com isso, o LeapMux passa a oferecer os shells dessa lista e o seu shell padrão. Separe as entradas como no `PATH`.

## O `leapmux` informa “no Hub selected” {#leapmux-says-no-hub-selected}

O comando mostra este erro:

```text
error: not_logged_in: no Hub selected
```

**Em uma aba do LeapMux**, o comando obtém a conexão de duas variáveis, `LEAPMUX_CONTROL_SOCK` e `LEAPMUX_CONTROL_TOKEN`. O erro significa que elas estão ausentes.

1. Rode `env | grep LEAPMUX_CONTROL`. O comando mostra várias linhas quando as variáveis estão presentes.
2. Se ele não mostrar nada, um script ou um shell aninhado as removeu. Abra uma nova aba de terminal e rode o comando nela.
3. Se a nova aba também não tiver as variáveis, o LeapMux não conseguiu criar a conexão para as abas dele. A página [Solução de problemas](/docs/troubleshooting/) mostra onde está o log dessa máquina, e o log informa o motivo. No macOS e no Linux, os motivos mais comuns são as permissões do diretório de dados e um caminho longo demais.

**No seu próprio terminal**, faça login uma vez:

```sh
leapmux auth login --hub https://hub.example.com
```

Substitua o endereço pelo que você abre no navegador. Adicione `--device-code` em uma máquina sem navegador. A página [Usar a linha de comando](/docs/cli/cli-guide/) traz os detalhes.

## Páginas relacionadas {#related}

- [Agentes compatíveis](/agents/): as etapas de instalação e os limites de cada agente.
- [Permissões e aprovações](/docs/agents/permissions/): por que um agente pede uma aprovação ou por que não pede.
- [O que para e o que continua em execução](/docs/machines/keep-agents-running/): o que é encerrado quando o computador é reiniciado ou suspenso, ou quando você faz logout dele.
- [Solução de problemas](/docs/troubleshooting/): os outros sintomas e o que anexar a um relato.
