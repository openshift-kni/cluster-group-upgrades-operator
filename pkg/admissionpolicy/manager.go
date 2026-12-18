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
	"net/http"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	reconcileInterval = 10 * time.Second
	requestTimeout    = 10 * time.Second
)

const fieldManager = "cluster-group-upgrades-operator"

const (
	cguCRDName  = "clustergroupupgrades.ran.openshift.io"
	ibguCRDName = "imagebasedgroupupgrades.lcm.openshift.io"
)

// Manager is a leader-elected runnable using an uncached client. It replaces
// the spec of its policies and server-side applies its bindings. Admission
// objects remain when the operator stops and are owned by their TALM CRD.
type Manager struct {
	client  client.Client
	desired []client.Object
}

// New must receive a direct API client, not the manager's cached client.
func New(apiClient client.Client) (*Manager, error) {
	objects, err := desiredObjects()
	if err != nil {
		return nil, err
	}
	return &Manager{client: apiClient, desired: objects}, nil
}

// Creation cannot be restricted with resourceNames. Reads and updates can.
// No permission to delete, list or watch admission policies is required.
// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicies;validatingadmissionpolicybindings,verbs=create
// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicies;validatingadmissionpolicybindings,resourceNames=talm-cgu-required-privileges;talm-ibgu-required-privileges,verbs=get;patch;update
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=clustergroupupgrades.ran.openshift.io;imagebasedgroupupgrades.lcm.openshift.io,verbs=get

func (m *Manager) NeedLeaderElection() bool { return true }

