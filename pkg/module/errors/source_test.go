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

package errors

import (
	"context"
	"errors"
	"testing"

	. "github.com/onsi/gomega"
)

// sourceCategories lists the source-domain category sentinels, in the
// order they are declared in source.go.
var sourceCategories = []error{
	ErrInvalidSourceInput,
	ErrSourceMetadataMissing,
	ErrSourceAcquisition,
}

// TestSourceCategoryIdentity proves each source category, wrapped over
// an unclassified cause, matches only its own sentinel and none of the
// other central categories.
func TestSourceCategoryIdentity(t *testing.T) {
	t.Parallel()

	for _, category := range sourceCategories {
		t.Run(category.Error(), func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			err := New(category, "public message", WithCause(errors.New("cause")))

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, category)).To(BeTrue())
			for _, other := range append(append([]error{}, allCategories...), sourceCategories...) {
				if other != category {
					g.Expect(errors.Is(err, other)).To(BeFalse(),
						"category %q must not match %q", category, other)
				}
			}
		})
	}
}

// TestSourceCategoriesSeparateInputFromAcquisition proves the two exit
// identities stay distinct: a source input failure never matches the
// acquisition sentinel and vice versa, so consumers map exit codes by
// category identity rather than message text.
func TestSourceCategoriesSeparateInputFromAcquisition(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	input := New(ErrInvalidSourceInput, "invalid source location <invalid-source-location>")
	acquisition := New(ErrSourceAcquisition, "fetching the source tree failed")

	g.Expect(errors.Is(input, ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(errors.Is(input, ErrSourceAcquisition)).To(BeFalse())
	g.Expect(errors.Is(acquisition, ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(acquisition, ErrInvalidSourceInput)).To(BeFalse())
}

// TestSourceCategoriesPreserveCancellation proves the source categories
// keep a cancellation or deadline cause reachable: classification is
// checked before cancellation identity, but never discards it.
func TestSourceCategoriesPreserveCancellation(t *testing.T) {
	t.Parallel()

	for _, category := range sourceCategories {
		t.Run(category.Error(), func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			err := New(category, "source stage failed",
				WithCause(context.Canceled))

			g.Expect(errors.Is(err, category)).To(BeTrue())
			g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
			g.Expect(err.Error()).To(Equal("source stage failed"))
		})
	}
}

// TestSourceMetadataMissingCarriesNoLabelValues proves the
// missing-metadata message names the absent labels without echoing the
// values that were supplied.
func TestSourceMetadataMissingCarriesNoLabelValues(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	err := New(ErrSourceMetadataMissing,
		"image provenance metadata is missing: git.url and git.commit labels must both carry a value",
		WithCause(errors.New("git.commit=")))

	g.Expect(err.Error()).To(ContainSubstring("git.commit"))
	g.Expect(err.Error()).NotTo(ContainSubstring("git.commit="))
}
