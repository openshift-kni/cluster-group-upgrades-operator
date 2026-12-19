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
// adapted to what TALM does on this release:
//   - TALM reconciles PlacementRule instead of Placement.
//   - TALM copies the managed policies into the CGU namespace, and the
//     ConfigMaps referenced by their hub templates, so it creates, updates and
//     deletes Policies and creates and updates ConfigMaps.
//   - TALM deletes objects one by one, so deletecollection is not required.
//   - TALM does not use ManifestWorks or ManifestWorkReplicaSets.
//   - The PreCachingConfig API does not exist on this release.
var cguPermissions = []permission{
	{"apps.open-cluster-management.io", "placementrules", []string{"create", "update", "delete"}},
	{"policy.open-cluster-management.io", "placementbindings", []string{"create", "update", "delete"}},
	{"policy.open-cluster-management.io", "policies", []string{"get", "list", "create", "update", "delete"}},
	{"view.open-cluster-management.io", "managedclusterviews", []string{"create", "update", "delete"}},
	{"action.open-cluster-management.io", "managedclusteractions", []string{"create", "delete"}},
	{"cluster.open-cluster-management.io", "managedclusters", []string{"update"}},
	{"", "configmaps", []string{"get", "create", "update"}},
}
