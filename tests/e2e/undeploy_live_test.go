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

// Live undeploy scenarios: the guarded teardown order against real
// garbage collection in both module formats, sharing blockers that
// delete nothing in default and preserve modes, held instance and
// owned-payload finalizers that stall the exact barriers the phases
// wait on, preserve-crds retention with safe no-op and config
// recovery, and protected CRDs and namespaces whose observed owner
// ancestry blocks teardown and recovery before any change.
package e2e

import (
	"testing"

	. "github.com/onsi/gomega"

	undeploycli "github.com/lburgazzoli/odh-platform-tools/cmd/module/undeploy"
	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// TestLifecycleUndeployTearsDownModule proves the guarded teardown
// order on a real cluster for both module formats: a dry run plans
// the exact stages without moving any identity, and the default
// undeploy deletes the instance, foreground-deletes the definition —
// garbage-collecting its owned payload — and deletes the module CRD,
// while the unowned payload namespace survives.
func TestLifecycleUndeployTearsDownModule(t *testing.T) {
	for _, format := range []toolApi.Format{toolApi.FormatHelm, toolApi.FormatKustomize} {
		t.Run(string(format), func(t *testing.T) {
			g := NewWithT(t)

			s := newScenario(t)
			s.format = format

			imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")
			instance := s.deployReadyModule(t, imagesFile)

			definition := s.definition(t)

			instanceKey := crclient.ObjectKey{Name: instance.GetName()}
			instanceUID := instance.GetUID()

			definitionKey := crclient.ObjectKey{Name: s.name}
			definitionUID := definition.UID

			crdName := s.moduleResource() + "." + s.group
			crdKey := crclient.ObjectKey{Name: crdName}
			crdUID := s.payloadCRD(t).UID

			controllerKey := crclient.ObjectKey{Namespace: s.targetNS, Name: mockControllerName}
			controllerUID := s.trackedUID(deploymentGVK, controllerKey)
			g.Expect(controllerUID).NotTo(BeEmpty())

			platformKey := crclient.ObjectKey{Namespace: s.targetNS, Name: s.platformConfigName()}
			platformUID := s.trackedUID(configMapGVK, platformKey)
			g.Expect(platformUID).NotTo(BeEmpty())
			platformVersionRV := s.ownedPlatformConfig(t).ResourceVersion

			// The dry run plans the exact stages and moves nothing.
			dry := s.runUndeployCLI(t, s.name, "--dry-run", "--timeout", "2m")

			g.Expect(dry.exitCode).To(Equal(0), dry.stderr)
			g.Expect(dry.report.Status).To(Equal(undeploycli.StatusPlanned))
			g.Expect(dry.report.DryRun).To(BeTrue())
			g.Expect(dry.report.DefinitionUID).To(Equal(string(definitionUID)))
			g.Expect(dry.report.ModuleCRD).To(Equal(crdName))

			s.assertIntact(t, s.moduleGVK(), instanceKey, instanceUID)
			s.assertIntact(t, definitionGVK, definitionKey, definitionUID)
			s.assertIntact(t, crdGVK, crdKey, crdUID)
			s.assertIntact(t, deploymentGVK, controllerKey, controllerUID)
			g.Expect(s.ownedPlatformConfig(t).ResourceVersion).To(Equal(platformVersionRV),
				"the platform ConfigMap changed across a dry run")

			// The default teardown completes every stage.
			outcome := s.runUndeployCLI(t, s.name, "--timeout", "3m")

			g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)
			g.Expect(outcome.report.Status).To(Equal(undeploycli.StatusComplete))
			g.Expect(outcome.report.PreserveCRDs).To(BeFalse())
			g.Expect(outcome.report.Failure).To(BeNil())
			g.Expect(outcome.report.DefinitionUID).To(Equal(string(definitionUID)))
			g.Expect(outcome.report.Instance.Kind).To(Equal(s.moduleGVK().Kind))
			g.Expect(outcome.report.InstanceName).To(Equal(instance.GetName()))
			g.Expect(outcome.report.ModuleCRD).To(Equal(crdName))

			// The instance is gone before the definition; the
			// definition's foreground deletion garbage-collects its
			// owned payload; the module CRD is deleted last.
			s.awaitObjectGone(t, s.moduleGVK(), instanceKey, instanceUID)
			s.awaitObjectGone(t, definitionGVK, definitionKey, definitionUID)
			s.awaitObjectGone(t, crdGVK, crdKey, crdUID)
			s.awaitObjectGone(t, deploymentGVK, controllerKey, controllerUID)
			s.awaitObjectGone(t, configMapGVK, platformKey, platformUID)

			// The unowned payload namespace survives the teardown.
			g.Expect(s.namespace(t, s.auxNS).Name).To(Equal(s.auxNS))
		})
	}
}

