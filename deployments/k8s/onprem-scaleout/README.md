# `onprem-scaleout`: multi-controller scale-out on premises

Opt-in horizontal multi-controller scale-out, layered on `onprem-ha`.
With it, the controllers run numbered execution slots:

- the primary holds slot `0`;
- workers hold slots `1` and up, each with its own generator fleet;
- warm standbys hold no slot.

It is a fixed-mode reference overlay. Read
[Multi-controller horizontal scale-out](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#multi-controller-horizontal-scale-out)
before you use it.

## What it adds over `onprem-ha`

- **Controller Deployment:** `3` replicas, `RollingUpdate` with `maxSurge: 1`
  and `maxUnavailable: 1`, and `terminationGracePeriodSeconds: 90`, so a
  terminating slot holder can release its lease. The controller PDB uses
  `maxUnavailable: 1` instead of the base's `minAvailable`.
- **Scale-out settings:** `APEXLOAD_CONTROLLER_SCALE_OUT=true`,
  `APEXLOAD_CONTROLLER_MAX_SLOTS=2` and `APEXLOAD_CONTROLLER_STANDBYS=1`.
  `APEXLOAD_CONTROLLER_AUTOSCALING` is left unset, so it is `false`.
- **Peer key ring:** the Secret `apexload-controller-peer` (key `peer.key`) is
  mounted read-only (mode `0440`) at `/var/run/secrets/apexload-peer/peer.key`,
  which is what `APEXLOAD_CONTROLLER_PEER_KEY_FILE` points to.
- **Dedicated peer port:** `APEXLOAD_CONTROLLER_PEER_ADDR=":8090"`, with the
  container port `peer`. No Service exposes `8090`. The controller
  NetworkPolicy admits other controller pods to `8080` and `8090`.
- **Peer TLS:** the Secret `apexload-controller-peer-tls` is mounted at
  `/var/run/secrets/apexload-controller-peer-tls/`. The overlay sets
  `APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE`, `APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE`
  and `APEXLOAD_CONTROLLER_PEER_CA_FILE` to its files, along with
  `APEXLOAD_CONTROLLER_PEER_SCHEME=https` and
  `APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME=apexload-controller.apexload.svc.cluster.local`.
  The public API port stays plain HTTP behind the ingress.
- **Worker slot endpoints** (`slot-controller-endpoints.yaml`): a selectorless
  Service and EndpointSlice `apexload-controller-slot-<n>` for slots `1` to
  `7`. Only the controller holding slot `n` points its slice at itself. The
  `apexload-controller-active-endpoint` Role is widened to these names.
- **Worker slot generators** (`slot-generators.yaml`, `slot-generator-pdbs.yaml`):
  a headless Service and StatefulSet `apexload-generator-slot-<n>` for slots `1`
  to `7`, using the same image as slot `0`'s generators, each with a
  `maxUnavailable: 1` PDB. The `apexload-data-platform` ConfigMap sets
  `APEXLOAD_GENERATORS=dns://apexload-generator-slot-{slot}.apexload.svc.cluster.local:9090`.
  Slot `0` drops the suffix and resolves the base `apexload-generator`
  StatefulSet. Slot `n` resolves its own StatefulSet. The generator ingress
  NetworkPolicy selects every generator pod
  (`app.kubernetes.io/component: generator`).
- **Ingress:** `/internal` goes to `apexload-internal-deny`. That
  selectorless Service has no endpoints, so `/internal/*` never reaches a
  controller from outside. Other paths:
  - `/api/v1/generator-gateway/slots/<n>` goes to `apexload-controller-slot-<n>`;
  - `/api/v1/generator-gateway` goes to `apexload-controller-active`;
  - everything else goes to `apexload-controller`.
- **Egress:** if you apply `../onprem/egress-policies.example.yaml`, it
  already allows controllers to reach generators on `9090` and other
  controllers on `8080` and `8090`.
- **Static worker generators, no KEDA:**
  - `APEXLOAD_CONTROLLER_MAX_SLOTS=2` opens slots `0` and `1`, so slot `1`
    is the only worker slot that needs generators.
    `apexload-generator-slot-1` runs `replicas: 2`, the same size as the base
    `apexload-generator` StatefulSet that serves slot `0`.
  - `slot-2` to `slot-7` ship at `replicas: 0`. Opening those slots later
    needs no new manifests.

## Secrets to create first

Create these in the `apexload` namespace before you apply the overlay. The
overlay references them but does not create them. A pod whose Secret is
missing stays in `ContainerCreating`.

1. **Base Secrets.** `apexload-data-platform` and the others that
   [the base README](../onprem/README.md) lists. Scale-out also needs HA's shared
   PostgreSQL and Redis/Valkey.
2. **Peer HMAC key ring, `apexload-controller-peer`.** The `peer.key` file
   holds either a bare key of at least 32 bytes, raw or base64, or a key ring
   JSON `{"active": "<base64>", "previous": "<base64>"}`. Every controller
   reads the same Secret.

   ```bash
   kubectl -n apexload create secret generic apexload-controller-peer \
     --from-literal=peer.key="$(openssl rand -base64 32)"
   ```

   Controllers reload the file when it changes. Rotate in three steps
   (stage, promote, retire), as described under **Peer key rotation** in
   [Multi-controller horizontal scale-out](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#multi-controller-horizontal-scale-out).
   `peer-secret.example.yaml` shows the shape. It is not part of the
   kustomization.
3. **Peer TLS, `apexload-controller-peer-tls`.** The Secret holds three
   files:
   - `tls.crt`, with the DNS SAN
     `apexload-controller.apexload.svc.cluster.local` and the `serverAuth`
     extended key usage;
   - `tls.key`;
   - `ca.crt`, the CA that signed `tls.crt` and the only CA peers trust on
     this hop.

   The base runs with `APEXLOAD_ENV=production`. There, a scale-out
   controller refuses to start without peer TLS. `peer-tls-secret.example.yaml`
   has an `openssl` recipe and a cert-manager `Certificate`. The peer
   listener picks up a renewed `tls.crt`/`tls.key` without a restart. A new
   `ca.crt` needs a `kubectl -n apexload rollout restart deployment/apexload-controller`.
   See [Controller peer transport security](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#controller-peer-transport-security).

   **Service mesh instead of peer TLS.** Use this only when a mesh (Istio,
   Linkerd, ...) enforces STRICT mutual TLS between controller pods on port
   `8090`:
   - Remove the five peer TLS env entries
     (`APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE`, `..._TLS_KEY_FILE`,
     `..._CA_FILE`, `..._SCHEME`, `..._TLS_SERVER_NAME`) from
     `kustomization.yaml`.
   - Remove the `controller-peer-tls` volume mount and volume as well.
   - Add `APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true`, and skip this Secret.

   The controller cannot check the mesh: the setting is your attestation.

## Fixed mode, standbys and autoscaling

This overlay runs in **fixed mode**. The controller replica count is static,
and it ships no controller `ScaledObject`.

- **Keep `replicas >= APEXLOAD_CONTROLLER_MAX_SLOTS + APEXLOAD_CONTROLLER_STANDBYS`.**
  The shipped values are `3 >= 2 + 1`, and
  `deployments/k8s/scaleout_render_test.go` checks this rule. In fixed mode
  the controllers hold back `STANDBYS` live replicas without a slot, so that
  a standby can take over a slot whose holder goes away. With fewer live
  replicas than slots plus standbys, the highest worker slots stay closed
  rather than use the standby.
- **To add slots:** raise `APEXLOAD_CONTROLLER_MAX_SLOTS` and the Deployment
  replicas together. This overlay defines worker slots `1` to `7`, so it
  supports at most `8` slots.
  - The stored `controller_scaling.max_slots` setting (**Settings →
    Controllers**) can lower the slot count at run time. It cannot raise the
    count above `APEXLOAD_CONTROLLER_MAX_SLOTS`.
  - Size PostgreSQL connections for the new replica count; see
    [Controller Sizing & Capacity Calibration](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#controller-sizing--capacity-calibration).
  - Scale each newly opened slot's generators yourself, for example
    `kubectl -n apexload scale statefulset/apexload-generator-slot-2 --replicas=2`.
    A slot with no generators runs nothing.
- **To remove slots:** drain the worker slots first, then lower the
  settings. Follow
  [Rolling upgrades and disabling scale-out](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#rolling-upgrades-and-disabling-scale-out).
- **Controller autoscaling:** with
  `APEXLOAD_CONTROLLER_AUTOSCALING=true`, the primary opens and closes slots
  and KEDA scales the controller Deployment to match. Use the
  [Helm chart](../../helm/apexload/README.md)
  (`controller.scaleOut.autoscaling.enabled=true`) for this: it renders the
  controller `ScaledObject` on `apexload_controller_autoscaling{signal="desired_replicas"}`,
  by default with `minReplicaCount` `max(2, 1 + standbys)` and
  `maxReplicaCount` `max(2, maxSlots + standbys)`. This overlay does not.
- **Generator autoscaling:** this overlay sizes every slot's generator
  StatefulSet statically and leaves `APEXLOAD_GENERATOR_AUTOSCALING_OWNER`
  unset. If you set it to `keda` (for example by combining this overlay with
  `deployments/k8s/onprem-ha-autoscaling`),
  every active slot's generator StatefulSet also needs a KEDA `ScaledObject`,
  as `deployments/k8s/aks-scaleout/slot-keda-scaledobjects.yaml` ships.
  Without one, every run on that slot fails with "KEDA archive source hold
  requires identified autoscaling workload", because the controller cannot
  find the autoscaler it must hold while it collects the run's archive.

## Apply

1. Do steps 1 to 5 of
   [Deployment order](../onprem/README.md#deployment-order). This overlay
   replaces steps 6 and 7. Also point the generator `images` entry in this
   overlay's `kustomization.yaml` at your registry.
2. Create the Secrets above.
3. Render with a stable installation ID, then apply the rendered file. A raw
   `kubectl apply -k` would leave the `${APEXLOAD_FLEET_ID}`
   placeholders in place. The script needs
   an absolute `--output` path that does not exist yet: when you render
   again (a retry, an upgrade or a rollback), use a new path or delete the
   old file first.

   ```bash
   export APEXLOAD_FLEET_ID=onprem-production-1
   scripts/render-onprem-manifests.sh --overlay-dir deployments/k8s/onprem-scaleout \
     --output /tmp/apexload-onprem-scaleout.yaml
   kubectl apply -f /tmp/apexload-onprem-scaleout.yaml
   ```

4. Check the rollout:
   - every controller pod is ready;
   - `GET /api/v1/system/controllers` lists slots `0` and `1` held and one
     standby;
   - `/api/v1/system/execution-readiness` answers `200` on the primary.

To upgrade an install that already runs, do not apply this overlay
directly. Follow
[Upgrading an existing install to this release](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#upgrading-an-existing-install-to-this-release).
It covers the migrations, the drain to one slot, the order in which peer TLS
goes in, and the rollback.

## Runbook sections

- [Multi-controller horizontal scale-out](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#multi-controller-horizontal-scale-out):
  slots, forwarding, the peer port, key rotation, clock skew and slot drain.
- [Controller peer transport security](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#controller-peer-transport-security):
  peer TLS, certificates, the mesh alternative, and switching a running fleet.
- [Upgrading an existing install to this release](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#upgrading-an-existing-install-to-this-release)
- [Rolling upgrades and disabling scale-out](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#rolling-upgrades-and-disabling-scale-out)
- [Controller Sizing & Capacity Calibration](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#controller-sizing--capacity-calibration)
