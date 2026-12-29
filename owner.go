package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"
)

var referencePattern = regexp.MustCompile("^[0-9a-f]{64}$")
var tenantPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

type ownerConfig struct {
	cfg               pollConfig
	tenant, reference string
}

func loadOwner(get func(string) string) (ownerConfig, error) {
	cfg, e := parseConfig(map[string]any{"brand": get("PLEOS_OWNER_BRAND"), "client_id": get("PLEOS_OWNER_CLIENT_ID_SECRET"), "client_secret": get("PLEOS_OWNER_CLIENT_SECRET"), "vin": get("PLEOS_OWNER_VIN_SECRET"), "owner_personal_use": get("PLEOS_PRIVATE_PROTOTYPE") == "owner-self-hosted"})
	o := ownerConfig{cfg: cfg, tenant: get("PLEOS_OWNER_TENANT_ID"), reference: get("PLEOS_OWNER_REFERENCE_SECRET")}
	if e != nil || !tenantPattern.MatchString(o.tenant) || !referencePattern.MatchString(o.reference) || strings.Trim(o.reference, "0") == "" {
		return ownerConfig{}, errors.New("operator owner configuration invalid")
	}
	return o, nil
}
func ownerFromEnv() (ownerConfig, error) { return loadOwner(os.Getenv) }
func (o ownerConfig) resolve(v map[string]any, bound bool) (pollConfig, error) {
	n := 2
	if bound {
		n = 4
	}
	ref, ok := v["owner_reference"].(string)
	own, _ := v["owner_personal_use"].(bool)
	if !ok || len(ref) != 64 || len(v) != n || !own || !referencePattern.MatchString(o.reference) || subtle.ConstantTimeCompare([]byte(ref), []byte(o.reference)) != 1 {
		return pollConfig{}, errors.New("owner access unavailable")
	}
	if bound && (value(v, "remote_id") != o.cfg.StaticDeviceID || value(v, "device_number") != o.cfg.StaticDeviceID) {
		return pollConfig{}, errors.New("binding identity mismatch")
	}
	return o.cfg, nil
}
func (h *handler) refreshDiscovery(ctx context.Context) error {
	h.mu.Lock()
	if time.Now().Before(h.discoveryNext) {
		h.mu.Unlock()
		return nil
	}
	h.discoveryNext = time.Now().Add(5 * time.Minute)
	h.mu.Unlock()
	s, e := h.stateFor(h.owner.cfg)
	if e == nil {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, e = s.discover(c, h.owner.cfg)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.discoveryOK = e == nil
	if e == nil {
		h.discoveryUntil = time.Now().Add(5*time.Minute + 15*time.Second)
	} else {
		h.discoveryUntil = time.Time{}
	}
	return e
}
