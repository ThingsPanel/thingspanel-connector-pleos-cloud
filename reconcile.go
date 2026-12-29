package main

import (
	"context"
	"encoding/json"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"log/slog"
	"os"
	"time"
)

type platformDevice struct {
	ID       string          `json:"id"`
	Tenant   string          `json:"tenant_id"`
	Enabled  string          `json:"is_enabled"`
	Active   string          `json:"activate_flag"`
	Protocol json.RawMessage `json:"protocol_config"`
	Voucher  json.RawMessage `json:"voucher"`
}
type platformAccess struct {
	ID      string           `json:"id"`
	Tenant  string           `json:"tenant_id"`
	Voucher json.RawMessage  `json:"voucher"`
	Devices []platformDevice `json:"devices"`
}

func object(raw json.RawMessage) map[string]any {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		raw = []byte(s)
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}
func sameConfig(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
func reconcileOnce(ctx context.Context, p *sdk.PlatformClient, h *handler) error {
	raw, e := p.ServiceAccessList(ctx)
	if e != nil {
		h.clearBindings()
		return e
	}
	var data []platformAccess
	if e = json.Unmarshal(raw, &data); e != nil {
		h.clearBindings()
		return e
	}
	prev, tokens := h.snapshot()
	var chosen *platformAccess
	for i := range data {
		a := &data[i]
		if a.ID == "" || a.Tenant != h.owner.tenant {
			continue
		}
		if _, e = h.owner.resolve(object(a.Voucher), false); e != nil {
			continue
		}
		if chosen != nil {
			h.clearBindings()
			return nil
		}
		chosen = a
	}
	if chosen == nil {
		h.clearBindings()
		return nil
	}
	num := h.owner.cfg.StaticDeviceID
	var dev *platformDevice
	for i := range chosen.Devices {
		d := &chosen.Devices[i]
		if d.ID == "" || d.Tenant != h.owner.tenant || d.Enabled != "enabled" || d.Active != "active" {
			continue
		}
		proto := object(d.Protocol)
		if len(proto) != 2 || value(proto, "remote_id") != num || value(proto, "device_number") != num || value(object(d.Voucher), "username") == "" {
			continue
		}
		if dev != nil {
			h.clearBindings()
			return nil
		}
		dev = d
	}
	for id := range prev {
		if dev == nil || id != dev.ID {
			_ = h.OnDeviceDelete(ctx, sdk.DeviceDeleteRequest{DeviceID: id})
		}
	}
	// Only a genuine service-access row from the authenticated runtime can initiate a vendor discovery.
	if e = h.refreshDiscovery(ctx); e != nil {
		for id := range prev {
			_ = h.OnDeviceDelete(ctx, sdk.DeviceDeleteRequest{DeviceID: id})
		}
		return e
	}
	h.mu.Lock()
	ready := h.discoveryOK && time.Now().Before(h.discoveryUntil)
	h.mu.Unlock()
	if !ready {
		if dev != nil {
			_ = h.OnDeviceDelete(ctx, sdk.DeviceDeleteRequest{DeviceID: dev.ID})
		}
		return nil
	}
	if dev == nil {
		return nil
	}
	cfg := object(chosen.Voucher)
	cfg["remote_id"] = num
	cfg["device_number"] = num
	token := value(object(dev.Voucher), "username")
	if old, ok := prev[dev.ID]; !ok || tokens[dev.ID] != token || !sameConfig(old, cfg) {
		if e = h.OnDeviceAdd(ctx, sdk.DeviceAddRequest{DeviceID: dev.ID, DeviceConfig: cfg, AccessToken: token}); e != nil {
			_ = h.OnDeviceDelete(ctx, sdk.DeviceDeleteRequest{DeviceID: dev.ID})
			return e
		}
	}
	return nil
}
func startReconciliation(ctx context.Context, p *sdk.PlatformClient, h *handler) {
	interval := 10 * time.Second
	if d, e := time.ParseDuration(os.Getenv("SERVICE_SYNC_INTERVAL")); e == nil && d >= 5*time.Second && d <= 60*time.Second {
		interval = d
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if e := reconcileOnce(ctx, p, h); e != nil {
			if sdk.IsAuthFailure(e) {
				slog.Warn("managed identity rejected")
				return
			}
			slog.Warn("managed discovery or binding unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-h.reconcile:
		}
	}
}
