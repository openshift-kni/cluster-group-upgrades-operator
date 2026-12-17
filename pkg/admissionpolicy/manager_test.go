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
		WithStatusSubresource(&admissionv1.ValidatingAdmissionPolicy{}).
		WithReturnManagedFields().Build()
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

func readyManager(t *testing.T) (*Manager, client.Client) {
	t.Helper()
	m, c := newTestManager(t)
	if err := m.ensure(context.Background()); err == nil {
		t.Fatal("activated before type checking")
	}
	checked(t, m, c)
	if err := m.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, c
}

func TestBootstrapAndRepair(t *testing.T) {
	ctx := context.Background()
	m, c := readyManager(t)
	if !m.NeedLeaderElection() {
		t.Fatal("policy writer must be leader elected")
	}
	if err := m.Check(ctx); err != nil {
		t.Fatal(err)
	}
	b := &admissionv1.ValidatingAdmissionPolicyBinding{}
	key := client.ObjectKey{Name: "talm-cgu-required-privileges"}
	if err := c.Get(ctx, key, b); err != nil {
		t.Fatal(err)
	}
	if len(b.OwnerReferences) != 1 || b.OwnerReferences[0].Name != cguCRDName {
		t.Fatalf("binding owner reference = %#v, want %s", b.OwnerReferences, cguCRDName)
	}
	p := &admissionv1.ValidatingAdmissionPolicy{}
	if err := c.Get(ctx, key, p); err != nil {
		t.Fatal(err)
	}
	if len(p.OwnerReferences) != 1 || p.OwnerReferences[0].Name != cguCRDName {
		t.Fatalf("policy owner reference = %#v, want %s", p.OwnerReferences, cguCRDName)
	}
	b.Spec.PolicyName = "different-policy"
	if err := c.Update(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(ctx); err == nil {
		t.Fatal("drift must block reconciliation")
	}
	if err := m.ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, b); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(ctx); err == nil {
		t.Fatal("missing binding must block reconciliation")
	}
	if err := m.ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestExistingObjectsAreAdoptedWithServerSideApply(t *testing.T) {
	for _, which := range []int{0, 2} {
		m, c := newTestManager(t)
		obj := m.desired[which].DeepCopyObject().(client.Object)
		obj.SetLabels(map[string]string{"external": "preserved"})
		if err := c.Create(context.Background(), obj); err != nil {
			t.Fatal(err)
		}
		if err := m.ensureObject(context.Background(), m.desired[which]); err != nil {
			t.Fatal(err)
		}
		actual := m.desired[which].DeepCopyObject().(client.Object)
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(actual), actual); err != nil {
			t.Fatal(err)
		}
		if actual.GetLabels()["external"] != "preserved" {
			t.Fatal("server-side apply removed an external label")
		}
	}
}

func TestExternallyManagedBindingFieldsDoNotBlockReadiness(t *testing.T) {
	m, c := readyManager(t)
	ctx := context.Background()
	b := &admissionv1.ValidatingAdmissionPolicyBinding{}
	key := client.ObjectKey{Name: "talm-cgu-required-privileges"}
	if err := c.Get(ctx, key, b); err != nil {
		t.Fatal(err)
	}
	b.Spec.MatchResources = &admissionv1.MatchResources{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"managed": "externally"}},
	}
	if err := c.Update(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(ctx); err != nil {
		t.Fatalf("externally managed binding field caused readiness failure: %v", err)
	}
	if err := m.ensure(ctx); err != nil {
		t.Fatal(err)
	}
	actual := &admissionv1.ValidatingAdmissionPolicyBinding{}
	if err := c.Get(ctx, key, actual); err != nil {
		t.Fatal(err)
	}
	if actual.Spec.MatchResources == nil || actual.Spec.MatchResources.NamespaceSelector == nil {
		t.Fatal("server-side apply removed the externally managed binding field")
	}
}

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

func TestDefaultingDoesNotCauseSpecDrift(t *testing.T) {
	m, c := readyManager(t)
	ctx := context.Background()
	p := &admissionv1.ValidatingAdmissionPolicy{}
	if err := c.Get(ctx, client.ObjectKey{Name: "talm-cgu-required-privileges"}, p); err != nil {
		t.Fatal(err)
	}
	p.Spec.MatchConstraints.NamespaceSelector = &metav1.LabelSelector{}
	p.Spec.MatchConstraints.ObjectSelector = &metav1.LabelSelector{}
	if err := c.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := m.ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
		t.Fatal(err)
	}
	if p.Spec.MatchConstraints.NamespaceSelector == nil || p.Spec.MatchConstraints.ObjectSelector == nil {
		t.Fatal("defaulted selectors were not preserved")
	}
}
