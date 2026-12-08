package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"
)

var deploymentsGVR = appsv1.SchemeGroupVersion.WithResource("deployments")

func ptr[T any](v T) *T { return &v }

func deployment(ns, name, host, port string, replicas, ready int32) *appsv1.Deployment {
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: ns,
			Labels:      map[string]string{"gateway": "enabled"},
			Annotations: map[string]string{},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr(replicas),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: name,
					Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("256Mi"),
					}},
				}}},
			},
		},
		Status: appsv1.DeploymentStatus{ReadyReplicas: ready},
	}
	if host != "" {
		d.Annotations[annotationHost] = host
	}
	if port != "" {
		d.Annotations[annotationPort] = port
	}
	return d
}

func pod(ns, app, name string, ready bool) *corev1.Pod {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app": app}},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: st}},
		},
	}
}

// harness: fake clientset + cache + gateway apontando para um backend local.
type harness struct {
	t        *testing.T
	cs       *fake.Clientset
	g        *gateway
	backend  *httptest.Server
	updates  atomic.Int32 // UpdateScale chamados
	gets     atomic.Int32 // GetScale chamados
	lastSet  atomic.Int32
	autoBoot bool // ao escalar para N, marca N réplicas prontas (simula o controller)
}

func newHarness(t *testing.T, namespaces []string, objs ...runtime.Object) *harness {
	t.Helper()
	h := &harness{t: t, autoBoot: true}
	h.backend = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "ok host=%s path=%s len=%d", r.Host, r.URL.Path, len(body))
	}))
	t.Cleanup(h.backend.Close)

	h.cs = fake.NewClientset(objs...)
	h.cs.PrependReactor("get", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "scale" {
			return false, nil, nil
		}
		h.gets.Add(1)
		obj, err := h.cs.Tracker().Get(deploymentsGVR, a.GetNamespace(), a.(k8stesting.GetAction).GetName())
		if err != nil {
			return true, nil, err
		}
		d := obj.(*appsv1.Deployment)
		return true, &autoscalingv1.Scale{
			ObjectMeta: metav1.ObjectMeta{Name: d.Name, Namespace: d.Namespace},
			Spec:       autoscalingv1.ScaleSpec{Replicas: desiredReplicas(d)},
		}, nil
	})
	h.cs.PrependReactor("update", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "scale" {
			return false, nil, nil
		}
		h.updates.Add(1)
		s := a.(k8stesting.UpdateAction).GetObject().(*autoscalingv1.Scale)
		h.lastSet.Store(s.Spec.Replicas)
		obj, err := h.cs.Tracker().Get(deploymentsGVR, a.GetNamespace(), s.Name)
		if err != nil {
			return true, nil, err
		}
		d := obj.(*appsv1.Deployment).DeepCopy()
		d.Spec.Replicas = ptr(s.Spec.Replicas)
		if h.autoBoot {
			d.Status.ReadyReplicas = s.Spec.Replicas
		}
		if err := h.cs.Tracker().Update(deploymentsGVR, d, d.Namespace); err != nil {
			return true, nil, err
		}
		return true, s, nil
	})

	cfg := defaultConfig()
	cfg.Namespaces = namespaces
	cfg.UIDir = ""
	h.g = newGateway(cfg, h.cs, nil, newMetricsCache(nil, time.Second))
	h.g.pollEvery = 10 * time.Millisecond
	addr := h.backend.Listener.Addr().String()
	h.g.resolve = func(ns, name string, port int) string { return addr }

	cc, err := newClusterCache(h.cs, namespaces, time.Minute, h.g.rebuild)
	if err != nil {
		t.Fatal(err)
	}
	h.g.cache = cc
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cc.start(ctx)
	if !cc.waitForSync(ctx) {
		t.Fatal("cache não sincronizou")
	}
	h.g.rebuild()
	return h
}

func (h *harness) do(host, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://"+host+path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.g.ServeHTTP(w, r)
	return w
}

