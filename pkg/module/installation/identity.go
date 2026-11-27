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
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// Baseline pins the installation view one operation observed: the
// definition UID and generation plus the deployment record's attempt.
// Readers re-reading a definition compare baselines so a changed UID,
// generation, or attempt never yields a result against a mixed
// baseline.
type Baseline struct {
	// UID is the live definition's UID.
	UID types.UID

	// Generation is the live definition's metadata.generation.
	Generation int64

	// AttemptID is the recorded deployment attempt; empty when the
	// definition carries no record.
	AttemptID string
}

// Baseline captures the installation's observed identity.
func (i Installation) Baseline() Baseline {
	baseline := Baseline{
		UID:        i.UID,
		Generation: i.Generation,
	}

	if i.Record != nil {
		baseline.AttemptID = i.Record.AttemptID
	}

	return baseline
}

// CompareBaselines reports whether two installation views agree. A
// changed UID, generation, or attempt — including a same-generation
// new attempt — fails with ErrInstallationChanged naming the changed
// fields.
func CompareBaselines(expected, observed Baseline) error {
	var changes []string

	if expected.UID != observed.UID {
		changes = append(changes, "the definition UID changed")
	}

	if expected.Generation != observed.Generation {
		changes = append(changes, fmt.Sprintf(
			"the definition generation changed from %d to %d",
			expected.Generation, observed.Generation))
	}

	if expected.AttemptID != observed.AttemptID {
		changes = append(changes, "the deployment attempt changed")
	}

	if len(changes) == 0 {
		return nil
	}

	return moduleerrors.New(
		moduleerrors.ErrInstallationChanged,
		fmt.Sprintf("module installation changed while it was being observed: %s",
			strings.Join(changes, "; ")))
}
