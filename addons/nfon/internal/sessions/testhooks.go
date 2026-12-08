// SPDX-License-Identifier: MIT
// Hooks for the tests of this add-on (the fake serves TLS with its own certificate, and the pacing must not slow the tests). The add-on itself never calls them.
package sessions

import (
	"context"
	"net/http"
	"time"
)

// SetTransportForTest makes c use tr (the fake's TLS trust) instead of the hardened default.
func SetTransportForTest(c *Client, tr *http.Transport) { c.tr = tr }

// SetSleepForTest replaces the wait between two requests.
func SetSleepForTest(c *Client, f func(context.Context, time.Duration) error) { c.sleep = f }
