---
title: "Héberger un Hub sur votre serveur"
description: "Transformez un serveur Linux vide en Hub LeapMux avec HTTPS, créez votre compte administrateur en toute sécurité et connectez-y deux machines pour vos agents."
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

Ce guide montre comment transformer un serveur Linux vide en Hub avec HTTPS, puis y connecter deux machines. Le Hub est le serveur qui vous authentifie et transmet les messages. Un Worker est le programme qui exécute vos agents sur l’une des machines.

Un Hub est nécessaire lorsque plusieurs personnes utilisent LeapMux, ou lorsque vous souhaitez accéder à vos machines depuis n’importe quel appareil. Pour un seul ordinateur, ou pour des machines auxquelles vous accédez via SSH, [vous n’avez pas besoin de Hub](/docs/getting-started/choose-a-setup/).

## Avant de commencer {#before-you-begin}

- **Un serveur** avec Debian 12, Ubuntu 24.04 ou une version ultérieure. Les versions antérieures ne proposent aucun paquet pour le serveur web de ce guide. Le serveur dispose d’une adresse IP publique et d’un compte qui peut utiliser `sudo`.
- **Un nom pour le Hub,** par exemple `hub.example.com`. Son entrée DNS pointe vers le serveur. Utilisez le nom de votre propre Hub à chaque étape.
- **Les ports 80 et 443 ouverts** dans le pare-feu. Le port 4327 reste fermé.
- **Une ou deux machines pour vos agents,** sous Linux ou macOS. Votre agent de programmation y est installé et connecté à votre compte.

## Mettre en place le serveur {#set-up-the-server}

{{% steps %}}

### Créer un compte pour le Hub {#create-an-account-for-the-hub}

Le Hub s’exécute sous son propre compte, et non en tant que `root`.

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

La première commande demande un nouveau mot de passe. Retenez-le, car `sudo` le demandera plus tard. Appuyez sur `Enter` (Entrée) pour les autres questions. La dernière commande vous fait passer au compte `leapmux`. Restez dans ce shell jusqu’à ce qu’une étape ultérieure vous demande de le quitter.

### Installer LeapMux et Caddy {#install-leapmux-and-caddy}

Caddy est un serveur web. Il ajoute HTTPS lors d’une étape ultérieure.

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` place le programme dans `/usr/local/bin`, où tous les comptes le trouvent immédiatement. Sans cette variable, le script utilise `~/.local/bin`, et un nouveau compte n’y trouve un programme qu’après l’ouverture de session suivante.

N’exécutez pas `leapmux up`, même si le script vous y invite. Cette commande démarre LeapMux pour un seul ordinateur et occupe le port de votre Hub.

### Garder le Hub privé pour l’instant {#keep-the-hub-private-for-now}

Avec ce fichier, seuls les programmes du serveur peuvent accéder au Hub. Sans lui, le Hub écoute sur tous les réseaux.

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### Créer l’administrateur {#create-the-administrator}

{{< callout type="warning" >}}
La première personne qui ouvre un nouveau Hub en devient l’administrateur. Créez votre compte avant de rendre le Hub accessible.
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

Remplacez `alice` par votre propre nom et saisissez un mot de passe d’au moins 8 caractères. La commande affiche `Created administrator "alice"`, avec le chemin de la base de données. Elle n’a pas besoin de `--config`, car votre fichier de configuration ne modifie que l’adresse d’écoute, et cette commande n’utilise pas cette adresse.

### Démarrer le Hub {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMux affiche le service qu’il va installer. Saisissez `y`. Si `sudo` demande ensuite un mot de passe, saisissez celui du compte `leapmux`. La commande affiche `Hub started.` Désormais, le Hub démarre aussi avec le serveur.

### Ajouter HTTPS {#add-https}

Indiquez le nom d’hôte de votre Hub sur la première ligne du fichier.

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy obtient lui-même le certificat. Patientez un instant, puis ouvrez `https://hub.example.com`. Vous voyez la page d’authentification.

### Retirer le droit `sudo` au compte du Hub {#remove-the-sudo-right-of-the-hub-account}

Le Hub est maintenant accessible depuis Internet, et son compte n’a plus besoin de `sudo`. Quittez le shell de `leapmux` avec `exit`. Exécutez ensuite ces commandes avec le compte que vous avez utilisé en premier :

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

Le redémarrage met fin à tous les programmes qui possèdent encore l’ancien droit. Patientez une minute, puis ouvrez de nouveau `https://hub.example.com`. Si la page s’affiche, le Hub démarre bien de lui-même.

Le compte du Hub ne peut plus redémarrer le service. Lorsqu’une autre page vous demande d’exécuter `leapmux daemon hub restart`, exécutez plutôt `sudo reboot` avec votre premier compte.

### Indiquer au Hub son adresse {#tell-the-hub-its-address}

Connectez-vous à votre compte administrateur. Cliquez sur le bouton **Menu** en haut à gauche et choisissez **Preferences…**. Modifiez ensuite trois paramètres sous **Administration**, dans cet ordre :

