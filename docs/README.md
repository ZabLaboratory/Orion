# Orion — index de la documentation

> **Statut — dernière vérification : 2026-12-08.**
> **Version : 2.0.3** (fichier `VERSION`, tag `v2.0.3` et section
> `CHANGELOG.md` alignés ; vérifié par `scripts/check-version.sh` et
> `version_test.go`).
> **État : actif, mais fragile en production.** Dernier commit 2026-10-19
> (merge #469). **21 issues ouvertes**, dont **2 incidents de production ouverts
> depuis le 2026-08-17** — lire « Incidents ouverts » dans le
> [README](../README.md) avant tout usage en production.
> **Ne pas déployer en production sans avoir lu #399 et #398.**

Orion est le **runtime local d'exécution des shows** (Go) : il admet les
capsules signées ZabCanvas, exécute leurs programmes Blue validés et publie
les mutations LSML au récepteur LSDP natif. Solar rend avec Retina
(porteur PC/desktop de Vision, chapeau du rendu LSML ; Iris en est le
porteur mobile Android, hors de ce chemin), Pulsar
compose et diffuse, Prism pilote via ZabGate.

```mermaid
flowchart LR
    Canvas["ZabCanvas<br/>capsules signées"] --> Orion["Orion (ce repo)<br/>admission + Blue + LSDP natif"]
    Orion --> Solar["Solar → Retina (Vision PC)<br/>rendu LSML"]
    Orion --> Pulsar["Pulsar<br/>composition / RTMP"]
    Prism["Prism<br/>cockpit opérateur"] -->|"scene-intent<br/>via ZabGate"| Orion
```

## Ce que c'est / ce que ce n'est pas

- **C'est :** le décideur du switch en live (voir
  [Autorité de switch](architecture/switch-authority.md)), l'admission des
  scènes, l'exécution Blue, la publication LSDP native. Stateless depuis
  #15 / #331.
- **Ce n'est pas :** un moteur de rendu (Solar/Retina), un service de
  diffusion (Pulsar), l'ancien Orion « stream + WHIP / MediaMTX » (mort en
  juin 2026), un service déployable tel quel en production aujourd'hui
  (#399, #398 ouverts).

## Architecture

| Document | Contenu |
|---|---|
| [architecture/overview.md](architecture/overview.md) | Frontières, admission et identités, exécution Blue, publication native, sélection déclarative, défaut #398, dépendances vendues. |
| [architecture/switch-authority.md](architecture/switch-authority.md) | **Décision canonique inter-repos : Orion décide, Pulsar exécute, Prism transmet.** |
| [development/source-render-boundary.md](development/source-render-boundary.md) | Frontière source / rendu (contrats de source et d'admission). |
| [development/scene-control.md](development/scene-control.md) | Sélection déclarative des scènes (`orion.scene-control.v1`). |
| [development/scene-feature-map.md](development/scene-feature-map.md) | Carte des fonctionnalités. |
| [development/extending-orion.md](development/extending-orion.md) | Ajouter une capacité. |
| [development/maturity.md](development/maturity.md) | Maturité locale et preuves (campagne 2026-10-05, verdict `PASS_LOCAL_READY_FOR_PRISM_INTEGRATION`). |

## Contrats

| Document | Contenu |
|---|---|
| [contracts/README.md](contracts/README.md) | Index : `orion.scene-control.v1`, `orion.lane-commit.v1`, admission `scene-intent`, contrats voisins. |
| [contracts/continuum-emitter.md](contracts/continuum-emitter.md) | Émetteur Continuum : Orion décide, Continuum journalise et rejoue ; mergé 2026-12-11, inerte sans `ORION_CONTINUUM_SOCKET`, activation production non faite. |
| [contracts/phase3-wire-contract.md](contracts/phase3-wire-contract.md) | Contrat wire phase 3. |
| [contracts/embedded-local-contracts.md](contracts/embedded-local-contracts.md) | Contrats embedded-local. |

## Runbooks

| Document | Contenu |
|---|---|
| [runbooks/README.md](runbooks/README.md) | **Incidents #399 et #398** (symptômes, causes, mesures avant fermeture, interdits), reprise native, diagnostic de base. |
| [runbooks/native-recovery.md](runbooks/native-recovery.md) | Reprise native. |
| [runbooks/orion-workload-identity.md](runbooks/orion-workload-identity.md) | Identité workload mTLS (contexte #399). |
| [runbooks/](runbooks/) | Autres runbooks (canary, CI, déploiements Solar, rollback). |

## Décisions (ADR)

- [adr/ADR-INDEX.md](adr/ADR-INDEX.md) — index des **16 ADR** (`docs/adr/`,
  001–003, 006–018 ; **ADR 004 et 005 absentes**). Les ADR sont des traces
  historiques : `internal/api/public.go` fait foi pour les routes, pas les ADR.

## Travail restant

- [WORK-ITEMS.md](WORK-ITEMS.md) — problèmes, gravités, preuves, actions
  vers 20/20 (P0 : #399, #398).

## Règles de lecture

- Les ADR et runbooks anciens sont des **traces historiques, pas la vérité
  des routes** — `internal/api/public.go` fait foi.
- `artifact_set_digest`, `scene_digest` et `scene_version` peuvent différer :
  ne jamais les substituer.
- Un port ouvert ne prouve pas la readiness (`GET /api/v1/ready`).
