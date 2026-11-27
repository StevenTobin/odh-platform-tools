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

// SafeDisplay returns a safe display identity for any locator, valid
// or rejected. A locator that parses keeps its authored spelling —
// literal local paths retain their normal display identity — while a
// rejected locator reports the reduced scheme, host, and path when
// redaction can be guaranteed, and the nonsecret placeholder
// otherwise. The result never carries credentials or secret query
// data, so commands and reports can label input identity even for
// input that was refused.
func SafeDisplay(locator string) string {
	reference, err := Parse(locator)
	if err == nil {
		return reference.Display()
	}

	return rejectedDisplay(locator)
}
