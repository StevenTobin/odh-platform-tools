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

// Package sourceflags registers the --source locator and the inference selections
// applicable to it. Registration only parses and stores values — it
// never fetches files, infers definitions, creates clients, or
// composes command service defaults.
//
// Occurrence violations are recorded, not rejected at parse time:
// pflag wraps every Set failure with the raw flag value, and a
// locator carrying credentials must never leak through a generated
// error. Commands surface the violations through Check before any
// acquisition, and URI syntax is validated by the source resolver through the source parser's safe display path.
package sourceflags

import (
	"strings"

	"github.com/spf13/pflag"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/generator"
)

// nonEmptyValue is a string flag value that records an explicitly
// empty occurrence as a violation; later nonempty occurrences
// overwrite earlier ones, matching ordinary string flags otherwise.
type nonEmptyValue struct {
	value string
	empty bool
}

// String returns the current value.
func (v *nonEmptyValue) String() string { return v.value }

// Set records an empty occurrence and stores every other value.
func (v *nonEmptyValue) Set(value string) error {
	if value == "" {
		v.empty = true

		return nil
	}

	v.value = value

	return nil
}

// Type names the value shape for help output.
func (v *nonEmptyValue) Type() string { return "string" }

// singleValue is a string flag value that keeps its first nonempty
// occurrence and records every later occurrence, empty or not, as a
// violation.
type singleValue struct {
	value    string
	set      bool
	repeated bool
	empty    bool
}

// String returns the current value.
func (v *singleValue) String() string { return v.value }

// Set stores the first nonempty occurrence and records the rest.
func (v *singleValue) Set(value string) error {
	if v.set {
		v.repeated = true

		return nil
	}

	if value == "" {
		v.empty = true

		return nil
	}

	v.value = value
	v.set = true

	return nil
}

// Type names the value shape for help output.
func (v *singleValue) Type() string { return "string" }

// Options holds the parsed generation flag values of one
// execution.
type Options struct {
	source        singleValue
	name          nonEmptyValue
	instanceName  nonEmptyValue
	initContainer nonEmptyValue
	valuesFile    singleValue
	values        []string
}

// Register registers --source and the applicable inference flags on
// the command's flag set, with the generate command's occurrence
// rules: a single nonempty --source and --values-file, nonempty
// last-wins identity selections, and ordered repeatable --values.
// The generate command registers its related-images option separately.
func (o *Options) Register(flags *pflag.FlagSet) {
	flags.Var(&o.source, "source",
		"module source: a local path or a git, image, or fs URI (incompatible with a positional source)")
	flags.Var(&o.name, "name",
		"module name; defaults to the lowercase CRD kind (source mode only)")
	flags.Var(&o.instanceName, "instance-name",
		"module instance name; defaults to the module name (source mode only)")
	flags.Var(&o.initContainer, "init-container",
		"controller init container name; required when the rendered Deployment has init containers (source mode only)")
	flags.Var(&o.valuesFile, "values-file",
		"Helm values file; a single nonempty occurrence (source mode, Helm sources only)")
	flags.StringArrayVar(&o.values, "values", nil,
		"ordered Helm set expression, each preserved verbatim including commas; repeatable (source mode, Helm sources only)")
}

// Check reports the recorded occurrence violations, naming the flags
// but never their values. It must run before any acquisition.
func (o Options) Check() error {
	messages := make([]string, 0, 6)

	for _, violated := range []struct {
		flag      string
		detail    string
		triggered bool
	}{
		{flag: "--source", detail: "may only be given once", triggered: o.source.repeated},
		{flag: "--values-file", detail: "may only be given once", triggered: o.valuesFile.repeated},
		{flag: "--source", detail: "must not be empty", triggered: o.source.empty},
		{flag: "--values-file", detail: "must not be empty", triggered: o.valuesFile.empty},
		{flag: "--name", detail: "must not be empty", triggered: o.name.empty},
		{flag: "--instance-name", detail: "must not be empty", triggered: o.instanceName.empty},
		{flag: "--init-container", detail: "must not be empty", triggered: o.initContainer.empty},
	} {
		if violated.triggered {
			messages = append(messages, violated.flag+" "+violated.detail)
		}
	}

	if len(messages) == 0 {
		return nil
	}

	return moduleerrors.New(moduleerrors.ErrInvalidGenerateOptions,
		"invalid generate options: "+strings.Join(messages, "; "))
}

// Source returns the parsed --source locator, empty when omitted.
func (o Options) Source() string {
	return o.source.value
}

// Input builds the generation request from the parsed flags.
func (o Options) Input() generator.Options {
	return generator.Options{
		Source:        o.source.value,
		Name:          o.name.value,
		InstanceName:  o.instanceName.value,
		InitContainer: o.initContainer.value,
		ValuesFile:    o.valuesFile.value,
		Values:        o.values,
	}
}
