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

package installation

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// testDefinition builds one complete authored definition. The spec is
// deliberately unexpanded where deploy persists it that way: the
// instance name is left for defaulting and the main container image
// stays a whole token.
func testDefinition(name string) v1alpha1.PlatformModuleDefinition {
	return v1alpha1.PlatformModuleDefinition{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha1.APIVersion,
			Kind:       v1alpha1.Kind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			UID:             types.UID("uid-" + name),
			Generation:      3,
			ResourceVersion: "42",
		},
		Spec: v1alpha1.PlatformModuleDefinitionSpec{
			Instance: v1alpha1.Instance{
				Type: v1alpha1.ModuleType{
					Group:   "feast.dev",
					Version: "v1alpha1",
					Kind:    "Feast",
				},
			},
			Manifests: v1alpha1.Manifests{
				Format: v1alpha1.FormatKustomize,
			},
			RelatedImages: []string{"RELATED_IMAGE_FEAST"},
			Controller: v1alpha1.Controller{
				Deployment: v1alpha1.ControllerDeployment{
					Name: name + "-controller",
					Container: &v1alpha1.ContainerDefinition{
						Name:  "manager",
						Image: "{{FEAST_IMAGE}}",
					},
					InitContainer: &v1alpha1.ContainerTarget{
						Name: "init",
					},
				},
			},
		},
	}
}

// testRecord builds one complete record for the test definition at
// generation 3, matching every selector agreement rule.
func testRecord(phase v1alpha1.DeploymentPhase) *v1alpha1.DeploymentRecord {
	return &v1alpha1.DeploymentRecord{
		AttemptID:          "attempt-1",
		ObservedGeneration: 3,
		Phase:              phase,
		Namespace:          "odh-feast",
		PlatformVersion:    "2.20.0",
		Controllers: []v1alpha1.DeploymentController{{
			Namespace: "odh-feast",
			Name:      "feast-controller",
			Container: v1alpha1.DeploymentContainerImage{
				Name:  "manager",
				Image: "quay.io/example/feast:v1",
			},
			InitContainer: &v1alpha1.DeploymentContainerImage{
				Name:  "init",
				Image: "quay.io/example/feast:v1",
			},
			RelatedImages: []v1alpha1.DeploymentRelatedImage{
				{Name: "RELATED_IMAGE_FEAST", Value: stringPtr("quay.io/example/feast:v1")},
			},
		}},
	}
}

// toUnstructured converts a typed definition, including any status
// deployment record, into the live object shape the seams return.
func toUnstructured(
	t *testing.T,
	definition v1alpha1.PlatformModuleDefinition,
) *unstructured.Unstructured {
	t.Helper()

	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&definition)
	if err != nil {
		t.Fatalf("convert definition to unstructured: %v", err)
	}

	return &unstructured.Unstructured{Object: content}
}

// stringPtr returns a pointer to value.
func stringPtr(value string) *string {
	return &value
}
