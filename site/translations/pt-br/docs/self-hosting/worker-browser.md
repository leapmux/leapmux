---
title: "Navegador em um Worker"
description: "Prepare uma máquina para abas de navegador: o navegador que um Worker roda, o que cada plataforma e contêiner exige, o que uma página acessa e os limites."
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

Uma [aba de navegador](/docs/workspace/browser/) precisa de um navegador no Worker dela. O Worker baixa um quando alguém abre a primeira aba de navegador; portanto, no macOS e no Windows (x64), você não precisa fazer nada. No Linux, o navegador também precisa de bibliotecas do sistema, e um contêiner precisa de uma imagem com um navegador. Esta página mostra como preparar uma máquina desse tipo, o que uma página pode acessar e como definir limites.

## Qual navegador roda {#which-browser-runs}

O Worker roda um destes navegadores:

1. O navegador que você define com `--browser-executable <path>`.
2. Caso contrário, uma versão fixa do Chrome for Testing. O Worker a baixa (cerca de 200 MB), confere o checksum SHA-256 dela com um valor conhecido e a mantém em `~/.cache/leapmux/browser/chrome/`. No Windows, o diretório é `%LOCALAPPDATA%\leapmux\cache\browser\chrome`.

O Worker nunca escolhe automaticamente uma versão instalada do Chrome, Chromium ou Edge. O Chrome for Testing é um aplicativo separado, e as políticas que a sua organização define para o Chrome não se aplicam a ele.

## Preparar a máquina {#prepare-the-machine}

