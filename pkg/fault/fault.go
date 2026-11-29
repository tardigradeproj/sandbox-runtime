// Copyright 2026 The Tardigrade Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package fault holds error types shared across packages, so callers can
// match them with errors.Is/errors.As regardless of which package
// returned them.
package fault

import "errors"

var ErrNotFound = errors.New("fault: not found")

var ErrAlreadyExists = errors.New("fault: already exists")

var ErrConflict = errors.New("fault: conflict")

var ErrNoFeasibleNode = errors.New("fault: no node satisfies the given affinity")
