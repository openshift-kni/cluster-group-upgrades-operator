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

// Package admissionpolicy maintains TALM's API-server admission policies.
package admissionpolicy

import (
	"bufio"
	"bytes"
	_ "embed"
	"fmt"
	"io"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	managedByLabel = "app.kubernetes.io/managed-by"
	managerName    = "cluster-group-upgrades-operator"
)

// Keep the reviewable CEL source with the binary, not in OLM's bundle manifests.
// This branch uses Placement. A PlacementRule-based release needs its own profile.
//
//go:embed manifests/policies.yaml
var policyYAML []byte

func desiredObjects() ([]client.Object, error) {
	scheme := runtime.NewScheme()
	if err := admissionv1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	decoder := serializer.NewCodecFactory(scheme).UniversalDeserializer()
	reader := yaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(policyYAML)))
	var policies, bindings []client.Object
	for {
		data, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		jsonData, err := yaml.ToJSON(data)
		if err != nil {
			return nil, err
		}
		decoded, _, err := decoder.Decode(jsonData, nil, nil)
		if err != nil {
			return nil, err
		}
		var obj client.Object
		switch value := decoded.(type) {
		case *admissionv1.ValidatingAdmissionPolicy:
			obj = value
			normalizePolicy(value)
			policies = append(policies, obj)
		case *admissionv1.ValidatingAdmissionPolicyBinding:
			obj = value
			bindings = append(bindings, obj)
		default:
			return nil, fmt.Errorf("unexpected embedded admission object %T", decoded)
		}
		obj.SetLabels(map[string]string{managedByLabel: managerName})
	}
	if len(policies) != 2 || len(bindings) != 2 {
		return nil, fmt.Errorf("expected two TALM policies and two bindings")
	}
	return append(policies, bindings...), nil
}

// API defaulting adds empty selectors. Normalize these before comparisons so
// defaulted objects do not trigger an update (and a new generation) every poll.
func normalizePolicy(policy *admissionv1.ValidatingAdmissionPolicy) {
	if match := policy.Spec.MatchConstraints; match != nil {
		if match.NamespaceSelector == nil {
			match.NamespaceSelector = &metav1.LabelSelector{}
		}
		if match.ObjectSelector == nil {
			match.ObjectSelector = &metav1.LabelSelector{}
		}
	}
}
