//go:build e2e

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

// Live deployment-record persistence and name-mode validation: the
// real API retains status.deployment — nested placements and the
// nullable related-image value — while the authored spec and
// generation stay untouched; a same-spec redeploy supersedes the
// attempt identity; and the validate CLI's name mode keeps working
// from the live record alone after the local module inputs are gone,
// catching deliberate related-image and target drift.
package e2e

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/validator"
)

// TestLifecycleRecordPersistsAcrossRedeploys proves the persisted
// deployment record through the real API: the attempt identity,
// observed generation, Applied phase, recorded namespace and platform
// version, and the controller placement with its effective images;
// the unresolved related image stays a distinct null value; the
// authored spec stays untouched; status writes never increment
// generation; and a same-spec redeploy supersedes the attempt with a
// fresh identity and the newly resolved value.
func TestLifecycleRecordPersistsAcrossRedeploys(t *testing.T) {
	g := NewWithT(t)

	s := newScenario(t)

	// No related-images source: the deployer records the declared
	// name with a null value instead of failing.
	instance := s.deployReadyModule(t, "")
	g.Expect(instance).NotTo(BeNil())

	definition := s.definition(t)
	record := definition.Status.Deployment

	g.Expect(record).NotTo(BeNil())
	g.Expect(record.AttemptID).NotTo(BeEmpty())
	g.Expect(record.Phase).To(Equal(toolApi.DeploymentPhaseApplied))
	g.Expect(record.Namespace).To(Equal(s.runNS))
	g.Expect(record.PlatformVersion).To(Equal(platformDeployVersion))
	g.Expect(record.ObservedGeneration).To(Equal(definition.Generation))

	g.Expect(record.Controllers).To(HaveLen(1))

	controller := record.Controllers[0]
	g.Expect(controller.Namespace).To(Equal(s.targetNS))
	g.Expect(controller.Name).To(Equal(mockControllerName))
	g.Expect(controller.Container.Name).To(Equal("manager"))
	g.Expect(controller.Container.Image).To(Equal(controllerImage(t)))
	g.Expect(controller.InitContainer).NotTo(BeNil())
	g.Expect(controller.InitContainer.Name).To(Equal("installer"))
	g.Expect(controller.InitContainer.Image).To(Equal(controllerImage(t)))

	g.Expect(controller.RelatedImages).To(HaveLen(1))
	g.Expect(controller.RelatedImages[0].Name).To(Equal("RELATED_IMAGE_ALPHA"))
	g.Expect(controller.RelatedImages[0].Value).To(BeNil(),
		"an unresolved related image must persist as a distinct null value")

	// The authored spec is unchanged and tokenized where authored so.
	g.Expect(definition.Spec.Controller.Deployment.Container.Image).To(Equal(controllerImage(t)))
	g.Expect(string(definition.Spec.Manifests.Helm.Values["message"].Raw)).To(Equal(`"authored-value"`))
	g.Expect(definition.Spec.RelatedImages).To(Equal([]string{"RELATED_IMAGE_ALPHA"}))

	generation := definition.Generation
	firstAttempt := record.AttemptID

	// The null recorded value is not a satisfied image requirement:
	// name-mode validation fails on the related-image check.
	unresolved := s.runNameValidateCLI(t)
	g.Expect(unresolved.exitCode).To(Equal(1), "%+v\n%s", unresolved.report, unresolved.stderr)

	checks := validateChecks(unresolved.report)
	g.Expect(checks[validator.CheckRelatedImages].Status).To(Equal(validator.StatusFail))
	g.Expect(checks[validator.CheckRelatedImages].Namespace).To(Equal(s.targetNS))
	g.Expect(checks[validator.CheckRelatedImages].Name).To(Equal(mockControllerName))

	// A same-spec redeploy with an explicit image source: generation
	// stays stable — status writes never increment it — while the
	// attempt identity and the recorded value change.
	imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")

	report, stderr, exit := s.runCLI(t, "--related-images-file", imagesFile)
	g.Expect(exit).To(Equal(0), "%+v\n%s", report, stderr)

	redeployed := s.definition(t)
	g.Expect(redeployed.Generation).To(Equal(generation),
		"a same-spec redeploy must not increment generation")
	g.Expect(redeployed.UID).To(Equal(definition.UID))

	redone := redeployed.Status.Deployment
	g.Expect(redone).NotTo(BeNil())
	g.Expect(redone.Phase).To(Equal(toolApi.DeploymentPhaseApplied))
	g.Expect(redone.AttemptID).NotTo(Equal(firstAttempt),
		"a same-spec redeploy must supersede the attempt identity")
	g.Expect(redone.ObservedGeneration).To(Equal(generation))

	g.Expect(redone.Controllers).To(HaveLen(1))
	g.Expect(redone.Controllers[0].RelatedImages).To(HaveLen(1))
	g.Expect(redone.Controllers[0].RelatedImages[0].Value).NotTo(BeNil())
	g.Expect(*redone.Controllers[0].RelatedImages[0].Value).To(Equal("quay.io/example/alpha:v3"))

	// The completed record satisfies name-mode validation.
	restored := s.runNameValidateCLI(t)
	s.assertAllPass(t, restored)
}