// eventually espera o watch entregar uma mudança no cache.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("tempo esgotado esperando: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiscovery(t *testing.T) {
	dup := deployment("pessoal", "books2", "books.site.com", "80", 0, 0)
	h := newHarness(t, []string{"default", "pessoal"},
		deployment("default", "books", "Books.Site.com", "8000", 0, 0),
		deployment("pessoal", "agenda", "agenda.site.com", "3000", 0, 0),
		deployment("default", "semhost", "", "80", 0, 0),
		deployment("default", "portaruim", "x.site.com", "abc", 0, 0),
		deployment("outro", "fora", "fora.site.com", "80", 0, 0), // namespace não observado
		dup,
	)
	g := h.g
	if a, ok := g.lookup("books.site.com"); !ok || a.namespace != "default" || a.port != 8000 {
		t.Fatalf("books: %+v %v", a, ok)
	}
	if a, ok := g.lookup("agenda.site.com"); !ok || a.namespace != "pessoal" {
		t.Fatalf("agenda: %+v %v", a, ok)
	}
	for _, host := range []string{"x.site.com", "fora.site.com"} {
		if _, ok := g.lookup(host); ok {
			t.Errorf("%s não devia ser publicado", host)
		}
	}
	if n := len(g.snapshot()); n != 2 {
		t.Errorf("apps = %d, quero 2", n)
	}

	// endereço real do Service
	real := newGateway(defaultConfig(), nil, nil, nil)
	if got := real.resolve("pessoal", "agenda", 3000); got != "agenda.pessoal.svc.cluster.local:3000" {
		t.Errorf("resolve = %s", got)
	}

	// Deployment novo chega pelo watch e mantém os contadores dos antigos.
	books, _ := g.lookup("books.site.com")
	books.begin()
	books.end()
	if _, err := h.cs.AppsV1().Deployments("default").Create(context.Background(),
		deployment("default", "fotos", "fotos.site.com", "8000", 0, 0), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "fotos publicado", func() bool { _, ok := g.lookup("fotos.site.com"); return ok })
	if again, _ := g.lookup("books.site.com"); again != books {
		t.Error("books foi recriado e perdeu os contadores")
	}

	// Remoção também chega pelo watch.
	if err := h.cs.AppsV1().Deployments("pessoal").Delete(context.Background(), "agenda", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "agenda removido", func() bool { _, ok := g.lookup("agenda.site.com"); return !ok })
}

func TestUnknownHost(t *testing.T) {
	h := newHarness(t, []string{"default"})
	if w := h.do("nada.site.com", "/", ""); w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
}

func TestRunningAppSkipsAPI(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	for i := 0; i < 5; i++ {
		w := h.do("books.site.com:443", "/livros", "abc")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "path=/livros len=3") {
			t.Fatalf("resposta %d %q", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "host=books.site.com:443") {
			t.Errorf("Host original não foi repassado: %q", w.Body.String())
		}
	}
	if n := h.gets.Load() + h.updates.Load(); n != 0 {
		t.Errorf("chamou a API %d vezes com o app ligado", n)
	}
}

func TestColdStartConcurrent(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 0, 0))
	var wg sync.WaitGroup
	codes := make([]int, 20)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = h.do("books.site.com", "/", strings.Repeat("x", 1<<20)).Code
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Errorf("requisição %d: %d", i, c)
		}
	}
	if n := h.updates.Load(); n != 1 {
		t.Errorf("UpdateScale chamado %d vezes, quero 1", n)
	}
	if h.lastSet.Load() != 1 {
		t.Errorf("escalou para %d", h.lastSet.Load())
	}
}

