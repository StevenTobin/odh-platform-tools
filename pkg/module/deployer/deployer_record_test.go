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
	"testing"

	"github.com/blang/semver/v4"

	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gstruct"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/deployer/adapt"
)

// recordEnvNames are related-image names unique to these tests, so an
// unrelated value in the operating environment cannot change what the
// adapted payload carries.
const (
	recordEnvAlpha = "RECORD_TEST_IMAGE_ALPHA"
	recordEnvBeta  = "RECORD_TEST_IMAGE_BETA"
	recordEnvGamma = "RECORD_TEST_IMAGE_GAMMA"
)

// recordStringPtr returns a pointer to value.
func recordStringPtr(value string) *string {
	return &value
}

// recordDefinition builds one prepared definition for record
// construction: a literal main image and caller-selected related
// images, explicit env, and init selection.
func recordDefinition(mutate func(*toolApi.PlatformModuleDefinition)) *toolApi.PlatformModuleDefinition {
	definition := &toolApi.PlatformModuleDefinition{
		TypeMeta:   metav1.TypeMeta{APIVersion: toolApi.APIVersion, Kind: toolApi.Kind},
		ObjectMeta: metav1.ObjectMeta{Name: "synthetic"},
		Spec: toolApi.PlatformModuleDefinitionSpec{
			Instance: toolApi.Instance{
				Type: toolApi.ModuleType{
					Group:   "components.platform.opendatahub.io",
					Version: "v1alpha1",
					Kind:    "SyntheticModule",
				},
			},
			Controller: toolApi.Controller{
				Deployment: toolApi.ControllerDeployment{
					Name: "synthetic-controller",
					Container: &toolApi.ContainerDefinition{
						Name:  "manager",
						Image: "quay.io/example/controller:v1",
					},
				},
			},
		},
	}

	if mutate != nil {
		mutate(definition)
	}

	return definition
}

// recordResource converts one typed controller Deployment into the
// unstructured payload shape.
func recordResource(t *testing.T, deployment *appsv1.Deployment) unstructured.Unstructured {
	t.Helper()

	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(deployment)
	if err != nil {
		t.Fatal(err)
	}

	return unstructured.Unstructured{Object: content}
}

// recordDeployment builds one controller Deployment with a main
// manager container, a caller-selected template environment, and an
// optional init container.
func recordDeployment(
	t *testing.T,
	namespace string,
	env []corev1.EnvVar,
	init *corev1.Container,
) unstructured.Unstructured {
	t.Helper()

	oneReplica := int32(1)

	deployment := &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "synthetic-controller"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &oneReplica,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "synthetic"}},
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  "manager",
						Image: "quay.io/example/chart-default:v1",
						Env:   env,
					}},
				},
			},
		},
	}

	if init != nil {
		deployment.Spec.Template.Spec.InitContainers = []corev1.Container{*init}
	}

	return recordResource(t, deployment)
}

// recordTarget loads and renders one prepared invocation — the
// already-rendered source mode — so its record is derived from the
// final adapted payload exactly as a deploy would.
func recordTarget(
	t *testing.T,
	definition *toolApi.PlatformModuleDefinition,
	resources ...unstructured.Unstructured,
) *Deployer {
	t.Helper()

	target := New(Options{Namespace: "run-namespace"})
	target.definition = definition
	injector := adapt.EnvInjector{Definition: definition, Namespace: "run-namespace"}
	adapted, err := injector.Run(t.Context(), resources)
	if err != nil {
		t.Fatal(err)
	}
	target.resources = adapted
	target.release.Version.Version = semver.MustParse("2.19.0")
	return target
}

// recordEnvVar builds one literal env entry.
func recordEnvVar(name string, value string) corev1.EnvVar {
	return corev1.EnvVar{Name: name, Value: value}
}

