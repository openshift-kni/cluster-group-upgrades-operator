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
is insufficient. The controller passes using its existing resource permissions.

Both policies apply to CREATE, UPDATE (including PATCH), and DELETE of the main
CR in every namespace, with `failurePolicy: Fail` and binding actions `Deny, Audit`.
They do not match GET/LIST/WATCH or subresources such as `/status`.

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

The policies check these permissions cluster-wide and always require all of
them, even if a CGU or IBGU does not use every feature. If a legitimate user is
denied, add it to the corresponding admin group instead of granting it these
cluster-wide permissions. Service accounts, including GitOps service accounts,
cannot use the admin groups; see
[Service accounts](#service-accounts).

### Exceptions

- Members of the `talm-cgu-admins` group are allowed for CGU, and members of the
  `talm-ibgu-admins` group for IBGU, after RBAC has granted them write access to
  that CR. See [Configuring the TALM admin groups](#configuring-the-talm-admin-groups).
- `system:serviceaccount:kube-system:generic-garbage-collector` is excluded
  through `matchConditions` for UPDATE and DELETE. It deletes CGUs owned by a
  deleted IBGU or ManagedCluster, and removes the `orphan` and
  `foregroundDeletion` finalizers. Deleting the owner is itself subject to the
  IBGU policy or cluster-scoped RBAC, and adding an owner reference to a CGU
  requires an UPDATE that the policy checks.
- `system:serviceaccount:kube-system:namespace-controller` is excluded through
  `matchConditions` for DELETE. It removes the CRs of a namespace whose deletion
  RBAC has already allowed.

Neither controller is excluded for CREATE. Deleting a CGU still runs TALM's
cleanup finalizer, so anyone who may delete a namespace can remove the CGUs and
IBGUs in it. Do not create CGUs or IBGUs in namespaces administered by
identities that should not be able to stop them.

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

### Service accounts

The admin groups only work for identities whose authenticated request carries
the group. A service account token carries only `system:serviceaccounts`,
`system:serviceaccounts:<namespace>`, and `system:authenticated`. On OpenShift,
membership in a `Group` object is added only for users authenticated through the
OAuth server, so `oc adm groups add-users talm-cgu-admins
system:serviceaccount:<namespace>:<name>` succeeds but has no effect on
admission, and the service account is still denied.

To let a trusted service account, such as a GitOps application controller,
write CGUs or IBGUs, bind it to a dedicated ClusterRole that grants exactly the
permissions checked by the corresponding policy. The policies check these
permissions cluster-wide, so a ClusterRoleBinding is required; a RoleBinding
does not satisfy them. The service account also needs RBAC write access to the
CR in its target namespace. For example, for CGU:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: talm-cgu-required-privileges
rules:
- apiGroups: [cluster.open-cluster-management.io]
  resources: [placements]
  verbs: [create, update, delete, deletecollection]
- apiGroups: [policy.open-cluster-management.io]
  resources: [placementbindings]
  verbs: [create, update, delete, deletecollection]
- apiGroups: [policy.open-cluster-management.io]
  resources: [policies]
  verbs: [get, list]
- apiGroups: [work.open-cluster-management.io]
  resources: [manifestworks]
  verbs: [create, delete, deletecollection]
- apiGroups: [work.open-cluster-management.io]
  resources: [manifestworkreplicasets]
  verbs: [get]
- apiGroups: [view.open-cluster-management.io]
  resources: [managedclusterviews]
  verbs: [create, update, delete, deletecollection]
- apiGroups: [action.open-cluster-management.io]
  resources: [managedclusteractions]
  verbs: [create, delete, deletecollection]
- apiGroups: [cluster.open-cluster-management.io]
  resources: [managedclusters]
  verbs: [update]
- apiGroups: [""]
  resources: [configmaps]
  verbs: [get]
- apiGroups: [ran.openshift.io]
  resources: [precachingconfigs]
  verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: talm-cgu-required-privileges-<namespace>-<name>
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: talm-cgu-required-privileges
subjects:
- kind: ServiceAccount
  name: <name>
  namespace: <namespace>
```

For IBGU, use the permissions listed for the IBGU policy in
[Authorization model](#authorization-model). These are the same permissions
TALM can exercise for anyone allowed to write the CR, so restrict access to the
service account, its tokens, impersonation of it, and the sources it applies.

## Requirements and lifecycle

- Requires OCP 4.17 or later (Kubernetes 1.30+), where the
  `admissionregistration.k8s.io/v1` ValidatingAdmissionPolicy API is available.
- TALM creates the two policies and their bindings at startup and reconciles
  them every ten seconds. If one is deleted or modified, TALM restores it.
- TALM does not process CGUs or IBGUs until both policies and bindings exist and
  the API server has type-checked the policies.
- TALM needs `create` on ValidatingAdmissionPolicies and their bindings (RBAC
  cannot restrict `create` by name) and `get`, `update`, and `patch` only on the
  two TALM objects.
- The policies check who sends each create, update, or delete request, not the
  existing objects. A CGU or IBGU created before the policies were active is
  still processed by TALM, and TALM's own updates to it are allowed. Only
  further changes by users without the required permissions are denied.
  Review existing CGUs and IBGUs after upgrading.

## Existing policies and bindings

The operator manages the two fixed global policy names and their bindings. It
does not require an ownership label.

If a policy with the same name already exists, TALM replaces its whole spec with
the one embedded in the installed release, including match rules, match
conditions, variables, validation expressions and failure policy. Nothing from
an earlier profile or from another manager is kept in the spec. The policy is
updated in place, so admission is never left without it; labels and
annotations are preserved.

Bindings are written with Server-Side Apply, with field manager
`cluster-group-upgrades-operator` and forced ownership of the fields declared in
the embedded configuration. Other fields, such as a `matchResources` managed by
another component, are preserved.

Administrators must compare an existing policy and binding with the embedded
configuration before installation, because TALM replaces them during
reconciliation.

Readiness checks compare only the fields declared in the embedded configuration,
so binding fields owned by another manager do not block reconciliation.

Only the leader writes the policies, so only the leader's readiness depends on
them. A replica that is not the leader reports ready; otherwise, during a
rolling update the previous pod would keep the lease and the new pod would never
become ready. CGU and IBGU reconciliation stays gated until the policies match.

An existing VAP or binding with a different name is not adopted and can remain
active independently. If it matches CGU or IBGU requests, both policies are
evaluated and every applicable `Deny` validation must pass.

## Upgrade and uninstall

When upgrading to a TALM version with these policies:

1. If CGUs or IBGUs are written by identities that do not hold the checked
   permissions, create the admin groups and their RBAC first. See
   [Configuring the TALM admin groups](#configuring-the-talm-admin-groups).
   For service accounts, such as GitOps, bind the checked permissions instead.
   See [Service accounts](#service-accounts).
2. After the upgrade, review the existing CGUs and IBGUs, especially in
   namespaces where tenants have `edit` or `admin` access. The policies do not
   check objects that already exist.

If the standalone policies from the KCS article are installed, TALM replaces
them with its own version. No action is needed.

### Verifying the policies

After installing or upgrading TALM, you can check that admission is enforced
without creating objects, using server-side dry-run and impersonation:

```bash
oc create -f cgu.yaml -n <namespace> --dry-run=server --as=<user>
```

A user that can only write CGUs is denied by `talm-cgu-required-privileges`
(`talm-ibgu-required-privileges` for IBGUs). Members of the corresponding
admin group, cluster administrators and the TALM service account are allowed.
`oc auth can-i` only checks RBAC, not admission.

To check a service account, send the request with its own token from a
kubeconfig that contains only that token, and confirm the identity first. Omit
`--as`: the request must be authenticated as the service account itself, and
`--as` would additionally require impersonation permission:

```bash
oc --kubeconfig=<sa-kubeconfig> auth whoami   # system:serviceaccount:<namespace>:<name>
oc --kubeconfig=<sa-kubeconfig> create -f cgu.yaml -n <namespace> --dry-run=server
```

With a client-certificate kubeconfig, `--token` is ignored and the request is
sent as the certificate's user.

### Policy cleanup

The policies and bindings stay in place when the operator stops or is
uninstalled, so enforcement does not depend on the operator running.

Each policy and binding has an owner reference to its CRD
(`clustergroupupgrades.ran.openshift.io` or
`imagebasedgroupupgrades.lcm.openshift.io`), not to an individual CGU or IBGU.
Deleting a CRD garbage-collects its policy and binding.

Uninstalling TALM through OLM keeps the CRDs, so the policies and bindings
remain. To remove them while keeping the CRDs:

```bash
oc delete validatingadmissionpolicybinding talm-cgu-required-privileges talm-ibgu-required-privileges
oc delete validatingadmissionpolicy talm-cgu-required-privileges talm-ibgu-required-privileges
```

## References

- [Kubernetes ValidatingAdmissionPolicy behavior and type-check limitations](https://kubernetes.io/docs/reference/access-authn-authz/validating-admission-policy/)
- [OLM operator manifests, permissions, and native APIs](https://olm.operatorframework.io/docs/tasks/creating-operator-manifests/)
