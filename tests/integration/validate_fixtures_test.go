//go:build integration

// Validate CLI fixtures: one standalone definition with identities
// independent of every other suite fixture, the scripted object
// bodies the offline API harness serves, and the kubeconfig template
// pointing the real CLI process at that harness.
package integration

import (
	"testing"
)

// The validate chain's fixed identities: definition, instance, GVK,
// controller Deployment, derived platform ConfigMap, namespace, and
// the platform release both sides normalize.
const (
	validateDefinitionName = "validate-module"
	validateInstanceName   = "validate-instance"
	validateModuleGroup    = "validation.opendatahub.io"
	validateModuleVersion  = "v1alpha1"
	validateModuleKind     = "ValidateModule"
	validateModulePlural   = "validatemodules"
	validateDeploymentName = "validate-controller"
	validateConfigMapName  = "odh-validate-module-config"
	validateNamespace      = "validate-ns"
	validatePlatform       = "2.3.4"
)

// validateDefinitionPath is the live-definition endpoint the recorded
// validation reads: the explicit PlatformModuleDefinition GVR lookup.
const validateDefinitionPath = "/apis/config.opendatahub.io/v1alpha1/platformmoduledefinitions/" +
	validateDefinitionName

// validateDefinitionYAML is the validate chain's definition: a
// complete custom-resource and controller identity — main container,
// init container, and one related image — with no manifests source at
// all. Validation loads the definition without rendering, so no
// render source needs to exist, and every controller check has a
// defined expectation to judge.
const validateDefinitionYAML = `apiVersion: config.opendatahub.io/v1alpha1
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
      initContainer:
        name: validate-setup
        image: quay.io/example/validate-setup:v1
  relatedImages:
  - RELATED_IMAGE_VALIDATE_TOOL
`

// validateDefinitionRemoteManifestsYAML points the manifests at an
// exact-commit Git locator that is never fetched: config mode loads
// and defaults the definition without rendering, so validating an
// otherwise healthy module succeeds without contacting the manifest
// tree.
const validateDefinitionRemoteManifestsYAML = `apiVersion: config.opendatahub.io/v1alpha1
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
  manifests:
    format: kustomize
    path: git://example.com/unreachable/module.git?ref=0011223344556677889900112233445566778899
  controller:
    deployment:
      name: validate-controller
      container:
        image: quay.io/example/validate-controller:v1
      initContainer:
        name: validate-setup
        image: quay.io/example/validate-setup:v1
  relatedImages:
  - RELATED_IMAGE_VALIDATE_TOOL
`

// validateDefinitionNoTypeYAML drops the instance type, so the loaded
// definition has an incomplete module GVK and fails local selector
// validation before any cluster access.
const validateDefinitionNoTypeYAML = `apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: validate-module
spec:
  controller:
    deployment:
      name: validate-controller
      container:
        image: quay.io/example/validate-controller:v1
`

// validateLiveDefinitionJSON is the live PlatformModuleDefinition the
// recorded-validation endpoint serves: the same identity the local
// definition and source-inferred definition select, carrying the
// deployment record of the attempt under validation — applied phase,
// current generation, the invocation namespace, the platform release,
// and the exact rendered controller placement, main and init
// containers, and related images the scripted Deployment serves.
const validateLiveDefinitionJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + validateDefinitionUID + `","resourceVersion":"42","generation":2},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}}},` +
	`"relatedImages":["RELATED_IMAGE_VALIDATE_TOOL"]},` +
	`"status":{"deployment":{"attemptID":"` + validateAttemptID +
	`","observedGeneration":2,"phase":"Applied","namespace":"` + validateNamespace +
	`","platformVersion":"` + validatePlatform + `","controllers":[` +
	`{"namespace":"` + validateNamespace + `","name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"},` +
	`"relatedImages":[{"name":"RELATED_IMAGE_VALIDATE_TOOL","value":"quay.io/example/validate-tool:v1"}]}]}}}`

// validateDefinitionUID and validateAttemptID are the fixed server
// identities of the live definition and its recorded attempt.
const (
	validateDefinitionUID = "7f3c1e56-1111-4a2b-9c3d-recorded0001"
	validateAttemptID     = "attempt-9f2b7c"
)

// validateReplacedDefinitionUID is the UID a replacement definition
// carries: the same name, a different object.
const validateReplacedDefinitionUID = "0a1b2c3d-9999-4e5f-8a7b-replacement9"

