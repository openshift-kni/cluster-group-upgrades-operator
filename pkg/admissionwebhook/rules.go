/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package admissionwebhook

// permission is a cluster-wide permission that a caller must hold for every verb.
type permission struct {
	group    string
	resource string
	verbs    []string
}

// cguPermissions mirrors the main-branch talm-cgu-required-privileges policy,
// adapted to this release: TALM reconciles PlacementRule instead of Placement,
// and ManifestWorkReplicaSet get is not required because that alpha API may be
// disabled on the hub even when CGUs do not use manifestWorkTemplates.
var cguPermissions = []permission{
	{"apps.open-cluster-management.io", "placementrules", []string{"create", "update", "delete", "deletecollection"}},
	{"policy.open-cluster-management.io", "placementbindings", []string{"create", "update", "delete", "deletecollection"}},
	{"policy.open-cluster-management.io", "policies", []string{"get", "list"}},
	{"work.open-cluster-management.io", "manifestworks", []string{"create", "delete", "deletecollection"}},
	{"view.open-cluster-management.io", "managedclusterviews", []string{"create", "update", "delete", "deletecollection"}},
	{"action.open-cluster-management.io", "managedclusteractions", []string{"create", "delete", "deletecollection"}},
	{"cluster.open-cluster-management.io", "managedclusters", []string{"update"}},
	{"", "configmaps", []string{"get"}},
	{"ran.openshift.io", "precachingconfigs", []string{"get"}},
}

// ibguPermissions mirrors the main-branch talm-ibgu-required-privileges policy.
var ibguPermissions = []permission{
	{"work.open-cluster-management.io", "manifestworkreplicasets", []string{"create"}},
	{"work.open-cluster-management.io", "manifestworks", []string{"create", "delete", "deletecollection"}},
	{"cluster.open-cluster-management.io", "managedclusters", []string{"update"}},
	{"", "configmaps", []string{"get"}},
	{"", "secrets", []string{"get"}},
}
