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

package deployer

import (
	"context"
)

// Apply loads, renders, and installs one module under Options.Timeout.
func (r *Deployer) Apply(ctx context.Context) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if err := r.options.Validate(); err != nil {
		return Result{}, err
	}

	invocation := *r
	return invocation.apply(ctx)
}

func (r *Deployer) apply(ctx context.Context) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, r.options.Timeout)
	defer cancel()

	if err := r.load(ctx); err != nil {
		return r.report(StageLoad, err)
	}

	if err := r.render(ctx); err != nil {
		return r.report(StageRender, err)
	}

	if err := r.deploy(ctx); err != nil {
		return r.report(StageDeploy, err)
	}

	// A wait failure retains the completed deployment in the result.
	if r.options.Wait {
		if err := r.waitForRollout(ctx); err != nil {
			return r.reportCompleted(StageDeploy, StageDeploy, err)
		}
	}

	return r.report(StageDeploy, nil)
}

func (r *Deployer) report(attempted Stage, err error) (Result, error) {
	completed := attempted
	if err != nil {
		completed = attempted.preceding()
	}

	return r.reportCompleted(attempted, completed, err)
}

func (r *Deployer) reportCompleted(attempted Stage, completed Stage, err error) (Result, error) {
	return Result{
		Attempted:      attempted,
		Completed:      completed,
		Owner:          r.owner,
		ApplyCompleted: r.applied,
		WaitRequested:  r.options.Wait,
		WaitCompleted:  r.waitCompleted,
		WaitTargets:    r.waitTargets,
	}, err
}
