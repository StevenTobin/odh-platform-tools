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

package generator

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api"
	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/generator/values"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/linter"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/renderer"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
	utilconfig "github.com/lburgazzoli/odh-platform-tools/pkg/util/config"
)

// Input is the resolved-source request of one inference pass: the
// module source as produced by source resolution, plus the plain
// per-call selections of a generate invocation. It carries no Cobra
// command and no output destination: inference never publishes.
type Input struct {
	// Source is the resolved module source root: a directory-shaped
	// read-only input. Local sources carry their native placement;
	// remote sources carry the acquired tree and its provenance,
	// including the primary image reference when the source was
	// reached through an image.
	Source source.Resolved

	// Resolver acquires self-contained auxiliary locators and resolves
	// paths inside remote trees. Nil degrades to a provider-less
	// resolver: in-tree resolution keeps working and remote
	// acquisition fails closed.
	Resolver *source.Resolver

	// DefinitionDir is the local directory the generated definition
	// resolves relative manifest paths against — the destination's
	// parent for file output, the working directory for stdout. It
	// anchors local sources only; remote sources always author their
	// canonical exact-commit Git locator and ignore it.
	DefinitionDir string

	// Name overrides the inferred module name. Empty infers the
	// lowercase CRD kind.
	Name string

	// InstanceName overrides the module instance name recorded in the
	// generated definition. Empty derives the instance name from the
	// module name, mirroring the loader default.
	InstanceName string

	// InitContainer selects the controller init container. It is
	// mandatory whenever the rendered Deployment has init containers.
	InitContainer string

	// RelatedImagesFile optionally names a related images file — a
	// bare path or a self-contained locator — whose names are copied
	// into the generated definition.
	RelatedImagesFile string

	// ValuesFile optionally names a Helm values file — a bare path or
	// a self-contained locator. Helm sources only.
	ValuesFile string

	// Values holds ordered Helm --set expressions. Helm sources only.
	Values []string

	// Namespace is the render namespace of the invoking deployment.
	// Empty — the portable generation default — leaves namespace
	// handling to the source; a deploying caller sets its resolved
	// namespace so chart objects templated against the release
	// namespace land in the deploy namespace exactly like the local
	// config path's render.
	Namespace string
}

// validate reports whether the input is usable. A sourceless input is
// an invalid-options failure classified by
// moduleerrors.ErrInvalidGenerateOptions.
func (i Input) validate() error {
	if i.Source.Filesystem() == nil {
		return moduleerrors.New(moduleerrors.ErrInvalidGenerateOptions,
			"invalid inference input: Source is required")
	}

	return nil
}

// Inference is the outcome of one successful inference pass: the
// effective definition, the final rendered objects, and the validation
// findings observed on them. Nothing is published and no output
// location is required; consumers decide how findings surface and
// whether, where, and how the document is written.
type Inference struct {
	// Definition is the effective module definition with
	// loader-equivalent defaults applied, carrying the authored
	// manifests placement and the bound controller images.
	Definition toolApi.PlatformModuleDefinition

	// Resources are the objects of the final render.
	Resources []unstructured.Unstructured

	// Diagnostics are the findings of the injected validation boundary
	// on the effective definition and rendered objects, in the
	// boundary's own severity terms. Error findings do not fail the
	// inference; refusing to publish on them is a consumer decision.
	Diagnostics []linter.Diagnostic

	// Source is the resolved module source the inference read.
	Source source.Resolved

	// The remaining fields are the minimal document inputs; Document
	// renders them.
	name          string
	instanceName  string
	moduleType    toolApi.ModuleType
	format        toolApi.Format
	manifestsPath string
	values        map[string]apiextensionsv1.JSON
	relatedImages []string
	selection     controllerSelection
}

// Document builds the minimal wire document of the inference: exactly
// the fields the loader cannot default — identity, manifests,
// applicable values and related images, nondefault controller
// selections, and a nondefault instance name.
func (in *Inference) Document() map[string]any {
	return minimalDocument(in.name, in.instanceName, in.moduleType, in.format,
		in.manifestsPath, in.values, in.relatedImages, in.selection)
}

