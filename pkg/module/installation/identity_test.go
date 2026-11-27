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

package installation

import (
	"errors"
	"testing"

	. "github.com/onsi/gomega"

	"k8s.io/apimachinery/pkg/types"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// testInstallation builds one observed installation view with the
// same defaults a live decode applies.
func testInstallation() Installation {
	definition := testDefinition("feast")
	applyDefaults(&definition)

	return Installation{
		Definition: definition,
		UID:        types.UID("uid-feast"),
		Generation: 3,
		Record:     testRecord(v1alpha1.DeploymentPhaseApplied),
	}
}

// TestBaselineChangeDetection proves baseline comparison detects UID,
// generation, and attempt changes — a same-generation new attempt is
// not the same installation view — while equal views agree.
func TestBaselineChangeDetection(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	observed := testInstallation().Baseline()

	scenarios := []struct {
		name     string
		expected Baseline
		message  string
	}{
		{
			name:     "uid changed",
			expected: Baseline{UID: "uid-other", Generation: 3, AttemptID: "attempt-1"},
			message:  "the definition UID changed",
		},
		{
			name:     "generation changed",
			expected: Baseline{UID: "uid-feast", Generation: 4, AttemptID: "attempt-1"},
			message:  "the definition generation changed from 4 to 3",
		},
		{
			name:     "attempt changed",
			expected: Baseline{UID: "uid-feast", Generation: 3, AttemptID: "attempt-2"},
			message:  "the deployment attempt changed",
		},
		{
			name:     "legacy record appeared",
			expected: Baseline{UID: "uid-feast", Generation: 3, AttemptID: ""},
			message:  "the deployment attempt changed",
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			err := CompareBaselines(scenario.expected, observed)
			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInstallationChanged)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(scenario.message))
		})
	}

	g.Expect(CompareBaselines(observed, testInstallation().Baseline())).To(Succeed())
}