// validateReplacedLiveDefinitionJSON is the live definition served
// with a different UID after the selector verification read: a
// replacement the cycle comparison must refuse instead of silently
// adopting as the validation baseline.
const validateReplacedLiveDefinitionJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + validateReplacedDefinitionUID + `","resourceVersion":"90","generation":2},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}}},` +
	`"relatedImages":["RELATED_IMAGE_VALIDATE_TOOL"]},` +
	`"status":{"deployment":{"attemptID":"` + validateAttemptID +
	`","observedGeneration":2,"phase":"Applied","namespace":"` + validateNamespace +
	`","platformVersion":"` + validatePlatform + `","controllers":[` +
	`{"namespace":"` + validateNamespace + `","name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"},` +
	`"relatedImages":[{"name":"RELATED_IMAGE_VALIDATE_TOOL","value":"quay.io/example/validate-tool:v1"}]}]}}}`

// validateLiveDefinitionNoRecordJSON is the live definition of a
// legacy deployment: the same identity, but no status.deployment
// record at all, so recorded validation fails with redeploy guidance
// instead of falling back to any local expectation.
const validateLiveDefinitionNoRecordJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + validateDefinitionUID + `","resourceVersion":"42","generation":2},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}}},` +
	`"relatedImages":["RELATED_IMAGE_VALIDATE_TOOL"]}}`

// validateLiveDefinitionStaleRecordJSON carries a record that belongs
// to an older generation than the live definition: the live object
// changed after the last deploy, so the record cannot judge the
// running module.
const validateLiveDefinitionStaleRecordJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + validateDefinitionUID + `","resourceVersion":"43","generation":3},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}}},` +
	`"relatedImages":["RELATED_IMAGE_VALIDATE_TOOL"]},` +
	`"status":{"deployment":{"attemptID":"` + validateAttemptID +
	`","observedGeneration":2,"phase":"Applied","namespace":"` + validateNamespace +
	`","platformVersion":"` + validatePlatform + `","controllers":[` +
	`{"namespace":"` + validateNamespace + `","name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"},` +
	`"relatedImages":[{"name":"RELATED_IMAGE_VALIDATE_TOOL","value":"quay.io/example/validate-tool:v1"}]}]}}}`

// validateLiveDefinitionFailedPhaseJSON carries an Applied-to-Failed
// attempt record over otherwise complete, matching observations: the
// apply phase is informational, so validation judges the live state
// and reports the phase without failing.
const validateLiveDefinitionFailedPhaseJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + validateDefinitionUID + `","resourceVersion":"42","generation":2},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}}},` +
	`"relatedImages":["RELATED_IMAGE_VALIDATE_TOOL"]},` +
	`"status":{"deployment":{"attemptID":"` + validateAttemptID +
	`","observedGeneration":2,"phase":"Failed","namespace":"` + validateNamespace +
	`","platformVersion":"` + validatePlatform + `","controllers":[` +
	`{"namespace":"` + validateNamespace + `","name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"},` +
	`"initContainer":{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"},` +
	`"relatedImages":[{"name":"RELATED_IMAGE_VALIDATE_TOOL","value":"quay.io/example/validate-tool:v1"}]}]}}}`

// validateLiveDefinitionMinimalJSON records a module that selects no
// init container and declares no related images: the intentional
// absence of both optional requirements is recorded, and matching
// live observations pass with not-applicable explanations.
const validateLiveDefinitionMinimalJSON = `{"apiVersion":"config.opendatahub.io/v1alpha1",` +
	`"kind":"PlatformModuleDefinition","metadata":{"name":"` + validateDefinitionName +
	`","uid":"` + validateDefinitionUID + `","resourceVersion":"42","generation":2},` +
	`"spec":{"instance":{"name":"` + validateInstanceName +
	`","type":{"group":"` + validateModuleGroup + `","version":"` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `"}},` +
	`"controller":{"deployment":{"name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"}}}},` +
	`"status":{"deployment":{"attemptID":"` + validateAttemptID +
	`","observedGeneration":2,"phase":"Applied","namespace":"` + validateNamespace +
	`","platformVersion":"` + validatePlatform + `","controllers":[` +
	`{"namespace":"` + validateNamespace + `","name":"` + validateDeploymentName +
	`","container":{"name":"manager","image":"quay.io/example/validate-controller:v1"}}]}}}`

