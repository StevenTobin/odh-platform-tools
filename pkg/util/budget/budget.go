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

// Package budget applies invocation timeouts as one overall context
// deadline shared by the module commands.
package budget

import (
	"context"
	"time"
)

// Start applies a positive timeout as one overall deadline around the
// whole invocation. Zero — the omitted default internal option
// callers already use — leaves the context untouched, and any earlier
// caller deadline always wins, because the derived context expires at
// the earlier of the two.
func Start(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return ctx, func() {}
	}

	return context.WithTimeout(ctx, timeout)
}
