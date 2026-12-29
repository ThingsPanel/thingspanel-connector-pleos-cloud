package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	sdk "github.com/thingspanel/device-connector-sdk-go"
)

type pollState struct {
	sid          string
	authStopped  bool
	discoverNext time.Time
	discoverErr  error
	quotaUntil   time.Time
	quotaErr     error
	mu           sync.Mutex
	client       *http.Client
	next         time.Time
	seq          uint64
	failures     int
	samples      []sample
	err          error
}
type binding struct {
	config     pollConfig
	raw        map[string]any
	token      string
	remoteID   string
	generation uint64
	lastSeq    uint64
	client     mqtt.Client
}
type handler struct {
	allowedCIDRs                  []*net.IPNet
	info                          sdk.ConnectorInfo
	owner                         ownerConfig
	discoveryOK                   bool
	discoveryUntil, discoveryNext time.Time
	mu                            sync.Mutex
	bound                         map[string]*binding
	states                        map[string]*pollState
	active                        map[string]bool
	cancels                       map[string]context.CancelFunc
	reconcile                     chan struct{}
	nextGeneration                uint64
	publishOverride               func(string, string, map[string]any, bool) error
}

func newHandler(info sdk.ConnectorInfo, owner ownerConfig) *handler {
	return &handler{info: info, owner: owner, bound: map[string]*binding{}, states: map[string]*pollState{}, active: map[string]bool{}, cancels: map[string]context.CancelFunc{}, reconcile: make(chan struct{}, 1)}
}
func value(m map[string]any, key string) string { s, _ := m[key].(string); return strings.TrimSpace(s) }
func marshal(v any) string                      { b, _ := json.Marshal(v); return string(b) }
func clone(m map[string]any) map[string]any {
	// Preserve isolation between platform responses and poll workers.
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		return map[string]any{}
	}
	return out
}
func (h *handler) FormConfig(context.Context) (sdk.FormConfig, error) {
	return sdk.FormConfig{Schema: map[string]any{"type": "object", "title": "Pleos 单所有者只读数据", "properties": map[string]any{
		"owner_reference":    map[string]any{"type": "string", "title": "管理员生成的随机接入引用", "inputType": "password"},
		"owner_personal_use": map[string]any{"type": "boolean", "title": "本人自管部署、已接受供应商条款的个人用途", "default": false}}, "required": []string{"owner_reference", "owner_personal_use"}}, UISchema: map[string]any{"owner_reference": map[string]any{"ui:widget": "password"}}}, nil
}
func (h *handler) FormConfigFor(ctx context.Context, req sdk.FormConfigRequest) (sdk.FormConfig, error) {
	if req.FormType == "CFG" {
		return sdk.FormConfig{Schema: map[string]any{"type": "object", "title": "Pleos 车辆绑定", "properties": map[string]any{"remote_id": map[string]any{"type": "string", "title": "远端设备标识"}, "device_number": map[string]any{"type": "string"}}, "required": []string{"remote_id", "device_number"}}}, nil
	}
	return h.FormConfig(ctx)
}
func (h *handler) RawFormDataFor(_ context.Context, req sdk.FormConfigRequest) (any, bool, error) {
	if req.FormType == "VCRT" {
		return map[string]any{}, true, nil
	}
	return nil, false, nil
}
func (h *handler) stateFor(c pollConfig) (*pollState, error) {
	key := groupKey(c)
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.states[key]; s != nil {
		return s, nil
	}
	// Always reclaim expired, unbound state, not only when capacity is full.
	used := map[string]bool{}
	for _, b := range h.bound {
		used[groupKey(b.config)] = true
	}
	for k, s := range h.states {
		if k == groupKey(h.owner.cfg) || used[k] || h.active[k] || !s.mu.TryLock() {
			continue
		}
		deadline := s.next
		if s.discoverNext.After(deadline) {
			deadline = s.discoverNext
		}
		if time.Now().After(deadline.Add(10 * time.Minute)) {
			s.sid = ""
			s.samples = nil
			s.discoverNext = time.Time{}
			s.next = time.Time{}
			s.client.CloseIdleConnections()
			delete(h.states, k)
		}
		s.mu.Unlock()
	}
	if len(h.states) >= 512 {
		return nil, errors.New("poll state capacity reached")
	}
	s := &pollState{client: makeHTTPClient(c, h.allowedCIDRs...)}
	h.states[key] = s
	return s, nil
}
func (s *pollState) samplesDue(ctx context.Context, c pollConfig) ([]sample, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.authStopped {
		return nil, s.seq, errPermission
	}
	if time.Now().Before(s.quotaUntil) {
		return nil, s.seq, s.quotaErr
	}
	if time.Now().Before(s.next) {
		return s.samples, s.seq, s.err
	}
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	now := time.Now()
	result, err := poll(ctx, c, s.client, now, &s.sid)
	s.seq++
	s.samples = result
	s.err = err
	if errors.Is(err, errAuth) || errors.Is(err, errPermission) {
		s.authStopped = true
		s.sid = ""
		s.samples = nil
	}
	delay := time.Duration(c.IntervalSeconds) * time.Second
	if err != nil {
		s.failures++
		n := s.failures
		if n > 6 {
			n = 6
		}
		backoff := time.Second * time.Duration(1<<n)
		if backoff > delay {
			delay = backoff
		}
		if s.holdQuota(err) {
			if remaining := time.Until(s.quotaUntil); remaining > delay {
				delay = remaining
			}
		}
	} else {
		s.failures = 0
	}

	s.next = time.Now().Add(delay)
	return s.samples, s.seq, s.err
}
func (h *handler) ListDevices(ctx context.Context, req sdk.DeviceListRequest) (sdk.DeviceListResponse, error) {
	var voucher map[string]any
	if err := json.Unmarshal([]byte(req.Voucher), &voucher); err != nil {
		return sdk.DeviceListResponse{}, errors.New("invalid access-point voucher")
	}
	c, e := h.owner.resolve(voucher, false)
	if e != nil {
		return sdk.DeviceListResponse{}, e
	}
	h.mu.Lock()
	ready := h.discoveryOK && time.Now().Before(h.discoveryUntil)
	h.mu.Unlock()
	found := []sdk.DiscoveredDevice{}
	if !ready {
		return sdk.DeviceListResponse{List: found}, nil
	}
	if req.Page <= 1 {
		num := c.StaticDeviceID
		found = append(found, sdk.DiscoveredDevice{DeviceName: "Pleos " + c.Brand + " owner vehicle", DeviceNumber: num, Description: "Owner read-only vehicle", ProtocolConfig: marshal(map[string]any{"remote_id": num, "device_number": num})})
	}
	return sdk.DeviceListResponse{Total: 1, List: found}, nil
}
func (h *handler) OnDeviceAdd(_ context.Context, req sdk.DeviceAddRequest) error {
	c, err := h.owner.resolve(req.DeviceConfig, true)
	if err != nil {
		return err
	}
	remote := value(req.DeviceConfig, "remote_id")
	if req.DeviceID == "" || req.AccessToken == "" || remote == "" {
		return errors.New("binding requires device ID, device MQTT credential and remote ID")
	}
	if c.StaticDeviceID != "" && remote != c.StaticDeviceID {
		return errors.New("static identity mismatch")
	}
	if strings.ContainsAny(req.DeviceID, "/# +\x00\r\n") {
		return errors.New("invalid platform device ID")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.bound) >= 1 && h.bound[req.DeviceID] == nil {
		return errors.New("only one owner binding allowed")
	}
	if old := h.bound[req.DeviceID]; old != nil {
		if old.client != nil {
			old.client.Disconnect(100)
		}
		oldKey := groupKey(old.config)
		delete(h.bound, req.DeviceID)
		if oldKey != groupKey(c) {
			h.releaseUnusedState(oldKey)
		}
	}
	h.nextGeneration++
	h.bound[req.DeviceID] = &binding{config: c, raw: clone(req.DeviceConfig), remoteID: remote, token: req.AccessToken, generation: h.nextGeneration}
	return nil
}
func (h *handler) OnConfigUpdate(ctx context.Context, req sdk.ConfigUpdateRequest) error {
	h.mu.Lock()
	b := h.bound[req.DeviceID]
	token := ""
	if b != nil {
		token = b.token
	}
	h.mu.Unlock()
	if b == nil {
		return errors.New("binding not found")
	}
	if e := h.OnDeviceAdd(ctx, sdk.DeviceAddRequest{DeviceID: req.DeviceID, DeviceConfig: req.DeviceConfig, AccessToken: token}); e != nil {
		_ = h.OnDeviceDelete(ctx, sdk.DeviceDeleteRequest{DeviceID: req.DeviceID})
		return e
	}
	return nil
}
func (h *handler) OnDeviceDelete(_ context.Context, req sdk.DeviceDeleteRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.bound[req.DeviceID]; old != nil {
		if old.client != nil {
			old.client.Disconnect(100)
		}
		key := groupKey(old.config)
		delete(h.bound, req.DeviceID)
		h.releaseUnusedState(key)
	}
	return nil
}