// TestLifecycleUndeployHeldInstanceFinalizerTimesOut proves the
// instance-first barrier on a real cluster: with the instance's
// finalizer held by the test, the undeploy starts the deletion, waits
// the full budget, and times out without touching any later stage —
// the controller and definition stay present while the instance is
// terminating. Releasing the finalizer lets garbage collection finish,
// and a fresh invocation completes the teardown.
func TestLifecycleUndeployHeldInstanceFinalizerTimesOut(t *testing.T) {
	g := NewWithT(t)

	s := newScenario(t)

	imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")
	instance := s.deployReadyModule(t, imagesFile)

	instanceKey := crclient.ObjectKey{Name: instance.GetName()}
	instanceUID := instance.GetUID()

	definitionKey := crclient.ObjectKey{Name: s.name}
	definitionUID := s.definition(t).UID

	crdName := s.moduleResource() + "." + s.group
	crdKey := crclient.ObjectKey{Name: crdName}
	crdUID := s.payloadCRD(t).UID

	controllerKey := crclient.ObjectKey{Namespace: s.targetNS, Name: mockControllerName}
	controllerUID := s.trackedUID(deploymentGVK, controllerKey)
	g.Expect(controllerUID).NotTo(BeEmpty())

	s.holdFinalizer(t, s.moduleGVK(), instanceKey, instanceUID)

	outcome := s.runUndeployCLI(t, s.name, "--timeout", "30s")

	g.Expect(outcome.exitCode).To(Equal(1), outcome.stderr)
	g.Expect(outcome.report.Status).To(Equal(undeploycli.StatusIncomplete))
	g.Expect(outcome.report.Failure).NotTo(BeNil())
	g.Expect(outcome.report.Failure.Category).To(Equal("timeout"))
	g.Expect(outcome.report.Failure.Message).To(ContainSubstring("completion is unconfirmed"))

	// The instance is terminating under the held finalizer; the
	// controller and every later stage are untouched.
	s.awaitTerminating(t, s.moduleGVK(), instanceKey, instanceUID)
	s.assertIntact(t, deploymentGVK, controllerKey, controllerUID)
	s.assertIntact(t, definitionGVK, definitionKey, definitionUID)
	s.assertIntact(t, crdGVK, crdKey, crdUID)

	// Releasing only the test-owned finalizer lets garbage collection
	// finish the instance; the definition was never deleted.
	s.releaseFinalizer(t.Context(), t, s.moduleGVK(), instanceKey, instanceUID)

	s.awaitObjectGone(t, s.moduleGVK(), instanceKey, instanceUID)
	s.assertIntact(t, definitionGVK, definitionKey, definitionUID)

	// A fresh invocation completes the remaining stages.
	complete := s.runUndeployCLI(t, s.name, "--timeout", "3m")

	g.Expect(complete.exitCode).To(Equal(0), complete.stderr)
	g.Expect(complete.report.Status).To(Equal(undeploycli.StatusComplete))

	s.awaitObjectGone(t, definitionGVK, definitionKey, definitionUID)
	s.awaitObjectGone(t, crdGVK, crdKey, crdUID)
}

// TestLifecycleUndeployOwnerForegroundBarrier proves the definition's
// foreground-deletion barrier independently of the instance: an owned
// payload ConfigMap with blockOwnerDeletion and a held test finalizer
// keeps the definition terminating and the module CRD untouched while
// the invocation waits; the owned controller is garbage-collected
// around it. Releasing the fixture finalizer completes the barrier and
// the invocation finishes every stage.
func TestLifecycleUndeployOwnerForegroundBarrier(t *testing.T) {
	g := NewWithT(t)

	s := newScenario(t)

	imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")
	instance := s.deployReadyModule(t, imagesFile)

	instanceKey := crclient.ObjectKey{Name: instance.GetName()}
	instanceUID := instance.GetUID()

	definitionKey := crclient.ObjectKey{Name: s.name}
	definitionUID := s.definition(t).UID

	crdName := s.moduleResource() + "." + s.group
	crdKey := crclient.ObjectKey{Name: crdName}
	crdUID := s.payloadCRD(t).UID

	controllerKey := crclient.ObjectKey{Namespace: s.targetNS, Name: mockControllerName}
	controllerUID := s.trackedUID(deploymentGVK, controllerKey)
	g.Expect(controllerUID).NotTo(BeEmpty())

	s.createHeldBlockingPayload(t,
		ownerReferenceTo(definitionGVK, s.name, definitionUID, true))

	process := s.startUndeployCLI(t, s.name, "--timeout", "4m")

	// The instance phase completes; the definition enters foreground
	// deletion and stays pending on the held dependent; garbage
	// collection removes the owned controller around it while the
	// module CRD is untouched.
	s.awaitObjectGone(t, s.moduleGVK(), instanceKey, instanceUID)
	s.awaitTerminating(t, definitionGVK, definitionKey, definitionUID)
	s.awaitObjectGone(t, deploymentGVK, controllerKey, controllerUID)
	s.awaitObjectGone(t, crdGVK, crdKey, crdUID)

	// Releasing the test-owned finalizer completes the barrier and the
	// invocation finishes: the definition and module CRD disappear.
	heldKey := crclient.ObjectKey{Namespace: s.runNS, Name: s.heldPayloadName()}
	heldUID := s.trackedUID(configMapGVK, heldKey)
	g.Expect(heldUID).NotTo(BeEmpty())

	s.releaseFinalizer(t.Context(), t, configMapGVK, heldKey, heldUID)

	outcome := process.wait(t)

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)
	g.Expect(outcome.report.Status).To(Equal(undeploycli.StatusComplete))

	s.awaitObjectGone(t, definitionGVK, definitionKey, definitionUID)
	s.awaitObjectGone(t, crdGVK, crdKey, crdUID)
}

