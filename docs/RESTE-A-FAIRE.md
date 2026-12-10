# Orion — reste à faire

> **Dernière mise à jour : 2026-12-10 19:36 CET.**
> Tête main au moment de la rédaction : `fe1fee38` (vérifiée par API).
> Docs uniquement : ce fichier ne modifie aucun code.
> Chaque entrée cite sa preuve ou son rapport de référence. Rien n'est inventé :
> ce qui n'est pas établi est marqué « à confirmer ».
>
> Rapports sources (locaux, `~/workspace/obs-refonte-analysis/`) :
> `FIX-TRAITABLE-2026-12-10.md`, `TOUT-TRAITER-2026-12-10.md`,
> `TOUT-MERGES-2026-12-10.md`,
> `fix-traitable/orion-runners-vps-ovh-2026-12-10.md`.
>
> Note : le README et `docs/WORK-ITEMS.md` datent du 2026-12-08 et listent
> encore #399 et #398 comme ouverts — leur mise à jour reste à confirmer.

## Fait — ne plus rouvrir

### F1. Hot-reload mTLS #399 — mergé (décision B)

- Décision B (hot-reload mTLS), A rejetée : un certificat longue durée
  affaiblirait la posture courte durée sans bénéfice sur le live et ne
  supprime pas le mécanisme.
- Branche `Anaïs-Recherche-orion-399-hotreload`, main `997d678e` → `9355f0f4`
  (merge commit, parents `997d678e` + `4c9c32d9`, arbre `34c9ace7`).
- `internal/workload/reloader.go` : `GetClientCertificate` (re-lecture +
  hash SHA-256 des 3 fichiers à chaque handshake, swap atomique),
  `VerifyPeerCertificate` (CA rechargée aussi), `Fingerprint()` dynamique.
  Échec de reload = ancienne identité conservée + log ; échec au boot = fatal.
- Preuves : `internal/workload` 15/15 × 15 passages sous `-race`,
  `./internal/...` 24 paquets ok, `./cmd/orion/` ok, connexion TLS tenue
  ouverte à travers la rotation → 200 (0 coupure), rotation de CA CA1→CA2
  sans restart, 7 cas de refus au boot.
- Référence : `TOUT-TRAITER-2026-12-10.md` §3,
  `TOUT-MERGES-2026-12-10.md` §1.

### F2. #398 `prepare-preview` sur l'antenne — mergé, issue fermée

- Fix `6514957` + durcissement `eff67ed2`, main → `997d678e` ; E2E PASS +
  mutations. Issue fermée 2026-12-10 14:41:50Z
  (`#issuecomment-7589703850`).
- Référence : `TOUT-TRAITER-2026-12-10.md` §1.

### F3. `File sizes` sur `ubuntu-latest` — mergé, run #85 vert

- Cause racine prouvée : Orion est un dépôt **public** et le seul groupe de
  runners de l'org (`Default`, id 1) a `allows_public_repositories: false` —
  GitHub ne route donc jamais un job d'Orion vers ces runners. Jobs queued
  indéfiniment sans erreur, runners online/idle, `runner_id: 0`.
- Fix : `File sizes` passe de `[self-hosted, vps-ovh]` à `ubuntu-latest`
  (comme Solar). Branche `Anaïs-Recherche-orion-runners-file-sizes-ubuntu`,
  commit `166da4a2`, merge `fe1fee38` (parents `9355f0f4` + `166da4a2`).
