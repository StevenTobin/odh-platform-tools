//go:build integration

/*
Copyright 2026 Luca Burgazzoli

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

// Undeploy CLI fixtures: the installation identities the offline
// undeploy harness serves — a legacy owner without a deployment
// record, its backing module CRD, the selected instance, the retained
// object families, and the list documents the preflight enumerates.
package integration

// The undeploy chain's fixed server identities. The definition reuses
// the validate fixture's identity so both lifecycle commands address
// one installation; the UIDs are undeploy-specific so delete-body
// preconditions are unambiguous.
const (
	undeployDefinitionUID = "undeploy-definition-uid"
	undeployInstanceUID   = "undeploy-instance-uid"
	undeployModuleCRDUID  = "undeploy-crd-uid"
	undeployModuleCRDName = "validatemodules." + validateModuleGroup
)

// undeployDefinitionJSON is the live owner: a complete instance and
// controller identity with no deployment record at all — legacy
// owners are equally removable, and no recorded namespace, image, or
// platform version is ever read.
const undeployDefinitionJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + undeployDefinitionUID + `","resourceVersion":"7","generation":1},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"}}}}}`

// undeployOtherDefinitionJSON is a second live definition referencing
// the same instance kind: a sharing blocker the preflight must refuse
// before any mutation.
const undeployOtherDefinitionJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"other-module",` +
	`"uid":"other-definition-uid","resourceVersion":"9","generation":1},` +
	`"spec":{"instance":{"name":"other-instance",` +
	`"type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}}}}`

// undeployModuleCRDJSON is the single cluster-scoped CRD backing the
// instance kind, serving one storage version.
const undeployModuleCRDJSON = `{"apiVersion":"apiextensions.k8s.io/v1",` +
	`"kind":"CustomResourceDefinition","metadata":{"name":"` + undeployModuleCRDName +
	`","uid":"` + undeployModuleCRDUID + `","resourceVersion":"3"},` +
	`"spec":{"group":"` + validateModuleGroup + `","scope":"Cluster",` +
	`"names":{"plural":"` + validateModulePlural + `","kind":"` + validateModuleKind + `"},` +
	`"versions":[{"name":"` + validateModuleVersion + `","served":true,"storage":true}]}}`

// undeployInstanceJSON is the selected module custom resource.
const undeployInstanceJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","uid":"` + undeployInstanceUID + `","resourceVersion":"5"}}`

// undeployReplacedInstanceJSON carries a different server identity:
// the selected instance was replaced during undeploy, and the
// recheck must refuse to follow the replacement.
const undeployReplacedInstanceJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","uid":"replacement-instance-uid","resourceVersion":"6"}}`

// undeployOtherInstanceJSON is a second instance of the same kind: a
// sharing blocker.
const undeployOtherInstanceJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"other-instance",` +
	`"uid":"other-instance-uid","resourceVersion":"5"}}`

// The list documents the preflight enumerates. Every item carries no
// owner references, so the ancestry walk observes nothing to follow.
const (
	undeployCRDListJSON = `{"apiVersion":"apiextensions.k8s.io/v1",` +
		`"kind":"CustomResourceDefinitionList","metadata":{"resourceVersion":"1"},` +
		`"items":[` + undeployModuleCRDJSON + `]}`

	undeployInstanceListJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
		`","kind":"` + validateModuleKind + `List","metadata":{"resourceVersion":"1"},` +
		`"items":[` + undeployInstanceJSON + `]}`

	undeployEmptyInstanceListJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
		`","kind":"` + validateModuleKind + `List","metadata":{"resourceVersion":"1"},` +
		`"items":[]}`

	undeploySharedInstanceListJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
		`","kind":"` + validateModuleKind + `List","metadata":{"resourceVersion":"1"},` +
		`"items":[` + undeployInstanceJSON + `,` + undeployOtherInstanceJSON + `]}`

	undeployDefinitionListJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
		`"kind":"PlatformModuleDefinitionList","metadata":{"resourceVersion":"1"},` +
		`"items":[` + undeployDefinitionJSON + `]}`

	undeploySharedDefinitionListJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
		`"kind":"PlatformModuleDefinitionList","metadata":{"resourceVersion":"1"},` +
		`"items":[` + undeployDefinitionJSON + `,` + undeployOtherDefinitionJSON + `]}`

	undeployEmptyDefinitionListJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
		`"kind":"PlatformModuleDefinitionList","metadata":{"resourceVersion":"1"},` +
		`"items":[]}`

	undeployContinuationListJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
		`","kind":"` + validateModuleKind + `List","metadata":{"resourceVersion":"1",` +
		`"continue":"stuck-token"},"items":[]}`

	undeployNamespaceListJSON = `{"apiVersion":"v1","kind":"NamespaceList",` +
		`"metadata":{"resourceVersion":"1"},"items":[` +
		`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"default","uid":"namespace-uid-1"}},` +
		`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"namespace-uid-2"}}]}`

	// One retained namespace carries a noncontroller, nonblocking
	// owner reference to the selected instance: every owner
	// reference is followed regardless of its flags.
	undeployOwnedNamespaceListJSON = `{"apiVersion":"v1","kind":"NamespaceList",` +
		`"metadata":{"resourceVersion":"1"},"items":[` +
		`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"default","uid":"namespace-uid-1",` +
		`"ownerReferences":[{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
		`","kind":"` + validateModuleKind + `","name":"` + validateInstanceName +
		`","uid":"` + undeployInstanceUID + `","controller":false,"blockOwnerDeletion":false}]}},` +
		`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"namespace-uid-2"}}]}`

	undeployEmptyCRDListJSON = `{"apiVersion":"apiextensions.k8s.io/v1",` +
		`"kind":"CustomResourceDefinitionList","metadata":{"resourceVersion":"1"},` +
		`"items":[]}`
)

// undeployDiscoveryJSON serves the module resource plus one
// intermediate cluster-scoped kind, so ancestry walks resolve owner
// references through targeted discovery.
const undeployDiscoveryJSON = `{"kind":"APIResourceList","apiVersion":"v1",` +
	`"groupVersion":"` + validateModuleGroup + `/` + validateModuleVersion + `","resources":[` +
	`{"name":"` + validateModulePlural + `","singular":"validatemodule","namespaced":false,` +
	`"kind":"` + validateModuleKind + `","verbs":["get","list","watch","delete"]},` +
	`{"name":"intermediates","singular":"intermediate","namespaced":false,` +
	`"kind":"Intermediate","verbs":["get","list","watch"]}]}`

// undeployChainLinkJSON is the intermediate ancestor of an indirect
// ownership chain: a cluster-scoped object owned by the selected
// instance.
const undeployChainLinkJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"Intermediate","metadata":{"name":"chain-link","uid":"chain-link-uid",` +
	`"resourceVersion":"2","ownerReferences":[{"apiVersion":"` + validateModuleGroup + `/` +
	validateModuleVersion + `","kind":"` + validateModuleKind + `","name":"` + validateInstanceName +
	`","uid":"` + undeployInstanceUID + `"}]}}`

// undeployChainedNamespaceListJSON is the retained-object family of
// the indirect chain: one namespace owned by the intermediate object,
// which is itself owned by the selected instance.
const undeployChainedNamespaceListJSON = `{"apiVersion":"v1","kind":"NamespaceList",` +
	`"metadata":{"resourceVersion":"1"},"items":[` +
	`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"default","uid":"namespace-uid-1",` +
	`"ownerReferences":[{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"Intermediate","name":"chain-link","uid":"chain-link-uid"}]}},` +
	`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"namespace-uid-2"}}]}`

// undeployChainLinkPath is the intermediate ancestor's object path.
const undeployChainLinkPath = "/apis/" + validateModuleGroup + "/" +
	validateModuleVersion + "/intermediates/chain-link"

// undeployStatusJSON is the success body a delete returns.
const undeployStatusJSON = `{"kind":"Status","apiVersion":"v1","status":"Success","code":200}`

// undeployConflictJSON is the Kubernetes status body of a failed UID
// precondition: the object was replaced before the delete landed.
const undeployConflictJSON = `{"kind":"Status","apiVersion":"v1","status":"Failure",` +
	`"code":409,"reason":"Conflict","message":"the UID in the precondition does not match"}`

// The request paths the undeploy chain addresses. Individual object
// reads and deletes share one path; lists carry no suffix.
const (
	undeployInstanceListPath = "/apis/" + validateModuleGroup + "/" +
		validateModuleVersion + "/" + validateModulePlural

	undeployInstanceObjectPath = undeployInstanceListPath + "/" + validateInstanceName

	undeployDefinitionListPath = "/apis/config.opendatahub.io/v1alpha1/platformmoduledefinitions"

	undeployDefinitionObjectPath = undeployDefinitionListPath + "/" + validateDefinitionName

	undeployCRDListPath = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions"

	undeployCRDObjectPath = undeployCRDListPath + "/" + undeployModuleCRDName

	undeployNamespaceListPath = "/api/v1/namespaces"
)

// undeployDefinitionYAML is the --config selector of the recovery
// scenarios: the same instance identity as the fixtures, so an absent
// owner's module CRD is positively identified. The document is never
// rendered and its image token is never resolved.
const undeployDefinitionYAML = `apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: validate-module
spec:
  instance:
    name: validate-instance
    type:
      group: validation.opendatahub.io
      version: v1alpha1
      kind: ValidateModule
  controller:
    deployment:
      name: validate-controller
      container:
        image: quay.io/example/validate-controller:v1
`