// TestBuildRecordCapturesAdaptedPlacements proves the record carries
// the actual unique placements of the adapted payload with their
// effective images, the invocation namespace, and the canonical
// platform version — never the input's noncanonical spelling.
func TestBuildRecordCapturesAdaptedPlacements(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := recordDefinition(func(definition *toolApi.PlatformModuleDefinition) {
		definition.Spec.RelatedImages = []string{recordEnvAlpha, recordEnvBeta}
	})

	nsA := recordDeployment(t, "ns-a", []corev1.EnvVar{
		recordEnvVar("LOG_LEVEL", "debug"),
		recordEnvVar(recordEnvAlpha, "quay.io/example/alpha:v1"),
	}, nil)
	nsB := recordDeployment(t, "ns-b", nil, nil)

	// A repeated identical document of one placement collapses to a
	// single recorded target.
	resources := []unstructured.Unstructured{nsB, nsA, *nsA.DeepCopy()}

	target := recordTarget(t, definition, resources...)

	record, err := target.buildDeploymentRecord()
	g.Expect(err).NotTo(HaveOccurred())

	g.Expect(record.Namespace).To(Equal("run-namespace"))
	g.Expect(record.PlatformVersion).To(Equal("2.19.0"))
	g.Expect(record.Controllers).To(HaveLen(2))

	// Targets sort by namespace then name.
	first, second := record.Controllers[0], record.Controllers[1]

	g.Expect(first.Namespace).To(Equal("ns-a"))
	g.Expect(first.Name).To(Equal("synthetic-controller"))
	g.Expect(first.Container.Name).To(Equal("manager"))

	// The adapted image — the resolved literal, not the chart default.
	g.Expect(first.Container.Image).To(Equal("quay.io/example/controller:v1"))
	g.Expect(first.InitContainer).To(BeNil())

	// Related values come from the adapted main container environment:
	// a declared-but-absent name records a missing value, and
	// undeclared names are never stored.
	g.Expect(first.RelatedImages).To(Equal([]toolApi.DeploymentRelatedImage{
		{Name: recordEnvAlpha, Value: recordStringPtr("quay.io/example/alpha:v1")},
		{Name: recordEnvBeta, Value: nil},
	}))

	g.Expect(second.Namespace).To(Equal("ns-b"))
	g.Expect(second.InitContainer).To(BeNil())

	// A placement without related env records every declared name as
	// missing.
	g.Expect(second.RelatedImages).To(Equal([]toolApi.DeploymentRelatedImage{
		{Name: recordEnvAlpha, Value: nil},
		{Name: recordEnvBeta, Value: nil},
	}))

	// The attempt identity is the publisher's, not the builder's.
	g.Expect(record.AttemptID).To(BeEmpty())
	g.Expect(record.ObservedGeneration).To(Equal(int64(0)))
}

// TestBuildRecordEnvPrecedence proves related-image values follow the
// final adapted environment: an explicit definition env overrides a
// chart literal, a chart valueFrom stays a missing value, and an
// explicitly empty literal stays empty.
func TestBuildRecordEnvPrecedence(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := recordDefinition(func(definition *toolApi.PlatformModuleDefinition) {
		definition.Spec.RelatedImages = []string{recordEnvAlpha, recordEnvBeta, recordEnvGamma}
		definition.Spec.Controller.Deployment.Container.Env = []toolApi.EnvVar{
			{Name: recordEnvAlpha, Value: recordStringPtr("quay.io/example/explicit:v9")},
		}
	})

	chartEnv := []corev1.EnvVar{
		recordEnvVar(recordEnvAlpha, "quay.io/example/chart-value:v1"),
		{Name: recordEnvBeta, ValueFrom: &corev1.EnvVarSource{
			ConfigMapKeyRef: &corev1.ConfigMapKeySelector{Key: "beta"},
		}},
		recordEnvVar(recordEnvGamma, ""),
		recordEnvVar("APPLICATIONS_NAMESPACE", "injected-elsewhere"),
	}

	target := recordTarget(t, definition, recordDeployment(t, "run-namespace", chartEnv, nil))

	record, err := target.buildDeploymentRecord()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(record.Controllers).To(HaveLen(1))

	related := record.Controllers[0].RelatedImages
	g.Expect(related).To(HaveLen(3))

	g.Expect(related[0].Name).To(Equal(recordEnvAlpha))
	g.Expect(related[0].Value).To(gstruct.PointTo(Equal("quay.io/example/explicit:v9")))

	g.Expect(related[1].Name).To(Equal(recordEnvBeta))
	g.Expect(related[1].Value).To(BeNil())

	g.Expect(related[2].Name).To(Equal(recordEnvGamma))
	g.Expect(related[2].Value).To(gstruct.PointTo(Equal("")))
}

