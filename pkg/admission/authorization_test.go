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

package admission

import (
	"context"
	"errors"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const controllerUser = "system:serviceaccount:talm-system:controller-manager"

func editorRole() *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: EditorRole},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"ran.openshift.io"}, Resources: []string{"clustergroupupgrades"}, Verbs: []string{"create", "update", "patch", "delete"}},
			{APIGroups: []string{"lcm.openshift.io"}, Resources: []string{"imagebasedgroupupgrades"}, Verbs: []string{"create", "update", "patch", "delete"}},
		},
	}
}

func userSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: name}
}

func binding(namespace string, subject rbacv1.Subject) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "talm-editor", Namespace: namespace},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: EditorRole},
		Subjects:   []rbacv1.Subject{subject},
	}
}

func request(operation admissionv1.Operation) admission.Request {
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		UID: "request-uid", Operation: operation, Namespace: "tenant", Name: "upgrade",
		Resource: metav1.GroupVersionResource{Group: "ran.openshift.io", Version: "v1alpha1", Resource: "clustergroupupgrades"},
		UserInfo: authenticationv1.UserInfo{Username: "user1", Groups: []string{"system:authenticated", "talm-admins"}},
	}}
}

func newClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func TestExplicitRoleAuthorization(t *testing.T) {
	tests := []struct {
		name    string
		objects []client.Object
		change  func(*admission.Request)
		allowed bool
	}{
		{name: "unbound user is denied"},
		{name: "direct user binding", objects: []client.Object{binding("tenant", userSubject("user1"))}, allowed: true},
		{name: "another user's binding", objects: []client.Object{binding("tenant", userSubject("alice"))}},
		{name: "binding in another namespace", objects: []client.Object{binding("other", userSubject("user1"))}},
		{name: "group binding", objects: []client.Object{binding("tenant", rbacv1.Subject{Kind: "Group", APIGroup: rbacv1.GroupName, Name: "talm-admins"})}, allowed: true},
		{name: "unrelated group", objects: []client.Object{binding("tenant", rbacv1.Subject{Kind: "Group", APIGroup: rbacv1.GroupName, Name: "other-admins"})}},
		{name: "cluster-wide binding", objects: []client.Object{&rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "explicit-editor"},
			RoleRef:    binding("tenant", userSubject("user1")).RoleRef,
			Subjects:   []rbacv1.Subject{userSubject("user1")},
		}}, allowed: true},
		{name: "bound automation service account", objects: []client.Object{binding("tenant", rbacv1.Subject{Kind: "ServiceAccount", Name: "automation", Namespace: "tools"})}, change: func(r *admission.Request) { r.UserInfo.Username = "system:serviceaccount:tools:automation" }, allowed: true},
		{name: "default service account namespace", objects: []client.Object{binding("tenant", rbacv1.Subject{Kind: "ServiceAccount", Name: "automation"})}, change: func(r *admission.Request) { r.UserInfo.Username = "system:serviceaccount:tenant:automation" }, allowed: true},
		{name: "service account namespace mismatch", objects: []client.Object{binding("tenant", rbacv1.Subject{Kind: "ServiceAccount", Name: "automation", Namespace: "tools"})}, change: func(r *admission.Request) { r.UserInfo.Username = "system:serviceaccount:other:automation" }},
		{name: "controller service account", change: func(r *admission.Request) { r.UserInfo.Username = controllerUser }, allowed: true},
		{name: "same SA name in tenant namespace", change: func(r *admission.Request) { r.UserInfo.Username = "system:serviceaccount:tenant:controller-manager" }},
		{name: "service account group is not exempt", change: func(r *admission.Request) { r.UserInfo.Groups = []string{"system:serviceaccounts"} }},
		{name: "cluster-admin is not an implicit exception", change: func(r *admission.Request) {
			r.UserInfo.Username = "admin"
			r.UserInfo.Groups = []string{"system:masters"}
		}},
		{name: "missing namespace", change: func(r *admission.Request) { r.Namespace = ""; r.UserInfo.Username = controllerUser }},
		{name: "missing identity", objects: []client.Object{binding("tenant", userSubject("user1"))}, change: func(r *admission.Request) { r.UserInfo.Username = "" }},
		{name: "unrelated resource", change: func(r *admission.Request) {
			r.Resource.Resource = "precachingconfigs"
			r.UserInfo.Username = controllerUser
		}},
		{name: "unknown subresource", change: func(r *admission.Request) { r.SubResource = "scale"; r.UserInfo.Username = controllerUser }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &Authorization{Reader: newClient(t, append(tt.objects, editorRole())...), ControllerUser: controllerUser}
			for _, operation := range []admissionv1.Operation{admissionv1.Create, admissionv1.Update, admissionv1.Delete} {
				for _, api := range []metav1.GroupVersionResource{
					{Group: "ran.openshift.io", Version: "v1alpha1", Resource: "clustergroupupgrades"},
					{Group: "lcm.openshift.io", Version: "v1alpha1", Resource: "imagebasedgroupupgrades"},
				} {
					r := request(operation)
					r.Resource = api
					if tt.change != nil {
						tt.change(&r)
					}
					got := a.Handle(context.Background(), r)
					if got.Allowed != tt.allowed {
						t.Errorf("%s %s: allowed=%v, want %v: %v", operation, api.Resource, got.Allowed, tt.allowed, got.Result)
					}
				}
			}
		})
	}
}

