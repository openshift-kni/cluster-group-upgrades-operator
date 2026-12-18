[![Coverage Status](https://coveralls.io/repos/github/openshift-kni/cluster-group-upgrades-operator/badge.svg?branch=main)](https://coveralls.io/github/openshift-kni/cluster-group-upgrades-operator?branch=main)

# Cluster Group Upgrades operator

## What is

Cluster Group Upgrades operator is a Kubernetes operator that facilitates software lifecycle management of fleets of clusters. It uses Red Hat Advanced Cluster Management (RHACM) for performing changes on target clusters, in particular by using RHACM policies.
Cluster Group Upgrades operator uses the following CRDs:

* **ClusterGroupUpgrade**
* **PreCachingConfig** (deprecated as of TALM 5.1 — use `lcm.openshift.io/ImageBasedGroupUpgrade` instead)
* **ImageBasedGroupUpgrade**

and it contains the following controllers:

* **clustergroupupgrade** that's doing both preparation steps like pre-caching and the actual cluster upgrade
* **managedclusterForCGU** used for initially deploying clusters with [Zero Touch Provisioning(ZTP)](https://github.com/openshift-kni/cnf-features-deploy/tree/master/ztp)
* **imagebasedgroupupgrade** that orchestrates image-based upgrades of groups of clusters (see [IBGU](/docs/ibgu))

## Prerequisites
* A [supported version](https://access.redhat.com/support/policy/updates/advanced-cluster-management) of the Red Hat Advanced Cluster Management (ACM) operator installed on the hub cluster

## The clustergroupupgrade controller

A ClusterGroupUpgrade CR defines a desired upgrade to a group clusters.
The spec allows you to define:
* Clusters belonging to group
* Number of concurrent upgrades
* Canary clusters
* Policies to be enforced

A set of **clustergroupupgrade** example CRs and **policy** CRs for OCP upgrade can be found in the **samples** folder.

## How it works

The ClusterGroupUpgrade controller is designed to perform an upgrade to a group of clusters in a given period of time, which by default is set to 4h. In order to model the various phases of an upgrade, the ClusterGroupUpgrade CR can be in a variety of states.

The states generally are represented by Conditions using appropriate reasons and types. The general workflow is:

ClustersSelected -> Validated -> PrecacheSpecValid -> PrecachingSuceeded -> Progressing -> Succeeded

Note that if precaching is not set to true then neither precaching condition will be present.

A full table of the conditions and their appropriate reasons and types are:

  | Type | Status| Reason| Message |
  |------|-------|---------|--------|
  `ClustersSelected`| True| ClusterSelectionCompleted| All selected clusters are valid| 
  | |False | ClusterNotFound | Unable to select clusters: error message |
  `Validated` | True | ValidationCompleted| Completed validation |
  | | False | NotAllManagedPoliciesExist| Missing managed policies: policyList,  invalid managed policies: policyList |
  | | False | InvalidPlatformImage | Error related to platform image |
  | | False | AmbiguousManagedPoliciesNames | Managed policy name should be unique, but was found in multiple namespaces: ... |
  | | False | NotAllManifestTemplatesExist | Missing manifest templates: ... |
  | | False | UnresolvableDenpendency | Managed Policy x depends on y, which is to be remediated later |
  `PrecacheSpecValid` *(deprecated)* | True | PrecacheSpecIsWellFormed | Precaching spec is valid and consistent |
  | | False | PrecacheSpecIncomplete| Precaching spec is incomplete |
  | | False | PrecacheSpecIncomplete| Precaching spec is incomplete: failed to get PreCachingConfig resource due to PreCachingConfig.ran.openshift.io "xxx" not found |
  `PrecachingSuceeded` *(deprecated)* | True | PrecachingCompleted | Precaching is completed for all clusters|
  | | True | PartiallyDone | Precaching failed for x clusters | 
  | | False | InProgress | Precaching is not completed | 
  | | False | InProgress | Precaching is in progress for x clusters | 
  | | False | Failed | Precaching failed for all clusters |
  `Progressing`| True | InProgress| Remediating non-compliant policies|
  | | True | WaitingForPlacement | Placement "x" in namespace "y" cannot select clusters: ... Create a ManagedClusterSetBinding for the "default" ManagedClusterSet in the policy namespace. |
  | | False | Completed | All clusters are compliant with all the managed policies |
  | | False | TimedOut | Policy remediation took too long |
  | | False | NotEnabled| Not enabled |
  | | False | MissingBlockingCR | Missing blocking CRs: ... |
  | | False | IncompleteBlockingCR | Blocking CRs that are not completed: ... | 
  `Succeeded`| True | Completed| All clusters are compliant with all the managed policies |
  | | True | Completed | All clusters already compliant with the specified managed policies |
  | | False | TimedOut | Policy remediation took too long |

When a timeout is hit only on the canary batch or on some clusters, the `TimedOut` message is suffixed with " on canary clusters" or " on some clusters".

For a **ClusterGroupUpgrade** that rolls out `manifestWorkTemplates` instead of `managedPolicies`, the `Progressing` and `Succeeded` messages differ:

  | Reason | Policy rollout message | ManifestWork rollout message |
  |--------|------------------------|------------------------------|
  | InProgress | Remediating non-compliant policies | Rolling out manifestworks |
  | TimedOut | Policy remediation took too long | Manifestwork rollout took too long |
  | Completed | All clusters are compliant with all the managed policies | All manifestworks rolled out successfully on all clusters |

A few important ones to consider are:
* **ClustersSelected**
  * In this state, the list of clusters that will be considered for the **ClusterGroupUpgrade** will be checked.
  * If any of the clusters are not present then the condition will block further progress of the **ClusterGroupUpgrade**
  * The cluster list will be generated in a set order which may later be divided into batches if necessary. The order is:
    * All the clusters explicitly specified using the *cluster* option on the *ClusterGroupUpgrade* configuration (This subset will be processed in the order defined in the configuration)
    * All the clusters that match the *clusterLabelSelectors* and *clusterSelector* options on the *ClusterGroupUpgrade* configuration (This subset will be sorted in alphabetical order)
* **PrecacheSpecValid**
  * In this state, the pre-caching specification that will be considered for the **ClusterGroupUpgrade** will be validated if pre-caching is enabled.
  * If a **PreCachingConfig** resource is referenced in the **ClusterGroupUpgrade**, it will be retrieved. If the **PreCachingConfig** resource cannot be retrieved or accessed, the validation will fail with a **PrecacheSpecIncomplete** reason and a corresponding message.
  * The validation can also fail if certain pre-caching config(s) overrides are not adequately set.
  * Successful validation will result in the **PrecacheSpecValid** set to **True** with the reason **PrecacheSpecIsWellFormed**.
* **NotEnabled**
  * In this state, the **ClusterGroupUpgrade** CR has just been created and the *enable* field is set to *false*
  * The controller will build a remediation plan based on the *clusters* list and with *enable* fields like:
    * If *canaries* field is defined with a list of clusters, the first batch(es) of the remediation plan will contain those clusters
    * The number of remediation batches will be the length of *clusters* divided by *maxConcurrency*, each batch with a length of *maxConcurrency* containing the clusters following the *clusters* list ordering
  * The admin can make changes to *clusters*, *managedPolicies* and *enable* only in this state, it will ignore them in others.
  * The controller will transition to **InProgress** state once the *enable* field is set to *true* or to **MissingBlockingCR** or **IncompleteBlockingCR** if there are issues preventing the upgrade.
* **InProgress**
  * In this state, the controller will make copies of the inform *managedPolicies* policies. These copied policies will have their *remediationAction* set to **enforce**. Afterwards, the controller adds clusters to the corresponding placements following the remediation plan built in the **Progressiong+NotEnabled** state.
  * Enforcing the policies for subsequent batches starts immediately after all the clusters of the current batch are compliant with all the *managedPolicies*. If the current batch times out, then the controller moves on to the next batch. The value for the batch timeout is the **ClusterGroupUpgrade** timeout divided by the number of batches from the remediation plan.
  * The controller will transition to **TimedOut** state in two cases:
    * If the **ClusterGroupUpgrade** has the first batch as canaries and the policies for this first batch are not compliant within the batch timeout
    * If the policies for the upgrade have not turned to compliant within the *timeout* value specified in the *remediationStrategy*
* **TimedOut**
  * In this state, the controller will remove all the *managedPolicies* copies created for the **ClusterGroupUpgrade**. This is to ensure that changes are not made after the **ClusterGroupUpgrade** has passed its specified timeout. The user may re-run the **ClusterGroupUpgrade** again (perhaps with a longer timeout) if they still need to enforce changes on the clusters.
* **Completed**
  * In this state, the upgrades of the clusters are complete
  * If the *action.afterCompletion.deleteObjects* field is set to **true** (which is the default value), the controller will delete the underlying RHACM objects (policies, placement bindings, placements, managed cluster views, ManifestWorks, precaching jobs and ManagedClusterActions) once the upgrade completes. This is to avoid having RHACM Hub to continously check for compliance since the upgrade has been successful.

### Events
The CGU reconciler emits kubernetes events while reconciling the policies in the clusters of the remediation plan. Successfull reconciliations would only emit events with CguCreated, CguStarted an CguSuccess reason, but CguStarted and CguSuccess are used for both global and batch scopes. `global` applies to the whole CGU reconciliation while `batch` applies to the current batch being remediated. Annotations are used to add extra payload, like the list of clusters being remediated in the current batch, or information related to validation failures (missing clusters, policies...). The CguTimedout event will appear always twice: one for the batch that timedout and other for the whole CGU (global).

Annotations that carry unbounded comma-separated lists (e.g. batch clusters, timedout clusters, missing policies) are automatically truncated to stay within the Kubernetes 64 KiB annotation size limit. When truncation occurs, the annotation `cgu.openshift.io/truncated` is added to the event with the key of the annotation that was truncated as its value.

| Type | Reason | Action | Message | Annotations | Related | Emitted when |
|------|--------|--------|---------|-------------|---------|--------------|
| Normal | CguCreated | BuildingRemediationPlan | New ClusterGroupUpgrade found: `<cgu-name>` | cgu.openshift.io/event-type: global | — | The reconciler has found a new CGU |
| Normal | CguStarted | RemediationStarted | ClusterGroupUpgrade `<cgu-name>` started remediating policies | cgu.openshift.io/event-type: global<br>cgu.openshift.io/total-batches-count: `<total-batches-count>`<br>cgu.openshift.io/total-clusters-count: `<total-clusters-count>` | — | The reconciler has started remediating policies based on the remediation plan |
| Normal | CguStarted | RemediationInBatchStarted | ClusterGroupUpgrade `<cgu-name>`: batch index `<batch-index>` upgrade started | cgu.openshift.io/event-type: batch<br>cgu.openshift.io/batch-clusters: `<cluster-name>`<br>cgu.openshift.io/batch-clusters-count: `<batch-clusters-count>`<br>cgu.openshift.io/total-clusters-count: `<total-clusters-count>` | — | Policies remediation started for the clusters in batch index `<batch-index>` of the remediation plan |
| Normal | CguStarted | RemediationInClusterStarted | ClusterGroupUpgrade `<cgu-name>`: cluster `<cluster-name>` upgrade started | cgu.openshift.io/event-type: cluster<br>cgu.openshift.io/cluster-name: `<cluster-name>` | ManagedCluster `<cluster-name>` | Policies remediation started for the cluster `<cluster-name>` |
| Normal | CguSuccess | RemediationInClusterCompleted | ClusterGroupUpgrade `<cgu-name>`: cluster `<cluster-name>` upgrade finished successfully | cgu.openshift.io/event-type: cluster<br>cgu.openshift.io/cluster-name: `<cluster-name>` | ManagedCluster `<cluster-name>` | Policies remediation has finished successfully for cluster `<cluster-name>` |
| Normal | CguSuccess | RemediationInBatchCompleted | ClusterGroupUpgrade `<cgu-name>`: all clusters in the batch index `<batch-index>` are compliant with managed policies | cgu.openshift.io/event-type: batch<br>cgu.openshift.io/batch-clusters: `<cluster-name>`<br>cgu.openshift.io/batch-clusters-count: `<batch-clusters-count>`<br>cgu.openshift.io/total-clusters-count: `<total-clusters-count>` | — | Policies remediation finished succesfully for all the clusters in batch index `<batch-index>` of the remediation plan |
| Normal | CguSuccess | RemediationCompleted | ClusterGroupUpgrade `<cgu-name>` succeeded remediating policies | cgu.openshift.io/event-type: global<br>cgu.openshift.io/total-clusters-count: `<total-clusters-count>` | — | All the policies have been successfully remediated for all the clusters in the remediation plan |
| Warning | CguTimedout | RemediationInBatchTimeout | ClusterGroupUpgrade `<cgu-name>`: some clusters in the batch index `<batch-index>` timed out remediating policies | cgu.openshift.io/event-type: batch<br>cgu.openshift.io/timedout-clusters: `<cluster-name1, cluster-name2>` | — | Some cluster in the current batch timedout remediating its policies |
| Warning | CguTimedout | RemediationTimeout | ClusterGroupUpgrade `<cgu-name>` timed-out remediating policies | cgu.openshift.io/event-type: global<br>cgu.openshift.io/timedout-clusters: `<cluster-name1, cluster-name2>` | — | Some cluster timedout remediating its policies |
| Warning | CguValidationFailure | RemediationOnHoldDueToValidationFailure | ClusterGroupUpgrade `<cgu-name>`: validation failure (missing clusters): `<missing-cluster-name1, missing-cluster-name2>` | cgu.openshift.io/event-type: global<br>cgu.openshift.io/missing-clusters-count: `<missing-clusters-count>`<br>cgu.openshift.io/missing-clusters: `<missing-cluster-name1, missing-cluster-name2>` | — | Any ManagedCluster from the cluster list does not exist |
| Warning | CguValidationFailure | RemediationOnHoldDueToValidationFailure | ClusterGroupUpgrade `<cgu-name>`: validation failure (missing policies): `<missing-policy-name1, missing-policy-name2>` | cgu.openshift.io/event-type: global<br>cgu.openshift.io/missing-policies: `<missing-policy-name1, missing-policy-name2>` | — | Any policy does not exist |
| Warning | CguValidationFailure | RemediationOnHoldDueToValidationFailure | ClusterGroupUpgrade `<cgu-name>`: validation failure (invalid policies): `<invalid-policy-name1, invalid-policy-name2>` | cgu.openshift.io/event-type: global<br>cgu.openshift.io/invalid-policies: `<invalid-policy-name1, invalid-policy-name2>` | — | Any policy is invalid |
| Warning | CguValidationFailure | RemediationOnHoldDueToValidationFailure | ClusterGroupUpgrade `<cgu-name>`: validation failure (ambiguous policies): `<ambiguous-policy-name1, ambiguous-policy-name2>` | cgu.openshift.io/event-type: global<br>cgu.openshift.io/ambiguous-policies: `<ambiguous-policy-name1, ambiguous-policy-name2>` | — | Any policy is duplicated across different namespaces |
| Warning | PreCachingDeprecated | DeprecationWarning | spec.preCaching and spec.preCachingConfigRef are deprecated as of TALM 5.1. Use lcm.openshift.io/ImageBasedGroupUpgrade instead. This feature will be removed in a future release. | cgu.openshift.io/event-type: global | — | A CGU with `spec.preCaching: true` or `spec.preCachingConfigRef` set is reconciled |


## The managedclusterForCGU controller

The managedclusterForCGU controller is designed to automatically create the **ClusterGroupUpgrade** CR for each RHACM managed cluster to apply configurations generated by [Zero Touch Provisioning(ZTP)](https://github.com/openshift-kni/cnf-features-deploy/tree/master/ztp). 

It monitors the **Ready** state of each **ManagedCluster** CR on the hub cluster. For any managed cluster in the **Ready** state without a "ztp-done" label applied, the managedclusterForCGU controller automatically creates a **ClusterGroupUpgrade** CR in the "ztp-install" namespace with a list of ordered cluster associated RHACM policies that are generated during the ZTP workflow.  The clustergroupupgrade controller then remediates the set of RHACM configuration policies that are listed in the auto-created **ClusterGroupUpgrade** CR to push the configuration CRs to the managed cluster. If there are no policies for the managed cluster at the time when the cluster becomes **Ready**, a **ClusterGroupUpgrade** CR with no policies will be created. Upon completion of the **ClusterGroupUpgrade** the managed cluster will be labeled as "ztp-done". If there are policies needed to be applied for that managed cluster the user should manually create a **ClusterGroupUpgrade** as a day-2 operation.

## Precaching (deprecated)

> **Deprecated**: The TALM pre-caching feature (`spec.preCaching`, `spec.preCachingConfigRef`, `PreCachingConfig`)
> is deprecated as of TALM 5.1 and will be removed in a future release.
> Migrate to image-based upgrades with [`lcm.openshift.io/ImageBasedGroupUpgrade`](/docs/ibgu), whose Prep
> stage pre-caches the images the upgrade needs on each spoke (see the lifecycle-agent
> [image-based upgrade guide](https://github.com/openshift-kni/lifecycle-agent/blob/main/docs/image-based-upgrade.md)).
> This is a different, seed-image-based upgrade
> workflow, not a drop-in replacement for policy-based pre-caching.

Legacy documentation found [here](/docs/pre-cache)

## Image-based group upgrades

Found [here](/docs/ibgu)

## How to deploy

1. Run **make docker-build docker-push IMG=*your_repo_image***
2. Run **make deploy IMG=*your_repo_image***

Depending on how the ClusterGroupUpgrade CR is defined, the operator may create pre-caching workloads on the spoke clusters. To specify custom workload images, follow the example below.
### How to deploy with pre-caching (deprecated)

> **Deprecated**: Pre-caching via TALM is deprecated as of 5.1. See [Precaching (deprecated)](#precaching-deprecated) for the migration path.

1. Run **make docker-build docker-push IMG=*your_repo_image***
1. Run **PRECACHE_IMG=*your_precache_repo_image* make docker-build-precache docker-push-precache**
1. Run **make deploy IMG=*your_repo_image* PRECACHE_IMG=*your_precache_repo_image***

### How to deploy bundle
The operator sdk can be used to run, upgrade, or remove a bundle on a cluster.
1. To deploy the bundle run **make bundle-build bundle-push bundle-run IMG=*your_repo_image***
2. To upgrade previously deployed bundle run **make bundle-build bundle-push bundle-upgrade IMG=*your_repo_image***
3. To clean deployed bundle run **make bundle-clean**

## How to test
Found [here](/tests)

## How to develop

1. Export **KUBECONFIG** environment variable to point to your cluster running RHACM
2. Run **make install run**

## Admission authorization

TALM installs and maintains ValidatingAdmissionPolicies for CGU and IBGU writes.
Callers must hold the additional permissions required by those policies.
See [authorization, rollout and verification](docs/security/admission-policies.md)
before deploying or upgrading this operator.
