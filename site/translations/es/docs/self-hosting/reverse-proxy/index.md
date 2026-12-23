---
title: "Proxy inverso"
description: "Dé a su Hub de LeapMux una dirección HTTPS con Caddy, nginx, Traefik, HAProxy o Apache: archivos probados, ajustes del Hub y comprobaciones."
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

El Hub no ofrece HTTPS por sí mismo. Coloque un proxy inverso delante de él, y los usuarios y los Workers se conectarán a `https://hub.example.com`. Esta página contiene archivos de configuración probados para cinco proxies.

Si todavía no tiene un proxy, use Caddy. Obtiene y renueva el certificado automáticamente.

## Antes de empezar {#before-you-start}

- **El Hub está en ejecución y tiene un administrador.** La primera persona que abre un Hub nuevo se convierte en su administrador. Cree su cuenta antes de permitir el acceso al Hub, por ejemplo con [`leapmux recover create-admin`](/docs/self-hosting/recover/).
- **Hasta que el Hub tenga un administrador,** responde solo en una dirección IP, en `localhost`, en un nombre de host de su opción `listen` y en su dirección pública. En cualquier otro nombre de host, responde con el estado `421`.
- **El Hub tiene su propio nombre de host,** como `hub.example.com`, y la entrada DNS apunta a su servidor. Una ruta como `https://example.com/leapmux` no funciona.
- **Los puertos 80 y 443 están abiertos** en el firewall del servidor.

Para LeapMux en modo Solo se siguen los mismos pasos. Primero, [establezca una contraseña](/docs/machines/phone-and-other-devices/). Sin una contraseña, el primer visitante puede establecerla.

## Configurar HTTPS {#set-up-https}

{{% steps %}}

### Vincular el Hub a la interfaz de loopback {#bind-the-hub-to-loopback}

Nadie debería acceder al Hub sin pasar por el proxy. Escriba esto en el [archivo de configuración](/docs/self-hosting/configuration/) del Hub y reinícielo:

```yaml
listen:
  - "127.0.0.1:4327"
```

En modo Solo, este es el valor predeterminado.

### Configurar el proxy {#configure-the-proxy}

Copie el archivo correspondiente a su proxy. El título de cada bloque es la ruta del archivo en Debian y Ubuntu. Reemplace `hub.example.com` por su nombre de host.

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 o posterior. No necesita ningún certificado.

{{< config-file file="Caddyfile" lang="caddyfile" >}}

