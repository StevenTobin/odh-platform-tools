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

// Package generate provides the module generate command.
package generate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/lburgazzoli/odh-platform-tools/cmd/module/sourceflags"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/generator"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/linter/checks"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/renderer"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source/git"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source/image"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/exit"
)

// Process exit statuses.
const (
	ExitSuccess = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// DefaultTimeout is the overall generation budget unless overridden.
const DefaultTimeout = 5 * time.Minute

// stdoutOutput is the normalized Result.Output of stream results.
const stdoutOutput = "stdout"

// Run is the command's local generation action.
type Run func(ctx context.Context, options generator.Options) (generator.Result, error)

// Action composes local rendering and the default manifest checks,
// and runs one generation pass.
func Action(ctx context.Context, options generator.Options) (generator.Result, error) {
	if options.Resolver == nil {
		options.Resolver = source.NewResolver(source.WithGitTree(git.TreeFunc()), source.WithImageMetadata(image.New().MetadataFunc()))
	}
	action := generator.NewAction(
		renderer.Render,
		checks.Default(),
	)

	result, err := action.Run(ctx, options)
	if err != nil {
		return result, moduleerrors.WrapStage("run the generation pass", err)
	}

	return result, nil
}

// Classified execution failure categories of one generate invocation.
const (
	FailureCancelled      = "cancelled"
	FailureInvalidOptions = "invalid-options"
	FailureSourceInput    = "source-input"
	FailureSourceMetadata = "source-metadata"
	FailureAcquisition    = "acquisition"
	FailureDefinition     = "definition"
	FailureImageFile      = "image-file"
	FailureReserved       = "reserved"
	FailureValidation     = "validation"
	FailureOutput         = "output"
	FailureRender         = "render"
)

// Cancellation identity takes precedence over the input, source, and
// backend categories.
func classify(err error) (string, int) {
	switch {
	case err == nil:
		return "", ExitSuccess
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return FailureCancelled, ExitFailure
	case errors.Is(err, moduleerrors.ErrInvalidGenerateOptions):
		return FailureInvalidOptions, ExitUsage
	case errors.Is(err, moduleerrors.ErrInvalidSourceInput):
		return FailureSourceInput, ExitUsage
	case errors.Is(err, moduleerrors.ErrSourceMetadataMissing):
		return FailureSourceMetadata, ExitUsage
	case errors.Is(err, moduleerrors.ErrSourceAcquisition):
		return FailureAcquisition, ExitFailure
	case errors.Is(err, moduleerrors.ErrInvalidDefinition):
		return FailureDefinition, ExitUsage
	case errors.Is(err, moduleerrors.ErrImageSource):
		return FailureImageFile, ExitUsage
	case errors.Is(err, moduleerrors.ErrReservedResource):
		return FailureReserved, ExitFailure
	case errors.Is(err, moduleerrors.ErrGenerateValidation):
		return FailureValidation, ExitFailure
	case errors.Is(err, moduleerrors.ErrGenerateOutput):
		return FailureOutput, ExitFailure
	case errors.Is(err, moduleerrors.ErrGenerateRender):
		return FailureRender, ExitFailure
	default:
		return FailureRender, ExitFailure
	}
}

// generateOptions holds the parsed `module generate` flag values of
// one execution.
type generateOptions struct {
	sources           sourceflags.Options
	relatedImagesFile string
	deployNamespace   string
	platformVersion   string
	output            nonEmptyValue
	timeout           time.Duration
}

// NewGenerateCommand binds flags to the supplied actions and writes
// their result.
func NewGenerateCommand(run Run) *cobra.Command {
	options := generateOptions{
		timeout: DefaultTimeout,
	}

	command := &cobra.Command{
		Use:   "generate [SOURCE_DIR]",
		Short: "Infer one module definition from local or remote manifests",
		Long: "Renders the Helm chart or Kustomize tree at SOURCE_DIR — " +
			"or at the module source named by --source: a local path " +
			"or a git, image, or fs URI — offline and infers a minimal " +
			"PlatformModuleDefinition from the rendered objects. " +
			"Exactly one source form is accepted: the positional " +
			"directory or --source, never both. " +
			"Discovery is strict: the source must render exactly one " +
			"CustomResourceDefinition with a single served storage " +
			"version and exactly one Deployment; the module name " +
			"defaults to the lowercase CRD kind, and the instance " +
			"name to the module name. The controller main " +
			"container is the unique manager, or the only container; " +
			"an explicit --init-container is mandatory whenever the " +
			"Deployment has init containers. The generated definition " +
			"is validated with the same checks as module lint before " +
			"any output, all under one overall --timeout budget. " +
			"Output defaults to stdout; a file path is " +
			"created once with 0600 permissions and never " +
			"overwritten. Exits 0 on success, 1 on render, " +
			"validation, output, acquisition, or cancellation " +
			"failures, and 2 on usage, definition, image-file, or " +
			"source input errors.",
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(command *cobra.Command, args []string) error {
			return options.execute(command, run, args)
		},
	}

	flags := command.Flags()
	options.sources.Register(flags)
	flags.StringVar(&options.relatedImagesFile, "related-images-file", "",
		"YAML file of related image names and values to copy into the definition")
	flags.StringVar(&options.deployNamespace, "deploy-namespace", "",
		"namespace for rendering and subsequent deployment")
	flags.StringVar(&options.platformVersion, "platform-version", "",
		"platform version to save for deployment")
	flags.Var(&options.output, "output",
		"destination: stdout (default) or a file path created once with 0600 permissions")
	flags.DurationVar(&options.timeout, "timeout", DefaultTimeout,
		"overall invocation budget, including acquisition, inference, and publication; positive, and shortened by any earlier caller deadline")

	return command
}

func (o generateOptions) execute(
	command *cobra.Command,
	run Run,
	args []string,
) error {
	// Flag-level input is validated before any acquisition, without
	// echoing flag values: occurrence violations name their flag only.
	if err := o.sources.Check(); err != nil {
		return err
	}

	if o.timeout <= 0 {
		return moduleerrors.New(
			moduleerrors.ErrInvalidGenerateOptions,
			fmt.Sprintf("invalid generate options: --timeout must be positive, got %s", o.timeout),
		)
	}

	positional := ""
	hasPositional := len(args) == 1
	if hasPositional {
		positional = args[0]
	}

	locator := o.sources.Source()

	identity := positional
	request := o.sources.Input()
	request.RelatedImagesFile = o.relatedImagesFile
	request.DeployNamespace = o.deployNamespace
	request.PlatformVersion = o.platformVersion
	request.Output = o.output.value
	request.Timeout = o.timeout
	if locator != "" {
		identity = source.SafeDisplay(locator)
	}
	if hasPositional {
		request.SourceDir = positional
	}
	if hasPositional == (locator != "") {
		return moduleerrors.New(moduleerrors.ErrInvalidGenerateOptions, "pass one positional source directory or --source")
	}
	result, err := run(command.Context(), request)

	if err != nil {
		category, code := classify(err)

		if _, writeErr := fmt.Fprintf(command.ErrOrStderr(), "module generate %s: %s: %s\n",
			identity, category, err); writeErr != nil {
			return &exit.Error{
				Code: ExitFailure,
				Err:  errors.Join(err, fmt.Errorf("write failure summary: %w", writeErr)),
			}
		}

		return &exit.Error{Code: code, Err: err}
	}

	// File results are already published; only stdout results write
	// here, and a file success produces no stdout.
	if result.Output == stdoutOutput {
		// Cancellation between the service return and the first
		// stdout write still prevents output.
		if err := command.Context().Err(); err != nil {
			return &exit.Error{Code: ExitFailure, Err: err}
		}

		written, err := command.OutOrStdout().Write(result.YAML)
		if err != nil {
			return &exit.Error{
				Code: ExitFailure,
				Err:  fmt.Errorf("write generated definition: %w", err),
			}
		}

		if written != len(result.YAML) {
			return &exit.Error{
				Code: ExitFailure,
				Err: fmt.Errorf("write generated definition: short write of %d of %d bytes",
					written, len(result.YAML)),
			}
		}
	}

	return nil
}
