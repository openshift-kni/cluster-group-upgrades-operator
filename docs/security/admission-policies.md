# TALM admission policies

TALM installs and maintains two ValidatingAdmissionPolicies (VAPs) and their
bindings through the Kubernetes API at runtime:

- `talm-cgu-required-privileges` protects ClusterGroupUpgrade (CGU).
- `talm-ibgu-required-privileges` protects ImageBasedGroupUpgrade (IBGU).

The policies are embedded from `pkg/admissionpolicy/manifests/policies.yaml` into
the operator binary. The OLM bundle contains the operator's management permissions
rather than the VAP objects. There is no admission webhook,
webhook Service, serving certificate, or additional admission authorization role.
Metrics TLS remains unchanged.

## Authorization model

The API server evaluates the requesting identity's effective RBAC permissions.
Existing RBAC must first allow the operation on CGU/IBGU. Admission additionally
requires **all** privileges in the applicable policy; an RBAC grant on the CR alone
is insufficient. Members of the explicitly named `talm-cgu-admins` and
`talm-ibgu-admins` groups are exceptions for their corresponding CR type and are
allowed by the policy after RBAC has granted them write access to that TALM CR.
The controller passes using its existing resource permissions.

Both policies apply to CREATE, UPDATE (including PATCH), and DELETE of the main
CR in every namespace, with `failurePolicy: Fail` and binding actions `Deny, Audit`.
They do not match GET/LIST/WATCH or subresources such as `/status`. They do not
intercept ManifestWork, PreCachingConfig, or BackupContent requests.

Two Kubernetes cleanup controllers are excluded through `matchConditions`,
because they only act on objects whose removal was already authorized elsewhere
and they do not hold the checked permissions:

- `system:serviceaccount:kube-system:generic-garbage-collector`, for UPDATE and
  DELETE only. It deletes CGUs owned by a deleted IBGU or ManagedCluster, and
  removes the `orphan` and `foregroundDeletion` finalizers and owner references.
  Deleting the owner is itself subject to the IBGU policy or cluster-scoped RBAC,
  and adding an owner reference to a CGU requires an UPDATE that the policy checks.
- `system:serviceaccount:kube-system:namespace-controller`, for DELETE only. It
  removes the CRs of a namespace whose deletion RBAC has already allowed.

Neither controller is excluded for CREATE. Deleting a CGU still runs TALM's
cleanup finalizer, so anyone who may delete a namespace can remove the CGUs and
IBGUs in it. Do not create CGUs or IBGUs in namespaces administered by
identities that should not be able to stop them.

The CGU policy checks these cluster-wide permissions:

- Placement and PlacementBinding: create, update, delete, deletecollection.
- Policy: get, list.
- ManifestWork: create, delete, deletecollection.
- ManifestWorkReplicaSet: get.
- ManagedClusterView: create, update, delete, deletecollection.
- ManagedClusterAction: create, delete, deletecollection.
- ManagedCluster: update.
- ConfigMap and PreCachingConfig: get.

The IBGU policy checks these cluster-wide permissions:

- ManifestWorkReplicaSet: create.
- ManifestWork: create, delete, deletecollection.
- ManagedCluster: update.
- ConfigMap and Secret: get.

The exact API groups, verbs, variables, and final AND expressions are reviewable
in the embedded YAML. BackupContent is deliberately not required by this profile.
This branch uses Placement. Backporting requires reviewing the target release's
APIs and using PlacementRule when that release uses it; OCP version alone does not
select the profile. Missing resources do not cause the checks to be skipped.

This is a coarse privilege prerequisite, not authorization against each selected
managed cluster. It applies even when an individual operation does not use every
checked permission. It does not make arbitrary manifests or images safe, validate
who supplied referenced inputs, or authorize existing CRs retrospectively.
Do not grant broad cluster permissions to a tenant or GitOps identity merely to
make admission succeed. Review legitimate callers before rollout.

## Configuring the TALM admin groups

The VAPs recognize the exact group names `talm-cgu-admins` for CGU and
`talm-ibgu-admins` for IBGU. Kubernetes does not create or manage group
membership; the groups must be defined and protected by the cluster's configured
identity provider. The group names are supplied by the authenticated request in
`request.userInfo.groups`.

