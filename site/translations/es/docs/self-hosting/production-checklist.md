---
title: "Lista de comprobación para producción"
description: "Compruebe un Hub antes de que lo usen otras personas: cuenta, base de datos, administrador, HTTPS, inicio de sesión, Workers, copias de seguridad y supervisión."
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

Repase esta lista antes de que otras personas usen su Hub. Cada elemento indica qué debe cumplirse y enlaza a la página que lo explica.

Si todavía no tiene un Hub, empiece por [Alojar un Hub en su servidor](/docs/guides/host-a-hub/). Esa guía completa los elementos marcados con “Incluido en la guía”. El orden de las tres primeras secciones es importante, porque un Hub nuevo sin administrador pertenece a la primera persona que lo abre.

```mermaid
flowchart LR
    People["Navegadores, LeapMux Desktop<br/>y el comando leapmux"]
    Workers["Workers"]
    subgraph Server["El servidor del Hub"]
        Proxy["Proxy inverso<br/>puertos 80 y 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("Base de datos y<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Todas las conexiones llegan al proxy, también las de los Workers. Un Worker no necesita ningún puerto abierto, y nadie accede al Hub sin pasar por el proxy.

## Preparar el servidor {#prepare-the-server}

- [ ] **Cuenta:** El Hub se ejecuta con una cuenta propia, nunca como `root`. Necesita `sudo` solo para instalar, iniciar o reiniciar el servicio, y usted le quitó este permiso después. (Incluido en la guía)
- [ ] **Base de datos:** SQLite es suficiente para un solo servidor. Elija PostgreSQL si quiere copias de seguridad administradas. LeapMux no tiene ningún comando para trasladar los datos más adelante. Consulte [Elegir una base de datos](/docs/self-hosting/configuration/#choose-a-database).
- [ ] **Dirección:** `listen` es `127.0.0.1:4327` en el archivo de configuración, para que solo el proxy acceda al Hub. (Incluido en la guía)
- [ ] **Secretos en el disco:** Si el archivo de configuración contiene la contraseña de una base de datos, sus permisos son `0600`. LeapMux protege por sí mismo `encryption.key`.

## Antes de que el Hub sea accesible {#before-the-hub-is-reachable}

- [ ] **Administrador:** El primer administrador ya existe. Créelo con [`leapmux recover create-admin`](/docs/self-hosting/recover/). Si el archivo de configuración selecciona otra base de datos u otro directorio de datos, añada `--config <file>`. (Incluido en la guía)
- [ ] **Arranque:** El servicio usa `--startup=boot`. Reinicie el servidor una vez y compruebe con `leapmux daemon hub status` que el Hub volvió a iniciarse. Consulte [Ejecutar como servicio](/docs/self-hosting/services/). (Incluido en la guía)

## HTTPS {#https}

- [ ] **Proxy:** El Hub tiene su propio nombre de host con HTTPS, y el proxy bloquea `/metrics`. Consulte [Proxy inverso](/docs/self-hosting/reverse-proxy/). (Incluido en la guía)
- [ ] **Ajustes del Hub:** Usted definió **Public base URL**, **Secure cookies** y **Trusted reverse proxies**, [en este orden](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Sin el último, el Hub ve la dirección del proxy para todos los usuarios, por lo que las contraseñas incorrectas de un solo usuario pueden bloquear el acceso de todos. (Incluido en la guía)

## Usuarios {#people}

- [ ] **Cuentas:** Usted decidió cómo obtienen una cuenta los usuarios. De forma predeterminada, el registro de usuarios está desactivado. [Cree las cuentas usted mismo](/docs/self-hosting/admin-cli/), use [un proveedor de inicio de sesión](/docs/self-hosting/sign-in-providers/) o active **Open sign-up** en **Preferences → Administration → Sign-Up & Access**.
- [ ] **Segundo administrador:** `leapmux admin user grant-admin <user>` da acceso a una segunda persona, por si la primera no está disponible.
- [ ] **Correo electrónico:** Si los usuarios deben poder recuperar por sí mismos una contraseña perdida, el Hub está configurado para enviar correo electrónico. Defina **SMTP relay** en **Preferences → Administration → Email (SMTP)**.
- [ ] **Seguridad:** Usted leyó la [lista de comprobación para administradores](/docs/security/authentication/) y [lo que puede ver el Hub](/docs/security/trust-model/).
- [ ] **Workers:** Cada usuario [registra sus propios Workers](/docs/machines/outbound-worker/), porque un Worker sirve a una sola cuenta. En un servidor, cada Worker usa `--startup=boot`.
- [ ] **Permisos de los agentes:** Ningún Worker se ejecuta como `root`. La cuenta de cada Worker no puede usar `sudo` sin contraseña, porque de lo contrario cualquier agente de esa máquina [puede convertirse en `root`](/docs/security/trust-model/#what-an-agent-can-reach). (Incluido en la guía)

## Operación {#operation}

- [ ] **Copia de seguridad:** Un trabajo programado copia juntos la base de datos y `encryption.key`, y guarda la copia cifrada y en otra máquina. Usted restauró una copia como prueba. Las conversaciones de los agentes no están en el Hub, así que haga también copias de seguridad de los Workers. Consulte [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/).
- [ ] **Disponibilidad:** Una herramienta de supervisión solicita [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) y le avisa cuando la respuesta no es `200`. Es necesaria, porque [LeapMux no vuelve a iniciar un servicio después de un cierre inesperado](/docs/self-hosting/services/#after-a-crash).
- [ ] **Métricas:** Prometheus lee `http://127.0.0.1:4327/metrics` en el servidor. Vigile primero estas:
  - `leapmux_active_workers`: el número de Workers conectados
  - `leapmux_connections_refused_total`: conexiones que el Hub rechazó, por ejemplo, porque un usuario alcanzó el límite
  - `leapmux_sendq_pool_overcommits_total`: un aumento constante significa que [la memoria para conexiones lentas](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) es insuficiente
- [ ] **Logs:** El Hub conserva los logs del inicio actual y de los diez anteriores, y [como máximo 12 MiB de cada inicio](/docs/self-hosting/services/#check-status-and-logs). Recopílelos en otro sistema si necesita más.

## Probar el resultado {#test-the-result}

Ejecute estos comandos en su propio equipo, con el nombre de su Hub:

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

El primer comando muestra `ok`. El segundo muestra `404` o `403`. El último muestra el tiempo que tarda un mensaje en llegar al Worker y volver.

## Páginas relacionadas {#related}

- [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/): el Hub no se inicia o no se puede acceder a él.
- [Ejecutar en un contenedor](/docs/self-hosting/containers/): el mismo Hub con Docker o Compose.
- [Referencia de configuración](/docs/self-hosting/configuration-reference/): todas las claves, los endpoints de comprobación de estado y las métricas.
