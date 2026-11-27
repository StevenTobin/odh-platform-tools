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

package deployer

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	fwresources "github.com/opendatahub-io/odh-platform-utilities/framework/resources"

	"github.com/lburgazzoli/odh-platform-tools/pkg/k8s"
	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// recordBuildFailureMessage summarizes an unrepresentable resolved
// payload: ambiguous placements or missing selected containers cannot
// yield a persisted record.
const recordBuildFailureMessage = "building the module deployment record failed"

// buildDeploymentRecord derives this invocation's deterministic
// deployment record from the final adapted payload: every rendered
// controller placement with its effective main and init images, and
// the declared related-image values captured from the adapted main
// container environment after all override precedence. The attempt
// identity and observed generation are filled in by the caller; the
// phase is set per publication.
func (r *Deployer) buildDeploymentRecord() (*toolApi.DeploymentRecord, error) {
	placements := make(map[string]toolApi.DeploymentController, len(r.resources))

	for i := range r.resources {
		resource := &r.resources[i]
		if !r.definition.IsControllerDeployment(resource.GroupVersionKind(), resource.GetName()) {
			continue
		}

		deployment := &appsv1.Deployment{}
		if err := fwresources.ObjectFromUnstructured(clientgoscheme.Scheme, resource, deployment); err != nil {
			return nil, fmt.Errorf(
				"decoding rendered controller Deployment %s/%s: %w",
				resource.GetNamespace(), resource.GetName(), err)
		}

		controller, err := r.recordController(deployment)
		if err != nil {
			return nil, err
		}

		// Repeated documents of one placement collapse to a single
		// recorded target; two different resolutions of one placement
		// are ambiguous and cannot be persisted.
		identity := controller.Namespace + "/" + controller.Name
		if repeated, found := placements[identity]; found {
			if !reflect.DeepEqual(repeated, controller) {
				return nil, fmt.Errorf(
					"the rendered payload resolves controller Deployment %q more than once with different settings", identity)
			}

			continue
		}

		placements[identity] = controller
	}

	if len(placements) == 0 {
		return nil, fmt.Errorf(
			"the rendered payload contains no controller Deployment %q",
			r.definition.ControllerDeploymentName())
	}

	controllers := make([]toolApi.DeploymentController, 0, len(placements))
	for _, identity := range slices.Sorted(maps.Keys(placements)) {
		controllers = append(controllers, placements[identity])
	}

	return &toolApi.DeploymentRecord{
		Namespace:       r.options.Namespace,
		PlatformVersion: r.release.Version.String(),
		Controllers:     controllers,
	}, nil
}

// recordController captures one rendered controller placement: the
// selected main and init containers with their effective literal
// images, and the declared related-image values from the adapted main
// container environment.
func (r *Deployer) recordController(deployment *appsv1.Deployment) (toolApi.DeploymentController, error) {
	selection := r.definition.Spec.Controller.Deployment

	if selection.Container == nil {
		return toolApi.DeploymentController{}, fmt.Errorf(
			"definition %q selects no main container",
			r.definition.Name)
	}

	mainIndex, found := k8s.FindContainer(deployment.Spec.Template.Spec.Containers, selection.Container.Name)
	if !found {
		return toolApi.DeploymentController{}, fmt.Errorf(
			"main container %q not found in rendered controller Deployment %s/%s",
			selection.Container.Name, deployment.Namespace, deployment.Name)
	}

	main := deployment.Spec.Template.Spec.Containers[mainIndex]

	controller := toolApi.DeploymentController{
		Namespace: deployment.Namespace,
		Name:      deployment.Name,
		Container: toolApi.DeploymentContainerImage{
			Name:  main.Name,
			Image: main.Image,
		},
		RelatedImages: r.relatedImageRecords(main.Env),
	}

	if init := selection.InitContainer; init != nil {
		initIndex, found := k8s.FindContainer(deployment.Spec.Template.Spec.InitContainers, init.Name)
		if !found {
			return toolApi.DeploymentController{}, fmt.Errorf(
				"init container %q not found in rendered controller Deployment %s/%s",
				init.Name, deployment.Namespace, deployment.Name)
		}

		adapted := deployment.Spec.Template.Spec.InitContainers[initIndex]

		controller.InitContainer = &toolApi.DeploymentContainerImage{
			Name:  adapted.Name,
			Image: adapted.Image,
		}
	}

	return controller, nil
}

// relatedImageRecords captures the declared related-image values from
// one adapted main container's final environment. Later entries win,
// as in a Pod; a literal value is recorded as-is — an explicitly empty
// literal stays empty — and an absent or non-literal entry records a
// missing value. Only declared names are stored, deduplicated and
// sorted.
func (r *Deployer) relatedImageRecords(env []corev1.EnvVar) []toolApi.DeploymentRelatedImage {
	declared := r.definition.Spec.RelatedImages
	if len(declared) == 0 {
		return nil
	}

	// Kubernetes resolves duplicate env names to the last entry; the
	// record reads the same final value.
	values := make(map[string]*string, len(env))
	for _, entry := range env {
		if entry.ValueFrom != nil {
			values[entry.Name] = nil

			continue
		}

		value := entry.Value
		values[entry.Name] = &value
	}

	names := slices.Compact(slices.Sorted(slices.Values(declared)))

	records := make([]toolApi.DeploymentRelatedImage, 0, len(names))
	for _, name := range names {
		records = append(records, toolApi.DeploymentRelatedImage{
			Name:  name,
			Value: values[name],
		})
	}

	return records
}