- Preuve : run #85 (déclenché par le merge, non relancé) `completed /
  success` sur runner hébergé, 7/7 étapes vertes — premier `File sizes`
  Orion vert depuis le 2026-10-25. Zéro CI volontaire.
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §1–4.

## Décisions à prendre (Mathias)

### D1. CI Orion — rouvrir le groupe, restaurer le JIT, ou basculer sur `ubuntu-latest`

- **Bloque : Mathias (décision de sécurité org).**
- Contexte : le workflow `CI` a la même cause racine que `File sizes`
  (voir F3). Il ne déclenche que sur PR vers main — d'où l'absence de runs
  CI queued aujourd'hui — mais ses 9 jobs demandent
  `[self-hosted, vps-ovh, zab-orion]` et le label `zab-orion` n'existe sur
  **aucun** des 3 runners. La prochaine PR vers main verra sa CI rester
  queued.
- Options :
  - **(a) Rouvrir le groupe aux dépôts publics**
    (`allows_public_repositories: true`) **+** ajouter le label `zab-orion`
    aux runners — restaure la CI self-hosted, mais ouvre le VPS au code des
    PRs (risque documenté : exécution de code via PR fork sur dépôt public ;
    à cadrer : garde anti-fork, approval des PRs externes, ou groupe dédié
    restreint à Orion). **Déconseillé sans garde-fous.**
  - **(b) Remettre en service l'orchestrateur JIT**
    (`zab-runner-orchestrator`, mort depuis ~fin octobre, dernier succès JIT
    2026-10-25, runs `jit-orion-*`) — runners éphémères isolés, la voie
    recommandée pour un dépôt public, mais exige un accès `ubuntu`/root au
    VPS et une remise en service à diagnostiquer.
  - **(c) Basculer la CI sur `ubuntu-latest` job par job** — à étudier job
    par job : le job `e2e` suppose PostgreSQL natif sur le runner et
    l'absence de Docker ; faisable sur hébergé avec `services: postgres`,
    mais c'est un chantier, pas un renommage de label.
- **Recommandation du rapport : (b) pour la CI si le VPS doit rester le lieu
  d'exécution, sinon (c). (a) seul est déconseillé sans garde-fous.**
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §5,
  `FIX-TRAITABLE-2026-12-10.md` §5.

### D2. Bascule antenne capsule signée — Go requis (proposée : vendredi 2027-01-08, 10:00 CET)

- **Bloque : Mathias (Go explicite). Sans Go : aucune bascule.**
- Contexte : politique décidée et justifiée (racines locales
  `lsdp-trust-roots/1` déployées par l'opérateur, jamais fournies par le
  bundle ni fetched ; durée de vie 90 jours ; une clé par rôle émetteur,
  `zabcanvas` seul producteur pour le live). Code capsule mergé côté natif
  (`e96bf93f`), Vision (`291bde0c`) et Solar — **rien n'est activé, aucune
  clé de production générée**. Orion admet les capsules signées : la bascule
  le concerne directement.
- 4 conditions cumulatives proposées : clé prod hors ligne + publique
  déployée ≥ 72 h avant sur les 3 vérifieurs, répétition sans refus
  inexpliqué depuis le 2026-12-18, preuves PC vertes, rollback prêt.
  Répétition staging proposée vendredi 2026-12-18.
- Référence : `TOUT-TRAITER-2026-12-10.md` §7,
  `FIX-TRAITABLE-2026-12-10.md` (« Hors scope »).

## Reste à faire

### R1. Workflow `CI` : 9 jobs + label `zab-orion` + commentaire `ci.yml` à corriger

- **Bloque : décision D1 (Mathias).**
- Le commentaire en tête de `ci.yml` parle d'un « repo-scoped fast
  rediscovery path » via `zab-orion` et d'une « org GitHub Actions billing
  frozen » — deux affirmations contredites par les faits (aucun runner
  `zab-orion` ; Solar tourne sur `ubuntu-latest` dans la même org).
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §5.

### R2. #399 : retirer le `docker restart` du script hôte VPS

- **Bloque : clearance Bastion.**
- Le hot-reload est mergé (F1), mais le script hôte VPS appelle encore
  `docker restart` à chaque rotation. Retrait exigeant la clearance
  Bastion (non accordée au 2026-12-10).
- Référence : `TOUT-TRAITER-2026-12-10.md` §3.

### R3. #399 : preuve finale sur VPS remis en service

- **Bloque : PC/VPS — remise en service du VPS + Orion côté VPS.**
- Preuve finale impossible d'ici : le VPS a été retiré du live (voir R5).
- Référence : `TOUT-TRAITER-2026-12-10.md` §3.

### R4. #398 : mesure live PC ≥ 1 cycle preview + take

- **Bloque : PC Windows de Mathias.**
- Le fix est mergé et l'issue fermée (F2), mais la mesure live sur PC
  (≥ 1 cycle preview + take) reste à faire.
- Référence : `TOUT-TRAITER-2026-12-10.md` §1 (« Restes notés »).

### R5. Live = sidecar local, pas VPS — décision actée, à ne pas rouvrir sans décision

- **Décision tranchée le 2026-12-10, avec les faits : sidecar local, pas VPS.**
- Faits : retrait VPS 2026-08-24 (runbook) ; `main.go:89-90` rejette tout
  profil non embedded-local au boot ; timer mort + certificat expiré
  vérifiés en lecture seule ; en mode embedded-local le chemin mTLS
  workload n'est même pas câblé. **#399 ne bloque donc pas le live** ; elle
  devient un chantier de remise en service VPS (R2, R3).
- Référence : `TOUT-TRAITER-2026-12-10.md` §3.

### R6. Bastion B4 réel : preuve broker mTLS côté VPS

- **Bloque : VPS + Prism + jeton opérateur (Mathias).**
- État : mock fidèle au contrat prouvé en local (driver
  `npm run prove:bastion-b4` 10/10 PASS, vérifieur 12/12, broker 7/7),
  mais non prouvable hors VM : sidecar `zab-internal` sans port hôte,
  certificats montés depuis le VPS seulement, Prism sans code appelant,
  jeton opérateur requis. Le broker existe côté Orion (`verify.go` §6.2)
  et côté ZabGate (module `workload`) ; Prism n'a aucune implémentation
  broker/mTLS/delegation. Procédure exacte en 8 étapes dans le runbook.
- Référence : `FIX-TRAITABLE-2026-12-10.md` §6.

### R7. Bastion B8 installé : rejeu Prism sur PC Windows

- **Bloque : PC Windows de Mathias.**
- État : test `prism-integration-local` 3/3 (mock Prism réel en HTTP
  loopback, consommateur `OrionSceneControl` — lancement → Program/Preview
  → mutation live → panne Prism → reprise → arrêt → reprise à froid).
  Non prouvable hors VM : Prism installé (Electron, package Windows) exige
  le PC — procédure exacte en 6 étapes dans le runbook.
- Référence : `FIX-TRAITABLE-2026-12-10.md` §6.

### R8. Accès `anais` au VPS pour les diagnostics futurs des runners

- **Bloque : décision Mathias (droits `ubuntu` / `deploy` / `docker`).**
- État constaté : `anais` n'est pas dans le groupe `docker`, pas de `sudo`,
  `journalctl` illisible, `HOME=/`. Pour tout diagnostic futur des runners
  (logs `_diag`, `docker logs`), il faudra les droits `ubuntu`/`deploy`/
  `docker` — ou une décision de Mathias.
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §2 et §5.

### R9. Nettoyage VPS : commandes `docker logs zab-runner-orchestrator` d'août toujours vivantes

- **Bloque : à confirmer (hors périmètre du diagnostic, signalé à l'occasion).**
- État : très nombreuses commandes `docker logs … zab-runner-orchestrator`
  de l'utilisateur `ubuntu`, datant de 2026-08-04/05, toujours vivantes
  (CPU 8–9 min chacune), non touchées.
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §5.

## Rien à faire

### N1. Runs `File sizes` #81–84 queued — auto-annulation à 24 h

- Rien à faire : ils s'annuleront seuls à 24 h de file (#81 ~11:32Z le
  2026-12-11). Ne pas les relancer : ils pointent sur d'anciens SHA avec
  l'ancien `runs-on`. Le run #85 sur main actuelle est vert (F3).
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §5.

## Compteur

- **Faits : 3** (F1–F3) — **Décisions à prendre : 2** (D1–D2) —
  **Reste à faire : 9** (R1–R9) — **Rien à faire : 1** (N1).
