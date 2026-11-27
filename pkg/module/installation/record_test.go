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
	"errors"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// recordInstallation decodes one live installation carrying a record
// derived from the shared fixture, so each scenario mutates its own
// copy.
func recordInstallation() Installation {
	installation := testInstallation()
	installation.Definition = decodeDefaults(installation.Definition)

	return installation
}

// decodeDefaults applies the same defaulting a live decode performs,
// so direct-construction tests exercise the defaulted spec shape.
func decodeDefaults(definition v1alpha1.PlatformModuleDefinition) v1alpha1.PlatformModuleDefinition {
	applyDefaults(&definition)

	return definition
}

// TestValidateRecordAcceptsCompletePhases proves a complete
// current-generation record is usable in every phase: Applying and
// Failed are apply outcomes that live checks judge, not record
// rejections.
func TestValidateRecordAcceptsCompletePhases(t *testing.T) {
	t.Parallel()

	for _, phase := range []v1alpha1.DeploymentPhase{
		v1alpha1.DeploymentPhaseApplying,
		v1alpha1.DeploymentPhaseApplied,
		v1alpha1.DeploymentPhaseFailed,
	} {
		t.Run(string(phase), func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			installation := recordInstallation()
			installation.Record.Phase = phase

			err := ValidateRecord(installation)
			if phase == v1alpha1.DeploymentPhaseApplied {
				g.Expect(err).NotTo(HaveOccurred())
			} else {
				g.Expect(errors.Is(err, moduleerrors.ErrDeploymentRecordUnavailable)).To(BeTrue())
			}
		})
	}
}

// TestValidateRecordAbsent proves a legacy definition without a record
// fails with redeploy guidance, classified as an unavailable record.
func TestValidateRecordAbsent(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordInstallation()
	installation.Record = nil

	err := ValidateRecord(installation)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrDeploymentRecordUnavailable)).To(BeTrue())
	g.Expect(err.Error()).To(SatisfyAll(
		ContainSubstring("has no deployment record"),
		ContainSubstring("redeploy the module"),
	))
}

// TestValidateRecordStaleGeneration proves a record from an earlier
// generation is stale and fails with redeploy guidance.
func TestValidateRecordStaleGeneration(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordInstallation()
	installation.Generation = 4

	err := ValidateRecord(installation)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrDeploymentRecordUnavailable)).To(BeTrue())
	g.Expect(err.Error()).To(SatisfyAll(
		ContainSubstring("belongs to generation 3"),
		ContainSubstring("live generation is 4"),
	))
}

// TestValidateRecordMalformedFields proves structural record problems
// are collected, not panic-level: empty attempt, unknown phase, and a
// non-semantic platform version.
func TestValidateRecordMalformedFields(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordInstallation()
	installation.Record.AttemptID = ""
	installation.Record.Phase = "Succeeded"
	installation.Record.PlatformVersion = "v2.20.0"

	err := ValidateRecord(installation)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrDeploymentRecordUnavailable)).To(BeTrue())
	g.Expect(err.Error()).To(SatisfyAll(
		ContainSubstring("attemptID is empty"),
		ContainSubstring(`deployment did not finish applying`),
		ContainSubstring(`platform version "v2.20.0" is not a semantic version`),
	))
}

// TestValidateRecordNoTargets proves a record without controller
// placements is incomplete.
func TestValidateRecordNoTargets(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordInstallation()
	installation.Record.Controllers = nil

	err := ValidateRecord(installation)
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(ContainSubstring("no controller placement is recorded"))
}

// TestValidateRecordTargetIdentity proves per-target identity
// problems: duplicate placements, invalid names, and disagreement with
// the definition's controller Deployment and main container names.
func TestValidateRecordTargetIdentity(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordInstallation()
	installation.Record.Controllers = append(
		installation.Record.Controllers,
		installation.Record.Controllers[0],
		installation.Record.Controllers[0],
	)
	installation.Record.Controllers[1].Namespace = "Bad_Ns!"
	installation.Record.Controllers[1].Name = "other-controller"
	installation.Record.Controllers[1].Container.Name = "other-manager"
	err := ValidateRecord(installation)
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(SatisfyAll(
		ContainSubstring("is a duplicate target"),
		ContainSubstring("not a valid namespace name"),
		ContainSubstring(`does not match the definition's controller Deployment "feast-controller"`),
		ContainSubstring(`the definition selects "manager"`),
	))
}

