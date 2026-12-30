//
// Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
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
//

package connector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"ragflow/internal/common"
)

const (
	// sitemapRateLimitRetries is how often one URL is requested again after the
	// website answers that it limits requests (429, or 503 with Retry-After).
	sitemapRateLimitRetries = 5
	// sitemapErrorRetries is how often one URL is requested again after a
	// temporary server error or a network error.
	sitemapErrorRetries = 2
	// sitemapMaxRetryWait is the longest accepted wait. A website that asks for
	// more is not requested again in this sync.
	sitemapMaxRetryWait     = 5 * time.Minute
	sitemapRateLimitBackoff = 15 * time.Second
	sitemapErrorBackoff     = 2 * time.Second

	maxSitemapReportedFailures = 10
)

// sitemapSleep waits, or returns early when ctx ends. Tests replace it.
var sitemapSleep = func(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// errSitemapNetwork marks a connection or read error, which can be temporary.
var errSitemapNetwork = errors.New("network error")

// sitemapHTTPError is an HTTP error status from the website.
type sitemapHTTPError struct {
	status     int
	retryAfter time.Duration // 0 when the website did not state it
}

func (e *sitemapHTTPError) Error() string {
	return fmt.Sprintf("remote URL returned HTTP %d", e.status)
}

func sitemapHTTPStatus(err error) int {
	var httpErr *sitemapHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status
	}
	return 0
}

// isSitemapRateLimited reports whether the website refused a request because
// there were too many.
func isSitemapRateLimited(err error) bool {
	return sitemapHTTPStatus(err) == http.StatusTooManyRequests
}

// isSitemapPageGone reports whether the website states that the page does not exist.
func isSitemapPageGone(err error) bool {
	status := sitemapHTTPStatus(err)
	return status == http.StatusNotFound || status == http.StatusGone
}

// fetchRemote downloads rawURL and requests it again after a temporary failure.
// It waits as long as the website asks for in Retry-After. An answer such as 403
// or 404 is final.
func (c *SitemapConnector) fetchRemote(ctx context.Context, rawURL string) ([]byte, string, error) {
	for attempt := 0; ; attempt++ {
		body, contentType, err := c.fetchRemoteOnce(ctx, rawURL)
		if err == nil {
			return body, contentType, nil
		}
		wait, retry := sitemapRetryWait(err, attempt)
		if !retry || ctx.Err() != nil {
			return nil, "", err
		}
		common.Info("sitemap: request failed, waiting before the next attempt",
			zap.String("url", rawURL), zap.Duration("wait", wait), zap.Error(err))
		if sleepErr := sitemapSleep(ctx, wait); sleepErr != nil {
			return nil, "", fmt.Errorf("%w (while waiting after: %w)", sleepErr, err)
		}
	}
}

// sitemapRetryWait returns the wait before the next request, and whether there
// must be one. attempt counts the retries already made.
func sitemapRetryWait(err error, attempt int) (time.Duration, bool) {
	var httpErr *sitemapHTTPError
	if !errors.As(err, &httpErr) {
		return sitemapErrorBackoff << attempt, attempt < sitemapErrorRetries && errors.Is(err, errSitemapNetwork)
	}
	limited := httpErr.status == http.StatusTooManyRequests ||
		(httpErr.status == http.StatusServiceUnavailable && httpErr.retryAfter > 0)
	switch {
	case limited:
		wait := httpErr.retryAfter
		if wait <= 0 {
			wait = min(sitemapRateLimitBackoff<<attempt, sitemapMaxRetryWait)
		}
		return wait, attempt < sitemapRateLimitRetries && wait <= sitemapMaxRetryWait
	case httpErr.status == http.StatusRequestTimeout || httpErr.status >= 500:
		return sitemapErrorBackoff << attempt, attempt < sitemapErrorRetries
	default:
		return 0, false
	}
}

// parseSitemapRetryAfter reads a Retry-After value: seconds or an HTTP date. One
// second is added, because the values are rounded to whole seconds.
func parseSitemapRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 && seconds < 1<<30 {
		return time.Duration(seconds+1) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(at.Sub(now), 0) + time.Second
	}
	return 0
}
