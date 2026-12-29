package main

import (
	"context"
	"encoding/json"
	"fmt"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fakeVIN = "TEST111111111TEST"

type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.pleos.ai" || req.URL.Scheme != "https" {
		return nil, fmt.Errorf("unexpected external request")
	}
	q := req.Clone(req.Context())
	u := *req.URL
	u.Scheme = r.target.Scheme
	u.Host = r.target.Host
	q.URL = &u
	q.Host = r.target.Host
	return r.base.RoundTrip(q)
}

type fixture struct {
	server                        *httptest.Server
	client                        *http.Client
	tokens, reads, lists          atomic.Int32
	revoke, expired, stale, limit atomic.Bool
	brand                         string
}

func voucher(brand string) map[string]any {
	return map[string]any{"brand": brand, "client_id": "fake-owner-id-" + brand, "client_secret": "fake-secret-" + brand, "vin": fakeVIN, "owner_personal_use": true, "interval_seconds": 900}
}
func ownerForTest(brand string) ownerConfig {
	c, _ := parseConfig(voucher(brand))
	return ownerConfig{cfg: c, tenant: "fixture-tenant", reference: strings.Repeat("a", 64)}
}
func publicVoucher() map[string]any {
	return map[string]any{"owner_reference": strings.Repeat("a", 64), "owner_personal_use": true}
}
func fixtureServer(t *testing.T, brand string) *fixture {
	t.Helper()
	f := &fixture{brand: brand}
	success := func(w http.ResponseWriter, data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "meta": map[string]any{"code": 200, "success": "true"}})
	}
	fail := func(w http.ResponseWriter, httpCode int, code string) {
		w.WriteHeader(httpCode)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": "synthetic"}})
	}
	f.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Brand") != brand {
			t.Errorf("wrong brand")
			fail(w, 400, "403")
			return
		}
		if r.URL.Path == "/v1/auth/personal-token" {
			var x map[string]string
			_ = json.NewDecoder(r.Body).Decode(&x)
			if r.Method != "POST" || x["clientId"] != "fake-owner-id-"+brand || x["clientSecret"] != "fake-secret-"+brand || r.Header.Get("Authorization") != "" {
				t.Errorf("invalid owner auth")
				fail(w, 400, "401")
				return
			}
			n := f.tokens.Add(1)
			success(w, map[string]any{"accessToken": fmt.Sprintf("fake-token-%d", n)})
			return
		}
		if r.Method != "GET" {
			t.Errorf("non-read request")
			fail(w, 400, "403")
			return
		}
		if r.Header.Get("Authorization") != fmt.Sprintf("Bearer fake-token-%d", f.tokens.Load()) {
			t.Errorf("bad bearer")
			fail(w, 400, "4011")
			return
		}
		if f.expired.Swap(false) {
			fail(w, 400, "4011")
			return
		}
		if f.limit.Load() {
			w.Header().Set("Retry-After", "1200")
			fail(w, 429, "rate")
			return
		}
		if r.URL.Path == "/v1/vehicles/consent" {
			f.lists.Add(1)
			list := []map[string]string{}
			if !f.revoke.Load() {
				list = append(list, map[string]string{"vin": fakeVIN})
			}
			success(w, map[string]any{"vehicles": list})
			return
		}
		f.reads.Add(1)
		stamp := time.Now().UTC()
		if f.stale.Load() {
			stamp = stamp.Add(-48 * time.Hour)
		}
		base := "/v1/vehicles/" + fakeVIN
		switch r.URL.Path {
		case base + "/batteries":
			success(w, map[string]any{"charge": map[string]any{"plugin": "disconnected", "charging": false, "stateOfCharge": 0, "remainTime": 0}, "timestamp": stamp.Format(time.RFC3339)})
		case base + "/powertrains":
			success(w, map[string]any{"distanceToEmpties": []map[string]string{{"type": "EV", "value": "100", "unit": "miles"}}, "timestamp": stamp.Format(time.RFC3339)})
		case base + "/driving":
			success(w, map[string]any{"odometer": map[string]any{"value": 0, "unit": "km"}, "timestamp": stamp.Format(time.RFC3339)})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			fail(w, 400, "403")
		}
	}))
	t.Cleanup(f.server.Close)
	u, _ := url.Parse(f.server.URL)
	c := f.server.Client()
	f.client = &http.Client{Transport: rewriteTransport{u, c.Transport}, Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	return f
}
func TestBrandMockLifecycle(t *testing.T) {
	for _, brand := range []string{"hyundai", "kia", "genesis"} {
		t.Run(brand, func(t *testing.T) {
			f := fixtureServer(t, brand)
			v := voucher(brand)
			c, e := parseConfig(v)
			if e != nil {
				t.Fatal(e)
			}
			h := newHandler(sdk.ConnectorInfo{}, ownerForTest(brand))
			h.states[groupKey(c)] = &pollState{client: f.client}
			raw, _ := json.Marshal(publicVoucher())
			if q, e := h.ListDevices(context.Background(), sdk.DeviceListRequest{Voucher: string(raw)}); e != nil || q.Total != 0 || f.tokens.Load() != 0 {
				t.Fatal("anonymous discovery used upstream")
			}
			if e = h.refreshDiscovery(context.Background()); e != nil {
				t.Fatal(e)
			}
			list, e := h.ListDevices(context.Background(), sdk.DeviceListRequest{Voucher: string(raw)})
			if e != nil || list.Total != 1 || f.reads.Load() != 0 {
				t.Fatalf("discovery must not read telemetry: %+v %v", list, e)
			}
			d := list.List[0]
			if d.DeviceNumber != c.StaticDeviceID || strings.Contains(d.ProtocolConfig, fakeVIN) || strings.Contains(d.ProtocolConfig, c.ClientSecret) {
				t.Fatal("identity exposure")
			}
			v = publicVoucher()
			v["remote_id"] = d.DeviceNumber
			v["device_number"] = d.DeviceNumber
			if e = h.OnDeviceAdd(context.Background(), sdk.DeviceAddRequest{DeviceID: "fixture", AccessToken: "fake-mqtt", DeviceConfig: v}); e != nil {
				t.Fatal(e)
			}
			pub := 0
			h.publishOverride = func(id, token string, payload map[string]any, online bool) error {
				pub++
				if id != "fixture" || token != "fake-mqtt" || !online || payload["battery_soc"] != float64(0) || payload["charging"] != false || payload["plugged_in"] != false || payload["odometer_km"] != float64(0) {
					t.Fatalf("invalid telemetry: %+v", payload)
				}
				if x := payload["range_km"].(float64); x < 160.93 || x > 160.94 {
					t.Fatal("bad range")
				}
				js, _ := json.Marshal(payload)
				if strings.Contains(string(js), fakeVIN) || strings.Contains(string(js), "fake-secret") || strings.Contains(string(js), "fake-token") {
					t.Fatal("secret in telemetry")
				}
				return nil
			}
			f.expired.Store(true)
			job := h.jobs()[0]
			h.runJob(context.Background(), job)
			if pub != 1 || f.tokens.Load() != 2 || f.reads.Load() != 3 {
				t.Fatal("refresh/lifecycle fails")
			}
			oldKeys := groupKey(c)
			if e = h.OnDeviceDelete(context.Background(), sdk.DeviceDeleteRequest{DeviceID: "fixture"}); e != nil {
				t.Fatal(e)
			}
			if st := h.states[oldKeys]; st == nil || st.sid != "" || len(st.samples) != 0 {
				t.Fatal("provider token or sample retained after unbind")
			}
			h.runJob(context.Background(), job)
			if f.reads.Load() != 3 || pub != 1 {
				t.Fatal("stale job after unbind")
			}
		})
	}
}
func TestPermissionFreshnessRateLimit(t *testing.T) {
	f := fixtureServer(t, "kia")
	c, _ := parseConfig(voucher("kia"))
	tok := ""
	f.revoke.Store(true)
	if _, e := poll(context.Background(), c, f.client, time.Now(), &tok); e == nil || f.reads.Load() != 0 || tok != "" {
		t.Fatal("revocation not enforced")
	}
	f.revoke.Store(false)
	f.stale.Store(true)
	if _, e := poll(context.Background(), c, f.client, time.Now(), &tok); e == nil {
		t.Fatal("stale telemetry accepted")
	}
	f.stale.Store(false)
	f.limit.Store(true)
	if _, e := poll(context.Background(), c, f.client, time.Now(), &tok); e == nil {
		t.Fatal("rate-limit accepted")
	} else if pe, ok := e.(*pollError); !ok || pe.retryAfter != 20*time.Minute {
		t.Fatal("backoff")
	}
}
func TestConfigIsolation(t *testing.T) {
	a := voucher("hyundai")
	c, _ := parseConfig(a)
	a["client_secret"] = "different"
	rot, _ := parseConfig(a)
	if c.StaticDeviceID != rot.StaticDeviceID || groupKey(c) == groupKey(rot) {
		t.Fatal("credential rotation isolation")
	}
	a["client_id"] = "different-owner"
	other, _ := parseConfig(a)
	if c.StaticDeviceID == other.StaticDeviceID {
		t.Fatal("owner collision")
	}
	a["endpoint"] = "https://other.example"
	if _, e := parseConfig(a); e == nil {
		t.Fatal("custom endpoint accepted")
	}
	delete(a, "endpoint")
	a["owner_personal_use"] = false
	if _, e := parseConfig(a); e == nil {
		t.Fatal("unconfirmed use accepted")
	}
}

