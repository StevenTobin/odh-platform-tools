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

package validator

import (
	"context"
	"errors"
	"fmt"
	"testing"

	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// fakeCluster scripts discovery and per-target read outcomes. Each target
// advances one step per cycle and repeats its last step when exhausted, so
// a scenario only names the transitions it cares about.
type fakeCluster struct {
	discoverySteps  []discoveryStep
	moduleSteps     []readStep
	deploymentSteps []readStep
	configMapSteps  []readStep
	definitionSteps []readStep

	discoveryCalls  int
	moduleCalls     int
	deploymentCalls int
	configMapCalls  int
	definitionCalls int

	moduleReads []string

	// reads records every object read as resource/namespace/name, in
	// order, for namespace-routing assertions.
	reads []string
}

type discoveryStep struct {
	list *metav1.APIResourceList
	err  error
}

type readStep struct {
	object *unstructured.Unstructured
	err    error

	// hook runs before the step is returned; it lets a scenario cancel
	// the caller's context deterministically.
	hook func()
}

func notFound(gvr schema.GroupVersionResource, name string) error {
	return apierrors.NewNotFound(gvr.GroupResource(), name)
}

func forbidden(message string) error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "mockmodules"}, "mock",
		errors.New(message))
}

func (f *fakeCluster) discover(_ context.Context, _ string) (*metav1.APIResourceList, error) {
	defer func() { f.discoveryCalls++ }()

	step := f.discoveryStepAt()

	if step.err != nil {
		return nil, step.err
	}

	return step.list, nil
}

func (f *fakeCluster) discoveryStepAt() discoveryStep {
	if f.discoveryCalls >= len(f.discoverySteps) {
		return f.discoverySteps[len(f.discoverySteps)-1]
	}

	return f.discoverySteps[f.discoveryCalls]
}

func (f *fakeCluster) readStepAt(steps []readStep, call int) readStep {
	if call >= len(steps) {
		return steps[len(steps)-1]
	}

	return steps[call]
}

func (f *fakeCluster) read(_ context.Context, gvr schema.GroupVersionResource, namespace string, name string) (*unstructured.Unstructured, error) {
	f.reads = append(f.reads, fmt.Sprintf("%s/%s/%s", gvr.Resource, namespace, name))

	step := readStep{}

	switch gvr.Resource {
	case "deployments":
		step = f.readStepAt(f.deploymentSteps, f.deploymentCalls)
		f.deploymentCalls++
	case "configmaps":
		step = f.readStepAt(f.configMapSteps, f.configMapCalls)
		f.configMapCalls++
	case "platformmoduledefinitions":
		// Recorded validation re-reads the authoritative definition
		// every cycle; scenarios without scripted definitions keep the
		// fake client's real NotFound behavior.
		if len(f.definitionSteps) == 0 {
			return nil, notFound(gvr, name)
		}

		step = f.readStepAt(f.definitionSteps, f.definitionCalls)
		f.definitionCalls++
	default:
		step = f.readStepAt(f.moduleSteps, f.moduleCalls)
		f.moduleCalls++
		f.moduleReads = append(f.moduleReads,
			fmt.Sprintf("%s/%s/%s", gvr.Resource, namespace, name))
	}

	if step.hook != nil {
		step.hook()
	}

	if step.err != nil {
		return nil, step.err
	}

	return step.object, nil
}

// readTargetError reports an error that is neither NotFound nor a context
// cause, for execution-failure scenarios.
func readTargetError() error {
	return forbidden("mockmodules is forbidden")
}

func testDefinition() v1alpha1.PlatformModuleDefinition {
	definition := v1alpha1.PlatformModuleDefinition{}
	definition.Name = "mock"
	definition.Spec.Instance.Name = "mock"
	definition.Spec.Instance.Type = v1alpha1.ModuleType{
		Group:   "mock.opendatahub.io",
		Version: "v1alpha1",
		Kind:    "MockModule",
	}
	definition.Spec.Controller.Deployment.Name = "mock-controller"
	definition.Spec.Controller.Deployment.Container = &v1alpha1.ContainerDefinition{
		Name:  v1alpha1.DefaultMainContainerName,
		Image: testControllerImage,
	}
	definition.Spec.Controller.Deployment.InitContainer = &v1alpha1.ContainerTarget{
		Name: testInitContainerName,
	}
	definition.Spec.RelatedImages = []string{testRelatedImageName}

	return definition
}

// unreadyModuleCR returns a healthy CR with Ready=False.
func unreadyModuleCR() *unstructured.Unstructured {
	cr := healthyModuleCR()
	status := cr.Object["status"].(map[string]any)
	status["conditions"] = []any{
		map[string]any{"type": "Ready", "status": "False"},
		map[string]any{"type": "ProvisioningSucceeded", "status": "True"},
	}

	return cr
}

// stubContextDiscovery records the context-aware discovery seam's inputs.
type stubContextDiscovery struct {
	ctx          context.Context
	groupVersion string
	list         *metav1.APIResourceList
	err          error
}

func (s *stubContextDiscovery) ServerResourcesForGroupVersionWithContext(
	ctx context.Context,
	groupVersion string,
) (*metav1.APIResourceList, error) {
	s.ctx = ctx
	s.groupVersion = groupVersion

	return s.list, s.err
}

// TestNewDiscoveryFunc checks that the adapter passes the caller's context
// and group/version through unchanged.
func TestNewDiscoveryFunc(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	stub := &stubContextDiscovery{
		list: &metav1.APIResourceList{APIResources: testDiscovery(false, true).Resources},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	list, err := NewDiscoveryFunc(stub)(ctx, "mock.opendatahub.io/v1alpha1")

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(list).To(Equal(stub.list))
	g.Expect(stub.ctx).To(Equal(ctx))
	g.Expect(stub.groupVersion).To(Equal("mock.opendatahub.io/v1alpha1"))
}

// mismatchedConfigMap returns the healthy ConfigMap with a different
// platform version than the CR reports.
func mismatchedConfigMap() *unstructured.Unstructured {
	cm := healthyConfigMap()
	cm.Object["data"].(map[string]any)["platformVersion"] = "9.9.9"

	return cm
}
