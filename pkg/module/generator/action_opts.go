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

// Package generator infers module definitions from local Helm or
// Kustomize sources with strict discovery and create-only YAML
// publication.
package generator

import (
	"time"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// Options are the plain per-call inputs of one generate invocation.
// They carry no Cobra command and no environment source: scalar
// emptiness and option-occurrence rules are enforced at the command
// boundary, so the service only rejects structurally missing inputs.
type Options struct {
	// SourceDir selects a literal local directory instead of Source.
	SourceDir string

	// Source selects a local or remote locator instead of SourceDir.
	Source string

	// Resolver supplies acquisition for remote locators.
	Resolver *source.Resolver

	// Name overrides the inferred module name. Empty infers the
	// lowercase CRD kind.
	Name string

	// InstanceName overrides the module instance name recorded in
	// the generated definition. Empty derives the instance name
	// from the module name, mirroring the loader default.
	InstanceName string

	// InitContainer selects the controller init container. It is
	// mandatory whenever the rendered Deployment has init containers.
	InitContainer string

	// RelatedImagesFile optionally names a file of related image names
	// and values to copy into the generated definition.
	RelatedImagesFile string

	// DeployNamespace is the optional render and deployment namespace.
	DeployNamespace string

	// PlatformVersion is the optional deployment platform version.
	PlatformVersion string

	// ValuesFile optionally names a Helm values file. Helm sources
	// only.
	ValuesFile string

	// Output is the destination: empty or "stdout" writes to stdout,
	// any other value is a file path.
	Output string

	// Values holds ordered Helm --set expressions. Helm sources only.
	Values []string

	// Timeout is the overall invocation budget around the whole
	// generation pass. Zero — the omitted default existing zero-value
	// callers use — leaves the caller's context untouched; a positive
	// value becomes one overall deadline that an earlier caller
	// deadline still shortens.
	Timeout time.Duration
}

// validate reports whether the options are usable. A missing source
// directory is an invalid-options failure classified by
// moduleerrors.ErrInvalidGenerateOptions.
func (o Options) validate() error {
	if (o.SourceDir == "") == (o.Source == "") {
		return moduleerrors.New(moduleerrors.ErrInvalidGenerateOptions,
			"invalid generate options: one of SourceDir or Source is required")
	}

	return nil
}
