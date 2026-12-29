package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// retryAfter accepts both standard HTTP Retry-After forms; never shorten a
// provider's quota suspension to the local poll interval.
func retryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	const maxDelay = time.Duration(1<<63 - 1)
	const maxSeconds = uint64(maxDelay / time.Second)
	if strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil || n > maxSeconds {
			return maxDelay
		}
		return time.Duration(n) * time.Second
	}
	at, err := http.ParseTime(value)
	if err != nil || !at.After(now) {
		return 0
	}
	return at.Sub(now)
}

// holdQuota runs behind s.mu. Discovery and polling for the same state share
// the provider's hold, rather than independently retrying a limited API.
func (s *pollState) holdQuota(err error) bool {
	var pe *pollError
	if !errors.As(err, &pe) || pe.retryAfter <= 0 {
		return false
	}
	until := time.Now().Add(pe.retryAfter)
	if until.After(s.quotaUntil) {
		s.quotaUntil = until
		s.quotaErr = err
	}
	return true
}
