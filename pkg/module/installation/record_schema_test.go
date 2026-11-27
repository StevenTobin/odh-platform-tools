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

// Package installation_test exercises the deployment-record wire
// contract from the consuming side; the API tree itself stays
// declaration-only.
package installation_test

import (
	"testing"

	jsonv2 "encoding/json/v2"

	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gstruct"

	"github.com/lburgazzoli/gomega-matchers/pkg/matchers/jq"
	"sigs.k8s.io/yaml"

	configcrd "github.com/lburgazzoli/odh-platform-tools/config/crd"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// legacyDefinitionJSON is a complete definition written before
// status.deployment existed: the framework status block carries only
// phase and observedGeneration, and the record member is absent.
const legacyDefinitionJSON = `{
  "apiVersion": "config.opendatahub.io/v1alpha1",
  "kind": "PlatformModuleDefinition",
  "metadata": {"name": "feast"},
  "spec": {
    "instance": {
      "name": "feast",
      "type": {"group": "feast.dev", "version": "v1alpha1", "kind": "Feast"}
    },
    "manifests": {"format": "kustomize"},
    "controller": {
      "deployment": {
        "name": "feast-controller",
        "container": {"name": "manager", "image": "{{FEAST_IMAGE}}"}
      }
    }
  },
  "status": {"phase": "Provisioning", "observedGeneration": 2}
}`

// completeRecordJSON is a current-generation record: two placements
// sorted by namespace/name, one with an init container, and declared
// related images covering a resolved literal, an explicitly empty
// literal, and a null value.
const completeRecordJSON = `{
  "attemptID": "attempt-7f3a",
  "observedGeneration": 4,
  "phase": "Applied",
  "namespace": "odh-feast",
  "platformVersion": "2.20.0",
  "controllers": [
    {
      "namespace": "odh-feast",
      "name": "feast-controller",
      "container": {"name": "manager", "image": "quay.io/example/feast:v1"},
      "initContainer": {"name": "init", "image": "quay.io/example/feast:v1"},
      "relatedImages": [
        {"name": "RELATED_IMAGE_FEAST", "value": "quay.io/example/feast:v1"},
        {"name": "RELATED_IMAGE_EMPTY", "value": ""},
        {"name": "RELATED_IMAGE_MISSING", "value": null}
      ]
    },
    {
      "namespace": "odh-feast-system",
      "name": "feast-controller",
      "container": {"name": "manager", "image": "quay.io/example/feast:v1"}
    }
  ]
}`

// TestLegacyStatusOmitsDeployment proves existing objects decode with
// no deployment record while their framework status survives and the
// spec wire shape is untouched.
func TestLegacyStatusOmitsDeployment(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	var definition v1alpha1.PlatformModuleDefinition
	g.Expect(jsonv2.Unmarshal([]byte(legacyDefinitionJSON), &definition)).To(Succeed())

	g.Expect(definition.Status.Deployment).To(BeNil())
	g.Expect(definition.Status.Phase).To(Equal("Provisioning"))
	g.Expect(definition.Status.ObservedGeneration).To(Equal(int64(2)))
	g.Expect(definition.Name).To(Equal("feast"))
	g.Expect(definition.Spec.Controller.Deployment.Name).To(Equal("feast-controller"))
	g.Expect(definition.Spec.Controller.Deployment.Container.Image).
		To(Equal("{{FEAST_IMAGE}}"))
}

// TestDeploymentRecordRoundTrip proves a complete record survives
// decode, deepcopy, and status re-encoding with every nested list and
// pointer intact, including the nullable versus empty related-image
// distinction.
func TestDeploymentRecordRoundTrip(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	var record v1alpha1.DeploymentRecord
	g.Expect(jsonv2.Unmarshal([]byte(completeRecordJSON), &record)).To(Succeed())

	g.Expect(record.AttemptID).To(Equal("attempt-7f3a"))
	g.Expect(record.ObservedGeneration).To(Equal(int64(4)))
	g.Expect(record.Phase).To(Equal(v1alpha1.DeploymentPhaseApplied))
	g.Expect(record.Namespace).To(Equal("odh-feast"))
	g.Expect(record.PlatformVersion).To(Equal("2.20.0"))
	g.Expect(record.Controllers).To(HaveLen(2))

	first := record.Controllers[0]
	g.Expect(first.Namespace).To(Equal("odh-feast"))
	g.Expect(first.Name).To(Equal("feast-controller"))
	g.Expect(first.Container).To(Equal(v1alpha1.DeploymentContainerImage{
		Name:  "manager",
		Image: "quay.io/example/feast:v1",
	}))
	g.Expect(first.InitContainer).NotTo(BeNil())
	g.Expect(first.InitContainer.Name).To(Equal("init"))
	g.Expect(first.RelatedImages).To(HaveLen(3))

	second := record.Controllers[1]
	g.Expect(second.Namespace).To(Equal("odh-feast-system"))
	g.Expect(second.InitContainer).To(BeNil())
	g.Expect(second.RelatedImages).To(BeEmpty())

	copied := record.DeepCopy()
	copied.Controllers[0].RelatedImages[0].Value = nil
	copied.Controllers[0].InitContainer = nil
	g.Expect(record.Controllers[0].RelatedImages[0].Value).
		To(gstruct.PointTo(Equal("quay.io/example/feast:v1")))
	g.Expect(record.Controllers[0].InitContainer).NotTo(BeNil())

	encoded, err := jsonv2.Marshal(record)
	g.Expect(err).To(Succeed())
	g.Expect(encoded).To(SatisfyAll(
		jq.Match(`.controllers | length == 2`),
		jq.Match(`.controllers[0].relatedImages[2].value == null`),
		jq.Match(`.controllers[0].relatedImages[1].value == ""`),
		jq.Match(`.controllers[1] | has("initContainer") | not`),
	))

	var decoded v1alpha1.DeploymentRecord
	g.Expect(jsonv2.Unmarshal(encoded, &decoded)).To(Succeed())
	g.Expect(&decoded).To(Equal(&record))
}

// TestRelatedImageValueNullability proves the three value states stay
// distinct on the wire: absent and null decode to a nil pointer, while
// an explicitly empty literal decodes to a pointer to an empty string.
func TestRelatedImageValueNullability(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	const document = `{
      "name": "RELATED_IMAGE_PROBE",
      "value": null
    }`

	var nullValue v1alpha1.DeploymentRelatedImage
	g.Expect(jsonv2.Unmarshal([]byte(document), &nullValue)).To(Succeed())
	g.Expect(nullValue.Name).To(Equal("RELATED_IMAGE_PROBE"))
	g.Expect(nullValue.Value).To(BeNil())

	var emptyValue v1alpha1.DeploymentRelatedImage
	g.Expect(jsonv2.Unmarshal(
		[]byte(`{"name": "RELATED_IMAGE_PROBE", "value": ""}`),
		&emptyValue,
	)).To(Succeed())
	g.Expect(emptyValue.Value).To(gstruct.PointTo(Equal("")))

	encoded, err := jsonv2.Marshal(nullValue)
	g.Expect(err).To(Succeed())
	g.Expect(encoded).To(SatisfyAll(
		jq.Match(`.value == null`),
		jq.Match(`.name == "RELATED_IMAGE_PROBE"`),
	))
}

// TestEmbeddedCRDAgreesWithDeploymentRecord proves the generated CRD
// schema matches the record contract: optional status member, phase
// enum, positive generation, map-keyed controller and related-image
// lists, and the nullable value.
func TestEmbeddedCRDAgreesWithDeploymentRecord(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	json, err := yaml.YAMLToJSON(configcrd.PlatformModuleDefinitionYAML)
	g.Expect(err).To(Succeed())

	status := `.spec.versions[0].schema.openAPIV3Schema.properties.status`

	g.Expect(json).To(SatisfyAll(
		jq.Match(status+` | has("required") | not`),
		jq.Match(status+`.properties.deployment.required
            == ["attemptID", "controllers", "namespace", "observedGeneration", "phase", "platformVersion"]`),
		jq.Match(status+`.properties.deployment.properties.phase.enum
            == ["Applying", "Applied", "Failed"]`),
		jq.Match(status+`.properties.deployment.properties.attemptID.minLength == 1`),
		jq.Match(status+`.properties.deployment.properties.observedGeneration.minimum == 1`),
		jq.Match(status+`.properties.deployment.properties.controllers.minItems == 1`),
		jq.Match(status+`.properties.deployment.properties.controllers."x-kubernetes-list-type" == "map"`),
		jq.Match(status+`.properties.deployment.properties.controllers."x-kubernetes-list-map-keys"
            == ["namespace", "name"]`),
		jq.Match(status+`.properties.deployment.properties.controllers.items.properties.relatedImages."x-kubernetes-list-type" == "map"`),
		jq.Match(status+`.properties.deployment.properties.controllers.items.properties.relatedImages."x-kubernetes-list-map-keys" == ["name"]`),
		jq.Match(status+`.properties.deployment.properties.controllers.items.properties.relatedImages.items.properties.value.nullable == true`),
		jq.Match(status+`.properties.deployment.properties.controllers.items.required == ["container", "name", "namespace"]`),
		jq.Match(status+`.properties.deployment.properties.controllers.items.properties.relatedImages | has("required") | not`),
		jq.Match(status+` | has("properties")`),
	))
}
