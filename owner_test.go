package main

import (
	"bytes"
	"context"
	"encoding/json"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAuthenticatedOwnerReconciliationAndAnonymousCache(t *testing.T) {
	f := fixtureServer(t, "kia")
	o := ownerForTest("kia")
	ref := o.reference
	num := o.cfg.StaticDeviceID
	v := publicVoucher()
	var mu sync.Mutex
	mode := "foreign-access"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/plugin/service/access/list" || r.Header.Get("Authorization") != "Bearer fixture-runtime" {
			w.WriteHeader(403)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["service_identifier"] != "pleos-cloud" {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		m := mode
		mu.Unlock()
		if m == "revoked" {
			w.WriteHeader(403)
			return
		}
		at, dt, flag := "fixture-tenant", "fixture-tenant", "enabled"
		if m == "foreign-access" {
			at = "wrong-tenant"
		}
		if m == "foreign-device" {
			dt = "wrong-tenant"
		}
		if m == "disabled" {
			flag = "disabled"
		}
		protocol := map[string]any{"remote_id": num, "device_number": num}
		if m == "protocol-injection" {
			protocol["client_secret"] = "overridden"
		}
		rows := []any{map[string]any{"id": "access", "tenant_id": at, "voucher": v, "devices": []any{map[string]any{"id": "fixture", "tenant_id": dt, "is_enabled": flag, "activate_flag": "active", "protocol_config": protocol, "voucher": map[string]any{"username": "fixture-mqtt"}}}}}
		if m == "duplicate" {
			rows = append(rows, rows[0])
		}
		if m == "removed" {
			rows = nil
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
	}))
	defer backend.Close()
	info := sdk.ConnectorInfo{ServiceIdentifier: "pleos-cloud", InstanceID: "test", BackendURL: backend.URL, RuntimeToken: "fixture-runtime"}
	h := newHandler(info, o)
	h.states[groupKey(o.cfg)] = &pollState{client: f.client}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)
	server := sdk.NewServer(info, h)
	discover := func(v map[string]any) string {
		b, _ := json.Marshal(v)
		r := httptest.NewRecorder()
		server.ServeHTTP(r, httptest.NewRequest("GET", "/api/v1/plugin/device/list?voucher="+url.QueryEscape(string(b)), nil))
		return r.Body.String()
	}
	set := func(m string) { mu.Lock(); mode = m; mu.Unlock() }
	if strings.Contains(discover(v), num) || f.tokens.Load() != 0 {
		t.Fatal("anonymous callback queried provider")
	}
	if e := reconcileOnce(context.Background(), server.Platform(), h); e != nil || f.tokens.Load() != 0 {
		t.Fatal("foreign access queried provider")
	}
	set("foreign-device")
	if e := reconcileOnce(context.Background(), server.Platform(), h); e != nil {
		t.Fatal(e)
	}
	if x, _ := h.snapshot(); len(x) != 0 {
		t.Fatal("foreign device bound")
	}
	if f.tokens.Load() != 1 || f.lists.Load() != 1 || f.reads.Load() != 0 {
		t.Fatal("owner discovery proof mismatch")
	}
	msg := discover(v)
	if !strings.Contains(msg, num) || f.lists.Load() != 1 || f.reads.Load() != 0 {
		t.Fatal("callback should use cache only")
	}
	bad := publicVoucher()
	bad["owner_reference"] = strings.Repeat("b", 64)
	if strings.Contains(discover(bad), num) || f.lists.Load() != 1 {
		t.Fatal("wrong ref leak")
	}
	bad = publicVoucher()
	bad["client_secret"] = "fixture-payload"
	if strings.Contains(discover(bad), num) || f.lists.Load() != 1 {
		t.Fatal("secret-bearing voucher accepted")
	}
	set("protocol-injection")
	if e := reconcileOnce(context.Background(), server.Platform(), h); e != nil {
		t.Fatal(e)
	}
	if x, _ := h.snapshot(); len(x) != 0 {
		t.Fatal("credential override accepted")
	}
	set("own")
	if e := reconcileOnce(context.Background(), server.Platform(), h); e != nil {
		t.Fatal(e)
	}
	x, tk := h.snapshot()
	if len(x) != 1 || x["fixture"]["client_secret"] != nil || tk["fixture"] != "fixture-mqtt" {
		t.Fatal("owner binding secret boundary")
	}
	for _, m := range []string{"disabled", "duplicate", "removed", "revoked"} {
		set(m)
		e := reconcileOnce(context.Background(), server.Platform(), h)
		if m == "revoked" && e == nil {
			t.Fatal("runtime revocation ignored")
		}
		if x, _ := h.snapshot(); len(x) != 0 {
			t.Fatalf("binding retained for %s", m)
		}
		if m != "disabled" && strings.Contains(discover(v), num) {
			t.Fatalf("cache retained for %s", m)
		}
		set("own")
		if e := reconcileOnce(context.Background(), server.Platform(), h); e != nil {
			t.Fatal(e)
		}
	}
	for _, s := range []string{o.cfg.ClientID, o.cfg.ClientSecret, fakeVIN, ref, strings.Repeat("b", 64), "fixture-runtime", "fixture-mqtt"} {
		if strings.Contains(logs.String(), s) || strings.Contains(msg, s) {
			t.Fatal("SDK logs/response exposed owner credential")
		}
	}
}
func TestRevokedOwnerKeyStopsDiscoveryAndPollingEvenAfterUnbind(t *testing.T) {
	f := fixtureServer(t, "hyundai")
	o := ownerForTest("hyundai")
	h := newHandler(sdk.ConnectorInfo{}, o)
	s := &pollState{client: f.client}
	h.states[groupKey(o.cfg)] = s
	f.revoke.Store(true)
	if e := h.refreshDiscovery(context.Background()); e == nil {
		t.Fatal("revoked owner discovery accepted")
	}
	before := f.tokens.Load() + f.lists.Load() + f.reads.Load()
	h.clearBindings()
	h.discoveryNext = time.Time{}
	if e := h.refreshDiscovery(context.Background()); e == nil {
		t.Fatal("revoked key not latched")
	}
	if _, _, e := s.samplesDue(context.Background(), o.cfg); e == nil || f.tokens.Load()+f.lists.Load()+f.reads.Load() != before {
		t.Fatal("revoked owner retried")
	}
}
func TestOperatorSettingsRequired(t *testing.T) {
	m := map[string]string{"PLEOS_OWNER_BRAND": "kia", "PLEOS_OWNER_CLIENT_ID_SECRET": "fixture-client", "PLEOS_OWNER_CLIENT_SECRET": "fixture-secret", "PLEOS_OWNER_VIN_SECRET": fakeVIN, "PLEOS_PRIVATE_PROTOTYPE": "owner-self-hosted", "PLEOS_OWNER_TENANT_ID": "fixture-tenant", "PLEOS_OWNER_REFERENCE_SECRET": strings.Repeat("a", 64)}
	get := func(k string) string { return m[k] }
	if _, e := loadOwner(get); e != nil {
		t.Fatal(e)
	}
	for k, v := range m {
		delete(m, k)
		if _, e := loadOwner(get); e == nil {
			t.Fatalf("missing site setting %s accepted", k)
		}
		m[k] = v
	}
}
func TestFixtureAddressContract(t *testing.T) {
	if !publicIP(net.ParseIP("192.0.2.240")) || publicIP(net.ParseIP("172.31.219.240")) {
		t.Fatal("stock fixture isolation address violates exact transport contract")
	}
}
