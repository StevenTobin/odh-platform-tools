// Package linter runs injected manifest checks and aggregates diagnostics.
package linter

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// Severity classifies the impact of a diagnostic.
type Severity string

const (
	// SeverityError findings fail validation.
	SeverityError Severity = "error"

	// SeverityWarning findings report claims that could not be
	// verified statically; they do not fail validation.
	SeverityWarning Severity = "warning"

	// SeverityInfo findings are informational and never fail.
	SeverityInfo Severity = "info"
)

// Validation checks a definition and rendered resources without mutating them.
// Errors indicate evaluation failure; manifest defects are diagnostics.
type Validation func(
	definition toolApi.PlatformModuleDefinition,
	resources []unstructured.Unstructured,
) ([]Diagnostic, error)

// Diagnostic identifies a finding and its resource location.
type Diagnostic struct {
	ID        string
	Severity  Severity
	GVK       schema.GroupVersionKind
	Namespace string
	Name      string
	Field     string
	Message   string
}

// Path formats the finding's location, or empty if unattached.
func (d Diagnostic) Path() string {
	var path []string

	if !d.GVK.Empty() {
		path = append(path, d.GVK.String())
	}

	for _, part := range []string{d.Namespace, d.Name, d.Field} {
		if part != "" {
			path = append(path, part)
		}
	}

	return strings.Join(path, "/")
}

// String renders the diagnostic as one report line.
func (d Diagnostic) String() string {
	return fmt.Sprintf("%s %s %s: %s", d.Severity, d.ID, d.Path(), d.Message)
}

// Result is the aggregated outcome of one validation run.
type Result struct {
	// Diagnostics are ordered by check ID, identity, field, and message.
	Diagnostics []Diagnostic
}

// SortDiagnostics returns the findings in the ordering every lint
// report uses: check ID, object identity, field, and message. It
// never mutates the input, so prepared-input consumers can sort
// findings they received as data.
func SortDiagnostics(diagnostics []Diagnostic) []Diagnostic {
	ordered := slices.Clone(diagnostics)

	slices.SortStableFunc(ordered, compareDiagnostics)

	return ordered
}

// compareDiagnostics orders two findings by check ID, object
// identity, field, and message.
func compareDiagnostics(x Diagnostic, y Diagnostic) int {
	return cmp.Or(
		cmp.Compare(x.ID, y.ID),
		cmp.Compare(x.GVK.String(), y.GVK.String()),
		cmp.Compare(x.Namespace, y.Namespace),
		cmp.Compare(x.Name, y.Name),
		cmp.Compare(x.Field, y.Field),
		cmp.Compare(x.Message, y.Message),
	)
}

// HasErrors reports whether any diagnostic has error severity.
func (r Result) HasErrors() bool {
	return slices.ContainsFunc(r.Diagnostics, func(d Diagnostic) bool {
		return d.Severity == SeverityError
	})
}

// HasWarnings reports whether any diagnostic has warning severity.
func (r Result) HasWarnings() bool {
	return slices.ContainsFunc(r.Diagnostics, func(d Diagnostic) bool {
		return d.Severity == SeverityWarning
	})
}