// TestLifecycleNameModeIgnoresLocalInputs proves the name-mode
// contract on a live cluster: after the local module inputs are
// deleted, and from a foreign working directory with a hostile image
// environment, validation still passes from the recorded placements;
// deliberate target drift and a wrong related-image literal each fail
// their exact check, and restoring the recorded values recovers.
func TestLifecycleNameModeIgnoresLocalInputs(t *testing.T) {
	g := NewWithT(t)

	s := newScenario(t)

	imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")
	s.deployReadyModule(t, imagesFile)

	// Hide every local module input the deploy used.
	g.Expect(os.RemoveAll(filepath.Join(s.root, "manifests"))).To(Succeed())
	g.Expect(os.Remove(filepath.Join(s.root, s.definitionFile))).To(Succeed())
	g.Expect(os.Remove(filepath.Join(s.root, "related-images.yaml"))).To(Succeed())

	// From a foreign directory, with a wrong ambient related-image
	// value the record must never consult.
	outcome := s.startNameValidateCLI(t, t.TempDir(),
		[]string{"RELATED_IMAGE_ALPHA=quay.io/example/wrong:v9"}).wait(t)

	s.assertAllPass(t, outcome)

	g.Expect(outcome.report.Installation).NotTo(BeNil())
	g.Expect(outcome.report.Installation.Definition).To(Equal(s.name))
	g.Expect(outcome.report.Installation.AttemptID).NotTo(BeEmpty())
	g.Expect(outcome.report.Installation.Phase).To(Equal("Applied"))

	// Target drift: a scaled-zero controller fails the deployment
	// check while the module keeps its last healthy status.
	s.scaleController(t, 0)
	s.awaitControllerScale(t, 0)

	drifted := s.runNameValidateCLI(t, "--timeout", validateHeldTimeout)
	g.Expect(drifted.exitCode).To(Equal(1), "%+v\n%s", drifted.report, drifted.stderr)

	checks := validateChecks(drifted.report)
	g.Expect(checks[validator.CheckDeployment].Status).To(Equal(validator.StatusFail))
	g.Expect(checks[validator.CheckDeployment].Field).To(Equal("spec.replicas"))
	g.Expect(checks[validator.CheckModuleReady].Status).To(Equal(validator.StatusPass))

	// A wrong related-image literal on the controller container fails
	// the related-image check against the recorded value.
	s.scaleController(t, 1)
	s.awaitControllerScale(t, 1)
	s.setControllerRelatedImage(t, "RELATED_IMAGE_ALPHA", "quay.io/example/wrong:v9")

	wrong := s.runNameValidateCLI(t, "--timeout", validateHeldTimeout)
	g.Expect(wrong.exitCode).To(Equal(1), "%+v\n%s", wrong.report, wrong.stderr)

	checks = validateChecks(wrong.report)
	g.Expect(checks[validator.CheckRelatedImages].Status).To(Equal(validator.StatusFail))
	g.Expect(checks[validator.CheckRelatedImages].Field).To(Equal("spec.template.spec.containers[0].env"))
	g.Expect(checks[validator.CheckRelatedImages].Message).To(ContainSubstring("RELATED_IMAGE_ALPHA"))

	// Restoring the recorded literal recovers.
	s.setControllerRelatedImage(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")

	restored := s.runNameValidateCLI(t)
	s.assertAllPass(t, restored)
}
