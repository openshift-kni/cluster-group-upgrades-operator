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
	"errors"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newTestManager(t *testing.T) (*Manager, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := admissionv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	crds := []client.Object{
		&apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: cguCRDName, UID: types.UID("cgu-crd")}},
		&apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: ibguCRDName, UID: types.UID("ibgu-crd")}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(crds...).
		WithStatusSubresource(&admissionv1.ValidatingAdmissionPolicy{}).Build()
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return m, c
}

func checked(t *testing.T, m *Manager, c client.Client) {
	t.Helper()
	for _, desired := range m.desired {
		if _, ok := desired.(*admissionv1.ValidatingAdmissionPolicy); !ok {
			continue
		}
		p := &admissionv1.ValidatingAdmissionPolicy{}
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(desired), p); err != nil {
			t.Fatal(err)
		}
		p.Status.ObservedGeneration = p.Generation
		p.Status.TypeChecking = &admissionv1.TypeChecking{}
		if err := c.Status().Update(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
}

// readyManager stores the managed objects directly and marks the policies as
// type-checked. The controller-runtime v0.17 fake client does not support
// server-side apply, so the objects are not written through ensure().
func readyManager(t *testing.T) (*Manager, client.Client) {
	t.Helper()
	m, c := newTestManager(t)
	for _, desired := range m.desired {
		if err := c.Create(context.Background(), desired.DeepCopyObject().(client.Object)); err != nil {
			t.Fatal(err)
		}
	}
	checked(t, m, c)
	return m, c
}

func TestPolicyAdminGroups(t *testing.T) {
	m, _ := newTestManager(t)
	expected := map[string]string{
		"talm-cgu-required-privileges":  "talm-cgu-admins",
		"talm-ibgu-required-privileges": "talm-ibgu-admins",
	}
	seen := 0
	for _, desired := range m.desired {
		policy, ok := desired.(*admissionv1.ValidatingAdmissionPolicy)
		if !ok {
			continue
		}
		group, ok := expected[policy.Name]
		if !ok {
			t.Fatalf("unexpected policy %s", policy.Name)
		}
		seen++
		if len(policy.Spec.Validations) != 1 {
			t.Fatalf("policy %s has %d validations, want 1", policy.Name, len(policy.Spec.Validations))
		}
		expression := policy.Spec.Validations[0].Expression
		want := "request.userInfo.groups.exists(group, group == '" + group + "')"
		if !strings.Contains(expression, want) {
			t.Fatalf("policy %s does not reference %s: %s", policy.Name, group, expression)
		}
	}
	if seen != len(expected) {
		t.Fatalf("checked %d policies, want %d", seen, len(expected))
	}
}

// The following tests are not included on release-4.18 because they exercise
// server-side apply through ensure(), and the controller-runtime v0.17 fake
// client rejects apply patches:
//   - TestLegacyKCSProfileIsReplaced
//   - TestBootstrapAndRepair
//   - TestExistingObjectsAreAdoptedWithServerSideApply
//   - TestExternallyManagedBindingFieldsDoNotBlockReadiness
//   - TestDefaultingDoesNotCauseSpecDrift
// Creating, repairing and replacing the policies with real server-side apply
// is covered by TestAdmissionIntegration (local API server) and by the
// admission-policies kuttl test.

func TestWarningsStaleStatusAndDriftBlock(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []string{"warnings", "stale", "pending", "drift"} {
		t.Run(scenario, func(t *testing.T) {
			m, c := readyManager(t)
			p := &admissionv1.ValidatingAdmissionPolicy{}
			if err := c.Get(ctx, client.ObjectKey{Name: "talm-ibgu-required-privileges"}, p); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "warnings":
				p.Status.TypeChecking.ExpressionWarnings = []admissionv1.ExpressionWarning{{FieldRef: "spec.validations[0].expression", Warning: "bad expression"}}
			case "stale":
				p.Status.ObservedGeneration--
			case "pending":
				p.Status.TypeChecking = nil
			case "drift":
				failurePolicy := admissionv1.Ignore
				p.Spec.FailurePolicy = &failurePolicy
				if err := c.Update(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "drift" {
				if err := c.Status().Update(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Check(ctx); err == nil {
				t.Fatal("unsafe policy accepted")
			}
		})
	}
}

type failingReader struct{ client.Client }

func (c failingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errors.New("API unavailable")
}

func TestReadFailure(t *testing.T) {
	m, c := readyManager(t)
	m.client = failingReader{c}
	if err := m.Check(context.Background()); err == nil {
		t.Fatal("API failure accepted")
	}
	if err := m.ensure(context.Background()); err == nil {
		t.Fatal("API failure hidden")
	}
}