func TestSDKFormAndDiscoveryNoCommand(t *testing.T) {
	f := fixtureServer(t, "genesis")
	v := voucher("genesis")
	c, _ := parseConfig(v)
	h := newHandler(sdk.ConnectorInfo{}, ownerForTest("genesis"))
	h.states[groupKey(c)] = &pollState{client: f.client}
	server := httptest.NewServer(sdk.NewServer(sdk.ConnectorInfo{ServiceIdentifier: "pleos-cloud", InstanceID: "test"}, h))
	defer server.Close()
	if e := h.refreshDiscovery(context.Background()); e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(publicVoucher())
	u := server.URL + "/api/v1/plugin/device/list?voucher=" + url.QueryEscape(string(raw))
	response, e := server.Client().Get(u)
	if e != nil || response.StatusCode != 200 {
		t.Fatal("SDK discovery", e)
	}
	var out struct {
		Code int
		Data struct {
			Total int
			List  []struct {
				DeviceNumber   string `json:"device_number"`
				ProtocolConfig string `json:"protocol_config"`
			}
		}
	}
	e = json.NewDecoder(response.Body).Decode(&out)
	response.Body.Close()
	if e != nil || out.Code != 200 || out.Data.Total != 1 || len(out.Data.List) != 1 || out.Data.List[0].DeviceNumber != c.StaticDeviceID || strings.Contains(out.Data.List[0].ProtocolConfig, fakeVIN) {
		t.Fatal("SDK identity gate")
	}
	response, e = server.Client().Get(server.URL + "/api/v1/form/config")
	if e != nil || response.StatusCode != 200 {
		t.Fatal("SDK form", e)
	}
	response.Body.Close()
	response, e = server.Client().Post(server.URL+"/api/v1/device/command", "application/json", strings.NewReader(`{"device_id":"synthetic","command":{"charging":true}}`))
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	if response.StatusCode < 300 || f.reads.Load() != 0 {
		t.Fatal("command or telemetry attempted in discovery")
	}
}
