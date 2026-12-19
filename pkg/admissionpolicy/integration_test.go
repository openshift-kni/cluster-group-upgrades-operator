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

package admissionpolicy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// Explicit opt-in: starts only local binaries, never uses a kubeconfig/cluster.
func TestAdmissionIntegration(t *testing.T) {
	if os.Getenv("TALM_VAP_ENVTEST") != "1" {
		t.Skip("set TALM_VAP_ENVTEST=1 and KUBEBUILDER_ASSETS to run a local API server")
	}
	ctx := context.Background()
	types := []struct{ group, kind, plural string }{
		{"ran.openshift.io", "ClusterGroupUpgrade", "clustergroupupgrades"},
		{"lcm.openshift.io", "ImageBasedGroupUpgrade", "imagebasedgroupupgrades"},
	}
	var crds []*apiextensionsv1.CustomResourceDefinition
	for _, typ := range types {
		preserve := true
		crds = append(crds, &apiextensionsv1.CustomResourceDefinition{
			ObjectMeta: metav1.ObjectMeta{Name: typ.plural + "." + typ.group},
			Spec: apiextensionsv1.CustomResourceDefinitionSpec{Group: typ.group, Scope: apiextensionsv1.NamespaceScoped,
				Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: typ.plural, Kind: typ.kind},
				Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: "v1alpha1", Served: true, Storage: true,
					Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
						Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
							"spec": {Type: "object", XPreserveUnknownFields: &preserve},
						},
					}},
				}},
			},
		})
	}
	cfg := startLocalAPI(t)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	create := func(obj client.Object) {
		t.Helper()
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	for i, crd := range crds {
		typ := types[i]
		create(crd)
		err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
			if err := admin.Get(ctx, client.ObjectKeyFromObject(crd), crd); err != nil {
				return false, err
			}
			for _, c := range crd.Status.Conditions {
				if c.Type == apiextensionsv1.Established && c.Status == apiextensionsv1.ConditionTrue {
					return true, nil
				}
			}
			return false, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var discoveryErr error
		err = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
			resources, err := discoveryClient.ServerResourcesForGroupVersion(typ.group + "/v1alpha1")
			if err != nil {
				discoveryErr = err
				return false, nil
			}
			for _, resource := range resources.APIResources {
				if resource.Name == typ.plural {
					return true, nil
				}
			}
			discoveryErr = fmt.Errorf("resource %s is not listed", typ.plural)
			return false, nil
		})
		if err != nil {
			t.Fatalf("CRD %s established but discovery did not publish %s: %v", crd.Name, typ.group+"/v1alpha1/"+typ.plural, discoveryErr)
		}
	}
	create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "vap-test"}})
	create(&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "talm", Namespace: "vap-test"}})

	// Use the real generated manager permissions to bootstrap the policies.
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	role := &rbacv1.ClusterRole{}
	if err := yaml.Unmarshal(data, role); err != nil {
		t.Fatal(err)
	}
	create(role)
	create(&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "talm-manager"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "talm", Namespace: "vap-test"}},
	})
	newCaller := func(identity string, groups ...string) client.Client {
		t.Helper()
		config := rest.CopyConfig(cfg)
		config.Impersonate = rest.ImpersonationConfig{UserName: identity, Groups: groups}
		c, err := client.New(config, client.Options{Scheme: scheme})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	operator := newCaller("system:serviceaccount:vap-test:talm", "system:serviceaccounts", "system:serviceaccounts:vap-test", "system:authenticated")
	m, err := New(operator)
	if err != nil {
		t.Fatal(err)
	}

	// Install the older standalone KCS profile under the same object names.
	// The manager must replace the policy expressions with its embedded
	// configuration before the admission cases below run.
	legacyExpressions := map[string]string{}
	for _, desired := range m.desired {
		legacy := desired.DeepCopyObject().(client.Object)
		if policy, ok := legacy.(*admissionv1.ValidatingAdmissionPolicy); ok {
			_, conjunction, found := strings.Cut(policy.Spec.Validations[0].Expression, "||")
			if !found {
				t.Fatalf("policy %s has no admin-group branch", policy.Name)
			}
			policy.Spec.Validations[0].Expression = strings.TrimSpace(conjunction)
			legacyExpressions[policy.Name] = policy.Spec.Validations[0].Expression
		}
		create(legacy)
		if policy, ok := legacy.(*admissionv1.ValidatingAdmissionPolicy); ok {
			actual := &admissionv1.ValidatingAdmissionPolicy{}
			if err := admin.Get(ctx, client.ObjectKeyFromObject(policy), actual); err != nil {
				t.Fatal(err)
			}
			actual.Status.ObservedGeneration = actual.Generation
			actual.Status.TypeChecking = &admissionv1.TypeChecking{}
			if err := admin.Status().Update(ctx, actual); err != nil {
				t.Fatal(err)
			}
		}
	}
	var last error
	err = wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		last = m.ensure(ctx)
		// This local API server has no kube-controller-manager. Supply only
		// its asynchronous status result; policy compilation and admission
		// evaluation still run in the real API server below.
		for _, desired := range m.desired {
			if _, ok := desired.(*admissionv1.ValidatingAdmissionPolicy); !ok {
				continue
			}
			actual := &admissionv1.ValidatingAdmissionPolicy{}
			if err := admin.Get(ctx, client.ObjectKeyFromObject(desired), actual); err != nil {
				continue
			}
			if actual.Status.ObservedGeneration != actual.Generation || actual.Status.TypeChecking == nil {
				actual.Status.ObservedGeneration = actual.Generation
				actual.Status.TypeChecking = &admissionv1.TypeChecking{}
				if err := admin.Status().Update(ctx, actual); err != nil {
					return false, err
				}
			}
		}
		return last == nil, nil
	})
	if err != nil {
		t.Fatalf("bootstrap: %v (last error: %v)", err, last)
	}
	// Confirm a second ensure does not keep changing the policies' generations.
	p := &admissionv1.ValidatingAdmissionPolicy{}
	if err := admin.Get(ctx, client.ObjectKey{Name: "talm-cgu-required-privileges"}, p); err != nil {
		t.Fatal(err)
	}
	generation := p.Generation
	if err := m.ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
		t.Fatal(err)
	}
	if p.Generation != generation {
		t.Fatal("API defaulting caused policy churn")
	}
	for _, desired := range m.desired {
		policy, ok := desired.(*admissionv1.ValidatingAdmissionPolicy)
		if !ok {
			continue
		}
		actual := &admissionv1.ValidatingAdmissionPolicy{}
		if err := admin.Get(ctx, client.ObjectKeyFromObject(policy), actual); err != nil {
			t.Fatal(err)
		}
		if actual.Spec.Validations[0].Expression == legacyExpressions[policy.Name] {
			t.Fatalf("policy %s was not replaced by the managed expression", policy.Name)
		}
	}

	// Grant both admin groups write access to both CRs. This isolates the
	// opposite-type denial to the VAP rather than ordinary RBAC.
	create(&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "cr-writer", Namespace: "vap-test"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"ran.openshift.io"}, Resources: []string{"clustergroupupgrades"}, Verbs: []string{"get", "create", "update", "patch", "delete"}},
		{APIGroups: []string{"lcm.openshift.io"}, Resources: []string{"imagebasedgroupupgrades"}, Verbs: []string{"get", "create", "update", "patch", "delete"}},
	}})
	create(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "user1", Namespace: "vap-test"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "cr-writer"},
		Subjects: []rbacv1.Subject{{Kind: "User", APIGroup: rbacv1.GroupName, Name: "user1"}},
	})
	create(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "talm-cgu-admins", Namespace: "vap-test"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "cr-writer"},
		Subjects: []rbacv1.Subject{{Kind: "Group", APIGroup: rbacv1.GroupName, Name: "talm-cgu-admins"}},
	})
	create(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "talm-ibgu-admins", Namespace: "vap-test"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "cr-writer"},
		Subjects: []rbacv1.Subject{{Kind: "Group", APIGroup: rbacv1.GroupName, Name: "talm-ibgu-admins"}},
	})
	// The kube-system cleanup controllers get the same CR write RBAC as user1
	// so that only the VAP match conditions distinguish them.
	gcName := "system:serviceaccount:kube-system:generic-garbage-collector"
	nsControllerName := "system:serviceaccount:kube-system:namespace-controller"
	for name, username := range map[string]string{"gc": gcName, "ns-controller": nsControllerName} {
		create(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "vap-test"},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "cr-writer"},
			Subjects: []rbacv1.Subject{{Kind: "User", APIGroup: rbacv1.GroupName, Name: username}},
		})
	}
	user := newCaller("user1", "system:authenticated")
	gc := newCaller(gcName, "system:serviceaccounts", "system:serviceaccounts:kube-system", "system:authenticated")
	nsController := newCaller(nsControllerName, "system:serviceaccounts", "system:serviceaccounts:kube-system", "system:authenticated")
	all := map[string]bool{"create": true, "update": true, "patch": true, "delete": true}
	only := func(ops ...string) map[string]bool {
		denied := map[string]bool{}
		for _, op := range ops {
			denied[op] = true
		}
		return denied
	}
	none := only()
	cguGroupAdmin := newCaller("cgu-group-admin", "system:authenticated", "talm-cgu-admins")
	ibguGroupAdmin := newCaller("ibgu-group-admin", "system:authenticated", "talm-ibgu-admins")
	for i, typ := range types {
		kind := []string{"cgu", "ibgu"}[i]
		policy := "talm-" + kind + "-required-privileges"
		gvk := schema.GroupVersionKind{Group: typ.group, Version: "v1alpha1", Kind: typ.kind}
		fixture := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{}}}
		fixture.SetGroupVersionKind(gvk)
		fixture.SetName("probe-" + kind)
		fixture.SetNamespace("vap-test")
		create(fixture)
		groupAdmin := func(adminKind string) map[string]bool {
			if kind == adminKind {
				return none
			}
			return all
		}
		callers := []struct {
			name   string
			c      client.Client
			denied map[string]bool
		}{
			{"user1", user, all},
			{"talm-cgu-admins member", cguGroupAdmin, groupAdmin("cgu")},
			{"talm-ibgu-admins member", ibguGroupAdmin, groupAdmin("ibgu")},
			{"administrator", admin, none},
			{"operator", operator, none},
			{"garbage collector", gc, only("create")},
			{"namespace controller", nsController, only("create", "update", "patch")},
		}
		for _, caller := range callers {
			// Wait for RBAC and VAP propagation using the same dry-run CREATE.
			probe := fixture.DeepCopy()
			probe.SetResourceVersion("")
			probe.SetUID("")
			probe.SetName("create-" + kind)
			err := wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
				last = caller.c.Create(ctx, probe.DeepCopy(), client.DryRunAll)
				if caller.denied["create"] {
					return apierrors.IsForbidden(last) && strings.Contains(last.Error(), policy) && strings.Contains(last.Error(), "requires all additional cluster-wide permissions checked by this policy."), nil
				}
				return last == nil, nil
			})
			if err != nil {
				t.Fatalf("%s create %s: %v", caller.name, kind, last)
			}
			for _, op := range []string{"update", "patch", "delete"} {
				t.Run(fmt.Sprintf("%s/%s/%s", kind, caller.name, op), func(t *testing.T) {
					object := fixture.DeepCopy()
					if err := admin.Get(ctx, client.ObjectKeyFromObject(object), object); err != nil {
						t.Fatal(err)
					}
					base := object.DeepCopy()
					object.SetAnnotations(map[string]string{"test": "dry-run"})
					var err error
					switch op {
					case "update":
						err = caller.c.Update(ctx, object, client.DryRunAll)
					case "patch":
						err = caller.c.Patch(ctx, object, client.MergeFrom(base), client.DryRunAll)
					case "delete":
						err = caller.c.Delete(ctx, object, client.DryRunAll)
					}
					if caller.denied[op] {
						if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), policy) || !strings.Contains(err.Error(), "requires all additional cluster-wide permissions checked by this policy.") {
							t.Fatalf("expected policy denial, got %v", err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
				})
			}
		}
		if err := user.Get(ctx, client.ObjectKeyFromObject(fixture), fixture); err != nil {
			t.Fatal(err)
		}
	}
}
