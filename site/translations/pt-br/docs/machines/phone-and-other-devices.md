---
title: "Usar um celular ou outro computador"
description: "Em um celular, um tablet ou um segundo computador, abra o LeapMux do seu computador, pela sua rede doméstica ou por uma VPN privada."
type: docs
weight: 6
source_blob: 9352ad9186fb7ea578a2d6d05a33d5ada2138726
---

Em um celular, um tablet ou um segundo computador, abra o LeapMux do seu computador. Você vê os mesmos workspaces e pode responder a um agente a partir desse dispositivo.

Estas etapas valem para o LeapMux no seu próprio computador: o LeapMux Desktop no modo Solo ou `leapmux up`. Se você já usa um Hub em um servidor, abra o endereço desse Hub no navegador do outro dispositivo e faça login.

Se o `leapmux up` estiver em execução em um servidor, você poderá abri-lo no seu próprio computador sem um endereço adicional. Rode `ssh -L 4327:127.0.0.1:4327 <user>@<server>` no seu próprio computador e abra `http://127.0.0.1:4327` nele.

{{< video-clip src="phone-agent" alt="Demonstração animada do LeapMux no navegador de um celular: um agente pergunta qual estratégia de jitter usar, o usuário responde com dois toques, e o agente edita o código, compila o módulo e termina a resposta com um diagrama do backoff" caption="Você responde à pergunta de um agente em um celular e acompanha o trabalho dele." >}}

## Antes de começar {#before-you-start}

- O LeapMux continua em execução no seu computador, e o computador não está suspenso. Consulte [O que para e o que continua em execução](/docs/machines/keep-agents-running/).
- Os dois dispositivos estão na mesma rede. É a sua rede doméstica ou uma VPN privada, como o Tailscale ou o WireGuard. Com uma VPN, o outro dispositivo pode estar em qualquer lugar.

{{< callout type="warning" >}}
Todas as pessoas que fazem login nesse endereço podem rodar comandos no seu computador. O endereço usa HTTP simples, que não criptografa a sua senha quando você faz login. Faça isso somente em uma rede em que você confia. Em qualquer outra rede, use uma VPN privada ou [HTTPS](#use-https).
{{< /callout >}}

## Tornar o LeapMux acessível {#make-leapmux-reachable}

Siga estas etapas no computador que roda o LeapMux.

1. Abra **Preferences → Administration → Network Access**. Em um navegador, primeiro clique em **Unlock Administration…**, se essa opção aparecer, e digite a sua senha.
2. Em **Additional addresses**, clique em **+ Add Address**.
3. Na nova linha, abra o menu **All interfaces** e escolha um endereço do seu computador:
   - Para a sua rede doméstica, escolha o endereço do Wi-Fi ou da Ethernet, por exemplo, `192.168.1.20`.
   - Para uma VPN, escolha o endereço da VPN, por exemplo, `100.101.102.103` para o Tailscale. Nesse caso, somente os dispositivos da VPN podem acessar o LeapMux.
4. Mantenha a porta `4327`.
5. Se o painel mostrar **Sign-in password for the “solo” account**, digite uma nova senha duas vezes.
6. Clique em **Apply**. Em seguida, o endereço aparece em **TCP listeners**.

**All interfaces** torna o LeapMux acessível em todas as redes às quais o computador se conecta. Não escolha essa opção em um notebook que você leva a outros lugares.

Todos os navegadores pedem essa senha, inclusive um navegador no próprio computador. Somente a janela do LeapMux Desktop não a pede.

## Abrir o LeapMux no outro dispositivo {#open-leapmux-on-the-other-device}

1. Abra o navegador do celular e digite o endereço completo, por exemplo, `http://192.168.1.20:4327`. Digite também `http://`, porque muitos navegadores tentam primeiro o HTTPS.
2. Faça login com o nome de usuário `solo` e a sua senha.

Você vê os seus workspaces. Uma nova aba, uma mensagem ou um layout alterado aparece imediatamente nos dois dispositivos.

Em um segundo computador, use o mesmo endereço em um navegador. Você também pode usar o LeapMux Desktop: na tela inicial, escolha **Distributed**, digite o endereço em **Hub URL** e clique em **Connect**. Depois, faça login com o seu navegador.

## O que é diferente em um celular {#what-is-different-on-a-phone}

O LeapMux usa o layout para celular quando a janela tem menos de 768 pixels de largura. A maioria dos tablets mostra o layout normal.

- **Um tile por vez:** Divisões, grades e janelas flutuantes ficam no computador. Toque no nome da aba atual, na parte superior, para escolher outra aba do mesmo tile.
- **Barras laterais:** Deslize para a direita para abrir os workspaces, onde você encontra as abas dos outros tiles. Deslize para a esquerda para abrir os arquivos. Os botões na parte superior fazem o mesmo.
- **Menus:** Mantenha uma aba ou uma linha pressionada para abrir o menu dela.
- **Teclas do terminal:** Quando o teclado na tela está aberto em um terminal, uma barra acima do teclado oferece `Esc`, `Tab`, `^C`, as teclas de seta e os símbolos comuns do shell (`|`, `/`, `-`, `~`), além de `Ctrl` e `Alt`, que valem só para a próxima tecla. O teclado permanece aberto quando você toca no terminal. Para fechar o teclado, toque em **Hide Keyboard** na extremidade direita da barra.
- **Notificações:** O LeapMux não envia notificações push. Abra a página para ver quais agentes aguardam você.

## Usar HTTPS {#use-https}

Uma VPN privada já criptografa a conexão, portanto você não precisa de HTTPS dentro dela.

Para um endereço com HTTPS, coloque um servidor web na frente do LeapMux. Consulte [Proxy reverso](/docs/self-hosting/reverse-proxy/). Se você quiser acessar o LeapMux de qualquer lugar ou compartilhá-lo com outras pessoas, [hospede um Hub](/docs/guides/host-a-hub/) em um servidor.

## Encerrar o acesso {#stop-the-access}

Abra **Preferences → Administration → Network Access** novamente. Clique em **×** ao lado do endereço e em **Apply**.

## Se algo der errado {#if-something-goes-wrong}

- **O celular não consegue abrir a página:** Verifique se o computador não está suspenso, se os dois dispositivos estão na mesma rede e se o endereço começa com `http://`. Um firewall no computador deve permitir conexões de entrada na porta `4327`.
- **O endereço mostra “bind failed”:** O computador não tem mais esse endereço. O seu roteador pode atribuir um novo endereço a ele a qualquer momento. Remova a linha e adicione o endereço atual. Um endereço fixo nas configurações do seu roteador evita esse problema.
- **A página mostra “Set a Password to Continue” (defina uma senha para continuar):** A conta `solo` ainda não tem uma senha. Defina-a imediatamente, porque a primeira pessoa que abrir a página poderá defini-la.
- **Copiar não funciona:** Alguns navegadores não permitem o acesso à área de transferência em uma página sem HTTPS.

## Páginas relacionadas {#related}

- [O que para e o que continua em execução](/docs/machines/keep-agents-running/): mantenha os agentes em execução enquanto você está ausente.
- [Permissões e aprovações](/docs/agents/permissions/): responda às perguntas de um agente.
- [Modelo de confiança](/docs/security/trust-model/): quem pode controlar o LeapMux sem digitar uma senha.
