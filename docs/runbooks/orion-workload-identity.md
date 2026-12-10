# Orion workload identity (software-P256)

This runbook records the étage 1 wiring for the Orion workload route. It is
intentionally separate from a closure report: it documents the deployment
contract and the remaining qualification work.

## Identity and topology

The current dev VPS identity is:

```text
WORKLOAD_ENVIRONMENT=production
WORKLOAD_NAME=orion
WORKLOAD_INSTANCE_ID=orion-1
ORION_WORKLOAD_SAN=spiffe://zab/workload/orion/production/orion-1
```

Orion reaches the Gate workload mTLS sidecar at:

```text
https://zabgate-workload.internal:4402
```

The sidecar terminates client mTLS, validates the Orion certificate and
forwards the request to the Gate workload endpoint. The certificate authority
and Orion client material are mounted from the VPS only:

```text
/etc/zab/workload-orion/orion-client-cert.pem
/etc/zab/workload-orion/orion-client-key.pem
/etc/zab/workload-orion/ca.pem
/etc/zab/workload-orion/canvas-trust.json
```

`docker-compose.prod.yml` mounts `/var/lib/zab/workload-orion` read-only at
that path. The Orion image runs as the distroless nonroot user (UID 65532), so
the directory must be traversable by that user, the private key must be mode
`0600` and owned by UID 65532, and public certificate/trust files may be
read-only.

`canvas-trust.json` is a JSON object mapping each Canvas signing `kid` to its
32-byte Ed25519 public key encoded with standard RFC 4648 base64. It is not a
base64url JWS segment; using the latter makes Orion refuse the surface at boot.

## Configuration contract

The deploy workflow writes the following non-secret values from the Orion
`production` environment variables:

```text
ORION_WORKLOAD_ZABGATE_URL
ORION_WORKLOAD_CLIENT_CERT_PATH
ORION_WORKLOAD_CLIENT_KEY_PATH
ORION_WORKLOAD_CA_PATH
ORION_WORKLOAD_SAN
ORION_CANVAS_TRUST_PATH
ORION_CANVAS_LOCATOR_PREFIX
ORION_OWNER_ID
ORION_TENANT_ID
```

The private key, issued certificate, CA and Canvas trust material must never be
committed, copied into the image, printed in CI, or placed in GitHub variables.
Only the file paths and identity metadata belong in the deploy configuration.

`ORION_OWNER_ID` and `ORION_TENANT_ID` are not arbitrary defaults. They must
match the owner and tenant claims in the Canvas resolved-scene-ref that Orion
is expected to consume. The values used for the current dev activation were
read from a live Canvas issuance: owner
`7b33a262-781f-464f-b3c7-e6f1f3c0fe9f`, tenant
`adr-blue-012-fixture`. The tenant name identifies a fixture and is not proof
of a production business tenant.

## Provisioning and rotation

The Orion client certificate was issued by ZabAuth through a workload challenge
bound to the real node proof key and the exact Orion SAN. The current Auth
policy caps workload certificates at 600 seconds. This means the first
provisioned certificate is a bootstrap artifact, not a complete production
rotation solution.

The production compose now includes a dedicated `orion-workload-identity-agent`
whose challenge binding is `orion/production/orion-1`. It is separate from the
Gate agent even though both use the node's provisioned software-P256 proof key.
The host installs `orion-workload-identity-rotation.timer`, which runs the
rotation coordinator every two minutes. When less than four minutes remain, the
coordinator creates a fresh P-256 key, obtains the Auth challenge and
certificate through the Unix-socket agent, validates the exact SAN, clientAuth
EKU and key/certificate match, replaces the material, and restores the
previous pair if the container does not become healthy. The old pair is kept
until the health check succeeds. Never log certificate bodies, private keys,
challenge responses or secret values.

## Hot-reload: no restart on rotation (#399, option B)

Since `Anaïs-Recherche-orion-399-hotreload`, Orion reloads the workload
material in place instead of requiring a restart to pick it up
(`internal/workload.CertReloader`, wired in `cmd/orion/scene_intent_wiring.go`):

- Every new mTLS handshake re-reads the three files and, when any bytes
  changed, re-validates the pair (exact SAN, clientAuth EKU, key/certificate
  match, currently valid — the same checks the coordinator runs before
  installing) and swaps it in. New handshakes present the new identity;
  already-established connections are never touched, so a rotation cuts
  nothing — no 1006, no 1001, no reconnect.
- The `x-workload-certificate-sha256` header follows the loaded pair, and
  the workload transport opens one handshake per call (no keep-alive), so
  the header and the presented peer certificate can never disagree across
  a rotation.
- The workload CA pool is reloaded the same way and the server chain is
  verified against it (the CA is long-lived — valid until Nov 2028 — and
  re-emitted verbatim, so this is a completeness guard, not the loop).
- A reload that fails (torn write, mismatched pair — the coordinator
  replaces the cert file before the key file, so a transient mismatch is
  part of every rotation) keeps serving the previous identity and logs
  the rejection; the next handshake retries. Only a boot-time load
  failure is fatal.

**Coordinator change required (host side, not in this repo):** the
rotation script must stop restarting Orion. Replace
`docker_restart_and_wait()` with a wait for the container to stay
healthy plus a check that Orion serves the new identity — e.g. poll
`docker logs orion` for `workload identity reloaded … cert_sha256=<new>`
(or compare the fingerprint in the next workload call's
`x-workload-certificate-sha256` header against the installed cert) and
restore the previous pair if the new fingerprint never appears within
the health timeout. Until that change lands, the restart loop — and
#399 — survive despite the code: the code removes the NEED for a
restart, the script removes the restart itself. This change needs
Bastion clearance (same as any change to the rotation path).

## Qualification checklist

The route is eligible for further validation only after all of these are
observable on the target VPS:

1. Orion starts with the read-only identity mount and logs that the scene-intent
   surface is wired.
2. The client certificate chains to the current workload CA, has clientAuth
   EKU, and has the exact Orion SAN.
3. A real Canvas resolved-scene-ref is accepted through Gate and a mismatched
   owner, tenant, locator, signature, expired reference or wrong SAN is
   rejected.
4. Plaintext access to the mTLS sidecar and spoofed identity headers are
   rejected.
5. Certificate rotation completes before the 600-second TTL and Orion remains
   healthy across the replacement — with zero restarts and zero dropped
   connections (hot-reload, #399 option B): the container uptime must not
   reset across a rotation, and the workload identity log must show
   `workload identity reloaded` with the new fingerprint.

Until those checks are recorded, this wiring is a dev-VPS deployment step and
not a production qualification or closure of the related issues.