func TestWakeReplicasAnnotation(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want int32
	}{{"", 1}, {"3", 3}, {" 2 ", 2}, {"0", 1}, {"-4", 1}, {"abc", 1}, {"50", maxWakeReplicas}} {
		d := deployment("default", "books", "books.site.com", "8000", 0, 0)
		if tc.val != "" {
			d.Annotations[annotationReplicas] = tc.val
		}
		if got := wakeReplicas(d); got != tc.want {
			t.Errorf("gateway/replicas=%q: %d, quero %d", tc.val, got, tc.want)
		}
	}

	d := deployment("default", "books", "books.site.com", "8000", 0, 0)
	d.Annotations[annotationReplicas] = "3"
	h := newHarness(t, []string{"default"}, d)
	if w := h.do("books.site.com", "/", ""); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if h.lastSet.Load() != 3 {
		t.Errorf("acordou com %d réplicas, quero 3", h.lastSet.Load())
	}
}

func TestRequestsPerSecond(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	for range 25 {
		if w := h.do("books.site.com", "/", ""); w.Code != 200 {
			t.Fatalf("status %d", w.Code)
		}
	}
	a, _ := h.g.lookup("books.site.com")
	now := time.Now()
	if r := a.rate(now.Add(-time.Second)); r != 0 {
		t.Errorf("antes das requisições: %v req/s, quero 0", r)
	}
	// As 25 terminaram neste segundo ou no anterior: no próximo segundo fechado entram todas.
	if r := a.rate(now.Add(2 * time.Second)); r != 2.5 {
		t.Errorf("logo depois: %v req/s, quero 2.5", r)
	}
	if r := a.rate(now.Add((rateWindow + 2) * time.Second)); r != 0 {
		t.Errorf("fora da janela: %v req/s, quero 0", r)
	}

	// Baldes reaproveitados: segundos antigos no mesmo índice não somam.
	var b app
	base := time.Unix(1_000_000, 0)
	for i := range 30 { // 30 s seguidos, 2 por segundo
		for range 2 {
			b.countDone(base.Add(time.Duration(i) * time.Second))
		}
	}
	if r := b.rate(base.Add(30 * time.Second)); r != 2 {
		t.Errorf("carga constante: %v req/s, quero 2", r)
	}
}

func TestWakeTimeout(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 0, 0))
	h.autoBoot = false // o pod nunca fica pronto
	h.g.cfg.WakeTimeout = 150 * time.Millisecond
	w := h.do("books.site.com", "/", "")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	a, _ := h.g.lookup("books.site.com")
	if a.counters().active != 0 {
		t.Error("contador de ativas não voltou a 0")
	}
}

func TestReaper(t *testing.T) {
	h := newHarness(t, []string{"default"},
		deployment("default", "books", "books.site.com", "8000", 1, 1),
		deployment("default", "fotos", "fotos.site.com", "8000", 1, 1),
		deployment("default", "wiki", "wiki.site.com", "8000", 0, 0),
	)
	g := h.g
	g.cfg.IdleTimeout = time.Minute
	books, _ := g.lookup("books.site.com")
	fotos, _ := g.lookup("fotos.site.com")
	wiki, _ := g.lookup("wiki.site.com")
	old := time.Now().Add(-2 * time.Minute)
	for _, a := range []*app{books, fotos, wiki} {
		a.mu.Lock()
		a.last = old
		a.mu.Unlock()
	}
	fotos.begin() // fotos tem requisição em andamento
	fotos.mu.Lock()
	fotos.last = old
	fotos.mu.Unlock()

	g.reapOnce(context.Background())
	if n := h.updates.Load(); n != 1 || h.lastSet.Load() != 0 {
		t.Fatalf("updates=%d lastSet=%d; quero só books para 0", n, h.lastSet.Load())
	}
	if !books.down.Load() || fotos.down.Load() {
		t.Error("estado down errado")
	}
	if n := h.gets.Load(); n != 1 {
		t.Errorf("GetScale chamado %d vezes; wiki já desligado não devia consultar a API", n)
	}

	// Antes do watch trazer a escala, o /status já mostra books desligando.
	st := g.status(context.Background())
	if s := st.Apps[0]; s.Name != "books" || s.DesiredReplicas != 0 {
		t.Errorf("books no status: %+v", s)
	}

	// Requisição nova acorda de novo, mesmo com o cache atrasado.
	if w := h.do("books.site.com", "/", ""); w.Code != 200 {
		t.Fatalf("acordar de novo: %d", w.Code)
	}
	if h.lastSet.Load() != 1 || books.down.Load() {
		t.Errorf("não voltou para 1 (lastSet=%d)", h.lastSet.Load())
	}

	// Recém-usado: o reaper não mexe.
	before := h.updates.Load()
	g.reapOnce(context.Background())
	if h.updates.Load() != before {
		t.Error("reaper desligou app recém-usado")
	}
}