// TestBuildRecordInitImage proves the recorded init image is the
// adapted effective literal: the main-image fallback when the
// selection carries no image of its own, and the selection's own
// literal when it does.
func TestBuildRecordInitImage(t *testing.T) {
	t.Parallel()

	t.Run("fallback to the main image", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		definition := recordDefinition(func(definition *toolApi.PlatformModuleDefinition) {
			definition.Spec.Controller.Deployment.InitContainer = &toolApi.ContainerTarget{Name: "init"}
		})

		target := recordTarget(t, definition,
			recordDeployment(t, "run-namespace", nil, &corev1.Container{
				Name:  "init",
				Image: "quay.io/example/chart-init:v1",
			}))

		record, err := target.buildDeploymentRecord()
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(record.Controllers).To(HaveLen(1))
		g.Expect(record.Controllers[0].InitContainer).NotTo(BeNil())
		g.Expect(record.Controllers[0].InitContainer.Name).To(Equal("init"))
		g.Expect(record.Controllers[0].InitContainer.Image).
			To(Equal(record.Controllers[0].Container.Image))
	})

	t.Run("own literal image", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		definition := recordDefinition(func(definition *toolApi.PlatformModuleDefinition) {
			definition.Spec.Controller.Deployment.InitContainer = &toolApi.ContainerTarget{
				Name:  "init",
				Image: "quay.io/example/init:v2",
			}
		})

		target := recordTarget(t, definition,
			recordDeployment(t, "run-namespace", nil, &corev1.Container{Name: "init"}))

		record, err := target.buildDeploymentRecord()
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(record.Controllers).To(HaveLen(1))
		g.Expect(record.Controllers[0].InitContainer).NotTo(BeNil())
		g.Expect(record.Controllers[0].InitContainer.Image).To(Equal("quay.io/example/init:v2"))
	})
}

// TestBuildRecordAmbiguousDuplicateTarget proves two different
// resolutions of one placement cannot be persisted: the record build
// fails instead of choosing.
func TestBuildRecordAmbiguousDuplicateTarget(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := recordDefinition(func(definition *toolApi.PlatformModuleDefinition) {
		definition.Spec.RelatedImages = []string{recordEnvAlpha}
	})

	plain := recordDeployment(t, "run-namespace", nil, nil)
	envolved := recordDeployment(t, "run-namespace", []corev1.EnvVar{
		recordEnvVar(recordEnvAlpha, "quay.io/example/other:v2"),
	}, nil)

	target := recordTarget(t, definition, plain, envolved)

	_, err := target.buildDeploymentRecord()
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(ContainSubstring(
		`resolves controller Deployment "run-namespace/synthetic-controller" more than once with different settings`))
}

// TestBuildRecordMissingSelectedContainer proves a payload whose
// controller Deployment lacks the selected main container cannot yield
// a record, even when the earlier render stages were satisfied by a
// different resource.
func TestBuildRecordMissingSelectedContainer(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	target := recordTarget(t, recordDefinition(nil),
		recordDeployment(t, "run-namespace", nil, nil))

	// Replace the rendered controller with one that carries no
	// manager container; the record build must fail closed.
	other := recordDeployment(t, "run-namespace", nil, nil)
	if err := unstructured.SetNestedField(
		other.Object,
		[]any{map[string]any{"name": "other", "image": "quay.io/example/other:v1"}},
		"spec", "template", "spec", "containers",
	); err != nil {
		t.Fatal(err)
	}

	target.resources = []unstructured.Unstructured{other}

	_, err := target.buildDeploymentRecord()
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(ContainSubstring(
		`main container "manager" not found in rendered controller Deployment run-namespace/synthetic-controller`))
}

// TestBuildRecordWithoutControllerDeployment proves a payload that
// matched no controller Deployment — possible only after the render
// stages were satisfied by other resources — fails closed.
func TestBuildRecordWithoutControllerDeployment(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	target := recordTarget(t, recordDefinition(nil),
		recordDeployment(t, "run-namespace", nil, nil))

	target.resources = nil

	_, err := target.buildDeploymentRecord()
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(ContainSubstring(
		`contains no controller Deployment "synthetic-controller"`))
}