// validatePlainDeploymentJSON is a fully rolled-out controller whose
// pod template carries only the main container: no init container and
// no related-image environment, matching the minimal record.
const validatePlainDeploymentJSON = `{"apiVersion":"apps/v1","kind":"Deployment",` +
	`"metadata":{"name":"` + validateDeploymentName + `","namespace":"` + validateNamespace +
	`","generation":2},"spec":{"replicas":1,"template":{"spec":{` +
	`"containers":[{"name":"manager","image":"quay.io/example/validate-controller:v1"}]}}},` +
	`"status":{"observedGeneration":2,` +
	`"replicas":1,"updatedReplicas":1,"readyReplicas":1,"availableReplicas":1}}`

// validateMissingRelatedEnvDeploymentJSON is fully rolled out and its
// init container and main image conform, but the main container does
// not set the recorded related-image environment variable.
const validateMissingRelatedEnvDeploymentJSON = `{"apiVersion":"apps/v1","kind":"Deployment",` +
	`"metadata":{"name":"` + validateDeploymentName + `","namespace":"` + validateNamespace +
	`","generation":2},"spec":{"replicas":1,"template":{"spec":{` +
	`"initContainers":[{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}],` +
	`"containers":[{"name":"manager","image":"quay.io/example/validate-controller:v1"}]}}},` +
	`"status":{"observedGeneration":2,` +
	`"replicas":1,"updatedReplicas":1,"readyReplicas":1,"availableReplicas":1}}`

// validateDefinitionOtherInstanceYAML selects a different instance
// name than the live definition serves: a config selector whose
// identity does not match any live installation.
const validateDefinitionOtherInstanceYAML = `apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: validate-module
spec:
  instance:
    name: other-instance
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

// validateDiscoveryJSON is the served APIResourceList: one
// cluster-scoped module resource with its status subresource.
const validateDiscoveryJSON = `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"` +
	validateModuleGroup + `/` + validateModuleVersion + `","resources":[` +
	`{"name":"` + validateModulePlural + `","singularName":"validatemodule","namespaced":false,"kind":"` + validateModuleKind + `"},` +
	`{"name":"` + validateModulePlural + `/status","singularName":"validatemodule","namespaced":false,"kind":"` + validateModuleKind + `"}]}`

// validateAPIGroupListJSON and validateAPIVersionsJSON satisfy any
// client bootstrap path before the group/version discovery request.
const (
	validateAPIGroupListJSON = `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"` +
		validateModuleGroup + `","versions":[{"groupVersion":"` + validateModuleGroup + `/` +
		validateModuleVersion + `","version":"` + validateModuleVersion +
		`"}],"preferredVersion":{"groupVersion":"` + validateModuleGroup + `/` +
		validateModuleVersion + `","version":"` + validateModuleVersion + `"}}]}`

	validateAPIVersionsJSON = `{"kind":"APIVersions","apiVersion":"v1","versions":["v1"]}`
)

// validateHealthyModuleJSON is the ready module custom resource: the
// status contract holds, generations are current, both required
// conditions are True, and the platform release is reported.
const validateHealthyModuleJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","generation":3},"status":{"phase":"Ready","observedGeneration":3,"conditions":[` +
	`{"type":"Ready","status":"True","observedGeneration":3,"lastTransitionTime":"2026-01-02T03:04:05Z"},` +
	`{"type":"ProvisioningSucceeded","status":"True","observedGeneration":3}],` +
	`"releases":[{"name":"platform","version":"` + validatePlatform + `"}]}}`

// validateUnreadyModuleJSON reports a not-yet-healthy controller: the
// Ready condition is False and the phase lags.
const validateUnreadyModuleJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","generation":3},"status":{"phase":"Pending","observedGeneration":3,"conditions":[` +
	`{"type":"Ready","status":"False","observedGeneration":3,"lastTransitionTime":"2026-01-02T03:04:05Z"},` +
	`{"type":"ProvisioningSucceeded","status":"True","observedGeneration":3}],` +
	`"releases":[{"name":"platform","version":"` + validatePlatform + `"}]}}`

