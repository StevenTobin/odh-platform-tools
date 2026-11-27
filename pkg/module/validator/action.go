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

package validator

import (
	"context"
	"time"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/installation"
)

// Service repeatedly observes a module's live state and evaluates a fresh
// complete cycle until every check passes together, the caller's deadline
// expires, or an execution failure occurs. All operations are reads; the
// caller's context bounds discovery, every read, and the poll loop.
type Service struct {
	discovery DiscoveryFunc
	reader    ObjectReader

	installations *installation.Service

	options ServiceOptions
}

// NewRecordedService constructs the live validator.
func NewRecordedService(discovery DiscoveryFunc, reader ObjectReader, installations *installation.Service, opts ...ServiceOption) *Service {
	options := ServiceOptions{}.preset()

	for _, opt := range opts {
		if opt != nil {
			opt.ApplyTo(&options)
		}
	}

	return &Service{
		discovery:     discovery,
		reader:        reader,
		installations: installations,
		options:       options,
	}
}

// awaitNextCycle waits one poll interval, reporting the caller's
// expired context.
func (s *Service) awaitNextCycle(ctx context.Context) error {
	timer := time.NewTimer(s.options.PollInterval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