// Called with h.mu held. Active requests may finish, but the generation
// guard prevents their results from reaching a removed or rotated binding.
func (h *handler) releaseUnusedState(key string) {
	for _, b := range h.bound {
		if groupKey(b.config) == key {
			return
		}
	}
	if cancel := h.cancels[key]; cancel != nil {
		cancel()
	}
	if s := h.states[key]; s != nil {
		if key != groupKey(h.owner.cfg) {
			delete(h.states, key)
		}
		if s.mu.TryLock() {
			s.sid = ""
			s.samples = nil
			s.discoverNext = time.Time{}
			s.next = time.Time{}
			s.client.CloseIdleConnections()
			s.mu.Unlock()
		}
	}
}
func (h *handler) OnEvent(context.Context, sdk.EventNotification) error {
	select {
	case h.reconcile <- struct{}{}:
	default:
	}
	return nil
}
func (h *handler) snapshot() (map[string]map[string]any, map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := map[string]map[string]any{}
	tok := map[string]string{}
	for id, b := range h.bound {
		cfg[id] = clone(b.raw)
		tok[id] = b.token
	}
	return cfg, tok
}
func (h *handler) clearBindings() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, b := range h.bound {
		if b.client != nil {
			b.client.Disconnect(100)
		}
		delete(h.bound, id)
	}
	for k := range h.states {
		h.releaseUnusedState(k)
	}
	h.discoveryOK = false
	h.discoveryUntil = time.Time{}
	h.discoveryNext = time.Time{}
}