1. Dans **General**, définissez **Public base URL** sur `https://hub.example.com`.
2. Dans **General**, activez **Secure cookies**. LeapMux vous déconnecte. Reconnectez-vous à votre compte et ouvrez de nouveau **Preferences…**.
3. Dans **Network Access**, recherchez **Trusted reverse proxies**. Cliquez sur **Add → IP Address or Range** et saisissez `127.0.0.1`. Ajoutez `::1` de la même façon, puis cliquez sur **Apply**.

Si vous ne voyez pas ces pages, cliquez sur **Unlock Administration…** et saisissez votre mot de passe.

{{% /steps %}}

## Connecter vos machines {#connect-your-machines}

Effectuez ces étapes sur chaque machine.

{{% steps %}}

### Vérifier le compte {#check-the-account}

Ouvrez une session avec le compte qui contient votre code et les identifiants de votre agent. Un agent peut faire tout ce que ce compte peut faire : n’utilisez donc jamais `root`. L’installation et le démarrage nécessitent `sudo`, mais `sudo` doit demander un mot de passe. Vérifiez ce point :

```bash
sudo -k
sudo -n true
```

La première commande fait oublier à `sudo` un mot de passe saisi auparavant. La seconde essaie d’utiliser `sudo` sans mot de passe. Un message d’erreur est le résultat attendu.

Si aucun message ne s’affiche, `sudo` ne demande pas de mot de passe, et tous les agents de la machine peuvent devenir `root`. C’est courant pour le premier compte d’un serveur cloud, comme `ubuntu`. N’utilisez pas ce compte. Sous Debian et Ubuntu, créez-en un autre avec `sudo adduser <name>` et `sudo usermod -aG sudo <name>`, puis passez à ce compte avec `sudo -iu <name>`. Installez-y votre agent s’il est absent, connectez-vous à votre compte dans l’agent et clonez votre dépôt.

### Installer LeapMux sur la machine {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

Il s’agit de la même commande que sur le serveur. Si le compte utilise déjà `~/.local/bin`, la forme courte `curl -fsSL https://leapmux.dev/install.sh | sh` convient aussi.

Ici non plus, n’exécutez pas `leapmux up`.

### Enregistrer la machine {#register-the-machine}

Dans LeapMux, cliquez sur **+** dans la section **Workers** de la barre latérale gauche. Saisissez un nom dans **Worker name**, par exemple `build-1`. Copiez la première commande de la boîte de dialogue et exécutez-la sur la machine. Elle ressemble à ceci :

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

La commande affiche `Worker registered.` En cas d’erreur, consultez la section [Lorsque l’enregistrement échoue](/docs/machines/outbound-worker/#when-registration-fails).

### Démarrer le Worker {#start-the-worker}

Exécutez la deuxième commande de la boîte de dialogue sur la machine :

```bash
leapmux daemon worker start
```

La commande demande à quel moment LeapMux doit démarrer. Saisissez `2`, afin que le Worker fonctionne aussi lorsque personne n’a ouvert de session. Saisissez ensuite `y`, puis votre mot de passe si `sudo` le demande. La boîte de dialogue indique maintenant que la machine est en ligne. Fermez-la, puis ouvrez-la de nouveau pour la machine suivante, car chaque clé ne fonctionne qu’une seule fois.

{{% /steps %}}

## Vérifier le résultat {#check-the-result}

Sur votre propre ordinateur, [installez la commande `leapmux`](/docs/getting-started/installation/), puis exécutez :

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

La première commande ouvre votre navigateur pour confirmer l’authentification. La seconde envoie un message chiffré à la machine via le Hub, reçoit sa réponse et affiche `latency_ms`. Vous pouvez maintenant [démarrer un agent](/docs/agents/start-an-agent/) sur cette machine.

## En cas de problème {#if-something-goes-wrong}

- **Le navigateur n’affiche aucune page, ou affiche une erreur de certificat :** vérifiez que l’entrée DNS pointe vers le serveur et que les ports 80 et 443 sont ouverts. `sudo journalctl -u caddy -n 50` indique pourquoi Caddy n’a pas obtenu de certificat.
- **La page indique « Create the first administrator account » (créer le premier compte administrateur) :** le Hub n’a pas d’administrateur. Créez le compte immédiatement, avant que quelqu’un d’autre ne le fasse.
- **Le Hub ne démarre pas :** sur le serveur, passez au compte du Hub avec `sudo -iu leapmux`. Exécutez `leapmux daemon hub status` et recherchez le message dans la page [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/).
- **Un Worker ne démarre pas, ou une machine reste hors ligne :** exécutez `leapmux daemon worker status` sur la machine et consultez la page [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/).

## Étapes suivantes {#next-steps}

- [Liste de contrôle pour la production](/docs/self-hosting/production-checklist/) : découvrez ce qu’il faut ajouter avant que d’autres personnes n’utilisent le Hub.
- [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) : effectuez votre première sauvegarde.
- [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/) : créez des comptes pour votre équipe.
