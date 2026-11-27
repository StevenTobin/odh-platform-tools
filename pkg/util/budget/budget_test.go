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

package budget

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

// TestStartOmitsZeroTimeout proves a zero timeout — the omitted
// default of existing zero-value internal option callers — forwards
// the caller's context untouched, without a new deadline.
func TestStartOmitsZeroTimeout(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	ctx := t.Context()

	derived, cancel := Start(ctx, 0)
	defer cancel()

	g.Expect(derived).To(BeIdenticalTo(ctx))
	_, hasDeadline := derived.Deadline()
	g.Expect(hasDeadline).To(BeFalse())
}

// TestStartOmitsNegativeTimeout proves a negative timeout is treated
// as omitted, not as a new invalid-options failure.
func TestStartOmitsNegativeTimeout(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	derived, cancel := Start(t.Context(), -time.Second)
	defer cancel()

	_, hasDeadline := derived.Deadline()
	g.Expect(hasDeadline).To(BeFalse())
}

// TestStartAppliesPositiveTimeout proves a positive timeout becomes
// one overall deadline.
func TestStartAppliesPositiveTimeout(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	derived, cancel := Start(t.Context(), 5*time.Minute)
	defer cancel()

	deadline, hasDeadline := derived.Deadline()
	g.Expect(hasDeadline).To(BeTrue())
	g.Expect(time.Until(deadline)).To(BeNumerically("<=", 5*time.Minute))
	g.Expect(time.Until(deadline)).To(BeNumerically(">", 4*time.Minute))
}

// TestStartEarlierDeadlineWins proves an earlier caller deadline is
// never extended by a longer budget.
func TestStartEarlierDeadlineWins(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	earlier, cancelEarlier := context.WithTimeout(t.Context(), time.Second)
	defer cancelEarlier()

	original, _ := earlier.Deadline()

	derived, cancel := Start(earlier, time.Hour)
	defer cancel()

	deadline, hasDeadline := derived.Deadline()
	g.Expect(hasDeadline).To(BeTrue())
	g.Expect(deadline).To(Equal(original))
}