func TestStatus(t *testing.T) {
	stopping := deployment("default", "fotos", "fotos.site.com", "8000", 0, 1)
	h := newHarness(t, []string{"default", "pessoal"},
		deployment("default", "books", "books.site.com", "8080", 3, 2),
		stopping,
		deployment("pessoal", "agenda", "agenda.site.com", "3000", 1, 0),
		deployment("pessoal", "wiki", "wiki.site.com", "8080", 0, 0),
		pod("default", "books", "books-a", true),
		pod("default", "books", "books-b", true),
		pod("default", "books", "books-c", false),
		pod("default", "fotos", "fotos-a", true),
		pod("pessoal", "agenda", "agenda-a", false),
		pod("default", "outro", "outro-a", true),
	)
	mcs := metricsfake.NewSimpleClientset()
	mcs.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		list := &metricsv1beta1.PodMetricsList{}
		if a.GetNamespace() == "default" {
			for name, u := range map[string][2]string{"books-a": {"140m", "150Mi"}, "books-b": {"95m", "100Mi"}} {
				list.Items = append(list.Items, metricsv1beta1.PodMetrics{
					ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
					Containers: []metricsv1beta1.ContainerMetrics{
						{Name: "app", Usage: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(u[0]), corev1.ResourceMemory: resource.MustParse(u[1])}},
						{Name: "sidecar", Usage: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("5m"), corev1.ResourceMemory: resource.MustParse("1Mi")}},
					},
				})
			}
		}
		return true, list, nil
	})
	h.g.metrics = newMetricsCache(mcs, time.Minute)

	books, _ := h.g.lookup("books.site.com")
	books.begin()
	agenda, _ := h.g.lookup("agenda.site.com")
	agenda.begin()
	agenda.end()

	srv := httptest.NewServer(h.g.adminHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type %q", ct)
	}
	var st StatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(st.Gateway.Namespaces, ","); got != "default,pessoal" {
		t.Errorf("namespaces %s", got)
	}
	if st.Gateway.NodePort != 30080 || st.Gateway.IdleTimeoutSeconds != 600 || st.Gateway.DiscoveryIntervalSeconds != 15 {
		t.Errorf("gateway %+v", st.Gateway)
	}
	var names []string
	byName := map[string]AppStatus{}
	for _, a := range st.Apps {
		names = append(names, a.Namespace+"/"+a.Name)
		byName[a.Name] = a
	}
	if got := strings.Join(names, " "); got != "default/books default/fotos pessoal/agenda pessoal/wiki" {
		t.Errorf("ordem %s", got)
	}
	for name, want := range map[string]string{"books": "running", "fotos": "stopping", "agenda": "waking", "wiki": "stopped"} {
		if byName[name].State != want {
			t.Errorf("%s: estado %s, quero %s", name, byName[name].State, want)
		}
	}

	b := byName["books"]
	if b.ReadyReplicas != 2 || b.DesiredReplicas != 3 || b.ActiveRequests != 1 || b.IdleShutdownInSeconds != nil || b.LastRequestAt == nil {
		t.Errorf("books %+v", b)
	}
	if b.Resources.Limits["cpu"] != "500m" || b.Resources.Limits["memory"] != "256Mi" {
		t.Errorf("limites %v", b.Resources.Limits)
	}
	if len(b.Pods) != 3 || b.Pods[0].Name != "books-a" || !b.Pods[0].Ready || b.Pods[2].Ready {
		t.Errorf("pods %+v", b.Pods)
	}
	if u := b.Pods[0].Usage; u == nil || u.CPU != "145m" || u.Memory != "151Mi" {
		t.Errorf("uso de books-a %+v", u)
	}
	if b.Pods[2].Usage != nil {
		t.Error("books-c sem métricas devia ser null")
	}
	if b.Usage == nil || b.Usage.CPU != "245m" || b.Usage.Memory != "252Mi" {
		t.Errorf("uso de books %+v", b.Usage)
	}

	a := byName["agenda"]
	if a.Usage != nil || len(a.Pods) != 1 || a.IdleShutdownInSeconds == nil || *a.IdleShutdownInSeconds < 590 {
		t.Errorf("agenda %+v", a)
	}
	w := byName["wiki"]
	if w.LastRequestAt != nil || w.IdleShutdownInSeconds != nil || len(w.Pods) != 0 {
		t.Errorf("wiki %+v", w)
	}

	// JSON cru: campos null e listas vazias como o painel espera.
	raw, _ := json.Marshal(w)
	for _, want := range []string{`"usage":null`, `"pods":[]`, `"lastRequestAt":null`, `"idleShutdownInSeconds":null`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("wiki sem %s: %s", want, raw)
		}
	}
}

