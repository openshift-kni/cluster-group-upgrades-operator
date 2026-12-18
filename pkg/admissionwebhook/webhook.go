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

// Package admissionwebhook denies ClusterGroupUpgrade and ImageBasedGroupUpgrade
// writes from callers that do not hold the cluster-wide permissions TALM uses to
// act on them. It is the release-4.16 equivalent of the ValidatingAdmissionPolicies
// used on releases where that API is generally available.
package admissionwebhook

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

//+kubebuilder:webhook:path=/validate-cgu-required-privileges,mutating=false,failurePolicy=fail,sideEffects=None,matchPolicy=Equivalent,groups=ran.openshift.io,resources=clustergroupupgrades,verbs=create;update;delete,versions=v1alpha1,name=cgu-required-privileges.talm.openshift.io,admissionReviewVersions=v1
//+kubebuilder:webhook:path=/validate-ibgu-required-privileges,mutating=false,failurePolicy=fail,sideEffects=None,matchPolicy=Equivalent,groups=lcm.openshift.io,resources=imagebasedgroupupgrades,verbs=create;update;delete,versions=v1alpha1,name=ibgu-required-privileges.talm.openshift.io,admissionReviewVersions=v1
//+kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

const (
	CGUPath  = "/validate-cgu-required-privileges"
	IBGUPath = "/validate-ibgu-required-privileges"

	CGUAdminGroup  = "talm-cgu-admins"
	IBGUAdminGroup = "talm-ibgu-admins"

	garbageCollector    = "system:serviceaccount:kube-system:generic-garbage-collector"
	namespaceController = "system:serviceaccount:kube-system:namespace-controller"
)

// authorizeFunc reports whether user may perform the verb on the resource.
type authorizeFunc func(ctx context.Context, user authenticationv1.UserInfo, attributes authorizationv1.ResourceAttributes) (bool, error)

// Validator admits a write only if the caller is excluded, belongs to the admin
// group, or holds every permission in the profile.
type Validator struct {
	// object names the CR in denial messages, for example "a CGU".
	object      string
	adminGroup  string
	permissions []permission
	authorize   authorizeFunc
}

// Register adds the CGU and IBGU validating webhooks to the manager's webhook server.
func Register(mgr ctrl.Manager) error {
	return register(mgr.GetWebhookServer(), mgr.GetConfig())
}

func register(server webhook.Server, cfg *rest.Config) error {
	// Each request needs one SubjectAccessReview per checked verb. Use a
	// dedicated client so they are not throttled by, and do not throttle, the
	// controllers' client-side rate limiter; API Priority and Fairness still
	// applies on the API server.
	cfg = rest.CopyConfig(cfg)
	cfg.RateLimiter = flowcontrol.NewFakeAlwaysRateLimiter()
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		return fmt.Errorf("creating SubjectAccessReview client: %w", err)
	}
	authorize := subjectAccessReview(c)
	server.Register(CGUPath, &webhook.Admission{Handler: &Validator{
		object: "a CGU", adminGroup: CGUAdminGroup, permissions: cguPermissions, authorize: authorize,
	}})
	server.Register(IBGUPath, &webhook.Admission{Handler: &Validator{
		object: "an IBGU", adminGroup: IBGUAdminGroup, permissions: ibguPermissions, authorize: authorize,
	}})
	return nil
}

// Handle implements admission.Handler.
func (v *Validator) Handle(ctx context.Context, req admission.Request) admission.Response {
	user := req.UserInfo
	if excluded(user.Username, req.Operation) {
		return admission.Allowed("Kubernetes cleanup controller")
	}
	if slices.Contains(user.Groups, v.adminGroup) {
		return admission.Allowed("member of " + v.adminGroup)
	}

	type result struct {
		attributes authorizationv1.ResourceAttributes
		allowed    bool
		err        error
	}
	var results []*result
	var wg sync.WaitGroup
	for _, p := range v.permissions {
		for _, verb := range p.verbs {
			r := &result{attributes: authorizationv1.ResourceAttributes{Group: p.group, Resource: p.resource, Verb: verb}}
			results = append(results, r)
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.allowed, r.err = v.authorize(ctx, user, r.attributes)
			}()
		}
	}
	wg.Wait()

	var missing []string
	for _, r := range results {
		if r.err != nil {
			return admission.Errored(http.StatusInternalServerError,
				fmt.Errorf("checking %s permission: %w", describe(r.attributes), r.err))
		}
		if !r.allowed {
			missing = append(missing, describe(r.attributes))
		}
	}
	if len(missing) > 0 {
		return admission.Denied(fmt.Sprintf(
			"Creating, updating, or deleting %s requires all additional cluster-wide permissions checked by TALM; missing: %s",
			v.object, strings.Join(missing, ", ")))
	}
	return admission.Allowed("")
}

// excluded matches the main-branch policies' matchConditions. The garbage
// collector removes dependents of a deleted owner and the orphan and
// foregroundDeletion finalizers; the namespace controller empties a namespace
// whose deletion RBAC has already allowed. Neither is excluded for CREATE.
func excluded(username string, operation admissionv1.Operation) bool {
	switch username {
	case garbageCollector:
		return operation == admissionv1.Update || operation == admissionv1.Delete
	case namespaceController:
		return operation == admissionv1.Delete
	}
	return false
}

func subjectAccessReview(c client.Client) authorizeFunc {
	return func(ctx context.Context, user authenticationv1.UserInfo, attributes authorizationv1.ResourceAttributes) (bool, error) {
		extra := make(map[string]authorizationv1.ExtraValue, len(user.Extra))
		for key, value := range user.Extra {
			extra[key] = authorizationv1.ExtraValue(value)
		}
		review := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
			User:               user.Username,
			UID:                user.UID,
			Groups:             user.Groups,
			Extra:              extra,
			ResourceAttributes: &attributes,
		}}
		if err := c.Create(ctx, review); err != nil {
			return false, err
		}
		return review.Status.Allowed, nil
	}
}

func describe(attributes authorizationv1.ResourceAttributes) string {
	resource := attributes.Resource
	if attributes.Group != "" {
		resource += "." + attributes.Group
	}
	return attributes.Verb + " " + resource
}
