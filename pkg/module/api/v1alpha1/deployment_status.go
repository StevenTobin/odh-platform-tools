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

package v1alpha1

// DeploymentPhase is the apply outcome of the latest deployment attempt.
// Phases describe apply completion, not module readiness or health.
//
// +kubebuilder:validation:Enum=Applying;Applied;Failed
type DeploymentPhase string

// Deployment phases include legacy values for older records.
const (
	// DeploymentPhaseApplying marks an attempt whose payload apply is
	// still in progress or was interrupted before a terminal phase.
	DeploymentPhaseApplying DeploymentPhase = "Applying"

	// DeploymentPhaseApplied marks an attempt whose payload apply
	// completed, regardless of any subsequent rollout wait.
	DeploymentPhaseApplied DeploymentPhase = "Applied"

	// DeploymentPhaseFailed marks an attempt whose payload apply failed.
	DeploymentPhaseFailed DeploymentPhase = "Failed"
)

// DeploymentRecord contains the resolved settings of a deployment.
type DeploymentRecord struct {
	// AttemptID is a nonempty opaque identifier, new for every deploy
	// invocation that reaches record publication, including same-spec
	// redeploys.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	AttemptID string `json:"attemptID"`

	// ObservedGeneration is the live definition generation to which the
	// record belongs; it is not a readiness claim.
	//
	// +required
	// +kubebuilder:validation:Minimum=1
	ObservedGeneration int64 `json:"observedGeneration"`

	// Phase is the apply outcome of the attempt.
	//
	// +required
	Phase DeploymentPhase `json:"phase"`

	// Namespace is the invocation and render namespace, which also
	// holds the platform ConfigMap.
	//
	// +required
	Namespace string `json:"namespace"`

	// PlatformVersion is the canonical platform version supplied to
	// deploy.
	//
	// +required
	PlatformVersion string `json:"platformVersion"`

	// Controllers lists every rendered controller placement, keyed by
	// namespace and name and sorted by those fields.
	//
	// +required
	// +kubebuilder:validation:MinItems=1
	// +listType=map
	// +listMapKey=namespace
	// +listMapKey=name
	Controllers []DeploymentController `json:"controllers"`
}

// DeploymentController records one rendered controller placement and
// its effective image inputs.
type DeploymentController struct {
	// Namespace is the actual rendered controller Deployment namespace.
	//
	// +required
	Namespace string `json:"namespace"`

	// Name is the actual rendered controller Deployment name.
	//
	// +required
	Name string `json:"name"`

	// Container is the selected main container and its effective image.
	//
	// +required
	Container DeploymentContainerImage `json:"container"`

	// InitContainer is the selected init container and its effective
	// image, including the main-image fallback. It is absent when the
	// definition selects no init container.
	//
	// +optional
	InitContainer *DeploymentContainerImage `json:"initContainer,omitzero"`

	// RelatedImages records one entry per distinct declared
	// related-image name, keyed and sorted by name. An empty list means
	// the definition declares none; a null Value inside an entry marks
	// a missing or unresolved value, distinct from an explicitly empty
	// literal.
	//
	// +optional
	// +listType=map
	// +listMapKey=name
	RelatedImages []DeploymentRelatedImage `json:"relatedImages,omitzero"`
}

// DeploymentContainerImage is a selected container and the effective
// literal image used for it.
type DeploymentContainerImage struct {
	// Name is the selected container name.
	//
	// +required
	Name string `json:"name"`

	// Image is the effective literal image reference, preserving the
	// supplied spelling; tags are never converted to digests.
	//
	// +required
	Image string `json:"image"`
}

// DeploymentRelatedImage records the effective value of one declared
// related-image environment variable.
type DeploymentRelatedImage struct {
	// Name is the declared related-image environment variable name.
	//
	// +required
	Name string `json:"name"`

	// Value is the effective literal captured after all override
	// precedence. It is null when the value is absent or not resolvable
	// as a literal without reading external environment sources; an
	// explicitly empty literal remains an empty string. Neither
	// satisfies an image requirement.
	//
	// +optional
	// +nullable
	Value *string `json:"value"`
}
