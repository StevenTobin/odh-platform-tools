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

package source

import (
	"testing"

	. "github.com/onsi/gomega"
)

// TestSafeDisplayKeepsValidIdentities proves every valid locator form
// keeps its authored spelling as its display identity.
func TestSafeDisplayKeepsValidIdentities(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		locator string
	}{
		{name: "bare local path", locator: "./examples/helm/chart"},
		{name: "local path with special bytes", locator: "module%20name.yaml"},
		{name: "fs absolute", locator: "fs:///work/modules"},
		{name: "fs relative", locator: "fs:./chart"},
		{
			name:    "git locator",
			locator: "git://example.com/team/repo.git?ref=0123456789abcdef0123456789abcdef01234567#module",
		},
		{
			name:    "image locator",
			locator: "image://quay.io/team/module:latest#module",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			g.Expect(SafeDisplay(tc.locator)).To(Equal(tc.locator))
		})
	}
}

// TestSafeDisplayRedactsRejectedLocators proves rejected locators
// never expose credentials or secret query data: an authority-carrying
// URI that parses cleanly is reduced to scheme, host, and path, and
// everything else reports the nonsecret placeholder.
func TestSafeDisplayRedactsRejectedLocators(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		locator  string
		expected string
	}{
		{
			name:     "credentials are replaced by the placeholder",
			locator:  "git://hunter:secret@example.com/team/repo.git?ref=0123456789abcdef0123456789abcdef01234567",
			expected: "<invalid-source-location>",
		},
		{
			name:     "secret query data is dropped",
			locator:  "git://example.com/team/repo.git?ref=not-a-commit&token=secret",
			expected: "git://example.com/team/repo.git",
		},
		{
			name:     "unsupported scheme reduces to scheme host and path",
			locator:  "ssh://example.com/team/repo.git",
			expected: "ssh://example.com/team/repo.git",
		},
		{
			name:     "malformed escapes report the placeholder",
			locator:  "git://example.com/team/re%po.git?ref=0123456789abcdef0123456789abcdef01234567",
			expected: "<invalid-source-location>",
		},
		{
			name:     "blank reports the placeholder",
			locator:  "",
			expected: "<invalid-source-location>",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			display := SafeDisplay(tc.locator)

			g.Expect(display).To(Equal(tc.expected))
			g.Expect(display).NotTo(ContainSubstring("secret"))
			g.Expect(display).NotTo(ContainSubstring("hunter"))
			g.Expect(display).NotTo(ContainSubstring("token"))
		})
	}
}