// validateStaleModuleJSON lags the resource generation: the
// controller has not observed the latest spec.
const validateStaleModuleJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","generation":3},"status":{"phase":"Ready","observedGeneration":2,"conditions":[` +
	`{"type":"Ready","status":"True","observedGeneration":3,"lastTransitionTime":"2026-01-02T03:04:05Z"},` +
	`{"type":"ProvisioningSucceeded","status":"True","observedGeneration":3}],` +
	`"releases":[{"name":"platform","version":"` + validatePlatform + `"}]}}`

// validateStaleConditionModuleJSON keeps a current status generation
// but one stale condition generation.
const validateStaleConditionModuleJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","generation":3},"status":{"phase":"Ready","observedGeneration":3,"conditions":[` +
	`{"type":"Ready","status":"True","observedGeneration":2,"lastTransitionTime":"2026-01-02T03:04:05Z"},` +
	`{"type":"ProvisioningSucceeded","status":"True","observedGeneration":3}],` +
	`"releases":[{"name":"platform","version":"` + validatePlatform + `"}]}}`

// validateMalformedModuleJSON carries a structurally invalid status
// field: the phase is a number.
const validateMalformedModuleJSON = `{"apiVersion":"` + validateModuleGroup + `/` + validateModuleVersion +
	`","kind":"` + validateModuleKind + `","metadata":{"name":"` + validateInstanceName +
	`","generation":3},"status":{"phase":3,"observedGeneration":3,"conditions":[` +
	`{"type":"Ready","status":"True","observedGeneration":3},` +
	`{"type":"ProvisioningSucceeded","status":"True","observedGeneration":3}],` +
	`"releases":[{"name":"platform","version":"` + validatePlatform + `"}]}}`

// validateControllerTemplateJSON is the pod template every served
// Deployment carries: the configured init container, the default-named
// main container running the defined controller image, and every
// declared related image env var.
const validateControllerTemplateJSON = `"template":{"spec":{` +
	`"initContainers":[{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}],` +
	`"containers":[{"name":"manager","image":"quay.io/example/validate-controller:v1",` +
	`"env":[{"name":"RELATED_IMAGE_VALIDATE_TOOL","value":"quay.io/example/validate-tool:v1"}]}]}}}`

// validateHealthyDeploymentJSON is a fully rolled-out controller whose
// pod template satisfies every controller check.
const validateHealthyDeploymentJSON = `{"apiVersion":"apps/v1","kind":"Deployment",` +
	`"metadata":{"name":"` + validateDeploymentName + `","namespace":"` + validateNamespace +
	`","generation":2},"spec":{"replicas":1,` + validateControllerTemplateJSON +
	`,"status":{"observedGeneration":2,` +
	`"replicas":1,"updatedReplicas":1,"readyReplicas":1,"availableReplicas":1}}`

// validateUnreadyDeploymentJSON is mid-rollout: one replica is not
// yet available.
const validateUnreadyDeploymentJSON = `{"apiVersion":"apps/v1","kind":"Deployment",` +
	`"metadata":{"name":"` + validateDeploymentName + `","namespace":"` + validateNamespace +
	`","generation":2},"spec":{"replicas":1,` + validateControllerTemplateJSON +
	`,"status":{"observedGeneration":2,` +
	`"replicas":1,"updatedReplicas":1,"readyReplicas":0,"availableReplicas":0,"unavailableReplicas":1}}`

// validateScaledZeroDeploymentJSON is scaled to zero.
const validateScaledZeroDeploymentJSON = `{"apiVersion":"apps/v1","kind":"Deployment",` +
	`"metadata":{"name":"` + validateDeploymentName + `","namespace":"` + validateNamespace +
	`","generation":2},"spec":{"replicas":0,` + validateControllerTemplateJSON +
	`,"status":{"observedGeneration":2,` +
	`"replicas":0,"updatedReplicas":0,"readyReplicas":0,"availableReplicas":0}}`

// validateWrongImageDeploymentJSON is fully rolled out and its init
// container and related images conform, but the main container runs a
// different image than the one the definition selects.
const validateWrongImageDeploymentJSON = `{"apiVersion":"apps/v1","kind":"Deployment",` +
	`"metadata":{"name":"` + validateDeploymentName + `","namespace":"` + validateNamespace +
	`","generation":2},"spec":{"replicas":1,"template":{"spec":{` +
	`"initContainers":[{"name":"validate-setup","image":"quay.io/example/validate-setup:v1"}],` +
	`"containers":[{"name":"manager","image":"quay.io/example/other:v9",` +
	`"env":[{"name":"RELATED_IMAGE_VALIDATE_TOOL","value":"quay.io/example/validate-tool:v1"}]}]}}},` +
	`"status":{"observedGeneration":2,` +
	`"replicas":1,"updatedReplicas":1,"readyReplicas":1,"availableReplicas":1}}`