func TestAggregatedOrLookalikeRolesDoNotAuthorize(t *testing.T) {
	for _, name := range []string{"edit", "admin", "cluster-admin", "olm-generated-editor", "lookalike"} {
		t.Run(name, func(t *testing.T) {
			b := binding("tenant", userSubject("user1"))
			b.RoleRef.Name = name
			other := editorRole()
			other.Name = name
			other.Labels = map[string]string{"rbac.authorization.k8s.io/aggregate-to-edit": "true"}
			a := &Authorization{Reader: newClient(t, editorRole(), other, b)}
			if a.Handle(context.Background(), request(admissionv1.Create)).Allowed {
				t.Fatal("unrelated or aggregated role authorized request")
			}
		})
	}
	b := binding("tenant", userSubject("user1"))
	b.RoleRef.Kind = "Role"
	a := &Authorization{Reader: newClient(t, editorRole(), b)}
	if a.Handle(context.Background(), request(admissionv1.Create)).Allowed {
		t.Fatal("namespaced Role with same name authorized request")
	}
}

func TestRevokedBindingAndMissingRole(t *testing.T) {
	ctx := context.Background()
	b := binding("tenant", userSubject("user1"))
	c := newClient(t, editorRole(), b)
	a := &Authorization{Reader: c}
	if !a.Handle(ctx, request(admissionv1.Create)).Allowed {
		t.Fatal("initial binding denied")
	}
	if err := c.Delete(ctx, b); err != nil {
		t.Fatal(err)
	}
	if a.Handle(ctx, request(admissionv1.Create)).Allowed {
		t.Fatal("revoked binding still authorized")
	}
	a.Reader = newClient(t, b)
	if a.Handle(ctx, request(admissionv1.Create)).Allowed {
		t.Fatal("dangling role reference authorized")
	}
}

func TestRoleRulesAndStatus(t *testing.T) {
	role := editorRole()
	role.Rules[0].Verbs = []string{"get"}
	a := &Authorization{Reader: newClient(t, role, binding("tenant", userSubject("user1"))), ControllerUser: controllerUser}
	if a.Handle(context.Background(), request(admissionv1.Create)).Allowed {
		t.Fatal("read-only role authorized write")
	}
	r := request(admissionv1.Update)
	r.SubResource = "status"
	if a.Handle(context.Background(), r).Allowed {
		t.Fatal("editor modified status without status permissions")
	}
	r.UserInfo.Username = controllerUser
	if !a.Handle(context.Background(), r).Allowed {
		t.Fatal("controller status update denied")
	}
	role = editorRole()
	role.Rules[0].ResourceNames = []string{"upgrade"}
	a.Reader = newClient(t, role, binding("tenant", userSubject("user1")))
	if a.Handle(context.Background(), request(admissionv1.Create)).Allowed {
		t.Fatal("resourceNames authorized creation")
	}
	r = request(admissionv1.Update)
	if !a.Handle(context.Background(), r).Allowed {
		t.Fatal("named resource update denied")
	}
	r.Name = "other"
	if a.Handle(context.Background(), r).Allowed {
		t.Fatal("wrong named resource update allowed")
	}
}

type failingReader struct {
	client.Reader
	failGet, failList bool
}

func (r failingReader) Get(ctx context.Context, key types.NamespacedName, obj client.Object, opts ...client.GetOption) error {
	if r.failGet {
		return errors.New("API unavailable")
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}
func (r failingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if r.failList {
		return errors.New("API unavailable")
	}
	return r.Reader.List(ctx, list, opts...)
}
func TestAuthorizationFailsClosed(t *testing.T) {
	for _, get := range []bool{true, false} {
		a := &Authorization{Reader: failingReader{Reader: newClient(t, editorRole()), failGet: get, failList: !get}}
		r := a.Handle(context.Background(), request(admissionv1.Create))
		if r.Allowed || r.Result.Code != 503 {
			t.Fatalf("expected fail-closed 503: %+v", r)
		}
	}
}
