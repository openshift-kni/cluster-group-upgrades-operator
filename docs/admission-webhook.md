# TALM admission webhook

TALM serves a validating admission webhook for ClusterGroupUpgrade (CGU) writes.
It is the equivalent, for this release, of the `talm-cgu-required-privileges`
ValidatingAdmissionPolicy used on releases where that API is generally available
(Kubernetes 1.30, OCP 4.17+). OCP 4.12 is based on Kubernetes 1.25, which does
not provide the generally available ValidatingAdmissionPolicy API.

## Authorization model

Existing RBAC must first allow the operation on the CGU. The webhook
additionally requires the caller to hold **all** the cluster-wide permissions
TALM uses to act on a CGU; an RBAC grant on the CGU alone is insufficient. For
each request, TALM sends one SubjectAccessReview per checked verb with the
caller's user, UID, groups, and extra attributes, so the API server's configured
authorizers make the decision.

The webhook applies to CREATE, UPDATE (including PATCH), and DELETE of CGUs in
every namespace, with `failurePolicy: Fail`. It does not match GET/LIST/WATCH or
subresources such as `/status`. A denial lists the missing permissions.

The webhook checks these cluster-wide permissions:

- PlacementRule and PlacementBinding: create, update, delete.
- Policy: get, list, create, update, delete.
- ManagedClusterView: create, update, delete.
- ManagedClusterAction: create, delete.
- ManagedCluster: update.
- ConfigMap: get, create, update.

Compared with the main-branch policy, this release checks what TALM does here:

- PlacementRule instead of Placement, because that is the API TALM reconciles.
- Policy and ConfigMap writes, because TALM copies the managed policies into the
  CGU namespace and copies the ConfigMaps referenced by their hub templates.
- No deletecollection, because TALM deletes objects one by one.
- No ManifestWork or ManifestWorkReplicaSet, because TALM does not use them.
- No PreCachingConfig, because that API does not exist in this release.

The exact profile is in `pkg/admissionwebhook/rules.go`. Missing resources do
not cause a check to be skipped.

This is a coarse privilege prerequisite, not authorization against each selected
managed cluster. It applies even when an individual operation does not use every
checked permission. It does not make arbitrary manifests or images safe, validate
who supplied referenced inputs, or authorize existing CRs retrospectively.
Do not grant broad cluster permissions to a tenant or GitOps identity merely to
make admission succeed. Review legitimate callers before rollout.

### Exceptions

- Members of the `talm-cgu-admins` group are allowed after RBAC has granted them
  write access to CGUs. See
  [Configuring the TALM admin group](#configuring-the-talm-admin-group).
- `system:serviceaccount:kube-system:generic-garbage-collector` is allowed for
  UPDATE and DELETE. It deletes CGUs owned by a deleted ManagedCluster, and
  removes the `orphan` and `foregroundDeletion` finalizers. Deleting the owner is
  itself subject to cluster-scoped RBAC, and adding an owner reference to a CGU
  requires an UPDATE that the webhook checks.
- `system:serviceaccount:kube-system:namespace-controller` is allowed for DELETE.
  It removes the CRs of a namespace whose deletion RBAC has already allowed.

Neither controller is allowed to CREATE. Deleting a CGU still runs TALM's cleanup
finalizer, so anyone who may delete a namespace can remove the CGUs in it. Do not
create CGUs in namespaces administered by identities that should not be able to
stop them.

## Configuring the TALM admin group

The webhook recognizes the exact group name `talm-cgu-admins`. Kubernetes does
not create or manage group membership; the group must be defined and protected
by the cluster's configured identity provider. The group names are taken from
the authenticated request.

An administrator must also grant the group write access to CGUs. For example,
the following optional RBAC manifests grant the group access only to CGUs:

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
```

This RBAC manifest is intentionally optional and must be reviewed and applied by
the cluster administrator. The operator does not create the group or install this
binding automatically. Anyone who can add identities to `talm-cgu-admins` can
bypass the additional permission checks, so group membership must be restricted
to trusted administrators.

## Requirements and lifecycle

The webhook is declared in the CSV `webhookdefinitions`. OLM creates the webhook
Service, the serving certificate (mounted in the TALM pod and rotated by OLM),
and the ValidatingWebhookConfiguration, and removes them when the operator is
uninstalled. TALM only needs permission to create SubjectAccessReviews.

Because the failure policy is `Fail`, CGU writes are rejected while the TALM pod
is not ready, for example during an upgrade or restart. TALM reports ready only
after its webhook server has started.

When TALM runs without the OLM-mounted certificate (`make run`, `make deploy`),
the webhook server is not started and no ValidatingWebhookConfiguration exists.

## Upgrading

When upgrading to a TALM version with this webhook:

1. If CGUs are written by identities that do not hold the checked permissions,
   create the admin group and its RBAC first. See
   [Configuring the TALM admin group](#configuring-the-talm-admin-group).
2. After the upgrade, review the existing CGUs, especially in namespaces where
   tenants have `edit` or `admin` access. The webhook does not check objects
   that already exist.

### Verifying the webhook

After installing or upgrading TALM, you can check that admission is enforced
without creating objects, using server-side dry-run and impersonation:

```bash
oc create -f cgu.yaml -n <namespace> --dry-run=server --as=<user>
```

A user that can only write CGUs is denied by the
`cgu-required-privileges.talm.openshift.io` webhook. Members of
`talm-cgu-admins`, cluster administrators and the TALM service account are
allowed. `oc auth can-i` only checks RBAC, not admission.