// Infer renders and infers a module definition from a resolved source
// input without publishing anything. The passes match Run: a bootstrap
// render with the explicit or temporary release name, then a final
// render rechecking module identity, both strict about cardinality,
// GVKs, and container selection.
//
// Remote sources render inside their acquired tree and author their
// canonical exact-commit Git locator as the manifests path, so the
// generated document survives disposal of the in-memory tree. Sources
// reached through an image bind their supplied image reference to the
// effective main controller; the selected init container follows
// whenever its rendered image is omitted or shared with the rendered
// main image. Validation findings are returned as data.
func (a *Action) Infer(ctx context.Context, input Input) (*Inference, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := input.validate(); err != nil {
		return nil, err
	}

	resolver := input.Resolver
	if resolver == nil {
		resolver = source.NewResolver()
	}

	base := input.Source

	format, err := detectBackend(base)
	if err != nil {
		return nil, err
	}

	if err := rejectKustomizeValues(format, input.ValuesFile, input.Values); err != nil {
		return nil, err
	}

	if input.Name != "" {
		if err := validateExplicitName(input.Name, format); err != nil {
			return nil, err
		}
	}

	if input.InstanceName != "" {
		if err := validateInstanceName(input.InstanceName); err != nil {
			return nil, err
		}
	}

	helmValues, err := loadHelmValues(ctx, resolver, base, input.ValuesFile, input.Values)
	if err != nil {
		return nil, err
	}

	relatedImages, err := loadRelatedImageNames(ctx, resolver, base, input.RelatedImagesFile)
	if err != nil {
		return nil, err
	}

	discovery, err := a.bootstrap(ctx, base, resolver, format, helmValues, input.Name, input.Namespace)
	if err != nil {
		if input.Name == "" {
			err = fmt.Errorf("generation bootstrap failed, an explicit name might help: %w", err)
		}

		return nil, err
	}

	name := input.Name
	if name == "" {
		name = inferredName(discovery.moduleType.Kind)

		if err := validateInferredName(name, format); err != nil {
			return nil, err
		}
	}

	// The instance name defaults to the module name, mirroring the
	// loader's default for the published document.
	instanceName := input.InstanceName
	if instanceName == "" {
		instanceName = name
	}

	resources, deployment, err := a.renderFinal(ctx, base, resolver, format, helmValues, name, discovery, input.Namespace)
	if err != nil {
		return nil, err
	}

	selection, err := discoverController(deployment, input.InitContainer, base.Origin().Image())
	if err != nil {
		return nil, err
	}

	manifestsPath, err := authoredPlacement(base, input.DefinitionDir)
	if err != nil {
		return nil, err
	}

	definition := effectiveDefinition(
		name, instanceName, discovery.moduleType, format, manifestsPath, helmValues, relatedImages, selection)

	if err := renderer.CheckReserved(definition, resources); err != nil {
		return nil, err
	}

	diagnostics, err := a.validate(definition, resources)
	if err != nil {
		return nil, err
	}

	return &Inference{
		Definition:    definition,
		Resources:     resources,
		Diagnostics:   diagnostics,
		Source:        base,
		name:          name,
		instanceName:  instanceName,
		moduleType:    discovery.moduleType,
		format:        format,
		manifestsPath: manifestsPath,
		values:        helmValues,
		relatedImages: relatedImages,
		selection:     selection,
	}, nil
}

// bootstrap renders the discovery pass with the explicit or temporary
// release name and infers the module identity from it.
func (a *Action) bootstrap(
	ctx context.Context,
	base source.Resolved,
	resolver *source.Resolver,
	format toolApi.Format,
	helmValues map[string]apiextensionsv1.JSON,
	name string,
	namespace string,
) (moduleDiscovery, error) {
	bootstrapName := name
	if bootstrapName == "" {
		bootstrapName = bootstrapReleaseName
	}

	definition := renderDefinition(bootstrapName, toolApi.ModuleType{}, format, helmValues)

	resources, err := a.renderSource(ctx, definition, base, resolver, namespace)
	if err != nil {
		return moduleDiscovery{}, renderFailure("bootstrap", base, err)
	}

	if err := ctx.Err(); err != nil {
		return moduleDiscovery{}, err
	}

	return discoverModule(resources)
}

// renderFinal renders with the final name and discovered type,
// rechecks cardinalities and CRD identity, and returns the final
// resources with their decoded controller Deployment.
func (a *Action) renderFinal(
	ctx context.Context,
	base source.Resolved,
	resolver *source.Resolver,
	format toolApi.Format,
	helmValues map[string]apiextensionsv1.JSON,
	name string,
	discovery moduleDiscovery,
	namespace string,
) ([]unstructured.Unstructured, *appsv1.Deployment, error) {
	definition := renderDefinition(name, discovery.moduleType, format, helmValues)

	resources, err := a.renderSource(ctx, definition, base, resolver, namespace)
	if err != nil {
		return nil, nil, renderFailure("final", base, err)
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	deployment, err := confirmModule(resources, discovery)
	if err != nil {
		return nil, nil, err
	}

	return resources, deployment, nil
}

// renderSource renders one generation pass against the resolved
// module source. Local sources keep the native definition-file
// anchoring of the local entrypoint — the synthetic definition name
// selects the source root without ever existing — while remote
// sources render inside their acquired tree through the source base,
// which anchors an omitted manifest path at the selected root itself.
func (a *Action) renderSource(
	ctx context.Context,
	definition toolApi.PlatformModuleDefinition,
	base source.Resolved,
	resolver *source.Resolver,
	namespace string,
) ([]unstructured.Unstructured, error) {
	// An explicit namespace reaches the backend exactly like the
	// local config path's render: Helm's release namespace or
	// Kustomize's namespace transform. The empty generation default
	// leaves namespace handling to the source.
	options := []renderer.RenderOption{}
	if namespace != "" {
		options = append(options, renderer.WithNamespace(namespace))
	}

	if base.Origin().Repository() == "" {
		if base.LocalPath() == "" {
			return nil, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
				"a local module source requires its native placement to anchor renders")
		}

		return a.render(ctx, definition,
			filepath.Join(base.LocalPath(), syntheticDefinitionName), options...)
	}

	return a.render(ctx, definition, "",
		append(options,
			renderer.WithSourceBase(base),
			renderer.WithSourceResolver(resolver))...)
}

