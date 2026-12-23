---
title: "Alojar un Hub en su servidor"
description: "Convierta un servidor Linux vacío en un Hub de LeapMux con HTTPS, cree su cuenta de administrador de forma segura y conecte dos máquinas que ejecutan agentes."
type: docs
weight: 7
source_blob: 130318e74ca394326ec2425ca0582e2cfe13bbff
---

En esta guía, convertirá un servidor Linux vacío en un Hub con HTTPS y, después, conectará a él dos máquinas. El Hub es el servidor que gestiona el inicio de sesión y transmite los mensajes. Un Worker es el programa que ejecuta sus agentes en una de las máquinas.

Necesita un Hub cuando varias personas usan LeapMux o cuando usted quiere acceder a sus máquinas desde cualquier dispositivo. Para un solo equipo, o para máquinas a las que accede por SSH, [no necesita ningún Hub](/docs/getting-started/choose-a-setup/).

## Antes de empezar {#before-you-begin}

- **Un servidor** con Debian 12, Ubuntu 24.04 o una versión posterior. Las versiones anteriores no tienen ningún paquete para el servidor web de esta guía. El servidor tiene una dirección IP pública y una cuenta que puede usar `sudo`.
- **Un nombre para el Hub,** como `hub.example.com`. Su entrada DNS apunta al servidor. Use el nombre de su Hub en todos los pasos.
- **Los puertos 80 y 443 abiertos** en el firewall. El puerto 4327 permanece cerrado.
- **Una o dos máquinas para sus agentes,** con Linux o macOS. Su agente de programación está instalado en ellas, y usted ha iniciado sesión en él.

## Preparar el servidor {#set-up-the-server}

{{% steps %}}

### Crear una cuenta para el Hub {#create-an-account-for-the-hub}

El Hub se ejecuta con una cuenta propia, no como `root`.

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

El primer comando pide una contraseña nueva. Recuérdela, porque `sudo` la pide más adelante. Presione `Enter` en las demás preguntas. El último comando cambia a la cuenta `leapmux`. Permanezca en este shell hasta que un paso posterior le indique que salga de él.

### Instalar LeapMux y Caddy {#install-leapmux-and-caddy}

Caddy es un servidor web. Añade HTTPS en un paso posterior.

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` coloca el programa en `/usr/local/bin`, donde todas las cuentas lo encuentran de inmediato. Sin esta variable, el script usa `~/.local/bin`, y una cuenta nueva encuentra allí un programa solo después del siguiente inicio de sesión.

No ejecute `leapmux up`, aunque el script se lo indique. Ese comando inicia LeapMux para un solo equipo y ocupa el puerto de su Hub.

### Mantener el Hub privado por ahora {#keep-the-hub-private-for-now}

Con este archivo, solo los programas del servidor pueden acceder al Hub. Sin él, el Hub escucha en todas las redes.

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### Crear el administrador {#create-the-administrator}

{{< callout type="warning" >}}
La primera persona que abre un Hub nuevo se convierte en su administrador. Cree su cuenta antes de hacer accesible el Hub.
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

Use su propio nombre en lugar de `alice` y escriba una contraseña de 8 caracteres como mínimo. El comando muestra `Created administrator "alice"`, con la ruta de la base de datos. No necesita `--config`, porque su archivo de configuración cambia solo la dirección de escucha, y este comando no usa esa dirección.

### Iniciar el Hub {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMux muestra el servicio que va a instalar. Escriba `y`. Si después `sudo` pide una contraseña, escriba la de la cuenta `leapmux`. El comando muestra `Hub started.` A partir de ahora, el Hub también se inicia con el servidor.

### Añadir HTTPS {#add-https}

Escriba el nombre de su Hub en la primera línea del archivo.

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy obtiene el certificado automáticamente. Espere un momento y abra `https://hub.example.com`. Aparece la página de inicio de sesión.

### Retirar el permiso de `sudo` a la cuenta del Hub {#remove-the-sudo-right-of-the-hub-account}

Ahora se puede acceder al Hub desde Internet, y la cuenta del Hub ya no necesita `sudo`. Salga del shell de `leapmux` con `exit`. Después, ejecute estos comandos con la cuenta que usó al principio:

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

El reinicio finaliza todos los programas que todavía tienen el permiso anterior. Espere un minuto y abra de nuevo `https://hub.example.com`. Si la página se abre, el Hub se inició automáticamente.

La cuenta del Hub ya no puede reiniciar el servicio. Cuando otra página le indique que ejecute `leapmux daemon hub restart`, ejecute en su lugar `sudo reboot` con su primera cuenta.

### Indicar al Hub su dirección {#tell-the-hub-its-address}

