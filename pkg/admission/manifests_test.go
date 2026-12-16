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
	"os"
	"path/filepath"
	"testing"

	operatorsv1alpha1 "github.com/operator-framework/api/pkg/operators/v1alpha1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

func readManifest(t *testing.T, path string, into interface{}) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, into); err != nil {
		t.Fatal(err)
	}
}

func TestShippedAdmissionConfiguration(t *testing.T) {
	var csv operatorsv1alpha1.ClusterServiceVersion
	readManifest(t, "bundle/manifests/cluster-group-upgrades-operator.clusterserviceversion.yaml", &csv)
	if len(csv.Spec.WebhookDefinitions) != 1 {
		t.Fatal("expected one TALM authorization webhook")
	}
	w := csv.Spec.WebhookDefinitions[0]
	if w.Type != operatorsv1alpha1.ValidatingAdmissionWebhook || w.WebhookPath == nil || *w.WebhookPath != Path ||
		w.FailurePolicy == nil || *w.FailurePolicy != admissionregistrationv1.Fail {
		t.Fatalf("invalid webhook definition: %+v", w)
	}
	if len(w.Rules) != 2 {
		t.Fatal("expected CGU and IBGU rules")
	}
	for _, rule := range w.Rules {
		for _, operation := range []admissionregistrationv1.OperationType{admissionregistrationv1.Create, admissionregistrationv1.Update, admissionregistrationv1.Delete} {
			found := false
			for _, actual := range rule.Operations {
				if actual == operation {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing %s in webhook rule", operation)
			}
		}
	}
	foundDeployment := false
	for _, deployment := range csv.Spec.InstallStrategy.StrategySpec.DeploymentSpecs {
		if deployment.Name != w.DeploymentName {
			continue
		}
		foundDeployment = true
		container := deployment.Spec.Template.Spec.Containers[0]
		foundPort := false
		for _, port := range container.Ports {
			if w.TargetPort != nil && port.Name == w.TargetPort.StrVal && port.ContainerPort == 9443 {
				foundPort = true
			}
		}
		if !foundPort {
			t.Fatal("webhook target port does not resolve to 9443")
		}
		for _, mount := range container.VolumeMounts {
			if mount.MountPath == "/tmp/k8s-webhook-server/serving-certs" {
				t.Fatal("standalone certificate mount conflicts with OLM")
			}
		}
		for _, name := range []string{"POD_NAMESPACE", "POD_SERVICE_ACCOUNT"} {
			found := false
			for _, env := range container.Env {
				if env.Name == name && env.ValueFrom != nil && env.ValueFrom.FieldRef != nil {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing downward API identity %s", name)
			}
		}
	}
	if !foundDeployment {
		t.Fatal("webhook points at a nonexistent deployment")
	}
	var role rbacv1.ClusterRole
	readManifest(t, "bundle/manifests/cluster-group-upgrades-operation-editor_rbac.authorization.k8s.io_v1_clusterrole.yaml", &role)
	if role.Name != EditorRole {
		t.Fatal("shipped role differs from authorization role")
	}
	for _, target := range []string{"admin", "edit", "view"} {
		if role.Labels["rbac.authorization.k8s.io/aggregate-to-"+target] == "true" {
			t.Fatal("explicit role must not be aggregated")
		}
	}
	var standalone admissionregistrationv1.ValidatingWebhookConfiguration
	readManifest(t, "config/webhook/validatingwebhookconfiguration.yaml", &standalone)
	if len(standalone.Webhooks) != 1 || standalone.Webhooks[0].ClientConfig.Service.Path == nil || *standalone.Webhooks[0].ClientConfig.Service.Path != Path {
		t.Fatal("standalone webhook path does not match server")
	}
}
