package main

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
)

// /status format: the same as gateway-status/status.example.json.

type StatusResponse struct {
	GeneratedAt time.Time   `json:"generatedAt"`
	Gateway     GatewayInfo `json:"gateway"`
	Apps        []AppStatus `json:"apps"`
}

type GatewayInfo struct {
	Namespaces               []string `json:"namespaces"`
	NodePort                 int      `json:"nodePort"`
	IdleTimeoutSeconds       int      `json:"idleTimeoutSeconds"`
	DiscoveryIntervalSeconds int      `json:"discoveryIntervalSeconds"`
	// Controls is true when the /control/ routes are on (a control token is configured).
	Controls bool `json:"controls"`
	// MaxReplicas is the most replicas a manual hold or gateway/replicas can ask for.
	MaxReplicas int `json:"maxReplicas"`
}

type AppStatus struct {
	Name                  string     `json:"name"`
	Namespace             string     `json:"namespace"`
	Host                  string     `json:"host"`
	Description           string     `json:"description,omitempty"` // annotation kubernetes.io/description
	Port                  int        `json:"port"`
	State                 string     `json:"state"` // running | waking | stopping | stopped
	ReadyReplicas         int32      `json:"readyReplicas"`
	DesiredReplicas       int32      `json:"desiredReplicas"`
	ActiveRequests        int64      `json:"activeRequests"`
	RequestsPerSecond     float64    `json:"requestsPerSecond"` // average over the last 10 s, 1 decimal place
	LastRequestAt         *time.Time `json:"lastRequestAt"`
	IdleShutdownInSeconds *int       `json:"idleShutdownInSeconds"`
	// ManualReplicas is the replica count someone held the app at through /control/, or null
	// when the gateway scales it on its own.
	ManualReplicas *int32      `json:"manualReplicas"`
	Resources      Resources   `json:"resources"`
	Usage          *Usage      `json:"usage"`
	Pods           []PodStatus `json:"pods"`
}

type Resources struct {
	Limits map[string]string `json:"limits"`
}

type PodStatus struct {
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	Usage *Usage `json:"usage"`
}

type Usage struct {
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

func appState(desired, ready int32) string {
	switch {
	case ready >= 1 && desired >= 1:
		return "running"
	case desired >= 1:
		return "waking"
	case ready >= 1:
		return "stopping"
	default:
		return "stopped"
	}
}

// podLimits sums the limits of the template's containers (the limit of one pod).
func podLimits(spec corev1.PodSpec) map[string]string {
	sum := corev1.ResourceList{}
	for _, c := range spec.Containers {
		for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
			if q, ok := c.Resources.Limits[name]; ok {
				cur := sum[name]
				cur.Add(q)
				sum[name] = cur
			}
		}
	}
	out := map[string]string{}
	for name, q := range sum {
		out[string(name)] = q.String()
	}
	return out
}