| Plataforma | Preparação |
| --- | --- |
| macOS e Windows (x64) | Nada |
| Debian e Ubuntu (x64 ou arm64) | Siga as etapas abaixo |
| Outro Linux com glibc, como o Fedora | Instale as dependências do pacote Chromium da distribuição |
| Alpine Linux | Rode `apk add chromium` e, em seguida, defina `--browser-executable /usr/bin/chromium` |
| Um contêiner | Use uma imagem `-browser`; consulte [Contêineres](#containers) |
| Qualquer outra plataforma | Instale o Chromium ou o Chrome e, em seguida, defina `--browser-executable <path>` |

No Debian e no Ubuntu, abra um terminal na máquina do Worker com a conta que roda o Worker. Rode este comando para baixar o Chrome for Testing, instalar as bibliotecas que faltam, configurar o sandbox e verificar se o navegador inicia.

```sh
leapmux daemon worker browser setup
```

Quando a aba de navegador mostrar um comando de configuração, clique em **Run in Terminal** para rodar o comando no Worker, ou clique em **Copy** para rodá-lo por conta própria. O terminal abre em uma janela flutuante ao lado da aba, e a aba repete a verificação automaticamente quando o comando termina. No celular, o terminal abre no mesmo tile e a aba repete a verificação quando você volta a ela.

Antes de responder **Yes**, revise as alterações no sistema. Se você recusar ou rodar o comando sem um terminal, o comando de configuração do navegador mostrará os comandos para você rodar. Para verificar o resultado, rode o comando de configuração do navegador novamente. Se a verificação for bem-sucedida, o comando mostrará a versão do navegador.

Se você usou `browser install --dir <path>`, informe o mesmo diretório em `browser setup --dir`. Defina `--browser-executable` com o caminho do executável que o comando de configuração do navegador mostra. Sem `--dir`, o comando de configuração do navegador verifica o navegador configurado explicitamente sem substituí-lo.

### O sandbox no Ubuntu 23.10 e versões posteriores {#the-sandbox-on-ubuntu-2310-and-later}

O Ubuntu pode restringir os namespaces de usuário de que o Chrome precisa para o sandbox. Nos sistemas com essa restrição, o pacote `.deb` do LeapMux Desktop instala o perfil padrão do AppArmor. Para outras instalações ou um cache personalizado, rode `leapmux daemon worker browser setup` na máquina do Worker.

O perfil permite que o Chrome for Testing e qualquer outro programa cujo caminho corresponda ao padrão no diretório de navegadores do LeapMux criem namespaces de usuário. Consulte [Abas de navegador no Ubuntu](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu) para ver os comandos de remoção e o que acontece quando você remove o pacote `.deb`.

### Outras formas de rodar o navegador {#other-ways-to-run-the-browser}

**Primeiro, tente usar o Google Chrome ou o Chromium já instalado.** Assim, o sandbox permanece ativado. A equipe do LeapMux testa uma versão específica do Chrome for Testing. A versão instalada na sua máquina pode ser diferente. O LeapMux precisa do Chrome ou do Chromium, por isso o Firefox não funciona. Ainda não testamos o snap do Chromium.

1. Localize o executável na máquina do Worker. No Ubuntu 24.04 e 26.04, recomendamos o Google Chrome instalado a partir do pacote do próprio Google. O sandbox dele funciona sem o perfil do AppArmor do LeapMux.
2. Adicione o caminho ao arquivo de configuração indicado na tabela abaixo. Por exemplo, use `browser_executable: /opt/google/chrome/chrome`.
3. Reinicie conforme as instruções da tabela e abra a aba de navegador novamente.

**Sem o sandbox**

{{< callout type="warning" >}}
Sem o sandbox, uma página maliciosa pode explorar uma falha do navegador para rodar comandos com a conta do Worker. Com isso, a página pode ler o código e as credenciais dessa conta. Desative o sandbox apenas em um contêiner ou onde o sandbox não puder rodar.
{{< /callout >}}

Adicione `browser_no_sandbox: true` ao arquivo correspondente ao seu tipo de instalação. Se você usa um contêiner, use a variável de ambiente em vez do arquivo.

| Tipo de instalação | Arquivo de configuração ou variável de ambiente | Como reiniciar |
| --- | --- | --- |
| Serviço do Worker | `~/.config/leapmux/worker/worker.yaml` | Rode `leapmux daemon worker restart`. |
| Serviço no modo Solo iniciado com `leapmux up` | `~/.config/leapmux/solo/solo.yaml` | Rode `leapmux daemon solo restart`. |
| LeapMux Desktop no modo Solo | `~/.config/leapmux/solo/solo.yaml` | No menu do ícone da bandeja ou da barra de menus, escolha **Quit LeapMux**. Em seguida, abra o LeapMux Desktop novamente. Se você apenas fechar a janela, o Worker poderá continuar em execução. |
| Contêiner | `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true` para um Worker ou `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` para o modo Solo | Recrie o contêiner com a nova variável. |

No Windows, substitua `~/.config` por `%APPDATA%`. Para caminhos personalizados, consulte [Configuração](/docs/self-hosting/configuration/).

Se você usa um serviço, pode rodar `leapmux daemon worker restart --browser-no-sandbox` ou `leapmux daemon solo restart --browser-no-sandbox` sem editar o arquivo. O serviço salva a opção da linha de comando, que tem prioridade sobre o arquivo. Para reativar o sandbox, reinicie o serviço com `--browser-no-sandbox=false`.

No modo Distributed, o Worker local do LeapMux Desktop não oferece nenhuma das duas configurações. No Ubuntu, rode `leapmux daemon worker browser setup` nessa máquina e volte à aba de navegador.

### Contêineres {#containers}

Use uma imagem do LeapMux cuja tag termine em `-browser`. Ela contém um navegador, as bibliotecas dele e fontes para chinês, japonês, coreano e emojis. Um contêiner padrão não pode rodar o sandbox de um navegador, portanto essa imagem desativa o sandbox. Por isso, uma página maliciosa pode acessar tudo o que está no contêiner. Consulte [Rodar em um contêiner](/docs/self-hosting/containers/).

Na sua própria imagem, instale um navegador e rode o Worker com `--browser-no-sandbox`.

## Definir uma opção {#set-an-option}

Defina cada opção na linha de comando de `leapmux daemon worker start`, como uma chave do arquivo de configuração ou como uma variável de ambiente. Em seguida, reinicie o Worker. O Worker integrado do modo Solo lê as mesmas chaves no arquivo `solo.yaml`. A página [Referência de configuração](/docs/self-hosting/configuration-reference/) lista todas as formas e todos os padrões.

| O que você quer fazer | Opção |
| --- | --- |
| Desativar as abas de navegador neste Worker | `--browser-enabled=false` |
| Proibir o download do navegador | `--browser-download=false` |
| Rodar outro navegador | `--browser-executable <path>` |
| Manter um navegador sem uso em execução por mais de 15 minutos | `--browser-idle-timeout 4h` |
| Permitir mais de 16 abas de navegador, ou menos | `--browser-max-sessions 32` |
| Nunca oferecer uma janela do navegador neste Mac | `--browser-window off` |

No modo Distributed, o Worker que o LeapMux Desktop roda no seu computador usa os valores padrão. Ele não tem opções para o navegador.

## O que uma página pode acessar {#what-a-page-can-reach}

Uma página acessa o que o Worker dela acessa, porque cada conexão começa no Worker:

- **Permitido:** o `localhost` do Worker, a rede privada do Worker e a internet.
- **Recusado:** endereços link-local, que incluem o endereço de metadados dos provedores de nuvem (`169.254.169.254`), os nomes desses serviços de metadados e endereços multicast.

Uma página pode, portanto, abrir um serviço interno que não exige login. Coloque um Worker em uma rede em que os agentes e as páginas deles possam usar tudo o que conseguem acessar.

Outras três regras se aplicam a cada aba de navegador:

- **Um nome mantém o tipo de endereço dele.** Quando um nome público passa a apontar para `localhost` ou para a rede privada, o Worker recusa a conexão. Isso impede um ataque conhecido como DNS rebinding.
- **Sem UDP:** O navegador não usa QUIC nem conexões UDP para WebRTC.
- **Sem tráfego próprio:** O Worker desativa as solicitações que o Chrome for Testing faz ao Google por conta própria.

### Atrás de um proxy HTTP {#behind-an-http-proxy}

O navegador usa o proxy indicado na variável `HTTPS_PROXY` ou `HTTP_PROXY` do Worker. Ele usa o proxy para todos os hosts, exceto `localhost` e os endereços do próprio Worker. Liste os hosts da sua rede privada em `NO_PROXY` para acessá-los diretamente.

É o proxy, e não o Worker, que resolve o endereço de cada nome. O Worker não pode verificar esses endereços, portanto configure o proxy para recusar os hosts que uma página não deve acessar.

### A rede de outro Worker {#the-network-of-another-worker}

Um usuário pode rodar o navegador em um Worker e fazer com que as conexões partam de outro Worker do mesmo usuário. Nesse caso, o outro Worker aplica as regras desta seção. Ele não precisa de um navegador, e `--browser-enabled=false` nele não impede esse uso. Para impedi-lo, [desative o acesso dos seus outros Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) nesse Worker.

## O que um navegador consome {#what-a-browser-uses}

Um único navegador compartilhado atende todas as abas de navegador efêmeras de um Worker. Cada perfil persistente ativo roda o próprio processo isolado do Chromium com um `--user-data-dir` dedicado abaixo do diretório de dados do Worker. Um processo de navegador é iniciado quando alguém abre uma aba e é encerrado após 15 minutos sem uma aba em uso. Como valor aproximado, 16 abas usam cerca de 1,3 GB de memória.

- **O número de abas:** O Worker permite 16 abas de navegador. Ele conta uma aba desde o primeiro uso dela após a inicialização do Worker até que a aba seja fechada, mesmo quando o navegador dela foi encerrado.
- **Perfis persistentes:** Os diretórios de perfil ficam abaixo do diretório de dados do Worker e permanecem após encerramentos por inatividade do navegador, falhas inesperadas e reinicializações do Worker. O LeapMux exclui um diretório de perfil apenas quando você exclui o perfil. Abas com perfil persistente mantêm exatamente as mesmas proteções de rede, envio de arquivos, navegação e alternância de controle que as abas efêmeras.
- **Gravações:** Todas as gravações de um Worker usam no máximo 500 MB. Não é possível alterar esse limite.
- **Arquivos de uma aba:** Os downloads e as gravações de uma aba permanecem no diretório de dados do Worker até que a aba seja fechada, mesmo após uma reinicialização.

Após uma falha inesperada, o navegador é iniciado novamente somente quando alguém usa uma aba.

## A janela do navegador em um Mac {#the-browser-window-on-a-mac}

No macOS, um usuário pode mostrar uma página em uma janela na tela da máquina. A configuração `--browser-window` tem três valores:

- `auto`, o padrão, oferece a janela para o LeapMux Desktop e para os modos Solo e dev, mas não para um Worker independente.
- `on` a oferece para todos os Workers.
- `off` nunca a oferece.

No Linux e no Windows, o navegador não tem janela, seja qual for o valor. Em um Mac sem uma sessão iniciada na tela, como um que você acessa somente por SSH, o navegador roda sem janela.

## Se algo der errado {#if-something-goes-wrong}

Uma aba de navegador mostra **This Worker cannot run a browser** (este Worker não pode rodar um navegador) com o motivo. Os motivos mais frequentes são:

- **“Chrome for Testing needs libraries that this system lacks”:** Rode o comando mostrado na aba ou siga as instruções de [Preparar a máquina](#prepare-the-machine).
- **Um texto sobre o AppArmor e `kernel.apparmor_restrict_unprivileged_userns=1`:** Consulte [O sandbox no Ubuntu 23.10 e versões posteriores](#the-sandbox-on-ubuntu-2310-and-later).
- **“The browser refuses to run as root with its sandbox”:** Rode o Worker com um usuário diferente de `root`.
- **“No browser is installed”:** Rode `leapmux daemon worker browser install` ou defina `--browser-executable`.
- **O botão New Browser está desativado:** Posicione o ponteiro sobre ele para ler o motivo. O LeapMux o desativa somente quando nenhum Worker online pode rodar um navegador.

A aba de navegador repete a verificação quando você volta a ela. Se você manteve a aba aberta, clique em **Check Again**.

## Páginas relacionadas {#related}

- [Abas de navegador](/docs/workspace/browser/): como uma pessoa as usa.
- [Permitir que um agente use o navegador](/docs/cli/agent-browser/): o que um agente pode ler e fazer.
- [Modelo de confiança](/docs/security/trust-model/): o que um agente pode acessar em uma máquina.
