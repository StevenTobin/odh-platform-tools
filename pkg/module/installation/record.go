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
	"fmt"
	"strings"

	"github.com/blang/semver/v4"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/deployer/images"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// ValidateRecord checks that an installation carries a complete,
// current-generation deployment record whose selectors agree with the
// defaulted live spec, so recorded validation can compare exact
// expectations against live state. A missing, stale, or malformed
// record fails with ErrDeploymentRecordUnavailable and redeploy
// guidance. A null or empty related-image value is a complete record
// of a missing input, not a reason to reject the record; the image
// checks report those failures against the live controller instead.
func ValidateRecord(installation Installation) error {
	name := installation.Definition.Name

	record := installation.Record
	if record == nil {
		return moduleerrors.New(
			moduleerrors.ErrDeploymentRecordUnavailable,
			fmt.Sprintf(
				"definition %q has no deployment record; redeploy the module to record its resolved settings",
				name))
	}

	var problems []string

	if record.AttemptID == "" {
		problems = append(problems, "attemptID is empty")
	}

	if record.Phase != v1alpha1.DeploymentPhaseApplied {
		problems = append(problems, "deployment did not finish applying")
	}

	switch {
	case installation.Generation < 1:
		problems = append(problems, "the live definition generation is not positive")
	case record.ObservedGeneration != installation.Generation:
		problems = append(problems, fmt.Sprintf(
			"the record belongs to generation %d but the live generation is %d; redeploy the module",
			record.ObservedGeneration, installation.Generation))
	}

	if record.Namespace == "" {
		problems = append(problems, "the recorded namespace is empty")
	} else if errs := apivalidation.NameIsDNSLabel(record.Namespace, false); len(errs) > 0 {
		problems = append(problems, fmt.Sprintf(
			"the recorded namespace %q is not a valid namespace name", record.Namespace))
	}

	if version, err := semver.Parse(record.PlatformVersion); err != nil {
		problems = append(problems, fmt.Sprintf(
			"the recorded platform version %q is not a semantic version", record.PlatformVersion))
	} else if version.String() != record.PlatformVersion {
		problems = append(problems, fmt.Sprintf(
			"the recorded platform version %q is not canonical; want %q",
			record.PlatformVersion, version.String()))
	}

	if len(record.Controllers) == 0 {
		problems = append(problems, "no controller placement is recorded")
	}

	problems = append(problems, targetProblems(installation)...)

	if len(problems) > 0 {
		return moduleerrors.New(
			moduleerrors.ErrDeploymentRecordUnavailable,
			fmt.Sprintf(
				"deployment record for definition %q is not usable: %s; redeploy the module to record fresh resolved settings",
				name, strings.Join(problems, "; ")))
	}

	return nil
}

// targetProblems validates every recorded controller placement and its
// agreement with the defaulted live spec.
func targetProblems(installation Installation) []string {
	record := installation.Record
	if record == nil || len(record.Controllers) == 0 {
		return nil
	}

	definition := installation.Definition
	deploymentName := definition.ControllerDeploymentName()
	mainContainer := definition.Spec.Controller.Deployment.Container
	initContainer := definition.Spec.Controller.Deployment.InitContainer

	var problems []string

	seen := make(map[string]bool, len(record.Controllers))

	for i, target := range record.Controllers {
		label := fmt.Sprintf("controller %d", i)
		if target.Name != "" {
			label = fmt.Sprintf("controller %q in namespace %q", target.Name, target.Namespace)
		}

		if target.Namespace == "" {
			problems = append(problems, "the recorded "+label+" has an empty namespace")
		} else if errs := apivalidation.NameIsDNSLabel(target.Namespace, false); len(errs) > 0 {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s has a namespace that is not a valid namespace name", label))
		}

		if target.Name == "" {
			problems = append(problems, fmt.Sprintf(
				"the recorded controller %d has an empty name", i))
		} else if errs := apivalidation.NameIsDNSSubdomain(target.Name, false); len(errs) > 0 {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s has a name that is not a valid object name", label))
		}

		identity := target.Namespace + "/" + target.Name
		if seen[identity] {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s is a duplicate target", label))
		}
		seen[identity] = true

		if target.Name != "" && target.Name != deploymentName {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s does not match the definition's controller Deployment %q",
				label, deploymentName))
		}

		if target.Container.Name == "" {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s has an empty main container name", label))
		} else if mainContainer != nil && target.Container.Name != mainContainer.Name {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s selects main container %q but the definition selects %q",
				label, target.Container.Name, mainContainer.Name))
		}

		if problem := imageProblem(target.Container.Image); problem != "" {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s main container image %s", label, problem))
		}

		switch {
		case initContainer == nil && target.InitContainer != nil:
			problems = append(problems, fmt.Sprintf(
				"the recorded %s records init container %q but the definition selects no init container",
				label, target.InitContainer.Name))
		case initContainer != nil && target.InitContainer == nil:
			problems = append(problems, fmt.Sprintf(
				"the definition selects init container %q but the recorded %s omits it",
				initContainer.Name, label))
		case initContainer != nil:
			if target.InitContainer.Name != initContainer.Name {
				problems = append(problems, fmt.Sprintf(
					"the recorded %s selects init container %q but the definition selects %q",
					label, target.InitContainer.Name, initContainer.Name))
			}

			if problem := imageProblem(target.InitContainer.Image); problem != "" {
				problems = append(problems, fmt.Sprintf(
					"the recorded %s init container image %s", label, problem))
			}
		}

		problems = append(problems, relatedImageProblems(label, target.RelatedImages, definition.Spec.RelatedImages)...)
	}

	return problems
}

// relatedImageProblems checks that one target's recorded related-image
// names are exactly the definition's declared names. Values are not
// judged here: a null or empty value records a missing input that the
// live controller checks report.
func relatedImageProblems(label string, recorded []v1alpha1.DeploymentRelatedImage, declared []string) []string {
	declaredNames := make(map[string]bool, len(declared))
	for _, name := range declared {
		declaredNames[name] = true
	}

	recordedNames := make(map[string]bool, len(recorded))

	var problems []string

	for _, entry := range recorded {
		if entry.Name == "" {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s has a related image with an empty name", label))

			continue
		}

		if recordedNames[entry.Name] {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s records related image %q more than once", label, entry.Name))
		}
		recordedNames[entry.Name] = true

		if !declaredNames[entry.Name] {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s records related image %q but the definition does not declare it",
				label, entry.Name))
		}
	}

	for name := range declaredNames {
		if !recordedNames[name] {
			problems = append(problems, fmt.Sprintf(
				"the recorded %s omits declared related image %q", label, name))
		}
	}

	return problems
}

// imageProblem reports why a recorded image is not a usable effective
// literal, or an empty string when it is.
func imageProblem(image string) string {
	switch {
	case image == "":
		return "is empty"
	case isImageToken(image):
		return fmt.Sprintf("%q is an unresolved image token, not an effective literal", image)
	default:
		return ""
	}
}

// isImageToken reports whether an image is a whole {{SOURCE}} token.
func isImageToken(image string) bool {
	_, token := images.ImageSourceKey(image)

	return token
}
