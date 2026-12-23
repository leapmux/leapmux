---
title: "Proxy inverse"
description: "Donnez une adresse HTTPS à votre Hub LeapMux avec Caddy, nginx, Traefik, HAProxy ou Apache : fichiers de configuration testés, paramètres du Hub, vérifications."
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

Le Hub ne gère pas lui-même HTTPS. Placez un proxy inverse devant lui : les utilisateurs et les Workers se connectent alors à `https://hub.example.com`. Cette page fournit un fichier de configuration testé pour chacun des cinq proxys présentés.

Si vous n’avez pas encore de proxy, utilisez Caddy. Il obtient et renouvelle lui-même le certificat.

## Avant de commencer {#before-you-start}

- **Le Hub est en cours d’exécution, et il a un administrateur.** La première personne qui ouvre un nouveau Hub en devient l’administrateur. Créez votre compte avant de rendre le Hub accessible, par exemple avec [`leapmux recover create-admin`](/docs/self-hosting/recover/).
- **Tant que le Hub n’a pas d’administrateur,** il ne répond qu’aux requêtes adressées à une adresse IP, à `localhost`, à un nom d’hôte de son option `listen` ou à son adresse publique. Pour tout autre nom d’hôte, il répond avec le code d’état `421`.
- **Le Hub a son propre nom d’hôte,** comme `hub.example.com`, et l’entrée DNS pointe vers votre serveur. Un chemin comme `https://example.com/leapmux` ne fonctionne pas.
- **Les ports 80 et 443 sont ouverts** dans le pare-feu du serveur.

Pour LeapMux en mode Solo, les mêmes étapes s’appliquent. [Définissez d’abord un mot de passe](/docs/machines/phone-and-other-devices/). Tant qu’aucun mot de passe n’est défini, le premier visiteur peut en choisir un.

## Configurer HTTPS {#set-up-https}

{{% steps %}}

### Limiter l’écoute du Hub à l’adresse de bouclage {#bind-the-hub-to-loopback}

Personne ne doit pouvoir accéder au Hub sans passer par le proxy. Ajoutez ces lignes au [fichier de configuration](/docs/self-hosting/configuration/) du Hub, puis redémarrez-le :

```yaml
listen:
  - "127.0.0.1:4327"
```

En mode Solo, il s’agit de la valeur par défaut.

### Configurer le proxy {#configure-the-proxy}

Copiez le fichier qui correspond à votre proxy. Le titre de chaque bloc est le chemin du fichier sous Debian et Ubuntu. Remplacez `hub.example.com` par votre nom d’hôte.

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 ou version ultérieure. Vous n’avez besoin d’aucun certificat.

{{< config-file file="Caddyfile" lang="caddyfile" >}}