// validateHealthyConfigMapJSON reports the platform version with a
// leading v, so the passing handshake proves tolerant normalization
// on both sides.
const validateHealthyConfigMapJSON = `{"apiVersion":"v1","kind":"ConfigMap",` +
	`"metadata":{"name":"` + validateConfigMapName + `","namespace":"` + validateNamespace +
	`"},"data":{"platformVersion":"v` + validatePlatform + `"}}`

// validateMismatchedConfigMapJSON reports a different platform
// version than the module consumed.
const validateMismatchedConfigMapJSON = `{"apiVersion":"v1","kind":"ConfigMap",` +
	`"metadata":{"name":"` + validateConfigMapName + `","namespace":"` + validateNamespace +
	`"},"data":{"platformVersion":"9.9.9"}}`

// validateNotFoundJSON is the Kubernetes status body of a missing
// object or group.
const validateNotFoundJSON = `{"kind":"Status","apiVersion":"v1","status":"Failure",` +
	`"code":404,"reason":"NotFound","message":"the server could not find the requested resource"}`

// validateForbiddenJSON is the Kubernetes status body of a denied
// read.
const validateForbiddenJSON = `{"kind":"Status","apiVersion":"v1","status":"Failure",` +
	`"code":403,"reason":"Forbidden","message":"forbidden: User cannot get resource"}`

// validateKubeconfigYAMLFor renders the standalone kubeconfig whose
// context carries the validate namespace and points at one harness
// server URL. The CLI always receives it explicitly; ambient
// kubeconfig resolution never runs.
func validateKubeconfigYAMLFor(serverURL string) string {
	return validateKubeconfigYAMLInNamespaceFor(serverURL, validateNamespace)
}

// validateKubeconfigYAMLInNamespaceFor renders the standalone
// kubeconfig whose context carries one explicit namespace. Recorded
// validation must never resolve it: the deployment record is the only
// placement input.
func validateKubeconfigYAMLInNamespaceFor(serverURL string, namespace string) string {
	return `apiVersion: v1
kind: Config
clusters:
- name: validate-cluster
  cluster:
    server: ` + serverURL + `
contexts:
- name: validate-context
  context:
    cluster: validate-cluster
    user: validate-user
    namespace: ` + namespace + `
current-context: validate-context
users:
- name: validate-user
  user: {}
`
}

// Source-mode fixtures: a local Helm module source whose inference
// lands exactly on the harness identities, so source-backed
// validation runs the same ten checks against the same scripted
// endpoint.
const (
	// validateSourceDeploymentTemplateYAML renders the harness
	// controller Deployment with the defined controller image and one
	// init container; the inferred definition binds both as the
	// expected main and init containers.
	validateSourceDeploymentTemplateYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: validate-controller
spec:
  replicas: 1
  selector:
    matchLabels:
      app: validate
  template:
    metadata:
      labels:
        app: validate
    spec:
      initContainers:
      - name: validate-setup
        image: quay.io/example/validate-setup:v1
      containers:
      - name: manager
        image: quay.io/example/validate-controller:v1
`

	// validateSourceCRDYAML declares the harness module type: one
	// cluster-scoped served storage version with a status
	// subresource, so strict inference derives the module GVK.
	validateSourceCRDYAML = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: validatemodules.validation.opendatahub.io
spec:
  group: validation.opendatahub.io
  names:
    plural: validatemodules
    singular: validatemodule
    kind: ValidateModule
    listKind: ValidateModuleList
  scope: Cluster
  versions:
  - name: v1alpha1
    served: true
    storage: true
    subresources:
      status: {}
    schema:
      openAPIV3Schema:
        type: object
`
)

// writeValidateSourceChart materializes the local Helm module source
// whose inference selects the harness identities, and returns its
// directory path — the source locator the report carries as the input
// identity.
func writeValidateSourceChart(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()

	writeGenerateChart(t, dir,
		validateSourceDeploymentTemplateYAML,
		validateSourceCRDYAML,
		nil)

	return dir
}
