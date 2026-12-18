# Admission policies kuttl test

This test checks the ValidatingAdmissionPolicies (VAPs) that TALM installs to
protect ClusterGroupUpgrade (CGU) and ImageBasedGroupUpgrade (IBGU) objects. It
runs on a real OpenShift cluster with TALM installed by OLM, so it uses the
policies, bindings and RBAC that a customer gets.

See [TALM admission policies](../../../../docs/security/admission-policies.md)
for how the policies work.

## Identities

The test runs `oc` as cluster-admin and impersonates two other identities with
`--as` and `--as-group`:

| Identity | RBAC in `talm-vap-tenant` | Expected result |
| --- | --- | --- |
| `tenant1` | Standard `edit` role and write access to CGU and IBGU | Denied for CGU and IBGU |
| `cgu-admin` in group `talm-cgu-admins` | Write access to CGU and IBGU | Allowed for CGU, denied for IBGU |

Neither identity has the cluster-wide permissions that the policies check, so
any denial comes from the policies and not from RBAC.

Requests that only need to be evaluated use `--dry-run=server`. The API server
runs admission, including the VAPs, but does not store the object.

## Steps

### 00: Setup

Creates the `talm-vap-tenant` namespace, the `cr-writer` Role and the
RoleBindings for both identities.

The assert checks that:

- RBAC allows `tenant1` to create CGUs and IBGUs (`oc auth can-i`).
- Both TALM policies and bindings exist, and each policy contains its admin
  group exception.

### 01: Tenant is denied

This is the scenario from CVE-2026-133354: a namespace user with write access to
CGUs and IBGUs must not be able to use them to act on managed clusters.

| Request | Expected result |
| --- | --- |
| `tenant1` creates a CGU | Denied by `talm-cgu-required-privileges` |
| `tenant1` creates an IBGU | Denied by `talm-ibgu-required-privileges` |
| `cgu-admin` creates a CGU | Allowed |
| `cgu-admin` creates an IBGU | Denied by `talm-ibgu-required-privileges` |

Each denial must come from the expected policy, so an unrelated error does not
make the step pass.

### 02: Standalone KCS policies are replaced

Before TALM shipped these policies, a KCS article provided standalone policies
with the same names but without the admin group exceptions. Customers who
applied them must get the TALM version after upgrading.

The step applies the KCS policies (`kcs-policies.yaml`) over the TALM ones and
checks that `oc apply` changed both policies.

The assert waits until TALM has restored its version:

- Both policies contain their admin group exception again.
- `cgu-admin` can create a CGU again. With the KCS policy it would be denied.

### 03: Deleted policies are recreated

The step deletes the CGU binding and the IBGU policy while TALM is running.

The assert waits until TALM has recreated both, and checks that `tenant1` is
denied again for CGU and IBGU. This shows that enforcement is active again, not
only that the objects exist.

### 04: Namespace deletion

The step creates a CGU in `talm-vap-tenant`, waits until TALM adds its
`ran.openshift.io/cleanup-finalizer`, and deletes the namespace.

The assert waits until the namespace is gone. The namespace controller deletes
the CGU, which the policies allow through their `matchConditions`, and TALM then
removes its finalizer. If the policies blocked the namespace controller, the
namespace would stay in `Terminating`.

The CGU selects no clusters and has `enable: false`, so TALM never acts on any
cluster for it.

This step also removes everything the test created.

## Fixtures

| File | Content |
| --- | --- |
| `cgu.yaml` | Minimal CGU with no clusters and `enable: false` |
| `ibgu.yaml` | Minimal IBGU that selects no clusters. Only used with `--dry-run=server` |
| `kcs-policies.yaml` | Standalone policies and bindings from the KCS article |

kuttl ignores these files as steps because their names do not start with a
number.

## Related checks in the IBGU tests

Deleting an IBGU makes the garbage collector delete the CGUs it owns. These
asserts check that no CGU is left behind, which would happen if the policies
blocked the garbage collector:

| Test | Assert | Checks |
| --- | --- | --- |
| `ibgu/prep-abort-upgrade-abort-finalize` | `12-assert.yaml` | No CGU has the label `ibgu=upgrade-4.15.0` |
| `ibgu/prep-backupcontent` | `02-assert.yaml` | No CGU has the label `ibgu=bc-copy` or `ibgu=bc-upgrade-only` |

## Not covered here

These cases need a different setup and are tested elsewhere or manually:

- Every operation (create, update, patch, delete) for each identity, the garbage
  collector and the namespace controller: covered by
  `pkg/admissionpolicy/integration_test.go`.
- Upgrading from a TALM version without the policies, with existing CGUs: the CI
  installs a single bundle, so this is tested manually.
- Deleting the CGU and IBGU CRDs: the other kuttl tests need them.
