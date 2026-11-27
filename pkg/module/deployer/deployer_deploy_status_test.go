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
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	. "github.com/onsi/gomega"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// recordFlowDefinitionYAML is a literal-image definition — no image
// environment is needed, so the flows over it run in parallel — that
// declares three related images, overrides one explicitly, and selects
// an init container without its own image.
const recordFlowDefinitionYAML = `apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: synthetic
spec:
  instance:
    type:
      group: components.platform.opendatahub.io
      version: v1alpha1
      kind: SyntheticModule
  manifests:
    format: helm
    helm:
      path: ./manifests/chart
  relatedImages:
  - RELATED_IMAGE_ALPHA
  - RELATED_IMAGE_BETA
  - RELATED_IMAGE_GAMMA
  controller:
    deployment:
      name: synthetic-controller
      container:
        image: quay.io/example/controller:v1
        env:
        - name: RELATED_IMAGE_ALPHA
          value: quay.io/example/explicit:v9
      initContainer:
        name: init
`

// recordFlowTemplateYAML renders the controller Deployment with chart
// literals for two declared related images, a declared-but-absent
// third, and an init container whose image the adaptation fills from
// the main image.
const recordFlowTemplateYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: synthetic-controller
  namespace: "{{ .Release.Namespace }}"
spec:
  replicas: 1
  template:
    metadata:
      labels:
        app: synthetic
    spec:
      containers:
      - name: manager
        image: quay.io/example/chart-default:v1
        env:
        - name: LOG_LEVEL
          value: debug
        - name: RELATED_IMAGE_ALPHA
          value: quay.io/example/chart-alpha:v1
        - name: RELATED_IMAGE_BETA
          value: quay.io/example/beta:v1
      initContainers:
      - name: init