func TestStatusMatchesExampleContract(t *testing.T) {
	// Os campos do Go precisam bater com status.example.json do painel.
	example, err := os.ReadFile(filepath.Join("testdata", "status.example.json"))
	if err != nil {
		t.Skip("testdata/status.example.json ausente")
	}
	var st StatusResponse
	dec := json.NewDecoder(strings.NewReader(string(example)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		t.Fatalf("exemplo tem campo que o Go não conhece: %v", err)
	}
	if len(st.Apps) == 0 {
		t.Fatal("exemplo sem apps")
	}
}

func TestUI(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!DOCTYPE html><html><head><title>x</title></head></html>"), 0o644)
	os.MkdirAll(filepath.Join(dir, "js"), 0o755)
	os.WriteFile(filepath.Join(dir, "js", "app.js"), []byte("console.log(1)"), 0o644)

	g := newGateway(defaultConfig(), nil, nil, nil)
	g.cfg.UIDir = dir
	srv := httptest.NewServer(g.adminHandler())
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	resp, _ := client.Get(srv.URL + "/")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/ui/" {
		t.Errorf("/ → %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = client.Get(srv.URL + "/ui/")
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `<head>`+"\n"+`<meta name="status-url" content="/status">`) {
		t.Errorf("meta não injetada: %s", body)
	}
	resp, _ = client.Get(srv.URL + "/ui/js/app.js")
	body, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "console.log(1)" {
		t.Errorf("js: %d %s", resp.StatusCode, body)
	}
	resp, _ = client.Get(srv.URL + "/readyz")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("readyz sem cache: %d", resp.StatusCode)
	}
}

func TestConfig(t *testing.T) {
	env := map[string]string{
		"GATEWAY_NAMESPACES":   " default, pessoal ,,default",
		"GATEWAY_IDLE_TIMEOUT": "5m",
		"GATEWAY_UI_DIR":       "",
	}
	c, err := loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Namespaces, ",") != "default,pessoal" || c.IdleTimeout != 5*time.Minute || c.UIDir != "" || c.Addr != ":8080" {
		t.Errorf("%+v", c)
	}
	env["GATEWAY_WAKE_TIMEOUT"] = "dez"
	if _, err := loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err == nil {
		t.Error("duração inválida devia falhar")
	}
}

func TestProxyStreamsLargeUpload(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	gw := httptest.NewServer(h.g)
	defer gw.Close()
	const size = 64 << 20
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/upload", io.LimitReader(zeroReader{}, size))
	req.Host = "books.site.com"
	req.ContentLength = size
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if want := fmt.Sprintf("len=%d", size); !strings.Contains(string(body), want) {
		t.Errorf("upload: %s", body)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