func (g *gateway) status(ctx context.Context) StatusResponse {
	now := time.Now()
	resp := StatusResponse{
		GeneratedAt: now.UTC().Truncate(time.Second),
		Gateway: GatewayInfo{
			Namespaces:               g.cfg.Namespaces,
			NodePort:                 g.cfg.NodePort,
			IdleTimeoutSeconds:       int(g.cfg.IdleTimeout / time.Second),
			DiscoveryIntervalSeconds: int(g.cfg.DiscoveryInterval / time.Second),
			Controls:                 g.controlsEnabled(),
			MaxReplicas:              maxWakeReplicas,
		},
		Apps: []AppStatus{},
	}

	apps := g.snapshot()
	order := map[string]int{}
	for i, ns := range g.cfg.Namespaces {
		order[ns] = i
	}
	sort.Slice(apps, func(i, j int) bool {
		if apps[i].namespace != apps[j].namespace {
			return order[apps[i].namespace] < order[apps[j].namespace]
		}
		return apps[i].name < apps[j].name
	})

	usageByNS := map[string]map[string]Usage{}
	for _, a := range apps {
		if _, ok := usageByNS[a.namespace]; !ok {
			usageByNS[a.namespace] = g.metrics.podUsage(ctx, a.namespace)
		}
	}

	for _, a := range apps {
		d := g.cache.deployment(a.namespace, a.name)
		if d == nil {
			continue
		}
		desired, ready := desiredReplicas(d), d.Status.ReadyReplicas
		if a.down.Load() {
			desired = 0 // the gateway already scaled to 0; the watch has not caught up yet
		}
		c := a.counters()
		s := AppStatus{
			Name:              a.name,
			Namespace:         a.namespace,
			Host:              a.host,
			Description:       strings.TrimSpace(d.Annotations[annotationDescription]),
			Port:              a.port,
			State:             appState(desired, ready),
			ReadyReplicas:     ready,
			DesiredReplicas:   desired,
			ActiveRequests:    c.active,
			RequestsPerSecond: math.Round(a.rate(now)*10) / 10,
			Resources:         Resources{Limits: podLimits(d.Spec.Template.Spec)},
			Pods:              []PodStatus{},
		}
		if !c.lastRequest.IsZero() {
			t := c.lastRequest.UTC().Truncate(time.Second)
			s.LastRequestAt = &t
		}
		hold := a.held()
		if hold != noHold {
			s.ManualReplicas = &hold
		}
		if desired >= 1 && c.active == 0 && hold == noHold {
			left := int(math.Ceil((g.cfg.IdleTimeout - now.Sub(c.last)).Seconds()))
			left = max(left, 0)
			s.IdleShutdownInSeconds = &left
		}

		var cpu, mem resource.Quantity
		withUsage := false
		usage := usageByNS[a.namespace]
		for _, p := range g.cache.podsFor(a.namespace, a.selector) {
			ps := PodStatus{Name: p.Name, Ready: podReady(p)}
			if u, ok := usage[p.Name]; ok {
				u := u
				ps.Usage = &u
				cpu.Add(resource.MustParse(u.CPU))
				mem.Add(resource.MustParse(u.Memory))
				withUsage = true
			}
			s.Pods = append(s.Pods, ps)
		}
		if withUsage {
			s.Usage = &Usage{CPU: milli(cpu), Memory: mebi(mem)}
		}
		resp.Apps = append(resp.Apps, s)
	}
	return resp
}

func (g *gateway) handleStatus(w http.ResponseWriter, r *http.Request) {
	if g.cfg.CORSOrigin != "" {
		w.Header().Set("Access-Control-Allow-Origin", g.cfg.CORSOrigin)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "use GET", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(g.status(ctx))
}

// milli formats CPU like kubectl top: "180m".
func milli(q resource.Quantity) string {
	return resource.NewMilliQuantity(q.MilliValue(), resource.DecimalSI).String()
}

// mebi formats memory in Mi (rounded up), e.g. "210Mi".
func mebi(q resource.Quantity) string {
	const mi = 1 << 20
	v := q.Value()
	return resource.NewQuantity((v+mi-1)/mi*mi, resource.BinarySI).String()
}

// metricsCache queries metrics-server (metrics.k8s.io) at most once per TTL
// per namespace. Without metrics-server, usage is null.
type metricsCache struct {
	client metricsclient.Interface // nil disables metrics
	ttl    time.Duration

	mu      sync.Mutex
	entries map[string]metricsEntry
	lastErr map[string]string
}

type metricsEntry struct {
	at    time.Time
	usage map[string]Usage
}

func newMetricsCache(client metricsclient.Interface, ttl time.Duration) *metricsCache {
	return &metricsCache{client: client, ttl: ttl, entries: map[string]metricsEntry{}, lastErr: map[string]string{}}
}

func (m *metricsCache) podUsage(ctx context.Context, ns string) map[string]Usage {
	if m == nil || m.client == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[ns]; ok && time.Since(e.at) < m.ttl {
		return e.usage
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	list, err := m.client.MetricsV1beta1().PodMetricses(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		if msg := err.Error(); m.lastErr[ns] != msg {
			m.lastErr[ns] = msg
			log.Printf("metrics for %s unavailable: %v", ns, err)
		}
		// cache the empty result too, so we do not hammer the API on every /status
		m.entries[ns] = metricsEntry{at: time.Now(), usage: nil}
		return nil
	}
	delete(m.lastErr, ns)
	usage := make(map[string]Usage, len(list.Items))
	for _, pm := range list.Items {
		var cpu, mem resource.Quantity
		for _, c := range pm.Containers {
			cpu.Add(c.Usage[corev1.ResourceCPU])
			mem.Add(c.Usage[corev1.ResourceMemory])
		}
		usage[pm.Name] = Usage{CPU: milli(cpu), Memory: mebi(mem)}
	}
	m.entries[ns] = metricsEntry{at: time.Now(), usage: usage}
	return usage
}