type jobBinding struct {
	id, remote string
	generation uint64
}
type pollJob struct {
	key      string
	cfg      pollConfig
	bindings []jobBinding
}

func (h *handler) jobs() []pollJob {
	h.mu.Lock()
	defer h.mu.Unlock()
	groups := map[string]*pollJob{}
	for id, b := range h.bound {
		key := groupKey(b.config)
		if h.active[key] {
			continue
		}
		if groups[key] == nil {
			groups[key] = &pollJob{key: key, cfg: b.config}
		}
		groups[key].bindings = append(groups[key].bindings, jobBinding{id: id, remote: b.remoteID, generation: b.generation})
	}
	out := make([]pollJob, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	return out
}
func (h *handler) runTelemetry(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var workers sync.WaitGroup
	sem := make(chan struct{}, 8)
	defer func() { workers.Wait(); h.clearBindings() }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if h.info.MQTTBroker == "" && h.publishOverride == nil {
				continue
			}
			for _, j := range h.jobs() {
				select {
				case sem <- struct{}{}:
					h.mu.Lock()
					h.active[j.key] = true
					h.mu.Unlock()
					workers.Add(1)
					go func(job pollJob) {
						defer workers.Done()
						defer func() { h.mu.Lock(); delete(h.active, job.key); h.mu.Unlock(); <-sem }()
						h.runJob(ctx, job)
					}(j)
				default:
				}
			}
		}
	}
}
func (h *handler) runJob(ctx context.Context, j pollJob) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h.mu.Lock()
	live := false
	for _, entry := range j.bindings {
		if b := h.bound[entry.id]; b != nil && b.generation == entry.generation {
			live = true
			break
		}
	}
	if !live || h.cancels[j.key] != nil {
		h.mu.Unlock()
		return
	}
	h.cancels[j.key] = cancel
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.cancels, j.key); h.releaseUnusedState(j.key); h.mu.Unlock() }()
	if ctx.Err() != nil {
		return
	}
	st, err := h.stateFor(j.cfg)
	if err != nil {
		return
	}
	samples, seq, problem := st.samplesDue(ctx, j.cfg)
	if problem != nil {
		h.mu.Lock()
		h.discoveryOK = false
		h.discoveryUntil = time.Time{}
		h.mu.Unlock()
	}
	if ctx.Err() != nil || seq == 0 {
		return
	}
	byID := map[string]sample{}
	for _, s := range samples {
		byID[s.ID] = s
	}
	for _, entry := range j.bindings {
		s, found := byID[entry.remote]
		online := problem == nil && found && s.Err == nil
		var payload map[string]any
		if online {
			payload = map[string]any{}
			for k, v := range s.Values {
				payload[k] = v
			}
			payload["observed_at"] = s.Observed.UTC().Format(time.RFC3339Nano)
		}
		h.mu.Lock()
		b := h.bound[entry.id]
		if b != nil && b.generation == entry.generation && b.lastSeq != seq {
			// Mark each attempt once. On later requests the next poll retries a failed MQTT session.
			b.lastSeq = seq
			if err := h.publishLocked(entry.id, b, payload, online); err != nil {
				slog.Warn("MQTT telemetry/status publish failed")
			} else if !online {
				slog.Warn("upstream poll or mapping unavailable")
			}
		}
		h.mu.Unlock()
	}
}
func (h *handler) publishLocked(id string, b *binding, payload map[string]any, online bool) error {
	if h.publishOverride != nil {
		return h.publishOverride(id, b.token, payload, online)
	}
	if h.info.MQTTBroker == "" || b.token == "" {
		return errors.New("MQTT unavailable")
	}
	if b.client == nil || !b.client.IsConnected() {
		if b.client != nil {
			b.client.Disconnect(100)
			b.client = nil
		}
		opts := mqtt.NewClientOptions().AddBroker(h.info.MQTTBroker).SetClientID("pleos-cloud-" + id).SetUsername(b.token).SetConnectTimeout(5 * time.Second).SetAutoReconnect(false)
		c := mqtt.NewClient(opts)
		tok := c.Connect()
		if !tok.WaitTimeout(6*time.Second) || tok.Error() != nil {
			c.Disconnect(100)
			return errors.New("MQTT connect failed")
		}
		b.client = c
	}
	send := func(topic string, msg []byte) error {
		t := b.client.Publish(topic, 1, false, msg)
		if !t.WaitTimeout(5*time.Second) || t.Error() != nil {
			b.client.Disconnect(100)
			b.client = nil
			return errors.New("MQTT publish failed")
		}
		return nil
	}
	status := []byte("0")
	if online {
		body, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("invalid telemetry")
		}
		if err := send("devices/telemetry", body); err != nil {
			return err
		}
		status = []byte("1")
	}
	return send("devices/status/"+id, status)
}
