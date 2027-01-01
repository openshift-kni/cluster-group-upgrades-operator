# Use case examples
## Requirements
The spoke cluster must have the LCA operator installed. With the recommended
`backupContent` path, OADP is **not** required on the spoke: TALM copies the
curated backup definition to the spoke as a `BackupContent` object (see the
[BackupContent](#backupcontent) section) and LCA applies it at pre-pivot.

`oadpContent` and `backupContent` are **mutually exclusive** on a single
`ibuSpec`, enforced by a CEL validation on the IBGU CRD (message
`oadpContent and backupContent are mutually exclusive`), not only by the CRD
field descriptions: an IBGU that sets both is rejected at admission. See
["Using backupContent"](#using-backupcontent) for a worked IBGU example.

### Deprecated: oadpContent

The `oadpContent` path is retained for backward compatibility and **requires the
OADP operator on the spoke**. A platform backup configmap can be created on the
hub cluster and IBGU will propagate it to spokes.
```
$ cat oadp.yaml
apiVersion: velero.io/v1
kind: Backup
metadata:
  name: acm-klusterlet
  annotations:
    lca.openshift.io/apply-label: "apps/v1/deployments/open-cluster-management-agent/klusterlet,v1/secrets/open-cluster-management-agent/bootstrap-hub-kubeconfig,rbac.authorization.k8s.io/v1/clusterroles/klusterlet,v1/serviceaccounts/open-cluster-management-agent/klusterlet,scheduling.k8s.io/v1/priorityclasses/klusterlet-critical,rbac.authorization.k8s.io/v1/clusterroles/open-cluster-management:klusterlet-work:ibu-role,rbac.authorization.k8s.io/v1/clusterroles/open-cluster-management:klusterlet-admin-aggregate-clusterrole,rbac.authorization.k8s.io/v1/clusterrolebindings/klusterlet,operator.open-cluster-management.io/v1/klusterlets/klusterlet,apiextensions.k8s.io/v1/customresourcedefinitions/klusterlets.operator.open-cluster-management.io,v1/secrets/open-cluster-management-agent/open-cluster-management-image-pull-credentials" 
  labels:
    velero.io/storage-location: default
  namespace: openshift-adp
spec:
  includedNamespaces:
  - open-cluster-management-agent
  includedClusterScopedResources:
  - klusterlets.operator.open-cluster-management.io
  - clusterroles.rbac.authorization.k8s.io
  - clusterrolebindings.rbac.authorization.k8s.io
  - priorityclasses.scheduling.k8s.io
  includedNamespaceScopedResources:
  - deployments
  - serviceaccounts
  - secrets
  excludedNamespaceScopedResources: []
---
apiVersion: velero.io/v1
kind: Restore
metadata:
  name: acm-klusterlet
  namespace: openshift-adp
  labels:
    velero.io/storage-location: default
  annotations:
    lca.openshift.io/apply-wave: "1"
spec:
  backupName:
    acm-klusterlet

$ oc create configmap oadp-cm -n openshift-adp --from-file oadp.yaml
```
Notice that `.metadata.annotations["lca.openshift.io/apply-label"]` has one more item compared to normal IBU platfrom backup.
`rbac.authorization.k8s.io/v1/clusterroles/open-cluster-management:klusterlet-work:ibu-role` this object is used by manifest work agent to access IBU object and it should be restored after pivot or else CGU can not see the status of IBU.

## Step by step
User can start the upgrade for a set of clusters by creating an IBGU with `Prep` action.
```yaml
    plan:
    - actions:        
      - Prep   
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 15
```
After the actions is completed, user can abort the failed cluster if there are any, by adding `AbortOnFailure` to the plan
```yaml
    plan:                     
    - actions:        
      - Prep   
      rolloutStrategy:            
        maxConcurrency: 200
        timeout: 15
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
```

The following command can be used to append an item to plan list:
```
oc patch ibgu <ibgu-name> --type=json -p '[{"op": "add", "path": "/spec/plan/-", "value": {"actions": ["AbortOnFailure"], "rolloutStrategy": {"maxConcurrency": 200, "timeout": 30}}}]'
```

After completion, user can continue the upgrade by adding `Upgrade` to the plan. This action only selects the managed clusters that have successfully completed prep.
``` yaml
    plan:
    - actions:
      - Prep
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 15
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
    - actions:
      - Upgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 60
```
Similar to the prep, after action completion user can abort cluster that have failed upgrade by adding `AbortOnFailure` to the plan.
``` yaml
    plan:
    - actions:
      - Prep
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 15
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
    - actions:
      - Upgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 60
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
```
Finally, user can finalize the upgrade by `FinalizeUpgrade` to the plan. 
``` yaml
    plan:
    - actions:
      - Prep
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 15
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
    - actions:
      - Upgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 60
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
    - actions:
      - FinalizeUpgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
```
## All actions together
User can create all the actions from the beginning without the need to manually add actions after previous action is completed. 
``` yaml
    plan:
    - actions:
      - Prep
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 15
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
    - actions:
      - Upgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 60
    - actions:
      - AbortOnFailure
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
    - actions:
      - FinalizeUpgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 10
```
By doing this after each action item is completed the next action item automatically starts. Note that using this method, clusters that fail `Prep` or `Upgrade` automatically are aborted and transition to `Idle` state and there will be no time for troubleshooting them.
## Single CGU with manual abort
User can put all actions in one item, IBGU will create only one cgu for all of the actions.
```yaml
    plan:
    - actions:
      - Prep
      - Upgrade
      - FinalizeUpgrade
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 200
```
In case there are clusters that have failed `Prep`or `Upgrade`, user can create a separate IBGU with `Abort` action and select the clusters manually using `spec.clusterLabelSelectors`.

Similarly to rollback successful upgrades or to abort successful prep, a separate IBGU can be created.

## Using backupContent
The recommended way to supply the platform backup is a hub `BackupContent` object referenced from `ibuSpec.backupContent`. During `Prep`, TALM resolves each reference to the `BackupContent` of that name in the IBGU's namespace and copies it into the Prep `ManifestWork` as a spoke `BackupContent` (see the [BackupContent](#backupcontent) section). No OADP operator or `oadp-cm` configmap is needed on the spoke for this path.
```yaml
apiVersion: lcm.openshift.io/v1alpha1
kind: ImageBasedGroupUpgrade
metadata:
  name: upgrade-example
  namespace: default
spec:
  clusterLabelSelectors:
    - matchExpressions:
        - key: name
          operator: In
          values:
            - spoke1
  ibuSpec:
    seedImageRef:
      # Use a seed whose format supports backupContent (LCA seed format >= 5);
      # an older seed is blocked with BackupContentUnsupportedSeed.
      image: quay.io/example/seed-image:<seed-version>
      version: "<seed-version>"
    backupContent:
      - name: ibu-platform-and-apps
  plan:
    - actions: ["Prep"]
      rolloutStrategy:
        maxConcurrency: 200
        timeout: 15
```
Each entry in `backupContent` names a hub `BackupContent` object that must already exist in the IBGU's namespace (`ibu-platform-and-apps` matches the [sample](../../config/samples/lcm_v1alpha1_backupcontent.yaml)); a reference that does not resolve blocks the IBGU terminally with `BackupReferenceUnresolvable` (see ["Terminal pre-flight blocks"](#terminal-pre-flight-blocks-plan-completion-and-the-start-deadline)). `oadpContent` and `backupContent` are mutually exclusive (see ["Requirements"](#requirements)).

A follow-up **Upgrade-only** IBGU (one whose plan has no `Prep` item) must carry the **same `backupContent` list** as the Prep IBGU. The Upgrade stage does not copy any `BackupContent` (only `Prep` does), but the list is still propagated into the spoke IBU, and LCA re-reads those spoke `BackupContent` objects — the ones the Prep IBGU copied — at pre-pivot. The reference pre-flight only validates `backupContent` for a plan that contains a `Prep` item, so a wrong or omitted list on an Upgrade-only IBGU is **not** caught on the hub and instead fails in LCA at pre-pivot. Keep the list identical to the Prep IBGU's.

# Reconcile
## Ensuring manifests
IBGU lists all cgus that have this ibgu as their owner via ibgu label.
IBGU goes through all plan items in the ibgu and generates the corresponding cgu for that plan item. 
- If the cgu exist
    - if cgu is completed, ibgu moves on to the next plan item.
    - if cgu is not completed, reconcile again until it is completed.
- if the cgu does not exist, create the cgu
### Creating cgu for plan item
for every action in the plan item, generate the corresponding IBU. Create a manifestworkreplicaset that contains the ibu and the clusterrole that allows manifestwork agent to modify ibu.
For prep, the manifestworkreplicaset also contains the manifests in the `oadpContent`. If `spec.ibuSpec.seedImageRef.pullSecretRef` is set, the controller copies that secret (read from the IBGU's namespace on the hub) into the manifest list; the secret is recreated on the spokes in the `openshift-lifecycle-agent` namespace. A set `pullSecretRef` that names a secret missing from the hub is a misconfiguration caught by the reference pre-flight gate as a terminal block (`SeedPullSecretNotFound` when the secret is the only thing missing; a missing `backupContent`/`oadpContent` reference blocks first with `BackupReferenceUnresolvable`, whose message still names the secret too) — the Prep cgu is never created without the secret. A plan with no `pullSecretRef` copies no secret.
After creating all the manifestworkreplicasets create a cgu containing the manifestworkreplicasets. If the upgrade action is in the plan item, the cgu will disable auto import before start and re enables it after completion.

### Resolving the cluster set
IBGU resolves the cluster set **once** and freezes it, and each generated cgu narrows that frozen set with its own label selector:
- Before the first cgu, the empty-set pre-flight gate resolves `spec.clusterLabelSelectors` against the `ManagedClusters` through the uncached reader, narrows the result to the clusters eligible for plan item 0's action, and freezes those names. The frozen set is therefore **the clusters plan item 0 acts on**, not every cluster the selector matches: for an `Upgrade`-only IBGU it is the matching clusters that already carry `ibgu-prep-completed`. Plan item 0's cgu receives the names as a selector on ACM's `name` label (`name In (<names>)`), and that selector is the frozen record for the whole IBGU. The selector matches by name, not by object. `ManagedClusters` added after this point with other names do not join the rollout. A `ManagedCluster` deleted and recreated with the same name during the rollout does join it: IBGU can copy the original cluster's completed-action labels to the replacement from CGU status, so a later step can act on it without that action having run on the new object.
- For every later plan item, IBGU reads the frozen names back from plan item 0's cgu and hands the item's cgu one or more `clusterLabelSelectors` entries that **each** carry the frozen set as `name In (<names>)` plus that item's action requirement: `Upgrade` needs `ibgu-prep-completed`, `Abort` needs `ibgu-upgrade-completed` to be absent, `Rollback`/`FinalizeUpgrade` need `ibgu-upgrade-completed`, `FinalizeRollback` needs `ibgu-rollback-completed`, and `AbortOnFailure` gets two entries (failed `Prep` or failed `Upgrade`) because a single selector ANDs its requirements. The cgu unions its entries, so because every entry carries the `name In (...)` requirement the union can only select clusters inside the frozen set.
- **Only plan item 0 is evaluated up front.** A first step that selects nothing is a spec error, so the IBGU is blocked terminally (`NoClustersMatchSelector` or `NoEligibleClusters`) before any cgu exists. A later step that selects nothing is a normal outcome (for example `AbortOnFailure` when nothing failed): IBGU does not resolve it, the step's cgu is created anyway, narrows the frozen set by label itself, selects nothing and completes. A cluster deleted mid-rollout likewise just stops matching: nothing needs to filter or report it, and no later plan item is blocked.
- `ManagedCluster` labels remain the authoritative carrier across IBGUs, so a separate `Abort` IBGU still narrows correctly. IBGU writes the `ibgu-<action>-(completed|failed)` labels from its synced status *before* it creates the next plan item's cgu, and each cgu resolves its own selectors in its own reconcile, after that write.

### Terminal pre-flight blocks, plan completion, and the start deadline

Before the first cgu is created, IBGU runs a set of **pre-flight gates**. An IBGU that fails a gate ends in a **durable terminal block** and never starts on its own later — a block that cleared hours after the operator acted would start a rollout at a time nobody chose, possibly outside the maintenance window (design `ibgu-ibu-v2-hub-design-options.md`, D2 "Empty set is terminal" and D4 "Blocks never resume on their own").

Both the terminal block and plan completion are recorded on the **`Succeeded` condition**, but they behave differently. The behaviour is keyed off the reason, not merely the presence of `Succeeded`:

| `Succeeded` | reason | kind | behaviour |
| ----------- | ------ | ---- | --------- |
| `False` | a block reason (`NoClustersMatchSelector`, `NoEligibleClusters`, `BackupReferenceUnresolvable`, `SeedPullSecretNotFound`, `SeedImageUnreadable`, `BackupContentUnsupportedSeed`, `PreflightWindowExpired`) | **pre-flight block** | **permanent**: never cleared by a restart or an appended plan item. Recovery is delete-and-recreate. |
| `True`  | `Completed`             | **plan completion** | the plan ran to the end with no failure. Final for its generation; appendable (see below). |
| `False` | `CompletedWithFailures` | **plan completion** | the plan ran to the end, but at least one cluster recorded a failed action in `status.clusters[].failedActions`, or a plan-item cgu ended `Succeeded=False` (e.g. a precaching failure with no available cluster, or a batch that timed out before any cluster started). Final for its generation; appendable (see below). |

`Progressing` is mirrored to `False` with the same reason at every terminal point, so existing consumers of `Progressing` (ACM UI, ZTP, scripts) see the IBGU stopped. The gates and the plan loop otherwise keep using `Progressing` for current state.

**A pre-flight block is permanent.** Once a block is recorded, `ensureManifests` returns immediately on every later reconcile without re-running any gate or the plan loop, so neither a late-matching `ManagedCluster` nor an appended plan item can revive it.

**A plan completion is final only for the generation it was recorded against.** The completion is stamped with `metadata.generation` on the condition's `observedGeneration`. A restart, or a late-matching `ManagedCluster` (which does not change the spec), leaves the IBGU finished — its completion's `observedGeneration` still matches the current generation, so `ensureManifests` short-circuits. **Appending a plan item resumes it.** The plan is the only mutable spec field (`ibuSpec` and `clusterLabelSelectors` are immutable; the plan is append-only), so a completion whose `observedGeneration` is *older* than the current generation means items were appended: IBGU drops `Succeeded`, sets `Progressing=InProgress`, and runs the plan loop. Earlier plan items keep their cgus (the pre-flight gates do not run again), and appended items act on the **frozen cluster set** recorded in plan item 0's cgu — never a re-resolved selector. `Succeeded` is re-written with the new generation when the appended items finish. This is what keeps the documented incremental workflow (["Step by step"](#step-by-step)) working, including appending `AbortOnFailure` after a `CompletedWithFailures` run to abort the clusters that failed.

**Every pre-flight failure is terminal at once.** A failed gate blocks the IBGU immediately — there is no retry and no grace window. The gate reasons are: no `ManagedCluster` matches the selector (`NoClustersMatchSelector`); the base set is non-empty but none is eligible for plan item 0's action (`NoEligibleClusters`); an unresolvable `backupContent`/`oadpContent` reference (`BackupReferenceUnresolvable`), or (for a plan with a Prep item) a set `pullSecretRef` that names a secret missing from the hub (`SeedPullSecretNotFound` when the secret alone is missing; a missing backup reference takes precedence and blocks with `BackupReferenceUnresolvable`, naming the secret in its message too); a seed image that cannot be read — registry unreachable, pull secret missing/unreadable, transport error (`SeedImageUnreadable`); and `spec.ibuSpec.backupContent` paired with a seed image older than the first format that supports it (`BackupContentUnsupportedSeed`). A blocked IBGU must be **deleted and recreated** after the cause is fixed.

**Do not delete an IBGU-owned cgu.** The controller creates the plan-item cgus and owns their lifecycle; an item whose selector matches no cluster (for example `AbortOnFailure` when nothing failed) still creates a cgu, which simply selects nothing and completes. Deleting an owned cgu out of band is unsupported: plan item 0's cgu carries the **frozen cluster set**, which is unrecoverable once gone, and a later item's cgu would be recreated and re-run against *current* `ManagedCluster` labels instead of the frozen set. **To stop an IBGU, delete the IBGU** (its cgus are garbage-collected with it), not an individual cgu.

**Pre-flight reads bypass the cache.** The gates read `ManagedClusters`, `BackupContent`/`ConfigMap` references and the seed pull secret through the manager's **uncached API reader**, and the Prep-cgu manifest builders that copy those references read through the same uncached reader in the same reconcile, so a resource applied alongside the IBGU (for example in the same GitOps sync) is read directly from the API server rather than a lagging informer cache. This is what makes it safe for every failure to be terminal immediately: a `NotFound` or empty result reflects the real cluster state, not cache lag. The terminal gates themselves are guarded the other way too: when the cached owned-cgu list is empty, IBGU re-lists the owned cgus through the uncached reader and runs the gates and the start deadline **only if that list is also empty** — so a cgu this controller just created but the informer cache has not yet caught cannot be mistaken for a never-started IBGU and blocked. To avoid ordering races, apply **every object the pre-flight reads and treats as terminal when missing** — `BackupContent`, referenced `oadpContent` `ConfigMap`s, the seed `pullSecretRef` secret, and the selector-matching `ManagedCluster` labels — **before** the IBGU, for example in an earlier Argo CD / GitOps **sync wave**, so they all exist by the time the IBGU is first reconciled. Any of them applied in the same sync wave as the IBGU can still be absent on the first reconcile and trip a permanent block.

Plan item 0's eligible cluster set is resolved **once** by the empty-set gate (through the uncached reader), and the first cgu is created from that exact set — plan item 0 never re-resolves the selector in the plan loop. Because the gate and the first cgu share one resolution, they can never disagree, so there is no empty-set race to re-check and the pre-flight never requeues; a genuine API fault returns an error and requeues with normal backoff, still bounded by the start deadline below.

The gates run in order **empty cluster set → references → seed format**, so a hub-only, deterministic failure (a selector typo, a missing `BackupContent`) is reported with its own reason before any registry read.

**The seed image registry must be trusted by the cluster.** The seed-format gate reads the image's format label from the registry inside the TALM manager, over HTTPS, so the registry's certificate must verify against the cluster's image-pull trust configuration, not just the CAs baked into the operator image. The gate therefore adds two bundles to the system pool it verifies with: the ConfigMap referenced by `image.config.openshift.io/cluster.spec.additionalTrustedCA` (one key per registry; the usual disconnected setup), and `openshift-config-managed/trusted-ca-bundle` (the merged system plus `proxy.config.openshift.io/cluster.spec.trustedCA` bundle). Supply the CA through one of those two fields — not through a `MachineConfig` alone. A CA that exists only in the node trust store is visible to CRI-O on the nodes but not to the IBGU pre-flight: the gate fails with `SeedImageUnreadable` and an `x509: certificate signed by unknown authority` message, and the IBGU is blocked terminally. The opt-out annotation `lcm.openshift.io/ibgu-skip-seed-compatibility-check` (set to any value, e.g. `""`) skips the check; it is for **lab use only** and should not be set on production IBGUs.

**Start deadline.** Even when every gate passes, the first cgu must be created within a fixed **5-minute start deadline** measured from the IBGU's `metadata.creationTimestamp` — the moment the operator acted. If TALM was down past that deadline and recovered, a now-passing pre-flight is blocked terminally (`PreflightWindowExpired`) rather than starting a rollout outside the chosen maintenance window. The deadline is a fixed constant with no annotation override, and it applies only before the first cgu — appended items (cgus already exist) are never gated on it.

> **Release note.** Every IBGU pre-flight failure is now **terminal immediately**, with no retry: an empty IBGU (no `ManagedCluster` matches the selector, or none is eligible for plan item 0), an unresolvable reference, an unreadable seed image, or an incompatible seed blocks the IBGU (`Succeeded=False`) and creates no cgu. Recovery is **delete-and-recreate** after fixing the cause. The `lcm.openshift.io/ibgu-preflight-retry-seconds` annotation and the transient grace window it configured have been **removed** (the annotation is ignored if set); pre-flight reads now go through the uncached API reader so cache lag cannot cause a false block. The first cgu must still be created within a fixed **5-minute start deadline** from creation, otherwise the IBGU is blocked with `PreflightWindowExpired` instead of starting a late rollout. A plan that finishes with a failed cluster action (or a plan-item cgu that ends `Succeeded=False`) reports `Succeeded=False`, reason `CompletedWithFailures`. Appending a plan item to a *completed* IBGU still resumes it; a terminal pre-flight block requires delete-and-recreate. **Finish or delete any in-flight IBGU before upgrading TALM:** an IBGU created under an earlier TALM is not migrated across the upgrade — one that already created its cgus continues from them, while one that never started is blocked terminally (a failing gate, or the start deadline once its creation is more than 5 minutes old) and must be deleted and recreated.

## Sync status
ibgu lists all cgus that are created by this ibgu and sorts them by the planIndex so that order of actions in the status will be correct. It then reads the status of cgus and add failed and completed actions to clusters field of ibgu. For failed actions ibgu also gathers the reason and message for that condition.

Example of ibgu status:

```yaml
status:
  clusters:
  - completedActions:
    - action: Prep
    - action: AbortOnFailure
    failedActions:
    - action: Upgrade
      message: "failed upgrade"
    name: spoke1
  - completedActions:
    - action: Prep
    - action: Upgrade
    - action: FinalizeUpgrade
    name: spoke4
  - completedActions:
    - action: AbortOnFailure
    failedActions:
    - action: Prep
      message: "failed prep"
    name: spoke6

```

## Labelling managed clusters
Some ibgu actions only run on managed clusters that have certain labels

| action             | managed cluster label                                                         |
| ------------------ | ----------------------------------------------------------------------------- |
| `FinalizeUpgrade`  | `lcm.openshift.io/ibgu-upgrade-completed`                                     |
| `FinalizeRollback` | `lcm.openshift.io/ibgu-rollback-completed`                                    |
| `AbortOnFailure`   | `lcm.openshift.io/ibgu-upgrade-failed` or `lcm.openshift.io/ibgu-prep-failed` |
| `Upgrade`          | `lcm.openshift.io/ibgu-prep-completed`                                        |
| `Rollback`         | `lcm.openshift.io/ibgu-upgrade-completed`                                     |

Notice that Rollback only selects clusters that have upgrade completed label. If upgrade fails almost always the hub cluster and IBGU controller can not manage the spoke cluster. So we rely on the IBU autorollback to handle failed upgrades.

`Abort` ibgu action only runs when `lcm.openshift.io/ibgu-upgrade-completed` is not present.

IBGU applies these labels according to its current status. After a successful `Abort`, `FinalizeUpgrade`, `FinalizeRollback` or `AbortOnFailure` IBGU removes these labels from the respective managed cluster.

# BackupContent

`BackupContent` (`lcm.openshift.io/v1alpha1`) is a hub-side, namespaced kind that holds a
curated backup definition for an upgrade path. One object is one backup definition, and it
outlives any single IBGU so definitions can be reused across upgrades. Its `spec` is LCA's
exported `BackupContentSpec` (`lca.openshift.io/v1`) type directly, with no wrapper field, so
a hub entry and its spoke copy differ only in `apiVersion` and namespace. During IBGU `Prep`,
TALM resolves each `ibuSpec.backupContent` reference to the hub `BackupContent` of that name in
the IBGU's namespace and copies it into the Prep `ManifestWork` as a spoke `BackupContent`
(`lca.openshift.io/v1`) in the `openshift-lifecycle-agent` namespace, with the hub spec verbatim
and all hub metadata (resourceVersion, managedFields, creationTimestamp, uid, ownerReferences,
generation, labels) stripped. The Prep `ManifestWork` uses the `Orphan` delete option, so the
copies survive on the spoke after the Prep `ManifestWork` is deleted, which is when LCA re-reads
them at pre-pivot. TALM does not create the `openshift-lifecycle-agent` namespace; a spoke whose
LCA is installed elsewhere fails loudly at apply time.

`spec` is immutable (enforced by a CEL `self == oldSelf` validation): updating an existing
`BackupContent` is rejected by admission, so a content change is a new entry and a new IBGU.
Deleting and recreating is allowed. The object name is reused verbatim as the spoke
`BackupContent` name, so it must be a valid LCA (RFC-1123) object name.

```yaml
apiVersion: lcm.openshift.io/v1alpha1
kind: BackupContent
metadata:
  name: ibu-platform-and-apps
  namespace: default
spec:
  backupWave: 2
  restoreWave: 2
  namespaces:
    - open-cluster-management-agent
  namespacedResources:
    - kind: deployments.apps
      names:
        - klusterlet
  clusterScopedResources:
    - kind: clusterroles.rbac.authorization.k8s.io
      names:
        - klusterlet
```
