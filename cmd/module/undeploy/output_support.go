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

package undeploy

import "fmt"

// Report output formats.
const (
	FormatText = "text"
	FormatJSON = "json"
)

// outputFormat is the --output flag value. Set rejects every value
// outside the two supported formats at flag-parse time.
type outputFormat string

// String returns the current format.
func (f *outputFormat) String() string { return string(*f) }

// Set validates and stores one output format.
func (f *outputFormat) Set(value string) error {
	switch value {
	case FormatText, FormatJSON:
		*f = outputFormat(value)

		return nil
	default:
		return fmt.Errorf("output must be %q or %q", FormatText, FormatJSON)
	}
}

// Type names the flag kind for help output.
func (f *outputFormat) Type() string { return "format" }
