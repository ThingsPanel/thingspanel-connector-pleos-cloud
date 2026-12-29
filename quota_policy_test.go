package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type quotaTransport func(*http.Request) (*http.Response, error)

func (f quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSharedQuotaBetweenDiscoveryAndPoll(t *testing.T) {
	cfg, err := parseConfig(voucher("kia"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, first := range []string{"discovery", "poll"} {
		t.Run(first, func(t *testing.T) {
			calls := 0
			transport := quotaTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{time.Now().Add(48 * time.Hour).UTC().Format(http.TimeFormat)}}, Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			s := &pollState{client: &http.Client{Transport: transport}}
			if first == "discovery" {
				s.samples = []sample{{ID: cfg.StaticDeviceID, Values: map[string]any{"battery_soc": 15}}}
				if _, err = s.discover(ctx, cfg); err == nil {
					t.Fatal("quota refusal lost")
				}
				vals, _, pollErr := s.samplesDue(ctx, cfg)
				if pollErr == nil || len(vals) != 0 {
					t.Fatal("poll bypassed quota or served stale sample")
				}
			} else {
				if _, _, err = s.samplesDue(ctx, cfg); err == nil {
					t.Fatal("quota refusal lost")
				}
				if _, err = s.discover(ctx, cfg); err == nil {
					t.Fatal("discovery bypassed quota")
				}
			}
			if calls != 1 || time.Until(s.quotaUntil) < 47*time.Hour {
				t.Fatal("shared hold shortened or duplicate provider calls")
			}
		})
	}
}

func TestHTTPPermissionWithoutJSON(t *testing.T) {
	c, _ := parseConfig(voucher("kia"))
	for _, status := range []int{401, 403} {
		cl := &http.Client{Transport: quotaTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("plain denial"))}, nil
		})}
		var out any
		err := request(context.Background(), c, cl, "/v1/vehicles/consent", "fixture", nil, &out)
		if status == 401 && !errors.Is(err, errAuth) || status == 403 && !errors.Is(err, errPermission) {
			t.Fatal("http-level denial ignored")
		}
	}
}
