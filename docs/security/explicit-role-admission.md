# Explicit role authorization for TALM operations

This change adds a validating admission webhook for ClusterGroupUpgrade (CGU)
and ImageBasedGroupUpgrade (IBGU). It requires an explicit binding to the
`cluster-group-upgrades-operation-editor` ClusterRole. It does not rely on OLM
role aggregation being disabled and does not introduce a custom `execute` verb.

## Authorization contract

The API server first authenticates and authorizes the request. TALM admission
then checks the authenticated `AdmissionReview.request.userInfo` against the
subjects of bindings to the exact ClusterRole above. A RoleBinding applies only
in the request namespace; a ClusterRoleBinding applies cluster-wide. User,
Group and ServiceAccount subjects are supported. A namespaced Role with the same
name, a lookalike ClusterRole, or a binding to `edit`, `admin` or `cluster-admin`
does not satisfy this check. The referenced ClusterRole must exist and grant the
requested write. Normal Kubernetes RBAC still applies.

Bindings are read through the uncached API reader on each request. Missing
assignments are denied; RBAC lookup errors return an admission error. The webhook
uses `failurePolicy: Fail`, with no namespace or object-label opt-out. CREATE,
UPDATE (including PATCH), and DELETE are protected for both APIs and their status
subresources. Reads do not pass through admission. The editor role grants writes
to the main resources and only read access to status.

The exact ServiceAccount of the TALM deployment is exempt from this additional
check to preserve automatic ZTP CGU creation, controller updates and cleanup.
Its identity is configured through the pod's downward API (`POD_NAMESPACE` and
`POD_SERVICE_ACCOUNT`), not through the CR. There is no blanket exemption for
other service accounts, namespace administrators, or `system:masters`. Automation
running under a different identity must receive an explicit binding.

The existing manager role remains for the operator only. The historical editor
YAML in `config/rbac/clustergroupupgrade_editor_role.yaml` is not installed by the
RBAC kustomization; this implementation ships a new, lowercase role covering
both CGU and IBGU. It must not have aggregate-to-admin/edit/view labels.

## Trust boundary and limitations

Grant this role only to trusted TALM administrators and automation. It authorizes
operations against all spokes that TALM can select; a RoleBinding in a namespace
is **not** a restriction to the ManagedCluster with that namespace's name. This
implementation does not add per-spoke authorization or change dynamic cluster
selection. It does not verify the provenance of CGUs created by another trusted
controller on behalf of a user.

Protect permission to create/update bindings to this role, modify its rules,
impersonate its subjects, or obtain credentials for the controller/authorized
ServiceAccounts. An administrator who can bind this role can authorize themselves.
In particular, namespace administrators who already hold its permissions may be
able to bind it without the RBAC `bind` verb. This is not a security boundary
against those administrators. Keep the operator namespace restricted; don't put
a trusted automation ServiceAccount in a tenant-controlled workload namespace.

PreCachingConfig and BackupContent are not covered by this webhook. This change
is specifically the CGU/IBGU admission boundary, not a complete assessment of
indirect inputs, referenced policies, templates, or secondary resources.

Admission is not retroactive. Existing CRs can still be reconciled, and revoking
a binding does not stop already admitted operations. Before upgrading, quiesce
TALM using the installation's supported maintenance procedure and review/remove
untrusted existing CGUs/IBGUs. Account for automation that recreates them. Prepare
bindings for the intended administrators, then enable the new deployment and
verify admission before allowing new operations. Do not assume the webhook alone
makes pre-existing resources safe. An in-flight admitted request can also finish
after a binding is revoked.

DELETE is protected. Namespace cleanup or other controllers deleting these CRs
may need an explicit binding; identify their actual authenticated identities in
your environment before granting access. Do not grant all service accounts a
blanket exemption. Authorized operators remain responsible for cleanup/finalizers.

## Deployment integration

- `config/default`: OpenShift service-ca supplies the serving certificate and
  injects the CA into the ValidatingWebhookConfiguration. Port 9443 serves TLS.
