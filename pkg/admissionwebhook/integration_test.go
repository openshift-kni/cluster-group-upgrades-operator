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

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/yaml"
)

// Explicit opt-in: starts only local binaries, never uses a kubeconfig/cluster.
func TestWebhookIntegration(t *testing.T) {
	if os.Getenv("TALM_WEBHOOK_ENVTEST") != "1" {
		t.Skip("set TALM_WEBHOOK_ENVTEST=1 and KUBEBUILDER_ASSETS to run a local API server")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg, certDir := startLocalAPI(t)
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
	create := func(obj client.Object) {
		t.Helper()
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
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

	types := []struct{ kind, group, crdKind, plural string }{
		{"cgu", "ran.openshift.io", "ClusterGroupUpgrade", "clustergroupupgrades"},
		{"ibgu", "lcm.openshift.io", "ImageBasedGroupUpgrade", "imagebasedgroupupgrades"},
	}
	for _, typ := range types {
		preserve := true
		crd := &apiextensionsv1.CustomResourceDefinition{
			ObjectMeta: metav1.ObjectMeta{Name: typ.plural + "." + typ.group},
			Spec: apiextensionsv1.CustomResourceDefinitionSpec{Group: typ.group, Scope: apiextensionsv1.NamespaceScoped,
				Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: typ.plural, Kind: typ.crdKind},
				Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: "v1alpha1", Served: true, Storage: true,
					Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
						Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
							"spec": {Type: "object", XPreserveUnknownFields: &preserve},
						},
					}},
				}},
			},
		}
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
	}
	create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "webhook-test"}})
	create(&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "talm", Namespace: "webhook-test"}})

	// The webhook authorizes with the real generated manager permissions, which
	// must include SubjectAccessReview create and every permission in the profiles.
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
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "talm", Namespace: "webhook-test"}},
	})
	operatorGroups := []string{"system:serviceaccounts", "system:serviceaccounts:webhook-test", "system:authenticated"}
	operatorConfig := rest.CopyConfig(cfg)
	operatorConfig.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:webhook-test:talm", Groups: operatorGroups}
	operator, err := client.New(operatorConfig, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	server := webhook.NewServer(webhook.Options{Host: "127.0.0.1", Port: port, CertDir: certDir})
	if err := register(server, operatorConfig); err != nil {
		t.Fatal(err)
	}
	go func() {
		if err := server.Start(ctx); err != nil {
			t.Error(err)
		}
	}()

	// Register the generated webhook configuration, pointed at the local server.
	data, err = os.ReadFile(filepath.Join("..", "..", "config", "webhook", "manifests.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	configuration := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	if err := yaml.Unmarshal(data, configuration); err != nil {
		t.Fatal(err)
	}
	caBundle, err := os.ReadFile(filepath.Join(certDir, "ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range configuration.Webhooks {
		hook := &configuration.Webhooks[i]
		url := fmt.Sprintf("https://127.0.0.1:%d%s", port, *hook.ClientConfig.Service.Path)
		hook.ClientConfig = admissionregistrationv1.WebhookClientConfig{URL: &url, CABundle: caBundle}
	}
	create(configuration)

	create(&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "cr-writer", Namespace: "webhook-test"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"ran.openshift.io"}, Resources: []string{"clustergroupupgrades"}, Verbs: []string{"get", "create", "update", "patch", "delete"}},
		{APIGroups: []string{"lcm.openshift.io"}, Resources: []string{"imagebasedgroupupgrades"}, Verbs: []string{"get", "create", "update", "patch", "delete"}},
	}})
	// Every caller below gets the same CR write RBAC, so only the webhook distinguishes them.
	subjects := []rbacv1.Subject{
		{Kind: "User", APIGroup: rbacv1.GroupName, Name: "user1"},
		{Kind: "User", APIGroup: rbacv1.GroupName, Name: garbageCollector},
		{Kind: "User", APIGroup: rbacv1.GroupName, Name: namespaceController},
		{Kind: "Group", APIGroup: rbacv1.GroupName, Name: CGUAdminGroup},
		{Kind: "Group", APIGroup: rbacv1.GroupName, Name: IBGUAdminGroup},
	}
	create(&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "cr-writers", Namespace: "webhook-test"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "cr-writer"},
		Subjects: subjects,
	})
	kubeSystemGroups := []string{"system:serviceaccounts", "system:serviceaccounts:kube-system", "system:authenticated"}
	user := newCaller("user1", "system:authenticated")
	cguGroupAdmin := newCaller("cgu-group-admin", "system:authenticated", CGUAdminGroup)
	ibguGroupAdmin := newCaller("ibgu-group-admin", "system:authenticated", IBGUAdminGroup)
	gc := newCaller(garbageCollector, kubeSystemGroups...)
	nsController := newCaller(namespaceController, kubeSystemGroups...)

	all := map[string]bool{"create": true, "update": true, "patch": true, "delete": true}
	only := func(ops ...string) map[string]bool {
		denied := map[string]bool{}
		for _, op := range ops {
			denied[op] = true
		}
		return denied
	}
	none := only()
	isDenial := func(err error, object string) bool {
		return apierrors.IsForbidden(err) && strings.Contains(err.Error(),
			"deleting "+object+" requires all additional cluster-wide permissions checked by TALM")
	}

	for _, typ := range types {
		denialObject := map[string]string{"cgu": "a CGU", "ibgu": "an IBGU"}[typ.kind]
		fixture := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{}}}
		fixture.SetGroupVersionKind(schema.GroupVersionKind{Group: typ.group, Version: "v1alpha1", Kind: typ.crdKind})
		fixture.SetName("probe-" + typ.kind)
		fixture.SetNamespace("webhook-test")
		// The administrator is allowed: system:masters holds every permission.
		var last error
		err := wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
			last = admin.Create(ctx, fixture.DeepCopy())
			return last == nil, nil
		})
		if err != nil {
			t.Fatalf("administrator create %s: %v", typ.kind, last)
		}
		groupAdmin := func(adminKind string) map[string]bool {
			if typ.kind == adminKind {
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
			for _, op := range []string{"create", "update", "patch", "delete"} {
				t.Run(fmt.Sprintf("%s/%s/%s", typ.kind, caller.name, op), func(t *testing.T) {
					object := fixture.DeepCopy()
					var err error
					if op == "create" {
						object.SetName("create-" + typ.kind)
						err = caller.c.Create(ctx, object, client.DryRunAll)
					} else {
						if err := admin.Get(ctx, client.ObjectKeyFromObject(object), object); err != nil {
							t.Fatal(err)
						}
						base := object.DeepCopy()
						object.SetAnnotations(map[string]string{"test": "dry-run"})
						switch op {
						case "update":
							err = caller.c.Update(ctx, object, client.DryRunAll)
						case "patch":
							err = caller.c.Patch(ctx, object, client.MergeFrom(base), client.DryRunAll)
						case "delete":
							err = caller.c.Delete(ctx, object, client.DryRunAll)
						}
					}
					if caller.denied[op] {
						if !isDenial(err, denialObject) {
							t.Fatalf("expected webhook denial, got %v", err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}