Chargez le nouveau fichier :

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
Obtenez d’abord un certificat, par exemple avec [Certbot](https://certbot.eff.org/). Le fichier utilise les chemins de Certbot.

Le fichier nécessite nginx 1.25.1 ou une version ultérieure. Debian 12 et Ubuntu 24.04 fournissent une version plus ancienne. Pour une telle version, supprimez la ligne `http2 on;`, et écrivez `listen 443 ssl http2;` à la place de `listen 443 ssl;`.

{{< config-file file="nginx.conf" lang="nginx" >}}

Vérifiez et chargez le nouveau fichier :

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 ou version ultérieure. Le premier fichier ouvre les ports :

{{< config-file file="traefik.yml" lang="yaml" >}}

Le deuxième fichier transmet les requêtes au Hub. Modifiez les chemins du certificat à la fin de ce fichier :

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Redémarrez Traefik.

Traefik peut aussi obtenir lui-même le certificat. Déclarez un résolveur de certificats dans `traefik.yml`, définissez `tls.certResolver` sur le routeur, et supprimez `tls.certificates`.
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 ou version ultérieure. Obtenez d’abord un certificat. Le fichier PEM doit contenir la chaîne de certificats, puis la clé privée.

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

Vérifiez et chargez le nouveau fichier :

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 ou version ultérieure. Obtenez d’abord un certificat, par exemple avec [Certbot](https://certbot.eff.org/). Le fichier utilise les chemins de Certbot.

{{< config-file file="apache.conf" lang="apache" >}}

Activez les modules et le site sous Debian et Ubuntu :

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### Définir l’URL publique, les cookies sécurisés et les proxys de confiance {#set-the-public-url-secure-cookies-and-trusted-proxies}

Ouvrez `https://hub.example.com`, puis connectez-vous en tant qu’administrateur. Cliquez sur le bouton **Menu** en haut à gauche, et choisissez **Preferences…**. Modifiez ensuite trois paramètres sous **Administration**, dans cet ordre :

1. Dans **General**, définissez **Public base URL** sur `https://hub.example.com`. Le Hub utilise cette adresse dans les e-mails et dans la commande d’enregistrement d’un Worker. À partir de ce moment, il utilise aussi des cookies sécurisés pour cette adresse. Tous les utilisateurs sont alors déconnectés de leur compte, y compris vous. Reconnectez-vous, et ouvrez de nouveau les préférences.
2. Dans **General**, activez **Secure cookies**. Le Hub utilise alors aussi ces cookies pour toutes les autres adresses.
3. Dans **Network Access**, repérez **Trusted reverse proxies**. Cliquez sur **Add → IP Address or Range**, et saisissez `127.0.0.1`. Ajoutez `::1` de la même manière, puis cliquez sur **Apply**. Le Hub connaît désormais l’adresse réelle de chaque utilisateur. Si le Hub s’exécute dans un conteneur, ou si le proxy se trouve sur une autre machine, utilisez l’adresse indiquée dans la section [Autres installations](#other-setups).

Ne commencez pas par les proxys de confiance. Cette étape déconnecterait de leur compte toutes les personnes qui utilisent LeapMux par l’intermédiaire du proxy, y compris vous, avant que les deux autres paramètres soient enregistrés.

Si vous ne voyez pas ces pages, cliquez sur **Unlock Administration…**, puis confirmez votre identité.

{{< screenshot src="preferences-admin" alt="La page Network Access des préférences d’administration, avec la section Trusted reverse proxies, un avertissement sur les plages des fournisseurs, des exemples d’adresses, et les boutons Add, Cancel et Apply" caption="Ajoutez l’adresse de votre proxy sous Trusted reverse proxies." >}}

Vous pouvez effectuer les mêmes opérations avec la commande `leapmux`. Elle nécessite [une authentification avec des autorisations d’administrateur](/docs/self-hosting/admin-cli/) :

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Les fichiers de cette page définissent l’en-tête `X-Forwarded-For`, que le Hub lit par défaut. Si votre proxy définit `Forwarded`, sélectionnez cet en-tête avant d’ajouter les proxys de confiance. Consultez la section [Comment le Hub lit les en-têtes](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers).

### Vérifier HTTPS et HTTP/2 {#verify-https-and-http2}

Exécutez cette commande sur un autre ordinateur. Elle affiche `2 200` : l’application web répond en HTTP/2.

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### Enregistrer et démarrer un Worker par l’intermédiaire du proxy {#register-and-start-a-worker-through-the-proxy}

[Enregistrez un Worker](/docs/machines/outbound-worker/) avec `--hub https://hub.example.com`, puis démarrez-le. Il apparaît dans la section **Workers** avec un point vert. Ouvrez un terminal sur ce Worker : si l’invite de commande s’affiche, les connexions WebSocket fonctionnent aussi.

{{% /steps %}}

## Ce que le proxy doit faire {#what-the-proxy-must-do}

Si vous utilisez un autre proxy, ou si vous modifiez un fichier, respectez ces règles :

- **Transmettez les connexions WebSocket** sous `/ws/`. Les mises à jour en direct, les terminaux et les Workers les utilisent, et elles restent ouvertes pendant des heures.
- **Attendez au moins une minute** avant de fermer une connexion inactive. Le Hub envoie un ping toutes les 10 secondes : une connexion saine n’est donc jamais inactive aussi longtemps.
- **Conservez l’en-tête `Host`.** Le Hub refuse une connexion WebSocket lorsque son en-tête `Host` diffère de l’adresse affichée dans le navigateur.
- **Supprimez les en-têtes `Forwarded` et `X-Forwarded-*` envoyés par le client,** et définissez-les de nouveau à partir de la connexion réelle. Sinon, un client pourrait envoyer une fausse adresse.
- **Autorisez les requêtes jusqu’à 16 Mio.** La valeur par défaut de nginx est de 1 Mio : le fichier désactive donc cette limite. Le Hub applique sa propre limite.
- **Utilisez HTTP/1.1 entre le proxy et le Hub.** Les navigateurs peuvent utiliser HTTP/2 pour se connecter au proxy.

## Autres installations {#other-setups}

- **Un autre port que 443 :** ajoutez le port à `public_url`, par exemple `https://hub.example.com:8443`. Pour nginx, remplacez aussi `$host` par `$http_host` dans la ligne `proxy_set_header Host`, car `$host` ne contient pas le port.
- **Le proxy se trouve sur une autre machine :** configurez le Hub pour qu’il écoute sur une adresse privée, et écrivez cette adresse dans le fichier du proxy. Ajoutez l’adresse du proxy aux proxys de confiance. La connexion entre les deux n’est pas chiffrée : utilisez donc un réseau privé.
- **Le Hub s’exécute dans un conteneur :** ne modifiez pas son option `listen`, et publiez le port avec `-p 127.0.0.1:4327:4327`. Le Hub voit la passerelle du réseau Docker comme étant le proxy. Ajoutez cette adresse aux proxys de confiance, par exemple `172.17.0.1`. La commande `docker network inspect bridge` l’affiche sous le nom `Gateway`. Avec Compose, inspectez plutôt le réseau `<project>_default`.
- **Cloudflare ou CloudFront est placé devant votre proxy :** lisez la section [Proxys inverses de confiance](/docs/self-hosting/configuration/#trusted-reverse-proxies) avant de faire confiance aux adresses d’un fournisseur.

## En cas de problème {#if-something-goes-wrong}

- **La page se charge, mais les terminaux et les mises à jour en direct ne fonctionnent pas :** consultez la section [La page se charge, mais les terminaux ne se connectent pas](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect).
- **Un Worker se connecte puis se déconnecte sans cesse :** consultez la section [Une machine apparaît hors ligne](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).
- **Vous devez sans cesse vous reconnecter à votre compte :** consultez la section [Je dois sans cesse me reconnecter à mon compte derrière un proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy).

## Pages associées {#related}

- [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/) : tout le parcours, d’un serveur vide jusqu’à deux Workers.
- [Liste de contrôle pour la production](/docs/self-hosting/production-checklist/) : ce qu’exige un Hub destiné à une équipe, en plus de HTTPS.
- [Points de terminaison de contrôle d’état](/docs/self-hosting/configuration-reference/#health-endpoints) : les chemins destinés à un répartiteur de charge ou à un contrôle de disponibilité.