`

// flowStoredRecord reads the live definition's deployment record
// through the fixture client.
func flowStoredRecord(t *testing.T, fixture *prepareCluster) *toolApi.DeploymentRecord {
	t.Helper()

	live := &toolApi.PlatformModuleDefinition{}
	if err := fixture.client.Get(t.Context(), crclient.ObjectKey{Name: "synthetic"}, live); err != nil {
		t.Fatal(err)
	}

	return live.Status.Deployment
}

// flowTimelineIndex returns the first timeline position carrying the
// substring, or -1.
func flowTimelineIndex(fixture *prepareCluster, substr string) int {
	return slices.IndexFunc(fixture.timeline, func(entry string) bool {
		return strings.Contains(entry, substr)
	})
}

// flowDeploy drives one target through load, render, and deploy.
func flowDeploy(ctx context.Context, t *testing.T, target *Deployer) error {
	t.Helper()

	if err := target.load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := target.render(ctx); err != nil {
		t.Fatal(err)
	}

	return target.deploy(ctx)
}

// TestDeployRecordsAttemptLifecycle proves successful apply publishes its settings,
// with the complete resolved record: the fresh attempt identity, the
// observed generation, the invocation namespace and platform version,
// and the single controller placement with its effective main image.
func TestDeployRecordsAttemptLifecycle(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	fixture := newPrepareCluster(t)
	root := composeRoot(t, literalControllerDefinitionYAML, composeTemplateYAML)
	target := newTestDeployer(t, testOptions(), fixture, root)

	g.Expect(flowDeploy(t.Context(), t, target)).To(Succeed())

	payload := flowTimelineIndex(fixture, preparePayloadDeploymentWrite)
	g.Expect(payload).To(BeNumerically(">", -1))
	g.Expect(flowTimelineIndex(fixture, "status:Applied")).To(BeNumerically(">", payload))
	g.Expect(fixture.statusWrites).To(HaveLen(1))
	attemptID := fixture.statusWrites[0].attemptID
	g.Expect(attemptID).NotTo(BeEmpty())

	record := flowStoredRecord(t, fixture)
	g.Expect(record).NotTo(BeNil())
	g.Expect(record.Phase).To(Equal(toolApi.DeploymentPhaseApplied))
	g.Expect(record.AttemptID).To(Equal(attemptID))
	g.Expect(record.ObservedGeneration).To(Equal(int64(1)))
	g.Expect(record.Namespace).To(Equal("run-namespace"))
	g.Expect(record.PlatformVersion).To(Equal("2.19.0"))

	g.Expect(record.Controllers).To(HaveLen(1))
	controller := record.Controllers[0]
	g.Expect(controller.Namespace).To(Equal("run-namespace"))
	g.Expect(controller.Name).To(Equal("synthetic-controller"))
	g.Expect(controller.Container.Name).To(Equal("manager"))
	g.Expect(controller.Container.Image).To(Equal("quay.io/example/controller:v1"))
	g.Expect(controller.InitContainer).To(BeNil())

	g.Expect(target.applied).To(BeTrue())
	g.Expect(string(target.owner.UID)).To(Equal(prepareServerUID(prepareDefinitionIdentity)))
}

// TestDeployRecordsRelatedImagesAndInitFallback proves the record's
// related-image values follow the adapted environment — an explicit
// definition env overrides a chart literal, an unset declared name
// records a missing value instead of rejecting the deploy — and the
// selected init container records the main-image fallback as its
// effective image.
func TestDeployRecordsRelatedImagesAndInitFallback(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	fixture := newPrepareCluster(t)
	root := composeRoot(t, recordFlowDefinitionYAML, recordFlowTemplateYAML)
	target := newTestDeployer(t, testOptions(), fixture, root)

	g.Expect(flowDeploy(t.Context(), t, target)).To(Succeed())

	record := flowStoredRecord(t, fixture)
	g.Expect(record).NotTo(BeNil())
	g.Expect(record.Phase).To(Equal(toolApi.DeploymentPhaseApplied))
	g.Expect(record.Controllers).To(HaveLen(1))

	controller := record.Controllers[0]
	g.Expect(controller.Container.Image).To(Equal("quay.io/example/controller:v1"))

	g.Expect(controller.InitContainer).NotTo(BeNil())
	g.Expect(controller.InitContainer.Name).To(Equal("init"))
	g.Expect(controller.InitContainer.Image).To(Equal("quay.io/example/controller:v1"))

	g.Expect(controller.RelatedImages).To(Equal([]toolApi.DeploymentRelatedImage{
		{Name: "RELATED_IMAGE_ALPHA", Value: recordStringPtr("quay.io/example/explicit:v9")},
		{Name: "RELATED_IMAGE_BETA", Value: recordStringPtr("quay.io/example/beta:v1")},
		{Name: "RELATED_IMAGE_GAMMA", Value: nil},
	}))
}

// TestDeployAppliedRecordingFailureRetainsApply proves a failed
// Applied publication fails the deploy while the completed payload
// apply stays confirmed.
func TestDeployAppliedRecordingFailureRetainsApply(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	fixture := newPrepareCluster(t)

	fixture.statusHook = func(_ int, _ *toolApi.PlatformModuleDefinition) error {
		return apierrors.NewForbidden(
			toolApi.GroupVersion.WithResource("platformmoduledefinitions").GroupResource(),
			"synthetic",
			errors.New("denied"))
	}

	root := composeRoot(t, literalControllerDefinitionYAML, composeTemplateYAML)
	target := newTestDeployer(t, testOptions(), fixture, root)

	err := flowDeploy(t.Context(), t, target)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrDeploymentStatusWrite)).To(BeTrue())

	payloadApplies, _ := fixture.applyIndex(preparePayloadDeploymentWrite)
	g.Expect(payloadApplies).To(Equal(1))

	g.Expect(target.applied).To(BeTrue())

	g.Expect(flowStoredRecord(t, fixture)).To(BeNil())
}

// TestDeployCancellationBeforeAttempt proves a deploy cancelled after
// the definition is published but before the attempt begins writes
// neither the record nor the payload.
func TestDeployCancellationBeforeAttempt(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	fixture := newPrepareCluster(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The cancellation lands with the definition's own apply — the
	// last operation of the owner publication.
	fixture.applyHook = func(_ context.Context, id string) {
		if id == prepareDefinitionIdentity {
			cancel()
		}
	}

	root := composeRoot(t, literalControllerDefinitionYAML, composeTemplateYAML)
	target := newTestDeployer(t, testOptions(), fixture, root)

	err := flowDeploy(ctx, t, target)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())

	payloadApplies, _ := fixture.applyIndex(preparePayloadDeploymentWrite)
	g.Expect(payloadApplies).To(Equal(0))
	g.Expect(fixture.statusWrites).To(BeEmpty())
	g.Expect(flowStoredRecord(t, fixture)).To(BeNil())
	g.Expect(target.applied).To(BeFalse())
}

// TestDeployRedeployFreshAttempt proves a re-deploy of the same
// definition publishes a fresh attempt identity over the prior
// Applied record, without accumulating stale controller targets.
func TestDeployRedeployFreshAttempt(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	fixture := newPrepareCluster(t)
	root := composeRoot(t, literalControllerDefinitionYAML, composeTemplateYAML)

	first := newTestDeployer(t, testOptions(), fixture, root)
	g.Expect(flowDeploy(t.Context(), t, first)).To(Succeed())

	firstRecord := flowStoredRecord(t, fixture)
	g.Expect(firstRecord).NotTo(BeNil())
	g.Expect(firstRecord.Phase).To(Equal(toolApi.DeploymentPhaseApplied))

	second := newTestDeployer(t, testOptions(), fixture, root)
	g.Expect(flowDeploy(t.Context(), t, second)).To(Succeed())

	secondRecord := flowStoredRecord(t, fixture)
	g.Expect(secondRecord).NotTo(BeNil())
	g.Expect(secondRecord.Phase).To(Equal(toolApi.DeploymentPhaseApplied))
	g.Expect(secondRecord.AttemptID).NotTo(BeEmpty())
	g.Expect(secondRecord.AttemptID).NotTo(Equal(firstRecord.AttemptID))
	g.Expect(secondRecord.ObservedGeneration).To(Equal(firstRecord.ObservedGeneration))
	g.Expect(secondRecord.Controllers).To(HaveLen(1))
	g.Expect(secondRecord.Controllers[0].Container.Image).
		To(Equal("quay.io/example/controller:v1"))

	// Two complete publications, in order, with no stale target or
	// image accumulation.
	g.Expect(fixture.statusWrites).To(HaveLen(3))
	g.Expect(fixture.statusWrites[0].phase).To(Equal("Applied"))
	g.Expect(fixture.statusWrites[1].phase).To(Equal(""))
	g.Expect(fixture.statusWrites[2].phase).To(Equal("Applied"))
}

// A failed same-spec redeploy must invalidate the last successful record.
func TestFailedRedeployClearsPreviousRecord(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	fixture := newPrepareCluster(t)
	root := composeRoot(t, literalControllerDefinitionYAML, composeTemplateYAML)
	target := newTestDeployer(t, testOptions(), fixture, root)

	_, err := target.Apply(t.Context())
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(flowStoredRecord(t, fixture)).NotTo(BeNil())

	fixture.failApply[preparePayloadDeploymentWrite] = &markerError{marker: "payload failed"}
	result, err := target.Apply(t.Context())
	g.Expect(errors.Is(err, moduleerrors.ErrDeployApply)).To(BeTrue())
	g.Expect(result.ApplyCompleted).To(BeFalse())
	g.Expect(flowStoredRecord(t, fixture)).To(BeNil())
}
