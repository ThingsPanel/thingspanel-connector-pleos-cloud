package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const apiOrigin = "https://api.pleos.ai"

type pollConfig struct {
	Brand, ClientID, ClientSecret, VIN, StaticDeviceID string
	IntervalSeconds, TimeoutSeconds                    int
}
type sample struct {
	ID, Name string
	Values   map[string]any
	Observed time.Time
	Err      error
}
type pollError struct {
	reason     string
	retryAfter time.Duration
}

func (e *pollError) Error() string { return e.reason }

var vinPattern = regexp.MustCompile(`^[A-HJ-NPR-Z0-9]{17}$`)

func parseConfig(v map[string]any) (pollConfig, error) {
	c := pollConfig{Brand: value(v, "brand"), ClientID: value(v, "client_id"), VIN: strings.ToUpper(value(v, "vin")), IntervalSeconds: 900, TimeoutSeconds: 12}
	c.ClientSecret, _ = v["client_secret"].(string)
	personal, ok := v["owner_personal_use"].(bool)
	if !ok || !personal {
		return c, errors.New("explicit personal owner/self-hosted use required")
	}
	if c.Brand != "hyundai" && c.Brand != "kia" && c.Brand != "genesis" {
		return c, errors.New("unsupported brand")
	}
	if len(c.ClientID) < 1 || len(c.ClientID) > 512 || len(c.ClientSecret) < 1 || len(c.ClientSecret) > 2048 || strings.ContainsAny(c.ClientID+c.ClientSecret, "\r\n\x00") || !vinPattern.MatchString(c.VIN) {
		return c, errors.New("invalid owner key or VIN")
	}
	if _, ok := v["endpoint"]; ok {
		return c, errors.New("custom endpoint not supported")
	}
	if n, ok := v["interval_seconds"]; ok {
		switch t := n.(type) {
		case float64:
			if t != math.Trunc(t) || t < 300 || t > 86400 {
				return c, errors.New("invalid interval")
			}
			c.IntervalSeconds = int(t)
		case int:
			c.IntervalSeconds = t
		default:
			return c, errors.New("invalid interval")
		}
	}
	if c.IntervalSeconds < 300 || c.IntervalSeconds > 86400 {
		return c, errors.New("invalid interval")
	}
	c.StaticDeviceID = identity(c.Brand, c.ClientID, c.VIN)
	return c, nil
}
func identity(brand, id, vin string) string {
	h := sha256.Sum256([]byte(brand + "\x00" + id + "\x00" + vin))
	return "pleos-" + hex.EncodeToString(h[:16])
}
func groupKey(c pollConfig) string {
	b, _ := json.Marshal(c)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func deviceNumber(c pollConfig, id string) string { return id }
func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsMulticast() && !ip.IsUnspecified()
}
func makeHTTPClient(c pollConfig, _ ...*net.IPNet) *http.Client {
	dialer := net.Dialer{Timeout: time.Duration(c.TimeoutSeconds) * time.Second}
	tr := &http.Transport{Proxy: nil, MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 8 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, e := net.SplitHostPort(addr)
			if e != nil || host != "api.pleos.ai" || port != "443" {
				return nil, errors.New("forbidden Pleos destination")
			}
			ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
			if e != nil || len(ips) == 0 {
				return nil, errors.New("Pleos DNS failed")
			}
			for _, a := range ips {
				if !publicIP(a.IP) {
					return nil, errors.New("forbidden Pleos destination address")
				}
			}
			for _, a := range ips {
				conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
				if e == nil {
					return conn, nil
				}
			}
			return nil, errors.New("Pleos connection failed")
		}}
	return &http.Client{Transport: tr, Timeout: time.Duration(c.TimeoutSeconds) * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

type envelope struct {
	Data json.RawMessage `json:"data"`
	Meta struct {
		Code    int             `json:"code"`
		Success json.RawMessage `json:"success"`
	} `json:"meta"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

var errAuth = errors.New("Pleos access token invalid")
var errMissing = errors.New("Pleos data unavailable")
var errPermission = errors.New("Pleos data access unavailable")

func request(ctx context.Context, c pollConfig, client *http.Client, path, token string, body []byte, out any) error {
	method := "GET"
	if body != nil {
		method = "POST"
		if path != "/v1/auth/personal-token" {
			return errors.New("forbidden POST")
		}
	}
	req, e := http.NewRequestWithContext(ctx, method, apiOrigin+path, bytes.NewReader(body))
	if e != nil {
		return errors.New("Pleos request error")
	}
	req.Header.Set("Brand", c.Brand)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, e := client.Do(req)
	if e != nil {
		return errors.New("Pleos transport error")
	}
	defer response.Body.Close()
	if response.StatusCode == 429 || response.StatusCode == 503 {
		delay := 15 * time.Minute
		if d := retryAfter(response.Header.Get("Retry-After"), time.Now()); d > delay {
			delay = d
		}
		return &pollError{"Pleos rate limit or unavailable", delay}
	}
	// Intermediaries may return a non-JSON authentication failure; never
	// ignore the transport's explicit denial due to a malformed body.
	if response.StatusCode == http.StatusUnauthorized {
		return errAuth
	}
	if response.StatusCode == http.StatusForbidden {
		return errPermission
	}
	data, e := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if e != nil || len(data) > 1<<20 {
		return errors.New("invalid Pleos response size")
	}
	var env envelope
	if e = json.Unmarshal(data, &env); e != nil {
		return errors.New("invalid Pleos response envelope")
	}
	code := ""
	if env.Error != nil {
		code = env.Error.Code
	}
	if response.StatusCode == 401 || code == "4011" || code == "401" {
		return errAuth
	}
	if response.StatusCode == 403 || code == "403" || code == "5006" || code == "4101" {
		return errPermission
	}
	if code == "4045" && response.StatusCode == 404 {
		return errMissing
	}
	if response.StatusCode != 200 || env.Error != nil || env.Meta.Code != 200 || (string(env.Meta.Success) != "true" && string(env.Meta.Success) != "\"true\"") {
		return errors.New("Pleos response unsuccessful")
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return errors.New("Pleos response absent")
	}
	if e = json.Unmarshal(env.Data, out); e != nil {
		return errors.New("invalid Pleos data schema")
	}
	return nil
}
func login(ctx context.Context, c pollConfig, client *http.Client, token *string) error {
	b, _ := json.Marshal(map[string]string{"clientId": c.ClientID, "clientSecret": c.ClientSecret})
	var out struct {
		Token string `json:"accessToken"`
	}
	if e := request(ctx, c, client, "/v1/auth/personal-token", "", b, &out); e != nil {
		return e
	}
	if len(out.Token) == 0 || len(out.Token) > 16384 || strings.ContainsAny(out.Token, "\r\n\x00") {
		return errors.New("invalid Pleos token")
	}
	*token = out.Token
	return nil
}
func get(ctx context.Context, c pollConfig, client *http.Client, token *string, path string, out any) error {
	if *token == "" {
		if e := login(ctx, c, client, token); e != nil {
			return e
		}
	}
	e := request(ctx, c, client, path, *token, nil, out)
	if errors.Is(e, errAuth) {
		*token = ""
		if e = login(ctx, c, client, token); e != nil {
			return e
		}
		e = request(ctx, c, client, path, *token, nil, out)
	}
	if errors.Is(e, errPermission) || errors.Is(e, errAuth) {
		*token = ""
	}
	return e
}
func owned(ctx context.Context, c pollConfig, client *http.Client, token *string) error {
	var d struct {
		Vehicles []struct {
			VIN string `json:"vin"`
		} `json:"vehicles"`
	}
	if e := get(ctx, c, client, token, "/v1/vehicles/consent", &d); e != nil {
		return e
	}
	if len(d.Vehicles) > 100 {
		return errors.New("Pleos owner list exceeds safe limit")
	}
	n := 0
	for _, v := range d.Vehicles {
		if v.VIN == c.VIN {
			n++
		}
	}
	if n != 1 {
		*token = ""
		return errPermission
	}
	return nil
}
func (s *pollState) discover(ctx context.Context, c pollConfig) ([]sample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.authStopped {
		return nil, errPermission
	}
	if time.Now().Before(s.quotaUntil) {
		return nil, s.quotaErr
	}
	// Bounded discovery rate. Do not query vehicle telemetry until bound.
	if time.Now().Before(s.discoverNext) {
		if s.discoverErr != nil {
			return nil, s.discoverErr
		}
		return []sample{{ID: c.StaticDeviceID, Name: "Pleos " + c.Brand + " owner vehicle"}}, nil
	}
	s.discoverErr = owned(ctx, c, s.client, &s.sid)
	if errors.Is(s.discoverErr, errPermission) || errors.Is(s.discoverErr, errAuth) {
		s.authStopped = true
		s.sid = ""
	}
	s.discoverNext = time.Now().Add(5 * time.Minute)
	if s.discoverErr != nil {
		if s.holdQuota(s.discoverErr) {
			s.discoverNext = s.quotaUntil
			// Invalidate cached successful telemetry when a shared quota blocks
			// ownership checking. Do not publish historical cache as fresh.
			s.samples, s.err = nil, s.discoverErr
			s.seq++
		}
		return nil, s.discoverErr
	}
	return []sample{{ID: c.StaticDeviceID, Name: "Pleos " + c.Brand + " owner vehicle"}}, nil
}
func timestamp(v string, now time.Time) (time.Time, error) {
	t, e := time.Parse(time.RFC3339, v)
	if e != nil || t.After(now.Add(5*time.Minute)) || t.Before(now.Add(-24*time.Hour)) {
		return time.Time{}, errors.New("Pleos data timestamp invalid or stale")
	}
	return t, nil
}
func bounded(p *float64, min, max float64) (float64, bool) {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || *p < min || *p > max {
		return 0, false
	}
	return *p, true
}
func km(v float64, u string) (float64, bool) {
	mul := 0.
	switch u {
	case "km":
		mul = 1
	case "mile", "miles":
		mul = 1.609344
	case "meter":
		mul = 0.001
	case "feet":
		mul = 0.0003048
	default:
		return 0, false
	}
	return v * mul, true
}

type chargeData struct {
	Charge struct {
		Plugin   *string  `json:"plugin"`
		Charging *bool    `json:"charging"`
		SOC      *float64 `json:"stateOfCharge"`
		Remain   *float64 `json:"remainTime"`
	} `json:"charge"`
	Timestamp string `json:"timestamp"`
}
type powerData struct {
	DTE       []struct{ Type, Value, Unit string } `json:"distanceToEmpties"`
	Timestamp string                               `json:"timestamp"`
}
type drivingData struct {
	Odometer struct {
		Value *float64 `json:"value"`
		Unit  string   `json:"unit"`
	} `json:"odometer"`
	Timestamp string `json:"timestamp"`
}

func poll(ctx context.Context, c pollConfig, client *http.Client, now time.Time, token *string) ([]sample, error) {
	if e := owned(ctx, c, client, token); e != nil {
		return nil, e
	}
	base := "/v1/vehicles/" + c.VIN
	var b chargeData
	if e := get(ctx, c, client, token, base+"/batteries", &b); e != nil {
		return nil, e
	}
	t, e := timestamp(b.Timestamp, now)
	if e != nil {
		return nil, e
	}
	soc, ok := bounded(b.Charge.SOC, 0, 100)
	if !ok {
		return nil, errors.New("Pleos charge SOC absent/invalid")
	}
	data := map[string]any{"battery_soc": soc, "battery_observed_at": t.UTC().Format(time.RFC3339)}
	if b.Charge.Plugin != nil {
		switch *b.Charge.Plugin {
		case "connected":
			data["plugged_in"] = true
		case "disconnected":
			data["plugged_in"] = false
		}
	}
	if b.Charge.Charging != nil {
		data["charging"] = *b.Charge.Charging
	}
	if v, ok := bounded(b.Charge.Remain, 0, 65535); ok && v == math.Trunc(v) {
		data["remaining_minutes"] = v
	}
	var power powerData
	if e = get(ctx, c, client, token, base+"/powertrains", &power); e == nil {
		if pt, e := timestamp(power.Timestamp, now); e == nil {
			n := 0
			var rangeKM float64
			for _, r := range power.DTE {
				if r.Type == "EV" {
					if v, e := strconv.ParseFloat(r.Value, 64); e == nil && v >= 1 && v <= 4095 {
						if k, ok := km(v, r.Unit); ok {
							n++
							rangeKM = k
						}
					}
				}
			}
			if n == 1 {
				data["range_km"] = rangeKM
				data["range_observed_at"] = pt.UTC().Format(time.RFC3339)
			}
		}
	} else if !errors.Is(e, errMissing) {
		return nil, e
	}
	var driving drivingData
	if e = get(ctx, c, client, token, base+"/driving", &driving); e == nil {
		if dt, e := timestamp(driving.Timestamp, now); e == nil {
			if v, ok := bounded(driving.Odometer.Value, 0, 16777214); ok {
				if k, ok := km(v, driving.Odometer.Unit); ok {
					data["odometer_km"] = k
					data["odometer_observed_at"] = dt.UTC().Format(time.RFC3339)
				}
			}
		}
	} else if !errors.Is(e, errMissing) {
		return nil, e
	}
	return []sample{{ID: c.StaticDeviceID, Name: "Pleos " + c.Brand + " owner vehicle", Values: data, Observed: now}}, nil
}
