---
title: "Automatisations"
description: "Planifiez agents et commandes de terminal ou lancez-les si une vérification échoue. Suivez les exécutions et le nettoyage, restaurez les changements des agents."
type: docs
weight: 5
sidebar:
  open: false
source_blob: 0a06b7f5217adb1f038ae307f4c934bcc0e262c1
---

Une automatisation (**Automation**) démarre un agent ou exécute une commande de terminal sur l’une de vos machines. Un calendrier, une vérification ou un webhook peut déclencher une exécution. Chaque automatisation dispose de son propre espace de travail dans la barre latérale gauche et conserve la liste de ses exécutions.

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="Créer une automatisation" icon="clock" subtitle="Choisissez la machine, le dossier, le calendrier ou la vérification, la condition et les options de notification." >}}
  {{< card link="/docs/automations/checks/" title="Vérifications et conditions" icon="terminal" subtitle="Écrivez des commandes de vérification et des conditions Only if avec les bons codes de sortie, les bons shells et des exemples testés." >}}
  {{< card link="/docs/automations/runs/" title="Exécutions, nettoyage et modifications par les agents" icon="collection" subtitle="Consultez les exécutions, contrôlez combien sont conservées sur le disque et restaurez les modifications faites par les agents." >}}
  {{< card link="/docs/guides/automations-and-roles/" title="Automatiser les tâches récurrentes avec des rôles" icon="sparkles" subtitle="Guide complet combinant rôles de dépôt, paramètres par défaut au démarrage, mémoire partagée et trois exemples d’automatisations YAML." >}}
{{< /cards >}}