// TestValidateRecordImageLiterals proves recorded images must be
// nonempty effective literals: an empty main image, a token main
// image, and a token init image are all rejected.
func TestValidateRecordImageLiterals(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordInstallation()
	installation.Record.Controllers[0].Container.Image = ""
	installation.Record.Controllers[0].InitContainer.Image = "{{FEAST_IMAGE}}"

	err := ValidateRecord(installation)
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(SatisfyAll(
		ContainSubstring("main container image is empty"),
		ContainSubstring(`init container image "{{FEAST_IMAGE}}" is an unresolved image token`),
	))
}

// TestValidateRecordInitAgreement proves init container records match
// the live selection exactly in both directions: a selected init may
// not be omitted, and an unselected init may not be recorded, and an
// unselected init requires no image field.
func TestValidateRecordInitAgreement(t *testing.T) {
	t.Parallel()

	t.Run("selected init omitted", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		installation := recordInstallation()
		installation.Record.Controllers[0].InitContainer = nil

		err := ValidateRecord(installation)
		g.Expect(err).To(HaveOccurred())
		g.Expect(err.Error()).To(ContainSubstring(
			`the definition selects init container "init" but the recorded`))
	})

	t.Run("unselected init recorded", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		installation := recordInstallation()
		installation.Definition.Spec.Controller.Deployment.InitContainer = nil

		err := ValidateRecord(installation)
		g.Expect(err).To(HaveOccurred())
		g.Expect(err.Error()).To(ContainSubstring(
			"but the definition selects no init container"))
	})

	t.Run("unselected init needs no image field", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		installation := recordInstallation()
		installation.Definition.Spec.Controller.Deployment.InitContainer = nil
		installation.Record.Controllers[0].InitContainer = nil

		g.Expect(ValidateRecord(installation)).To(Succeed())
	})

	t.Run("init name mismatch", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		installation := recordInstallation()
		installation.Record.Controllers[0].InitContainer.Name = "other-init"

		err := ValidateRecord(installation)
		g.Expect(err).To(HaveOccurred())
		g.Expect(err.Error()).To(ContainSubstring(
			`selects init container "other-init" but the definition selects "init"`))
	})
}

// TestValidateRecordRelatedNames proves the recorded related-image
// name set must be exactly the declared set: missing, extra, and
// duplicated names are rejected, while null and empty values are
// complete records of missing inputs, not rejections.
func TestValidateRecordRelatedNames(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name     string
		recorded []v1alpha1.DeploymentRelatedImage
		message  []string
	}{
		{
			name: "undeclared and duplicated names",
			recorded: []v1alpha1.DeploymentRelatedImage{
				{Name: "RELATED_IMAGE_OTHER"},
				{Name: "RELATED_IMAGE_FEAST"},
				{Name: "RELATED_IMAGE_FEAST"},
			},
			message: []string{
				"the definition does not declare it",
				`records related image "RELATED_IMAGE_FEAST" more than once`,
			},
		},
		{
			name:     "declared name omitted",
			recorded: []v1alpha1.DeploymentRelatedImage{{Name: "RELATED_IMAGE_OTHER"}},
			message: []string{
				`omits declared related image "RELATED_IMAGE_FEAST"`,
				"the definition does not declare it",
			},
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			installation := recordInstallation()
			installation.Record.Controllers[0].RelatedImages = scenario.recorded

			err := ValidateRecord(installation)
			g.Expect(err).To(HaveOccurred())

			expectations := make([]types.GomegaMatcher, 0, len(scenario.message))
			for _, message := range scenario.message {
				expectations = append(expectations, ContainSubstring(message))
			}

			g.Expect(err.Error()).To(SatisfyAll(expectations...))
		})
	}

	t.Run("missing values are complete records", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		installation := recordInstallation()
		installation.Record.Controllers[0].RelatedImages = []v1alpha1.DeploymentRelatedImage{
			{Name: "RELATED_IMAGE_FEAST"},
		}

		g.Expect(ValidateRecord(installation)).To(Succeed())
	})

	t.Run("empty declared list accepts empty record list", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		installation := recordInstallation()
		installation.Definition.Spec.RelatedImages = nil
		installation.Record.Controllers[0].RelatedImages = nil

		g.Expect(ValidateRecord(installation)).To(Succeed())
	})
}
