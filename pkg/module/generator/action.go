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
	"strings"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/linter"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/budget"
)

// publishFunc installs the encoded document at the destination. The
// production implementation stages and links; tests may substitute.
type publishFunc func(
	ctx context.Context,
	dest string,
	data []byte,
) error

// Action renders, infers, validates, and emits module definitions. It
// holds no per-call state; concurrent use requires concurrency-safe
// dependencies.
type Action struct {
	render   linter.ManifestRender
	validate linter.Validation
	publish  publishFunc
}

// NewAction supplies the rendering and validation function
// boundaries, following linter.NewAction.
func NewAction(
	render linter.ManifestRender,
	validate linter.Validation,
) *Action {
	return &Action{
		render:   render,
		validate: validate,
		publish:  publishFile,
	}
}

// Result is the outcome of one successful generation run.
type Result struct {
	// YAML is the complete generated document.
	YAML []byte

	// Output is outputStdout or the absolute destination path. A file
	// result means the document is already published.
	Output string
}

// Run infers a module definition from a local or remote source and either
// returns its YAML for stdout or publishes it create-only. A
// successful file result is final: cancellation after the commit
// point does not turn it into a failure.
func (a *Action) Run(ctx context.Context, options Options) (Result, error) {
	ctx, cancel := budget.Start(ctx, options.Timeout)
	defer cancel()

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if err := options.validate(); err != nil {
		return Result{}, err
	}

	locator := options.Source
	if options.SourceDir != "" {
		var err error
		locator, err = resolveSourceDir(options.SourceDir)
		if err != nil {
			return Result{}, err
		}
	}
	resolver := options.Resolver
	if resolver == nil {
		resolver = source.NewResolver()
	}
	base, err := resolver.Resolve(ctx, locator)
	if err != nil {
		return Result{}, err
	}

	format, err := detectBackend(base)
	if err != nil {
		return Result{}, err
	}

	if err := rejectKustomizeValues(format, options.ValuesFile, options.Values); err != nil {
		return Result{}, err
	}

	if options.Name != "" {
		if err := validateExplicitName(options.Name, format); err != nil {
			return Result{}, err
		}
	}

	if options.InstanceName != "" {
		if err := validateInstanceName(options.InstanceName); err != nil {
			return Result{}, err
		}
	}

	output, err := resolveOutput(options.Output)
	if err != nil {
		return Result{}, err
	}

	definitionDir, err := output.definitionDir()
	if err != nil {
		return Result{}, moduleerrors.New(
			moduleerrors.ErrGenerateOutput,
			"resolve the generated definition directory",
			moduleerrors.WithCause(err),
		)
	}

	if output.file {
		if err := ensureDestinationParent(output.path); err != nil {
			return Result{}, err
		}

		if format == toolApi.FormatHelm && base.LocalPath() != "" {
			if err := guardChartDestination(base.LocalPath(), output.path); err != nil {
				return Result{}, err
			}
		}
	}

	inference, err := a.Infer(ctx, Input{
		Source:            base,
		Resolver:          resolver,
		DefinitionDir:     definitionDir,
		Name:              options.Name,
		InstanceName:      options.InstanceName,
		InitContainer:     options.InitContainer,
		RelatedImagesFile: options.RelatedImagesFile,
		Namespace:         options.DeployNamespace,
		PlatformVersion:   options.PlatformVersion,
		ValuesFile:        options.ValuesFile,
		Values:            options.Values,
	})
	if err != nil {
		return Result{}, err
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	return a.emit(ctx, inference, output)
}

// emit gates the inference's findings, encodes its minimal document,
// and installs it at the resolved destination. It is the publication
// tail of generation.
func (a *Action) emit(ctx context.Context, inference *Inference, output outputPath) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if findings := errorFindings(inference.Diagnostics); len(findings) > 0 {
		return Result{}, moduleerrors.New(
			moduleerrors.ErrGenerateValidation,
			"generated definition failed validation: "+findings,
		)
	}

	document, err := encodeDocument(inference.Document())
	if err != nil {
		return Result{}, err
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if !output.file {
		return Result{YAML: document, Output: outputStdout}, nil
	}

	if err := a.publish(ctx, output.path, document); err != nil {
		return Result{}, err
	}

	return Result{YAML: document, Output: output.path}, nil
}

// errorFindings joins the error-severity diagnostic strings.
func errorFindings(diagnostics []linter.Diagnostic) string {
	messages := make([]string, 0, len(diagnostics))

	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == linter.SeverityError {
			messages = append(messages, diagnostic.String())
		}
	}

	return strings.Join(messages, "; ")
}