// renderFailure rewraps a native render error with a sanitized
// stage-and-source message: native renderer messages may quote chart
// templates or supplied values, so the raw cause stays wrapped for
// category and cancellation identity without its text reaching
// wrapper diagnostics. Errors that already carry a public module
// message, such as reserved-resource findings, pass through
// unchanged.
func renderFailure(stage string, base source.Resolved, err error) error {
	var moduleErr *moduleerrors.ModuleError
	if errors.As(err, &moduleErr) {
		return err
	}

	return moduleerrors.New(
		moduleerrors.ErrGenerateRender,
		"the "+stage+" render of "+base.Origin().Display()+" failed; the raw renderer "+
			"error is wrapped, not printed, because it may quote chart or "+
			"values content",
		moduleerrors.WithCause(err),
	)
}

// rejectKustomizeValues fails Helm-only value options on Kustomize
// sources before any render.
func rejectKustomizeValues(format toolApi.Format, valuesFile string, values []string) error {
	if format != toolApi.FormatKustomize {
		return nil
	}

	if valuesFile != "" || len(values) > 0 {
		return moduleerrors.New(
			moduleerrors.ErrInvalidGenerateOptions,
			"Helm values options require a Helm chart source",
		)
	}

	return nil
}

// loadHelmValues loads the optional values file and ordered overrides
// for a Helm source, resolving the authored locator against the
// module source: bare paths follow the source's own anchoring rules
// and self-contained locators acquire their own input. Bare local
// paths keep the local entrypoints' read-failure message and
// category.
func loadHelmValues(
	ctx context.Context,
	resolver *source.Resolver,
	base source.Resolved,
	valuesFile string,
	overrides []string,
) (map[string]apiextensionsv1.JSON, error) {
	if valuesFile == "" {
		return values.Load(nil, "", overrides)
	}

	filesystem, entry, err := resolveAuxiliary(ctx, resolver, base, valuesFile)
	if err != nil {
		return nil, legacyReadFailure(err, base, valuesFile,
			moduleerrors.ErrInvalidDefinition, "read Helm values file ")
	}

	return values.Load(filesystem, entry, overrides)
}

// loadRelatedImageNames copies the related-image names of the
// optional related images file through the existing permissive
// decoder, sorted and deduplicated. Values are never resolved against
// the environment, and the authored locator resolves against the
// module source like every auxiliary input.
func loadRelatedImageNames(
	ctx context.Context,
	resolver *source.Resolver,
	base source.Resolved,
	path string,
) ([]string, error) {
	if path == "" {
		return nil, nil
	}

	filesystem, entry, err := resolveAuxiliary(ctx, resolver, base, path)
	if err != nil {
		return nil, legacyReadFailure(err, base, path,
			moduleerrors.ErrImageSource, "read related images file ")
	}

	var config api.RelatedImagesConfig
	if err := utilconfig.Load(filesystem, entry, &config); err != nil {
		return nil, moduleerrors.New(
			moduleerrors.ErrImageSource,
			"read related images file "+path,
			moduleerrors.WithCause(err),
		)
	}

	names := make([]string, 0, len(config.RelatedImages))
	for _, image := range config.RelatedImages {
		names = append(names, image.Name)
	}

	slices.Sort(names)

	return slices.Compact(names), nil
}

// resolveAuxiliary resolves an auxiliary authored locator — a values
// or related images file — against the module source through source
// resolution: self-contained locators acquire their own input, and
// bare paths select within remote trees or keep operating-system
// semantics for local sources.
func resolveAuxiliary(
	ctx context.Context,
	resolver *source.Resolver,
	base source.Resolved,
	locator string,
) (fs.FS, string, error) {
	resolved, err := resolver.ResolveIn(ctx, base, locator)
	if err != nil {
		return nil, "", err
	}

	return resolved.Filesystem(), resolved.Entry(), nil
}

// legacyReadFailure preserves the local entrypoints' read-failure
// categories and messages for bare local paths — a typo'd values or
// related images file reads as its role, not as a source resolution.
// Remote and self-contained locators keep their source-resolution
// failures untouched.
func legacyReadFailure(
	err error,
	base source.Resolved,
	locator string,
	category error,
	prefix string,
) error {
	if base.Origin().Repository() != "" || source.IsURI(locator) {
		return err
	}

	return moduleerrors.New(category, prefix+locator, moduleerrors.WithCause(err))
}

// authoredPlacement computes the authored manifests path of the
// generated definition: the canonical exact-commit Git locator for
// remote sources — portable across machines and survivable disposal
// of the acquired tree, carrying no credentials — or the placement
// relative to the definition directory for local sources.
func authoredPlacement(base source.Resolved, definitionDir string) (string, error) {
	if base.Origin().Repository() != "" {
		locator, err := base.PortableLocator()
		if err != nil {
			return "", err
		}

		return locator, nil
	}

	return manifestPath(base.LocalPath(), definitionDir), nil
}
