package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExplicitBrandAndOwnerFixture(t *testing.T) {
	c := fixture{Brand: "kia", ClientID: "fixture-id", ClientSecret: "fixture-secret", VIN: "TEST111111111TEST"}
	h, counts := newFixture(c)
	s := httptest.NewTLSServer(h)
	defer s.Close()
	check := func(method, path, brand, token, body string, status int) map[string]any {
		r, e := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Brand", brand)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		resp, e := s.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("unexpected status %d", resp.StatusCode)
		}
		var out map[string]any
		if status == 200 && json.NewDecoder(resp.Body).Decode(&out) != nil {
			t.Fatal("bad fixture envelope")
		}
		return out
	}
	check("POST", "/v1/auth/personal-token", "hyundai", "", `{"clientId":"fixture-id","clientSecret":"fixture-secret"}`, 403)
	token := check("POST", "/v1/auth/personal-token", "kia", "", `{"clientId":"fixture-id","clientSecret":"fixture-secret"}`, 200)["data"].(map[string]any)["accessToken"].(string)
	check("GET", "/v1/vehicles/consent", "kia", token, "", 200)
	for _, p := range []string{"/batteries", "/powertrains", "/driving"} {
		check("GET", "/v1/vehicles/"+c.VIN+p, "kia", token, "", 200)
	}
	check("POST", "/v1/vehicles/"+c.VIN+"/batteries", "kia", token, "{}", 405)
	rr := httptest.NewRecorder()
	counts.ServeHTTP(rr, httptest.NewRequest("GET", "/counters", nil))
	var n counters
	if json.Unmarshal(rr.Body.Bytes(), &n) != nil || n.Login != 1 || n.List != 1 || n.Battery != 1 || n.Powertrain != 1 || n.Driving != 1 || n.Mutation != 1 || n.Rejected != 1 {
		t.Fatal("incorrect independent counters")
	}
}