Cargue el archivo nuevo:

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
Obtenga primero un certificado, por ejemplo con [Certbot](https://certbot.eff.org/). El archivo usa las rutas de Certbot.

El archivo requiere nginx 1.25.1 o posterior. Debian 12 y Ubuntu 24.04 incluyen una versión anterior. En ese caso, elimine la línea `http2 on;` y escriba `listen 443 ssl http2;` en lugar de `listen 443 ssl;`.

{{< config-file file="nginx.conf" lang="nginx" >}}

Compruebe y cargue el archivo nuevo:

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 o posterior. El primer archivo abre los puertos:

{{< config-file file="traefik.yml" lang="yaml" >}}

El segundo archivo envía las solicitudes al Hub. Cambie las rutas del certificado que figuran al final:

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Reinicie Traefik.

Traefik también puede obtener el certificado automáticamente. Defina un solucionador de certificados (certificate resolver) en `traefik.yml`, configure `tls.certResolver` en el router y elimine `tls.certificates`.
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 o posterior. Obtenga primero un certificado. El archivo PEM debe contener la cadena de certificados y, a continuación, la clave privada.

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

Compruebe y cargue el archivo nuevo:

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 o posterior. Obtenga primero un certificado, por ejemplo con [Certbot](https://certbot.eff.org/). El archivo usa las rutas de Certbot.

{{< config-file file="apache.conf" lang="apache" >}}

Active los módulos y el sitio en Debian y Ubuntu:

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### Definir la URL pública, las cookies seguras y los proxies de confianza {#set-the-public-url-secure-cookies-and-trusted-proxies}

Abra `https://hub.example.com` e inicie sesión como administrador. Haga clic en el botón **Menu**, en la parte superior izquierda, y seleccione **Preferences…**. Después, cambie tres ajustes en **Administration**, en este orden:

1. En **General**, asigne a **Public base URL** el valor `https://hub.example.com`. El Hub lo usa en los correos electrónicos y en el comando para registrar un Worker. A partir de ese momento, también usa cookies seguras en esta dirección. Esto cierra la sesión de todos los usuarios, también la suya. Vuelva a iniciar sesión y abra de nuevo las preferencias.
2. En **General**, active **Secure cookies**. A partir de entonces, el Hub las usa también en todas las demás direcciones.
3. En **Network Access**, busque **Trusted reverse proxies**. Haga clic en **Add → IP Address or Range** y escriba `127.0.0.1`. Añada `::1` del mismo modo y haga clic en **Apply**. El Hub conoce ahora la dirección real de cada usuario. Si el Hub se ejecuta en un contenedor, o si el proxy está en otra máquina, use la dirección que se indica en [Otros tipos de instalación](#other-setups).

No empiece por los proxies de confianza. Ese paso cerraría la sesión de todos los usuarios que acceden a LeapMux a través del proxy, también la suya, antes de que se guardaran los otros dos ajustes.

Si no ve estas páginas, haga clic en **Unlock Administration…** y verifique su identidad.

{{< screenshot src="preferences-admin" alt="La página Network Access de las preferencias de administración, con la sección Trusted reverse proxies, una advertencia sobre los rangos de los proveedores, ejemplos de direcciones y los botones Add, Cancel y Apply" caption="Añada la dirección de su proxy en Trusted reverse proxies." >}}

Puede hacer lo mismo con el comando `leapmux`. Para ello debe [iniciar sesión con permisos de administrador](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Los archivos de esta página escriben `X-Forwarded-For`, que el Hub lee de forma predeterminada. Si su proxy escribe `Forwarded`, seleccione ese encabezado antes de añadir los proxies de confianza. Consulte [Cómo lee el Hub los encabezados](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers).

### Comprobar HTTPS y HTTP/2 {#verify-https-and-http2}

Ejecute esto en otro equipo. El comando muestra `2 200`: la aplicación web responde por HTTP/2.

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### Registrar e iniciar un Worker a través del proxy {#register-and-start-a-worker-through-the-proxy}

[Registre un Worker](/docs/machines/outbound-worker/) con `--hub https://hub.example.com` e inícielo. Aparece en la sección **Workers** con un punto verde. Abra una terminal en él: si aparece el prompt del shell, las conexiones WebSocket también funcionan.

{{% /steps %}}

## Qué debe hacer el proxy {#what-the-proxy-must-do}

Si usa otro proxy, o si modifica un archivo, respete estas reglas:

- **Reenvíe las conexiones WebSocket** cuya ruta empieza por `/ws/`. Las usan las actualizaciones en vivo, las terminales y los Workers, y permanecen abiertas durante horas.
- **Espere al menos un minuto** antes de cerrar una conexión inactiva. El Hub envía un ping cada 10 segundos, por lo que una conexión en buen estado nunca permanece inactiva tanto tiempo.
- **Conserve el encabezado `Host`.** El Hub rechaza un WebSocket cuando su `Host` es distinto de la dirección que aparece en el navegador.
- **Elimine los encabezados `Forwarded` y `X-Forwarded-*` que envíe el cliente,** y vuelva a establecerlos a partir de la conexión real. De lo contrario, un cliente podría enviar una dirección falsa.
- **Permita solicitudes de hasta 16 MiB.** El valor predeterminado de nginx es 1 MiB, por lo que el archivo de configuración desactiva ese límite. El Hub tiene su propio límite.
- **Use HTTP/1.1 para la conexión con el Hub.** Los navegadores pueden usar HTTP/2 para la conexión con el proxy.

## Otros tipos de instalación {#other-setups}

- **Un puerto distinto de 443:** Añada el puerto a `public_url`, por ejemplo `https://hub.example.com:8443`. En nginx, reemplace también `$host` por `$http_host` en la línea `proxy_set_header Host`, porque `$host` no incluye el puerto.
- **El proxy está en otra máquina:** Haga que el Hub escuche en una dirección privada y escriba esta dirección en el archivo del proxy. Añada la dirección del proxy a los proxies de confianza. La conexión entre ambos no está cifrada, así que use una red privada.
- **El Hub se ejecuta en un contenedor:** No modifique su opción `listen`, y publique el puerto con `-p 127.0.0.1:4327:4327`. Desde el punto de vista del Hub, el proxy es el gateway de la red de Docker. Marque esa dirección como de confianza, por ejemplo `172.17.0.1`. El comando `docker network inspect bridge` la muestra como `Gateway`. Con Compose, inspeccione en su lugar la red `<project>_default`.
- **Cloudflare o CloudFront está delante de su proxy:** Lea [Proxies inversos de confianza](/docs/self-hosting/configuration/#trusted-reverse-proxies) antes de confiar en las direcciones de un proveedor.

## Si algo sale mal {#if-something-goes-wrong}

- **La página se carga, pero las terminales y las actualizaciones en vivo no funcionan:** Consulte [La página se carga, pero las terminales no se conectan](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect).
- **Un Worker se conecta y se desconecta una y otra vez:** Consulte [Una máquina aparece sin conexión](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).
- **Tiene que iniciar sesión una y otra vez:** Consulte [Debo iniciar sesión una y otra vez detrás de un proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy).

## Páginas relacionadas {#related}

- [Alojar un Hub en su servidor](/docs/guides/host-a-hub/): el proceso completo, desde un servidor vacío hasta dos Workers.
- [Lista de comprobación para producción](/docs/self-hosting/production-checklist/): lo que necesita un Hub para varias personas, además de HTTPS.
- [Endpoints de comprobación de estado](/docs/self-hosting/configuration-reference/#health-endpoints): las rutas para un balanceador de carga o una comprobación de disponibilidad.