An administrator must also grant each group write access to its corresponding
TALM CR. For example, the following optional RBAC manifests grant each group
access only to its own CR:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: talm-cgu-admin
rules:
- apiGroups: [ran.openshift.io]
  resources: [clustergroupupgrades]
  verbs: [create, get, list, watch, update, patch, delete]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: talm-cgu-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: talm-cgu-admin
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: talm-cgu-admins
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: talm-ibgu-admin
rules:
- apiGroups: [lcm.openshift.io]
  resources: [imagebasedgroupupgrades]
  verbs: [create, get, list, watch, update, patch, delete]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: talm-ibgu-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: talm-ibgu-admin
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: talm-ibgu-admins
```

This RBAC manifest is intentionally optional and must be reviewed and applied by
the cluster administrator. The operator does not create the group or install this
binding automatically. Anyone who can add identities to `talm-cgu-admins` or
`talm-ibgu-admins` can bypass the additional permission checks for that CR type,
so group membership must be restricted to trusted administrators.

## Requirements and lifecycle

The implementation requires the stable `admissionregistration.k8s.io/v1` VAP API
(Kubernetes 1.30+, available in OCP 4.17+). The CSV declares the two required
native APIs so OLM can verify that the cluster provides them. The release bundle
generation process sets `minKubeVersion`. The operator must run with its generated
RBAC.

A leader-elected manager reconciles the embedded objects every ten seconds using
an uncached client. It waits for policy type-check status without warnings before
creating the corresponding binding. It repairs spec drift and missing objects.

Readiness and each CGU and IBGU reconciliation verify all four persisted objects
with uncached reads. The automatic ManagedCluster-to-CGU controller is not gated:
it only creates the ZTP CGU as TALM, and that CGU is not acted on until the CGU
reconciliation passes the check. Missing objects, spec
drift, stale type-check status, or API errors block those
reconciliations. A request already in flight is not cancelled by a later change.

These checks **do not prove that every API server has observed the bindings**.
Admission configuration propagates asynchronously. Type-check status is also not
an enforcement test, and Kubernetes has limitations when type-checking wildcard
and CRD matches. Verify real requests during rollout. An object admitted before
activation, or during a gap, can still be processed after the policies are ready;
this implementation does not record trustworthy admission provenance.

The operator has `create` on the two admission kinds and `get/update/patch` restricted
to the two TALM names. Kubernetes RBAC cannot restrict `create` by resource name.
These are sensitive cluster permissions; they belong only to the operator's
installation role. The operator does not need list, watch, delete, or permission
to read user RoleBindings for this implementation.

## Existing policies and server-side apply

The operator manages the two fixed global policy names and their bindings through
Server-Side Apply with field manager `cluster-group-upgrades-operator` and forced
ownership of the fields declared in its embedded configuration. If an object with
the same name already exists, TALM adopts the fields it declares and preserves
fields managed by other actors. It does not require an ownership label.

Administrators must compare an existing policy and binding with the embedded
configuration before installation. Fields managed by TALM, including the match
rules, validation expressions, failure policy, and validation actions, are
authoritative and may be replaced during reconciliation. Unmanaged metadata and
other fields are preserved where the API's field ownership permits it.

Readiness checks compare only the fields declared in the embedded configuration,
so fields owned by another manager do not permanently block reconciliation.

An existing VAP or binding with a different name is not adopted and can remain
active independently. If it matches CGU or IBGU requests, both policies are
evaluated and every applicable `Deny` validation must pass.

## Rollout, upgrade, and uninstall

1. Review existing CGUs/IBGUs and referenced inputs before enabling or resuming
   reconciliation. Restrict untrusted writes during rollout; admission does not
   revalidate old objects.
2. Review existing policies and bindings with the same names, then deploy the
   operator with its generated ClusterRole/CSV. Wait for both policies and
   bindings and operator readiness.
3. Test server-side dry-run CREATE, UPDATE/PATCH, and DELETE for both CRs. A caller
   with only CR write permission must be rejected by the corresponding policy.
   A trusted administrator for each CR type and the actual controller ServiceAccount
   must pass.
   A successful `oc auth can-i` checks RBAC only and does not test admission.
4. Confirm that the VAPs and their bindings remain present, have completed
   API-server type checking, and report no policy drift. If a policy or binding
   is deleted or modified, TALM must recreate or reconcile it before normal
   CGU/IBGU processing is restored.
5. Restore intended access only after those checks. An OLM upgrade or rollback
   must be tested in a disposable OpenShift cluster before release.

Policies and bindings are intentionally retained when the operator stops. They
have an owner reference to the corresponding TALM CRD, so deleting the CRD can
also garbage-collect its policy and binding. Removing only the operator pod does
not remove admission enforcement. A rollback can leave the newer policy profile
enforced; review compatibility explicitly. Changing fields managed by TALM
manually is temporary: the active operator restores them on its next
reconciliation.

The owner is the cluster-scoped CRD itself (`clustergroupupgrades.ran.openshift.io`
or `imagebasedgroupupgrades.lcm.openshift.io`), not an individual CGU or IBGU
object. This keeps the global admission policy lifecycle independent of any
single namespaced custom resource.

Because CRD deletion can remove the associated policy and binding, treat CRD
deletion as part of the TALM uninstall procedure and verify the resulting
admission state. If TALM is removed while the CRDs are retained, the policies
remain active and must be deleted explicitly if they are no longer wanted.

## Local verification

Unit tests cover bootstrap, existing-object adoption, legacy KCS profile
replacement, drift repair, missing bindings, stale/warning status, API failures,
and reconciliation gates:

```bash
go test -mod=vendor ./pkg/admissionpolicy/... ./controllers/...
```

An opt-in integration test starts temporary etcd and kube-apiserver binaries on
loopback. It never reads kubeconfig or connects to an existing cluster. Supply
compatible envtest binaries (tested with Kubernetes 1.34.1):

```bash
TALM_VAP_ENVTEST=1 \
KUBEBUILDER_ASSETS=/path/to/envtest/binaries \
  go test -mod=vendor -v ./pkg/admissionpolicy/... \
    -run TestAdmissionIntegration -count=1
```

The test uses the generated manager ClusterRole to install the policies and
checks real API-server CEL admission for CREATE, UPDATE, PATCH, and DELETE of
both CRs: CR-only user denied, the corresponding type-specific group admin
allowed, the opposite group admin denied, and administrator and operator allowed;
reads remain allowed. The local control plane has no kube-controller-manager, so the test
supplies its asynchronous type-check status. Admission compilation, RBAC, and
request evaluation are real. This does not test OLM upgrade/uninstall lifecycle,
multi-API-server propagation, or an actual TALM/spoke workflow.

The integration test first installs the older standalone KCS profile under the
same policy and binding names, with the admin-group branch omitted. The manager
then replaces those objects with its embedded configuration before the admission
cases above run.

References:

- [Kubernetes ValidatingAdmissionPolicy behavior and type-check limitations](https://kubernetes.io/docs/reference/access-authn-authz/validating-admission-policy/)
- [OLM operator manifests, permissions, and native APIs](https://olm.operatorframework.io/docs/tasks/creating-operator-manifests/)
