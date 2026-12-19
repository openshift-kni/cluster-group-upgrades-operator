# Admission webhook kuttl test

This test checks the validating admission webhook that TALM uses to protect
ClusterGroupUpgrade (CGU) objects. It runs against a live cluster with TALM
installed by OLM, which registers the webhook and its serving certificate, so it
checks the real webhook configuration and the cluster's RBAC. `pkg/admissionwebhook/integration_test.go` covers the full
matrix against a local API server.

See [TALM admission webhook](../../../../docs/admission-webhook.md) for how the
webhook works.

## When it runs

`make kuttl-test` runs this test when the
`cgu-required-privileges.talm.openshift.io` webhook is registered or a TALM
ClusterServiceVersion exists. In CI TALM is installed by OLM, so the test always
runs there and fails if the webhook is missing. It is skipped on kind or with
`make deploy`, where no webhook is deployed.

## Identities

The test runs `oc` as cluster-admin and impersonates two other identities with
`--as` and `--as-group`:

| Identity | RBAC in `talm-admission-tenant` | Expected result |
| --- | --- | --- |
| `tenant1` | Standard `edit` role and write access to CGU | Denied |
| `cgu-admin` in group `talm-cgu-admins` | Write access to CGU | Allowed |

Neither identity has the cluster-wide permissions that the webhook checks, so
any denial comes from the webhook and not from RBAC.

Requests that only need to be evaluated use `--dry-run=server`. The API server
runs admission, including the webhook, but does not store the object.

## Steps

### 00: Setup

Creates the `talm-admission-tenant` namespace, the `cr-writer` Role and the
RoleBindings for both identities.

The assert checks that:

- RBAC allows `tenant1` to create CGUs (`oc auth can-i`).
- OLM has registered the `cgu-required-privileges.talm.openshift.io` webhook.
  OLM adds a suffix to the ValidatingWebhookConfiguration name, so the assert
  looks for the webhook name.

### 01: Tenant is denied

This is the scenario from CVE-2026-133354: a namespace user with write access to
CGUs must not be able to use them to act on managed clusters.

| Request | Expected result |
| --- | --- |
| `tenant1` creates a CGU | Denied by `cgu-required-privileges.talm.openshift.io` |
| `cgu-admin` creates a CGU | Allowed |

The denial must come from the TALM webhook, so an unrelated error does not make
the step pass.

### 02: Namespace deletion

The step creates a CGU in `talm-admission-tenant`, waits until TALM adds its
`ran.openshift.io/cleanup-finalizer`, and deletes the namespace.

The assert waits until the namespace is gone. The namespace controller deletes
the CGU, which the webhook allows, and TALM then removes its finalizer. If the
webhook blocked the namespace controller, the namespace would stay in
`Terminating`.

The CGU selects no clusters and has `enable: false`, so TALM never acts on any
cluster for it.

This step also removes everything the test created.

## Fixtures

| File | Content |
| --- | --- |
| `cgu.yaml` | Minimal CGU with no clusters and `enable: false` |

kuttl ignores this file as a step because its name does not start with a
number.

## Not covered here

These cases need a different setup and are tested elsewhere or manually:

- Every operation (create, update, patch, delete) for each identity, the garbage
  collector and the namespace controller: covered by
  `pkg/admissionwebhook/integration_test.go`.
- Deleting the ValidatingWebhookConfiguration: OLM manages it, not TALM.
