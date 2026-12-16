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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// Exercise the same AdmissionReview transport used by the API server, including
// dry-run and a forged creator annotation. The caller identity is UserInfo only.
func TestAdmissionReviewOverTLS(t *testing.T) {
	c := newClient(t, editorRole())
	handler := &Authorization{Reader: c, ControllerUser: controllerUser}
	mux := http.NewServeMux()
	mux.Handle(Path, &admission.Webhook{Handler: handler})
	server := httptest.NewTLSServer(mux)
	defer server.Close()

	call := func(want bool) {
		t.Helper()
		r := request(admissionv1.Create)
		dryRun := true
		r.DryRun = &dryRun
		r.Object = runtime.RawExtension{Raw: []byte(`{"apiVersion":"ran.openshift.io/v1alpha1","kind":"ClusterGroupUpgrade","metadata":{"name":"upgrade","namespace":"tenant","annotations":{"created-by":"system:serviceaccount:talm-system:controller-manager"}}}`)}
		body, err := json.Marshal(admissionv1.AdmissionReview{TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"}, Request: &r.AdmissionRequest})
		if err != nil {
			t.Fatal(err)
		}
		response, err := server.Client().Post(server.URL+Path, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("HTTP status %d", response.StatusCode)
		}
		var review admissionv1.AdmissionReview
		if err := json.NewDecoder(response.Body).Decode(&review); err != nil {
			t.Fatal(err)
		}
		if review.Response == nil || review.Response.UID != r.UID || review.Response.Allowed != want {
			t.Fatalf("unexpected admission response: %+v", review.Response)
		}
	}
	call(false)
	if err := c.Create(context.Background(), binding("tenant", userSubject("user1"))); err != nil {
		t.Fatal(err)
	}
	call(true)
	if err := c.Delete(context.Background(), binding("tenant", userSubject("user1"))); err != nil {
		t.Fatal(err)
	}
	call(false)
}
