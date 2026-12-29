package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

type fixture struct{ Brand, ClientID, ClientSecret, VIN string }
type counters struct{ Login, List, Battery, Powertrain, Driving, Rejected, Mutation int }

func newFixture(c fixture) (http.Handler, http.Handler) {
	var mu sync.Mutex
	var n counters
	stats := http.NewServeMux()
	stats.HandleFunc("/counters", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(n)
	})
	m := http.NewServeMux()
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		send := func(v any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": v, "meta": map[string]any{"code": 200, "success": true}})
		}
		deny := func(status int) { n.Rejected++; w.WriteHeader(status) }
		if r.Header.Get("Brand") != c.Brand {
			deny(403)
			return
		}
		if r.URL.Path == "/v1/auth/personal-token" && r.Method == "POST" {
			var v struct {
				ID     string `json:"clientId"`
				Secret string `json:"clientSecret"`
			}
			if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&v) != nil || v.ID != c.ClientID || v.Secret != c.ClientSecret || r.Header.Get("Authorization") != "" {
				deny(403)
				return
			}
			n.Login++
			send(map[string]any{"accessToken": "fixture-pleos-token-only"})
			return
		}
		if r.Method != "GET" {
			n.Mutation++
			w.WriteHeader(405)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture-pleos-token-only" {
			deny(401)
			return
		}
		stamp := time.Now().UTC().Format(time.RFC3339)
		switch r.URL.Path {
		case "/v1/vehicles/consent":
			n.List++
			send(map[string]any{"vehicles": []any{map[string]any{"vin": c.VIN, "nickname": "private-fixture-never-forward"}}})
		case "/v1/vehicles/" + c.VIN + "/batteries":
			n.Battery++
			send(map[string]any{"charge": map[string]any{"plugin": "disconnected", "charging": false, "stateOfCharge": 0, "remainTime": 0}, "timestamp": stamp})
		case "/v1/vehicles/" + c.VIN + "/powertrains":
			n.Powertrain++
			send(map[string]any{"distanceToEmpties": []any{map[string]string{"type": "EV", "value": "100", "unit": "miles"}}, "timestamp": stamp})
		case "/v1/vehicles/" + c.VIN + "/driving":
			n.Driving++
			send(map[string]any{"odometer": map[string]any{"value": 0, "unit": "km"}, "timestamp": stamp})
		default:
			deny(404)
		}
	})
	return m, stats
}
func main() {
	count := flag.Bool("counts", false, "fixture-local counts")
	flag.Parse()
	if *count {
		r, e := http.Get("http://127.0.0.1:8081/counters")
		if e != nil {
			os.Exit(1)
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			os.Exit(1)
		}
		_, _ = io.Copy(os.Stdout, io.LimitReader(r.Body, 4096))
		return
	}
	b, e := os.ReadFile("/fixture/config.json")
	if e != nil {
		panic("fixture missing")
	}
	var c fixture
	if json.Unmarshal(b, &c) != nil || c.Brand == "" || c.ClientID == "" || c.ClientSecret == "" || len(c.VIN) != 17 {
		panic("invalid fixture config")
	}
	h, counts := newFixture(c)
	go func() { _ = http.ListenAndServe("127.0.0.1:8081", counts) }()
	s := http.Server{Addr: ":443", Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	if s.ListenAndServeTLS("/fixture/server.pem", "/fixture/server.key") != nil {
		fmt.Fprintln(os.Stderr, "fixture TLS unavailable")
		os.Exit(1)
	}
}
