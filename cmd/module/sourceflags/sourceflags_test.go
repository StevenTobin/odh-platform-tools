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

package sourceflags

import (
	"errors"
	"testing"

	"github.com/spf13/pflag"

	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// parse registers the shared flags on a fresh flag set, parses the
// given arguments, and checks the recorded occurrence violations.
func parse(t *testing.T, args ...string) (Options, error) {
	t.Helper()

	options := Options{}

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	options.Register(flags)

	if err := flags.Parse(args); err != nil {
		return options, err
	}

	return options, options.Check()
}

// TestRegisterParsesSharedFlags proves the shared flags parse into an
// effective-input request with their values intact.
func TestRegisterParsesSharedFlags(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	options, err := parse(t,
		"--source", "git://example.com/team/module.git?ref=0123456789abcdef0123456789abcdef01234567#module",
		"--name", "demo",
		"--instance-name", "instance",
		"--init-container", "setup",
		"--values-file", "values.yaml",
		"--values", "a=b",
		"--values", "c=d,e=f",
	)
	g.Expect(err).NotTo(HaveOccurred())

	request := options.Input()

	g.Expect(request.Source).To(Equal(
		"git://example.com/team/module.git?ref=0123456789abcdef0123456789abcdef01234567#module"))
	g.Expect(request.Name).To(Equal("demo"))
	g.Expect(request.InstanceName).To(Equal("instance"))
	g.Expect(request.InitContainer).To(Equal("setup"))
	g.Expect(request.ValuesFile).To(Equal("values.yaml"))

	// Ordered set expressions keep their order and inner commas.
	g.Expect(request.Values).To(Equal([]string{"a=b", "c=d,e=f"}))
}

// TestRegisterOccurrenceRules proves the deterministic occurrence
// rules: a single nonempty --source and --values-file, and nonempty
// identity selections. Violations surface through Check as
// input-options failures naming the flag, never its value.
func TestRegisterOccurrenceRules(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		args   []string
		expect string
	}{
		{
			name:   "second source rejected",
			args:   []string{"--source", "a", "--source", "b"},
			expect: "--source may only be given once",
		},
		{
			name:   "empty source rejected",
			args:   []string{"--source", ""},
			expect: "--source must not be empty",
		},
		{
			name:   "second values file rejected",
			args:   []string{"--values-file", "a.yaml", "--values-file", "b.yaml"},
			expect: "--values-file may only be given once",
		},
		{
			name:   "empty values file rejected",
			args:   []string{"--values-file", ""},
			expect: "--values-file must not be empty",
		},
		{
			name:   "empty name rejected",
			args:   []string{"--name", ""},
			expect: "--name must not be empty",
		},
		{
			name:   "empty instance name rejected",
			args:   []string{"--instance-name", ""},
			expect: "--instance-name must not be empty",
		},
		{
			name:   "empty init container rejected",
			args:   []string{"--init-container", ""},
			expect: "--init-container must not be empty",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := parse(t, tc.args...)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidGenerateOptions)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.expect))
		})
	}
}

// TestRegisterNameLastWins proves identity selections overwrite
// earlier occurrences like ordinary string flags.
func TestRegisterNameLastWins(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	options, err := parse(t, "--name", "first", "--name", "second")
	g.Expect(err).NotTo(HaveOccurred())

	g.Expect(options.Input().Name).To(Equal("second"))
}

// TestRegisterFirstSourceWins proves a repeated --source keeps its
// first occurrence while Check reports the violation.
func TestRegisterFirstSourceWins(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	options := Options{}

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	options.Register(flags)

	g.Expect(flags.Parse([]string{"--source", "first", "--source", "second"})).
		NotTo(HaveOccurred())
	g.Expect(options.Source()).To(Equal("first"))
	g.Expect(options.Check()).To(HaveOccurred())
}

// TestRegisterOmittedFlags proves omitted flags leave their defaults:
// empty strings and no set expressions.
func TestRegisterOmittedFlags(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	options, err := parse(t)
	g.Expect(err).NotTo(HaveOccurred())

	g.Expect(options.Source()).To(BeEmpty())

	request := options.Input()
	g.Expect(request.Name).To(BeEmpty())
	g.Expect(request.InstanceName).To(BeEmpty())
	g.Expect(request.InitContainer).To(BeEmpty())
	g.Expect(request.ValuesFile).To(BeEmpty())
	g.Expect(request.Values).To(BeEmpty())
}

// TestFlagErrorsNeverEchoValues proves neither pflag-generated parse
// errors nor Check violations echo a locator's raw bytes: a URI
// carrying credentials must never leak through flag handling.
func TestFlagErrorsNeverEchoValues(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	secret := "git://user:secret@example.com/team/module.git"

	// A repeated --source parses without any pflag error at all.
	options := Options{}

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	options.Register(flags)

	g.Expect(flags.Parse([]string{"--source", secret, "--source", secret})).
		NotTo(HaveOccurred())

	err := options.Check()

	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).NotTo(ContainSubstring(secret))
	g.Expect(err.Error()).NotTo(ContainSubstring("secret"),
		"the raw locator must not leak through flag violations")
	g.Expect(err.Error()).To(ContainSubstring("--source may only be given once"))
}
