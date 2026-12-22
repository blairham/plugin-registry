// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package artifact

import (
	"testing"
	"time"
)

// NoTagWait makes tag retry at once for the rest of the test.
func NoTagWait(t *testing.T) {
	t.Helper()
	old := tagWait
	tagWait = make([]time.Duration, len(old))
	t.Cleanup(func() { tagWait = old })
}