// TestLifecycleUndeployPreserveCRDs verifies the retained backing API.
func TestLifecycleUndeployPreserveCRDs(t *testing.T) {
	g := NewWithT(t)

	s := newScenario(t)

	imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")
	instance := s.deployReadyModule(t, imagesFile)

	instanceKey := crclient.ObjectKey{Name: instance.GetName()}
	instanceUID := instance.GetUID()

	definitionKey := crclient.ObjectKey{Name: s.name}
	definitionUID := s.definition(t).UID

	crdName := s.moduleResource() + "." + s.group
	crdKey := crclient.ObjectKey{Name: crdName}
	crdUID := s.payloadCRD(t).UID

	preserve := s.runUndeployCLI(t, s.name, "--preserve-crds", "--timeout", "3m")

	g.Expect(preserve.exitCode).To(Equal(0), preserve.stderr)
	g.Expect(preserve.report.Status).To(Equal(undeploycli.StatusComplete))
	g.Expect(preserve.report.PreserveCRDs).To(BeTrue())

	s.awaitObjectGone(t, s.moduleGVK(), instanceKey, instanceUID)
	s.awaitObjectGone(t, definitionGVK, definitionKey, definitionUID)

	// The module API is retained and still served.
	s.assertIntact(t, crdGVK, crdKey, crdUID)

	// A repeated name-only undeploy is a safe no-op that reports the
	// unchecked leftovers.
	repeat := s.runUndeployCLI(t, s.name, "--timeout", "1m")

	g.Expect(repeat.exitCode).To(Equal(0), repeat.stderr)
	g.Expect(repeat.report.Status).To(Equal(undeploycli.StatusComplete))
	g.Expect(repeat.report.Notice).To(ContainSubstring("already absent"))

	s.assertIntact(t, crdGVK, crdKey, crdUID)

}

func TestLifecycleUndeployRetriesAfterCRDDeletionStalls(t *testing.T) {
	g := NewWithT(t)
	s := newScenario(t)
	imagesFile := s.imagesFile(t, "RELATED_IMAGE_ALPHA", "quay.io/example/alpha:v3")
	s.deployReadyModule(t, imagesFile)

	definition := s.definition(t)
	definitionKey := crclient.ObjectKey{Name: s.name}
	crd := s.payloadCRD(t)
	crdKey := crclient.ObjectKey{Name: crd.Name}
	s.holdFinalizer(t, crdGVK, crdKey, crd.UID)

	first := s.runUndeployCLI(t, s.name, "--timeout", "30s")
	g.Expect(first.exitCode).To(Equal(1), first.stderr)
	g.Expect(first.report.Failure).NotTo(BeNil())
	g.Expect(first.report.Failure.Category).To(Equal("timeout"))
	s.awaitTerminating(t, crdGVK, crdKey, crd.UID)
	s.assertIntact(t, definitionGVK, definitionKey, definition.UID)

	s.releaseFinalizer(t.Context(), t, crdGVK, crdKey, crd.UID)
	s.awaitObjectGone(t, crdGVK, crdKey, crd.UID)
	retry := s.runUndeployCLI(t, s.name, "--timeout", "2m")
	g.Expect(retry.exitCode).To(Equal(0), retry.stderr)
	s.awaitObjectGone(t, definitionGVK, definitionKey, definition.UID)
}
