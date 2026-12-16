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
	"fmt"
	"net/http"
	"slices"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	// EditorRole is deliberately not aggregated into the default user roles.
	EditorRole = "cluster-group-upgrades-operation-editor"
	Path       = "/validate-talm-authorization"
)

// Authorization requires a direct binding to EditorRole. Checking ordinary
// create/update permissions through a SAR would also accept OLM-aggregated edit.
// Reader must be uncached: revoked bindings must not remain effective until an
// informer catches up. ControllerUser is the exact deployment ServiceAccount.
type Authorization struct {
	Reader         client.Reader
	ControllerUser string
}

// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=rolebindings;clusterrolebindings,verbs=list
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,resourceNames=cluster-group-upgrades-operation-editor,verbs=get

func (a *Authorization) Handle(ctx context.Context, req admission.Request) admission.Response {
	if !protectedResource(req) || req.Namespace == "" {
		return admission.Denied("unsupported TALM admission request")
	}
	verbs := operationVerbs(req.Operation)
	if len(verbs) == 0 || req.UserInfo.Username == "" {
		return admission.Denied("unsupported operation or missing authenticated user")
	}
	// This identity performs ZTP CGU creation, status updates and finalization.
	// Do not exempt all service accounts, groups, or user-supplied annotations.
	if a.ControllerUser != "" && req.UserInfo.Username == a.ControllerUser {
		return admission.Allowed("TALM controller service account")
	}

	allowed, err := a.authorized(ctx, req, verbs)
	if err != nil {
		log.FromContext(ctx).Error(err, "TALM admission authorization failed")
		return admission.Errored(http.StatusServiceUnavailable, fmt.Errorf("unable to verify TALM role assignment"))
	}
	if !allowed {
		return admission.Denied(fmt.Sprintf("%s requires an explicit binding to ClusterRole %s in namespace %s or cluster-wide",
			req.Operation, EditorRole, req.Namespace))
	}
	return admission.Allowed("explicit TALM role assignment")
}

func protectedResource(req admission.Request) bool {
	if req.SubResource != "" && req.SubResource != "status" {
		return false
	}
	return (req.Resource.Group == "ran.openshift.io" && req.Resource.Resource == "clustergroupupgrades") ||
		(req.Resource.Group == "lcm.openshift.io" && req.Resource.Resource == "imagebasedgroupupgrades")
}

func operationVerbs(operation admissionv1.Operation) []string {
	switch operation {
	case admissionv1.Create:
		return []string{"create"}
	case admissionv1.Update:
		// Admission represents both HTTP PUT and PATCH as UPDATE. The API server
		// has already checked the actual HTTP operation's RBAC permission.
		return []string{"update", "patch"}
	case admissionv1.Delete:
		return []string{"delete"}
	default:
		return nil
	}
}

func (a *Authorization) authorized(ctx context.Context, req admission.Request, verbs []string) (bool, error) {
	role := &rbacv1.ClusterRole{}
	if err := a.Reader.Get(ctx, types.NamespacedName{Name: EditorRole}, role); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !roleAllows(role, req, verbs) {
		return false, nil
	}
	bindings := &rbacv1.RoleBindingList{}
	if err := a.Reader.List(ctx, bindings, client.InNamespace(req.Namespace)); err != nil {
		return false, err
	}
	for _, binding := range bindings.Items {
		if matchesRole(binding.RoleRef) && matchesSubject(binding.Subjects, req.UserInfo, binding.Namespace) {
			return true, nil
		}
	}
	clusterBindings := &rbacv1.ClusterRoleBindingList{}
	if err := a.Reader.List(ctx, clusterBindings); err != nil {
		return false, err
	}
	for _, binding := range clusterBindings.Items {
		if matchesRole(binding.RoleRef) && matchesSubject(binding.Subjects, req.UserInfo, "") {
			return true, nil
		}
	}
	return false, nil
}

func matchesRole(ref rbacv1.RoleRef) bool {
	return ref.APIGroup == rbacv1.GroupName && ref.Kind == "ClusterRole" && ref.Name == EditorRole
}

func matchesSubject(subjects []rbacv1.Subject, user authenticationv1.UserInfo, bindingNamespace string) bool {
	for _, subject := range subjects {
		switch subject.Kind {
		case rbacv1.UserKind:
			if subject.APIGroup == rbacv1.GroupName && subject.Name == user.Username {
				return true
			}
		case rbacv1.GroupKind:
			if subject.APIGroup == rbacv1.GroupName && slices.Contains(user.Groups, subject.Name) {
				return true
			}
		case rbacv1.ServiceAccountKind:
			namespace := subject.Namespace
			if namespace == "" {
				namespace = bindingNamespace
			}
			if subject.APIGroup == "" && namespace != "" && subject.Name != "" &&
				user.Username == "system:serviceaccount:"+namespace+":"+subject.Name {
				return true
			}
		}
	}
	return false
}

func roleAllows(role *rbacv1.ClusterRole, req admission.Request, verbs []string) bool {
	resource := req.Resource.Resource
	if req.SubResource != "" {
		resource += "/" + req.SubResource
	}
	for _, rule := range role.Rules {
		if !containsOrWildcard(rule.APIGroups, req.Resource.Group) || !containsOrWildcard(rule.Resources, resource) {
			continue
		}
		// resourceNames cannot authorize CREATE or an unnamed collection request.
		if len(rule.ResourceNames) > 0 && (req.Operation == admissionv1.Create || req.Name == "" ||
			!slices.Contains(rule.ResourceNames, req.Name)) {
			continue
		}
		for _, verb := range verbs {
			if containsOrWildcard(rule.Verbs, verb) {
				return true
			}
		}
	}
	return false
}

func containsOrWildcard(values []string, value string) bool {
	return slices.Contains(values, value) || slices.Contains(values, "*")
}