Inicie sesión como administrador. Haga clic en el botón **Menu**, en la parte superior izquierda, y seleccione **Preferences…**. Después, cambie tres ajustes debajo de **Administration**, en este orden:

1. En **General**, establezca **Public base URL** en `https://hub.example.com`. LeapMux cierra su sesión. Vuelva a iniciar sesión y abra de nuevo **Preferences…**.
2. En **General**, active **Secure cookies**.
3. En **Network Access**, busque **Trusted reverse proxies**. Haga clic en **Add → IP Address or Range** y escriba `127.0.0.1`. Añada `::1` de la misma forma y haga clic en **Apply**.

Si no ve estas páginas, haga clic en **Unlock Administration…** y escriba su contraseña.

{{% /steps %}}

## Conectar sus máquinas {#connect-your-machines}

Siga estos pasos en cada máquina.

{{% steps %}}

### Comprobar la cuenta {#check-the-account}

Inicie sesión con la cuenta en la que están su código y el inicio de sesión de su agente. Un agente puede hacer todo lo que puede hacer esta cuenta, así que no use nunca `root`. La instalación y el inicio necesitan `sudo`, pero `sudo` debe pedir una contraseña. Compruébelo:

```bash
sudo -k
sudo -n true
```

El primer comando hace que `sudo` olvide una contraseña que usted haya escrito antes. El segundo intenta usar `sudo` sin contraseña. Un mensaje de error es el resultado correcto.

Si no aparece ningún mensaje, `sudo` no necesita contraseña, y cualquier agente de la máquina puede convertirse en `root`. Esto es habitual en la primera cuenta de un servidor en la nube, como `ubuntu`. No use esa cuenta. En Debian y Ubuntu, cree otra con `sudo adduser <name>` y `sudo usermod -aG sudo <name>`, y cambie a ella con `sudo -iu <name>`. Instale allí su agente si falta, inicie sesión en él y clone su repositorio.

### Instalar LeapMux en la máquina {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

Es el mismo comando que en el servidor. Si la cuenta ya usa `~/.local/bin`, también funciona la forma corta `curl -fsSL https://leapmux.dev/install.sh | sh`.

Tampoco ejecute `leapmux up` aquí.

### Registrar la máquina {#register-the-machine}

En LeapMux, haga clic en **+** en la sección **Workers** de la barra lateral izquierda. Escriba un nombre en **Worker name**, como `build-1`. Copie el primer comando del cuadro de diálogo y ejecútelo en la máquina. Tiene este aspecto:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'build-1'
```

El comando muestra un código. Escríbalo en el cuadro de diálogo y haga clic en **Approve**. A continuación, el comando muestra `Worker registered.` Si aparece un error, consulte [Cuando falla el registro](/docs/machines/outbound-worker/#when-registration-fails).

### Iniciar el Worker {#start-the-worker}

Ejecute en la máquina el segundo comando del cuadro de diálogo:

```bash
leapmux daemon worker start
```

El comando pregunta cuándo se debe iniciar LeapMux. Escriba `2`, para que el Worker también se ejecute cuando nadie tenga la sesión iniciada. Después, escriba `y`, y su contraseña si `sudo` la pide. El cuadro de diálogo indica ahora que la máquina está en línea. Para la máquina siguiente, repita estos pasos.

{{% /steps %}}

## Comprobar el resultado {#check-the-result}

En su propio equipo, [instale el comando `leapmux`](/docs/getting-started/installation/) y ejecute:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

El primer comando abre su navegador para confirmar el inicio de sesión. El segundo envía un mensaje cifrado de ida y vuelta a la máquina a través del Hub, y muestra `latency_ms`. Ahora puede [iniciar un agente](/docs/agents/start-an-agent/) en ella.

## Si algo sale mal {#if-something-goes-wrong}

- **El navegador no muestra ninguna página, o muestra un error de certificado:** Compruebe que la entrada DNS apunta al servidor y que los puertos 80 y 443 están abiertos. `sudo journalctl -u caddy -n 50` muestra por qué Caddy no obtuvo un certificado.
- **La página indica “Create the first administrator account” (crear la primera cuenta de administrador):** El Hub no tiene administrador. Cree la cuenta de inmediato, antes de que lo haga otra persona.
- **El Hub no se inicia:** En el servidor, cambie a la cuenta del Hub con `sudo -iu leapmux`. Ejecute `leapmux daemon hub status` y busque el mensaje en [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/).
- **Un Worker no se inicia, o una máquina sigue sin conexión:** Ejecute `leapmux daemon worker status` en la máquina y consulte [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/).

## Siguientes pasos {#next-steps}

- [Lista de comprobación para producción](/docs/self-hosting/production-checklist/): qué debe añadir antes de que otros usuarios usen el Hub.
- [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/): haga su primera copia de seguridad.
- [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/): cree cuentas para su equipo de trabajo.