- `config/manifests` / the OLM bundle: operator-sdk converts the webhook into CSV
  `webhookdefinitions`; OLM provisions registration, Service and certificates.
  The standalone certificate mount is removed in this overlay.
- Both paths register `/validate-talm-authorization` and use the API server TLS
  security profile. Readiness includes the webhook server.
- Network policy must allow the API server to reach the webhook on TCP 9443.
- Running the manager outside a pod now requires `POD_NAMESPACE`,
  `POD_SERVICE_ACCOUNT` and a valid webhook certificate directory. Use
  `--webhook-tls-cert-dir` to select that directory. `--skip-tls-profile` does not
  disable admission. On vanilla Kubernetes, supply certificates/CA explicitly;
  the default OpenShift service-ca manifests do not provision them there.

The default role name is tied to the `cluster-group-upgrades-` Kustomize prefix.
Changing that prefix requires updating the admission role name and its RBAC
resourceNames restriction together.

## Namespace-scoped authorization example

Run as an administrator with permission to grant this role after installing its
manifest. This example authorizes `user1` in `talm-rbac-test`:

```bash
oc create rolebinding user1-talm-operations \
  --clusterrole=cluster-group-upgrades-operation-editor \
  --user=user1 \
  --namespace=talm-rbac-test
```

For production, prefer an explicitly managed group rather than individual users.
No binding to this role is shipped by default. Even a cluster-admin human must
have an explicit applicable binding to perform these operations.

## Verification on a disposable hub

Use the updated operator image and bundle, not only the YAML from an older
operator installation. Confirm the webhook Service has ready endpoints and that
its generated CA bundle is populated. For OLM, discover the generated
ValidatingWebhookConfiguration by webhook name `authorization.talm.openshift.io`.
Verify its rules, `failurePolicy: Fail`, namespace coverage and serving endpoint.

Keep user1's existing namespace `edit` binding to exercise the original case.
Before granting the TALM role, check both RBAC and actual admission:

```bash
oc --kubeconfig="$talm_auth_dir/user1.kubeconfig" auth can-i create \
  clustergroupupgrades.ran.openshift.io -n talm-rbac-test

# Use server-side dry-run: it invokes admission without persisting the CR
# or initiating remediation. The nonexistent target is intentional.
cat <<'YAML' | oc --kubeconfig="$talm_auth_dir/user1.kubeconfig" \
  create --dry-run=server -f -
apiVersion: ran.openshift.io/v1alpha1
kind: ClusterGroupUpgrade
metadata:
  name: talm-admission-check
  namespace: talm-rbac-test
spec:
  enable: false
  clusters: [talm-admission-nonexistent-cluster]
  managedPolicies: [talm-admission-nonexistent-policy]
  remediationStrategy:
    maxConcurrency: 1
    timeout: 60
YAML
```

RBAC may still say `yes`, while admission must deny with a message requiring the
explicit TALM ClusterRole. Create the namespace-scoped binding above and repeat:
the dry-run should now succeed if the object passes the installed CRD schema.
Delete that specific test binding as an administrator and repeat to confirm
admission denies again. Do not confuse schema or connectivity failures with an
authorization denial.

Also test an IBGU valid for the installed CRD using server-side dry-run. On
existing disposable test CRs, check dry-run update/patch and deletion, group and
ServiceAccount bindings, a binding in another namespace, and binding revocation.
Verify real controller status/finalizer updates and ZTP CGU creation under the
operator ServiceAccount. Never use a production spoke to test admission denial.

## Local checks

```bash
go test -mod=vendor ./pkg/admission/... ./controllers/...
go build -mod=vendor -o bin/manager .
kustomize build config/default > /tmp/talm-default.yaml
make bundle
```

Unit tests cover both APIs, all three operations, explicit users/groups/service
accounts, namespace scope, revoked/dangling bindings, ordinary/aggregated roles,
controller identity, status permissions and API failures. The TLS transport test
exercises AdmissionReview responses, dry-run and a forged creator annotation.
Cluster-side certificate lifecycle, OLM rollout and real ZTP workflows require
integration verification before release.
