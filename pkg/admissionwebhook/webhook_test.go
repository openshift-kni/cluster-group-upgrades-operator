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
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// fakeAuthorizer grants only the listed "verb resource.group" permissions.
func fakeAuthorizer(granted ...string) authorizeFunc {
	return func(_ context.Context, _ authenticationv1.UserInfo, attributes authorizationv1.ResourceAttributes) (bool, error) {
		return slices.Contains(granted, describe(attributes)), nil
	}
}

func all(permissions []permission) []string {
	var granted []string
	for _, p := range permissions {
		for _, verb := range p.verbs {
			granted = append(granted, describe(authorizationv1.ResourceAttributes{Group: p.group, Resource: p.resource, Verb: verb}))
		}
	}
	return granted
}

func request(operation admissionv1.Operation, username string, groups ...string) admission.Request {
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: operation,
		UserInfo:  authenticationv1.UserInfo{Username: username, Groups: groups},
	}}
}

func TestValidator(t *testing.T) {
	operations := []admissionv1.Operation{admissionv1.Create, admissionv1.Update, admissionv1.Delete}
	profiles := []struct {
		name        string
		object      string
		adminGroup  string
		otherGroup  string
		permissions []permission
	}{
		{"cgu", "a CGU", CGUAdminGroup, IBGUAdminGroup, cguPermissions},
		{"ibgu", "an IBGU", IBGUAdminGroup, CGUAdminGroup, ibguPermissions},
	}
	for _, profile := range profiles {
		allPermissions := all(profile.permissions)
		cases := []struct {
			name    string
			granted []string
			user    string
			groups  []string
			denied  map[admissionv1.Operation]bool
		}{
			{"user without permissions", nil, "user1", []string{"system:authenticated"}, deny(operations...)},
			{"user missing one permission", allPermissions[1:], "user1", nil, deny(operations...)},
			{"user with all permissions", allPermissions, "user1", nil, deny()},
			{"own admin group", nil, "admin1", []string{profile.adminGroup}, deny()},
			{"other admin group", nil, "admin1", []string{profile.otherGroup}, deny(operations...)},
			{"garbage collector", nil, garbageCollector, nil, deny(admissionv1.Create)},
			{"namespace controller", nil, namespaceController, nil, deny(admissionv1.Create, admissionv1.Update)},
		}
		for _, tc := range cases {
			v := &Validator{object: profile.object, adminGroup: profile.adminGroup,
				permissions: profile.permissions, authorize: fakeAuthorizer(tc.granted...)}
			for _, operation := range operations {
				t.Run(profile.name+"/"+tc.name+"/"+string(operation), func(t *testing.T) {
					response := v.Handle(context.Background(), request(operation, tc.user, tc.groups...))
					if tc.denied[operation] {
						if response.Allowed {
							t.Fatal("expected denial")
						}
						message := response.Result.Message
						if !strings.Contains(message, "deleting "+profile.object+" requires all additional cluster-wide permissions") {
							t.Fatalf("unexpected denial message %q", message)
						}
					} else if !response.Allowed {
						t.Fatalf("expected allowed, got %q", response.Result.Message)
					}
				})
			}
		}
	}
}

func deny(operations ...admissionv1.Operation) map[admissionv1.Operation]bool {
	denied := map[admissionv1.Operation]bool{}
	for _, operation := range operations {
		denied[operation] = true
	}
	return denied
}

func TestValidatorListsMissingPermissions(t *testing.T) {
	granted := all(cguPermissions)
	missing := granted[0]
	v := &Validator{object: "a CGU", adminGroup: CGUAdminGroup, permissions: cguPermissions,
		authorize: fakeAuthorizer(granted[1:]...)}
	response := v.Handle(context.Background(), request(admissionv1.Create, "user1"))
	if response.Allowed || !strings.HasSuffix(response.Result.Message, "missing: "+missing) {
		t.Fatalf("expected denial listing %q, got %q", missing, response.Result.Message)
	}
}

func TestValidatorFailsClosedOnAuthorizationError(t *testing.T) {
	v := &Validator{object: "a CGU", adminGroup: CGUAdminGroup, permissions: cguPermissions,
		authorize: func(context.Context, authenticationv1.UserInfo, authorizationv1.ResourceAttributes) (bool, error) {
			return false, errors.New("authorization unavailable")
		}}
	response := v.Handle(context.Background(), request(admissionv1.Create, "user1"))
	if response.Allowed || !strings.Contains(response.Result.Message, "authorization unavailable") {
		t.Fatalf("expected error response, got allowed=%v %q", response.Allowed, response.Result.Message)
	}
}

func TestSubjectAccessReviewUsesCallerIdentity(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := authorizationv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reviews []authorizationv1.SubjectAccessReviewSpec
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
			review := obj.(*authorizationv1.SubjectAccessReview)
			mu.Lock()
			reviews = append(reviews, review.Spec)
			mu.Unlock()
			review.Status.Allowed = review.Spec.ResourceAttributes.Verb == "get"
			return nil
		},
	}).Build()
	user := authenticationv1.UserInfo{Username: "user1", UID: "uid-1", Groups: []string{"group1"},
		Extra: map[string]authenticationv1.ExtraValue{"scopes": {"a", "b"}}}
	authorize := subjectAccessReview(c)
	for verb, want := range map[string]bool{"get": true, "create": false} {
		allowed, err := authorize(context.Background(), user, authorizationv1.ResourceAttributes{
			Group: "ran.openshift.io", Resource: "precachingconfigs", Verb: verb})
		if err != nil {
			t.Fatal(err)
		}
		if allowed != want {
			t.Fatalf("%s: allowed=%v, want %v", verb, allowed, want)
		}
	}
	for _, spec := range reviews {
		if spec.User != "user1" || spec.UID != "uid-1" || len(spec.Groups) != 1 || spec.Groups[0] != "group1" ||
			len(spec.Extra["scopes"]) != 2 || spec.ResourceAttributes.Namespace != "" {
			t.Fatalf("unexpected review %+v", spec)
		}
	}
}
