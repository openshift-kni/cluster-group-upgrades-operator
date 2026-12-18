# TALM admission webhook

TALM serves a validating admission webhook for ClusterGroupUpgrade (CGU) and
ImageBasedGroupUpgrade (IBGU) writes. It is the equivalent, for this release, of
the `talm-cgu-required-privileges` and `talm-ibgu-required-privileges`
ValidatingAdmissionPolicies used on releases where that API is generally
available (Kubernetes 1.30, OCP 4.17+). OCP 4.16 is based on Kubernetes 1.29,
which does not provide the generally available ValidatingAdmissionPolicy API.

## Authorization model

Existing RBAC must first allow the operation on the CGU or IBGU. The webhook
additionally requires the caller to hold **all** the cluster-wide permissions
TALM uses to act on that CR; an RBAC grant on the CR alone is insufficient. For
each request, TALM sends one SubjectAccessReview per checked verb with the
caller's user, UID, groups, and extra attributes, so the API server's configured
authorizers make the decision.

The webhook applies to CREATE, UPDATE (including PATCH), and DELETE of the main
CR in every namespace, with `failurePolicy: Fail`. It does not match
GET/LIST/WATCH or subresources such as `/status`. A denial lists the missing
permissions.

The CGU webhook checks these cluster-wide permissions:

- PlacementRule and PlacementBinding: create, update, delete, deletecollection.
- Policy: get, list.
- ManifestWork: create, delete, deletecollection.
- ManagedClusterView: create, update, delete, deletecollection.
- ManagedClusterAction: create, delete, deletecollection.
- ManagedCluster: update.
- ConfigMap and PreCachingConfig: get.

Compared with the main-branch policy, this release checks PlacementRule instead of
Placement, because that is the API TALM reconciles here. ManifestWorkReplicaSet
get is not checked for CGU: it is an alpha API that may be disabled on the hub,
and requiring it would deny every CGU writer that does not have RBAC on it.

The IBGU webhook checks these cluster-wide permissions:

- ManifestWorkReplicaSet: create.
- ManifestWork: create, delete, deletecollection.
- ManagedCluster: update.
- ConfigMap and Secret: get.

The exact profiles are in `pkg/admissionwebhook/rules.go`. Missing resources do
not cause a check to be skipped.

This is a coarse privilege prerequisite, not authorization against each selected
managed cluster. It applies even when an individual operation does not use every
checked permission. It does not make arbitrary manifests or images safe, validate
who supplied referenced inputs, or authorize existing CRs retrospectively.
Do not grant broad cluster permissions to a tenant or GitOps identity merely to
make admission succeed. Review legitimate callers before rollout.

### Exceptions

- Members of the `talm-cgu-admins` group are allowed for CGU, and members of the
  `talm-ibgu-admins` group for IBGU, after RBAC has granted them write access to
  that CR. See [Configuring the TALM admin groups](#configuring-the-talm-admin-groups).
- `system:serviceaccount:kube-system:generic-garbage-collector` is allowed for
  UPDATE and DELETE. It deletes CGUs owned by a deleted IBGU or ManagedCluster,
  and removes the `orphan` and `foregroundDeletion` finalizers. Deleting the
  owner is itself subject to the IBGU webhook or cluster-scoped RBAC, and adding
  an owner reference to a CGU requires an UPDATE that the webhook checks.
- `system:serviceaccount:kube-system:namespace-controller` is allowed for DELETE.
  It removes the CRs of a namespace whose deletion RBAC has already allowed.

Neither controller is allowed to CREATE. Deleting a CGU still runs TALM's cleanup
finalizer, so anyone who may delete a namespace can remove the CGUs and IBGUs in
it. Do not create CGUs or IBGUs in namespaces administered by identities that
should not be able to stop them.

## Configuring the TALM admin groups

The webhook recognizes the exact group names `talm-cgu-admins` for CGU and
`talm-ibgu-admins` for IBGU. Kubernetes does not create or manage group
membership; the groups must be defined and protected by the cluster's configured
identity provider. The group names are taken from the authenticated request.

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

The webhooks are declared in the CSV `webhookdefinitions`. OLM creates the
webhook Service, the serving certificate (mounted in the TALM pod and rotated by
OLM), and the ValidatingWebhookConfigurations, and removes them when the operator
is uninstalled. TALM only needs permission to create SubjectAccessReviews.

Because the failure policy is `Fail`, CGU and IBGU writes are rejected while the
TALM pod is not ready, for example during an upgrade or restart. TALM reports
ready only after its webhook server has started.

When TALM runs without the OLM-mounted certificate (`make run`, `make deploy`),
the webhook server is not started and no ValidatingWebhookConfiguration exists.

## Upgrading

When upgrading to a TALM version with these webhooks:

1. If CGUs or IBGUs are written by identities that do not hold the checked
   permissions, create the admin groups and their RBAC first. See
   [Configuring the TALM admin groups](#configuring-the-talm-admin-groups).
2. After the upgrade, review the existing CGUs and IBGUs, especially in
   namespaces where tenants have `edit` or `admin` access. The webhooks do not
   check objects that already exist.

### Verifying the webhooks

After installing or upgrading TALM, you can check that admission is enforced
without creating objects, using server-side dry-run and impersonation:

```bash
oc create -f cgu.yaml -n <namespace> --dry-run=server --as=<user>
```

A user that can only write CGUs is denied by the
`cgu-required-privileges.talm.openshift.io` webhook
(`ibgu-required-privileges.talm.openshift.io` for IBGUs). Members of the
corresponding admin group, cluster administrators and the TALM service account
are allowed. `oc auth can-i` only checks RBAC, not admission.