func (m *Manager) Start(ctx context.Context) error {
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		err := m.ensure(requestCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "TALM admission policies are not ready; operations remain gated")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func spec(object client.Object) any {
	switch value := object.(type) {
	case *admissionv1.ValidatingAdmissionPolicy:
		normalizePolicy(value)
		// Compare every policy spec field: the policy is replaced as a whole,
		// so drift in any of them must be detected.
		return struct {
			FailurePolicy    *admissionv1.FailurePolicyType
			MatchConstraints *admissionv1.MatchResources
			MatchConditions  []admissionv1.MatchCondition
			Variables        []admissionv1.Variable
			Validations      []admissionv1.Validation
			ParamKind        *admissionv1.ParamKind
			AuditAnnotations []admissionv1.AuditAnnotation
		}{
			FailurePolicy:    value.Spec.FailurePolicy,
			MatchConstraints: value.Spec.MatchConstraints,
			MatchConditions:  value.Spec.MatchConditions,
			Variables:        value.Spec.Variables,
			Validations:      value.Spec.Validations,
			ParamKind:        value.Spec.ParamKind,
			AuditAnnotations: value.Spec.AuditAnnotations,
		}
	case *admissionv1.ValidatingAdmissionPolicyBinding:
		// matchResources is deliberately omitted from the embedded binding and
		// may be managed by another component. Do not treat it as TALM drift.
		return struct {
			PolicyName        string
			ValidationActions []admissionv1.ValidationAction
		}{
			PolicyName:        value.Spec.PolicyName,
			ValidationActions: value.Spec.ValidationActions,
		}
	default:
		panic("unexpected admission object")
	}
}

func policyChecked(policy *admissionv1.ValidatingAdmissionPolicy) error {
	if policy.Status.ObservedGeneration != policy.Generation || policy.Status.TypeChecking == nil {
		return fmt.Errorf("policy %s is waiting for API-server type checking", policy.Name)
	}
	if len(policy.Status.TypeChecking.ExpressionWarnings) != 0 {
		return fmt.Errorf("policy %s has expression warnings: %v", policy.Name, policy.Status.TypeChecking.ExpressionWarnings)
	}
	return nil
}

func (m *Manager) ensure(ctx context.Context) error {
	// Apply both policies before bindings; do not activate a new binding before
	// its policy has been checked. Existing bindings remain during policy updates.
	for _, desired := range m.desired {
		if binding, ok := desired.(*admissionv1.ValidatingAdmissionPolicyBinding); ok {
			policy := &admissionv1.ValidatingAdmissionPolicy{}
			if err := m.client.Get(ctx, client.ObjectKey{Name: binding.Spec.PolicyName}, policy); err != nil {
				return err
			}
			if err := policyChecked(policy); err != nil {
				return err
			}
		}
		if err := m.ensureObject(ctx, desired); err != nil {
			return err
		}
	}
	return m.Check(ctx)
}

func (m *Manager) ensureObject(ctx context.Context, desired client.Object) error {
	actual := desired.DeepCopyObject().(client.Object)
	err := m.client.Get(ctx, client.ObjectKeyFromObject(desired), actual)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	exists := err == nil
	if exists && !actual.GetDeletionTimestamp().IsZero() {
		return fmt.Errorf("admission object %s (%T) is being deleted", desired.GetName(), desired)
	}
	owner, err := m.ownerReference(ctx, desired)
	if err != nil {
		return err
	}
	if policy, ok := desired.(*admissionv1.ValidatingAdmissionPolicy); ok {
		return m.replacePolicy(ctx, policy, actual.(*admissionv1.ValidatingAdmissionPolicy), exists, owner)
	}
	applyObject := desired.DeepCopyObject().(client.Object)
	applyObject.SetOwnerReferences([]metav1.OwnerReference{owner})
	applyConfig, err := applyConfiguration(applyObject)
	if err != nil {
		return err
	}
	// Bindings use server-side apply: it adopts the named object and claims
	// only the fields in the desired configuration, so matchResources managed
	// by another component is preserved. ForceOwnership makes the operator
	// authoritative for the fields it declares.
	return m.client.Apply(ctx, applyConfig,
		client.FieldOwner(fieldManager), client.ForceOwnership)
}

// replacePolicy creates the policy, or replaces the whole spec of an existing
// policy with the same name with the one embedded in this release. Nothing
// written by another manager or by an earlier profile is kept in the spec.
// The object is updated in place, so admission is never left without the
// policy; labels and annotations are preserved.
func (m *Manager) replacePolicy(ctx context.Context, desired, actual *admissionv1.ValidatingAdmissionPolicy,
	exists bool, owner metav1.OwnerReference) error {
	if !exists {
		policy := desired.DeepCopy()
		policy.OwnerReferences = []metav1.OwnerReference{owner}
		return m.client.Create(ctx, policy, client.FieldOwner(fieldManager))
	}
	owners := []metav1.OwnerReference{owner}
	if equality.Semantic.DeepEqual(spec(actual.DeepCopy()), spec(desired.DeepCopy())) &&
		equality.Semantic.DeepEqual(actual.OwnerReferences, owners) {
		return nil
	}
	actual.Spec = *desired.Spec.DeepCopy()
	actual.OwnerReferences = owners
	return m.client.Update(ctx, actual, client.FieldOwner(fieldManager))
}

func applyConfiguration(object client.Object) (runtime.ApplyConfiguration, error) {
	data, err := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
	if err != nil {
		return nil, err
	}
	gvk := object.GetObjectKind().GroupVersionKind()
	data["apiVersion"] = gvk.GroupVersion().String()
	data["kind"] = gvk.Kind
	return client.ApplyConfigurationFromUnstructured(&unstructured.Unstructured{Object: data}), nil
}

func (m *Manager) ownerReference(ctx context.Context, desired client.Object) (metav1.OwnerReference, error) {
	crdName := cguCRDName
	if desired.GetName() == "talm-ibgu-required-privileges" {
		crdName = ibguCRDName
	}
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := m.client.Get(ctx, client.ObjectKey{Name: crdName}, crd); err != nil {
		return metav1.OwnerReference{}, fmt.Errorf("cannot resolve owner CRD %s: %w", crdName, err)
	}
	return metav1.OwnerReference{
		APIVersion:         "apiextensions.k8s.io/v1",
		Kind:               "CustomResourceDefinition",
		Name:               crd.Name,
		UID:                crd.UID,
		BlockOwnerDeletion: boolPtr(false),
		Controller:         boolPtr(false),
	}, nil
}

func boolPtr(value bool) *bool { return &value }

// Check gates every business reconcile and readiness through uncached reads.
// This verifies persisted configuration, NOT instantaneous propagation to all
// API servers or the provenance of existing CRs; see the rollout documentation.
func (m *Manager) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	for _, desired := range m.desired {
		actual := desired.DeepCopyObject().(client.Object)
		if err := m.client.Get(ctx, client.ObjectKeyFromObject(desired), actual); err != nil {
			return fmt.Errorf("TALM admission policy check failed for %s: %w", desired.GetName(), err)
		}
		if !actual.GetDeletionTimestamp().IsZero() ||
			!equality.Semantic.DeepEqual(spec(actual), spec(desired)) {
			return fmt.Errorf("TALM admission object %s (%T) does not match the managed configuration", desired.GetName(), desired)
		}
		if policy, ok := actual.(*admissionv1.ValidatingAdmissionPolicy); ok {
			if err := policyChecked(policy); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) Ready(request *http.Request) error {
	return m.Check(request.Context())
}

// ReadyAfterElection returns a readiness check that reports ready until
// elected is closed, and Ready afterwards. Only the leader writes the policies,
// so a replica that is not the leader cannot make them match its own
// configuration. During a rolling update, the previous pod keeps the lease
// until the new pod is ready; gating the new pod on the policies would block
// the update forever. The controllers remain gated by Check either way.
func (m *Manager) ReadyAfterElection(elected <-chan struct{}) healthz.Checker {
	return func(request *http.Request) error {
		select {
		case <-elected:
			return m.Ready(request)
		default:
			return nil
		}
	}
}
