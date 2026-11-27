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
	stderrors "errors"
)

// ErrInvalidSourceInput identifies a malformed or unsupported source
// location: a blank, unparseable, or credentialed locator, or one
// asking for schemes, query fields, refs, or entry paths outside the
// supported forms. Source input failures map to the usage exit code.
var ErrInvalidSourceInput = stderrors.New(
	"invalid source location",
)

// ErrSourceMetadataMissing identifies a remote source whose required
// provenance metadata is absent, such as an image without git.url or
// git.commit labels. Missing metadata maps to the usage exit code.
var ErrSourceMetadataMissing = stderrors.New(
	"source provenance metadata missing",
)

// ErrSourceAcquisition identifies a failure acquiring remote source
// content — network, transport, or registry and Git retrieval errors
// that are not source input problems. Acquisition failures map to the
// runtime exit code; cancellation and deadline causes stay reachable
// through errors.Is.
var ErrSourceAcquisition = stderrors.New(
	"source acquisition failed",
)
