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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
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

// harness: fake clientset + cache + gateway pointed at a local backend.
type harness struct {
	t        *testing.T
	cs       *fake.Clientset
	g        *gateway
	backend  *httptest.Server
	updates  atomic.Int32 // UpdateScale calls
	gets     atomic.Int32 // GetScale calls
	lastSet  atomic.Int32
	autoBoot bool // when scaling to N, mark N replicas ready (simulates the controller)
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
		t.Fatal("cache did not sync")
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

// eventually waits for the watch to deliver a change to the cache.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiscovery(t *testing.T) {
	dup := deployment("personal", "books2", "books.site.com", "80", 0, 0)
	h := newHarness(t, []string{"default", "personal"},
		deployment("default", "books", "Books.Site.com", "8000", 0, 0),
		deployment("personal", "agenda", "agenda.site.com", "3000", 0, 0),
		deployment("default", "nohost", "", "80", 0, 0),
		deployment("default", "badport", "x.site.com", "abc", 0, 0),
		deployment("other", "outside", "outside.site.com", "80", 0, 0), // namespace not watched
		dup,
	)
	g := h.g
	if a, ok := g.lookup("books.site.com"); !ok || a.namespace != "default" || a.port != 8000 {
		t.Fatalf("books: %+v %v", a, ok)
	}
	if a, ok := g.lookup("agenda.site.com"); !ok || a.namespace != "personal" {
		t.Fatalf("agenda: %+v %v", a, ok)
	}
	for _, host := range []string{"x.site.com", "outside.site.com"} {
		if _, ok := g.lookup(host); ok {
			t.Errorf("%s should not be published", host)
		}
	}
	if n := len(g.snapshot()); n != 2 {
		t.Errorf("apps = %d, want 2", n)
	}

	// real Service address
	real := newGateway(defaultConfig(), nil, nil, nil)
	if got := real.resolve("personal", "agenda", 3000); got != "agenda.personal.svc.cluster.local:3000" {
		t.Errorf("resolve = %s", got)
	}

	// A new Deployment arrives via watch, and existing ones keep their counters.
	books, _ := g.lookup("books.site.com")
	books.begin()
	books.end()
	if _, err := h.cs.AppsV1().Deployments("default").Create(context.Background(),
		deployment("default", "photos", "photos.site.com", "8000", 0, 0), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "photos published", func() bool { _, ok := g.lookup("photos.site.com"); return ok })
	if again, _ := g.lookup("books.site.com"); again != books {
		t.Error("books was recreated and lost its counters")
	}

	// Removal also arrives via watch.
	if err := h.cs.AppsV1().Deployments("personal").Delete(context.Background(), "agenda", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "agenda removed", func() bool { _, ok := g.lookup("agenda.site.com"); return !ok })
}

func TestUnknownHost(t *testing.T) {
	h := newHarness(t, []string{"default"})
	if w := h.do("nothing.site.com", "/", ""); w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
}

func TestRunningAppSkipsAPI(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	for i := 0; i < 5; i++ {
		w := h.do("books.site.com:443", "/books", "abc")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "path=/books len=3") {
			t.Fatalf("response %d %q", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "host=books.site.com:443") {
			t.Errorf("original Host was not forwarded: %q", w.Body.String())
		}
	}
	if n := h.gets.Load() + h.updates.Load(); n != 0 {
		t.Errorf("called the API %d times with the app running", n)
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
			t.Errorf("request %d: %d", i, c)
		}
	}
	if n := h.updates.Load(); n != 1 {
		t.Errorf("UpdateScale called %d times, want 1", n)
	}
	if h.lastSet.Load() != 1 {
		t.Errorf("scaled to %d", h.lastSet.Load())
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
			t.Errorf("gateway/replicas=%q: %d, want %d", tc.val, got, tc.want)
		}
	}

	d := deployment("default", "books", "books.site.com", "8000", 0, 0)
	d.Annotations[annotationReplicas] = "3"
	h := newHarness(t, []string{"default"}, d)
	if w := h.do("books.site.com", "/", ""); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if h.lastSet.Load() != 3 {
		t.Errorf("woke up with %d replicas, want 3", h.lastSet.Load())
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
		t.Errorf("before the requests: %v req/s, want 0", r)
	}
	// All 25 finished in this second or the previous one: the next closed second counts them all.
	if r := a.rate(now.Add(2 * time.Second)); r != 2.5 {
		t.Errorf("right after: %v req/s, want 2.5", r)
	}
	if r := a.rate(now.Add((rateWindow + 2) * time.Second)); r != 0 {
		t.Errorf("outside the window: %v req/s, want 0", r)
	}

	// Reused buckets: old seconds at the same index are not counted.
	var b app
	base := time.Unix(1_000_000, 0)
	for i := range 30 { // 30 s in a row, 2 per second
		for range 2 {
			b.countDone(base.Add(time.Duration(i) * time.Second))
		}
	}
	if r := b.rate(base.Add(30 * time.Second)); r != 2 {
		t.Errorf("steady load: %v req/s, want 2", r)
	}
}

func TestWakeTimeout(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 0, 0))
	h.autoBoot = false // the pod never becomes ready
	h.g.cfg.WakeTimeout = 150 * time.Millisecond
	w := h.do("books.site.com", "/", "")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	a, _ := h.g.lookup("books.site.com")
	if a.counters().active != 0 {
		t.Error("active counter did not return to 0")
	}
	if n := h.g.waiting.Load(); n != 0 {
		t.Errorf("%d cold-start slot(s) still taken after the timeout", n)
	}
}

func TestColdStartWaiterCap(t *testing.T) {
	h := newHarness(t, []string{"default"},
		deployment("default", "books", "books.site.com", "8000", 0, 0),
		deployment("default", "photos", "photos.site.com", "8000", 1, 1),
	)
	h.autoBoot = false // books stays down until the test marks it ready
	h.g.cfg.MaxWakeWaiters = 3
	h.g.cfg.WakeTimeout = 10 * time.Second

	// Fill the cap with requests waiting on books.
	codes := make(chan int, 3)
	for range 3 {
		go func() { codes <- h.do("books.site.com", "/", "").Code }()
	}
	eventually(t, "3 requests waiting", func() bool { return h.g.waiting.Load() == 3 })

	// The next one is turned away at once, with Retry-After.
	start := time.Now()
	w := h.do("books.site.com", "/", "")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("overflow: status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("overflow took %s to be answered; it should not wait", d)
	}
	if n := h.g.waiting.Load(); n != 3 {
		t.Errorf("waiting = %d after the overflow, want 3", n)
	}

	// A running app needs no slot, so the full cap does not touch it.
	if w := h.do("photos.site.com", "/", ""); w.Code != 200 {
		t.Errorf("running app while the cap is full: %d", w.Code)
	}

	// books comes up: the admitted requests are served and give their slots back.
	eventually(t, "books scaled up", func() bool { return h.updates.Load() == 1 })
	obj, err := h.cs.Tracker().Get(deploymentsGVR, "default", "books")
	if err != nil {
		t.Fatal(err)
	}
	d := obj.(*appsv1.Deployment).DeepCopy()
	d.Spec.Replicas = ptr(int32(1))
	d.Status.ReadyReplicas = 1
	if err := h.cs.Tracker().Update(deploymentsGVR, d, "default"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		select {
		case c := <-codes:
			if c != 200 {
				t.Errorf("admitted request: %d, want 200", c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("admitted requests were not served after the app came up")
		}
	}
	if n := h.g.waiting.Load(); n != 0 {
		t.Errorf("waiting = %d after the cold start, want 0", n)
	}
	if w := h.do("books.site.com", "/", ""); w.Code != 200 {
		t.Errorf("after the cold start: %d", w.Code)
	}
}

func TestReaper(t *testing.T) {
	h := newHarness(t, []string{"default"},
		deployment("default", "books", "books.site.com", "8000", 1, 1),
		deployment("default", "photos", "photos.site.com", "8000", 1, 1),
		deployment("default", "wiki", "wiki.site.com", "8000", 0, 0),
	)
	g := h.g
	g.cfg.IdleTimeout = time.Minute
	books, _ := g.lookup("books.site.com")
	photos, _ := g.lookup("photos.site.com")
	wiki, _ := g.lookup("wiki.site.com")
	old := time.Now().Add(-2 * time.Minute)
	for _, a := range []*app{books, photos, wiki} {
		a.mu.Lock()
		a.last = old
		a.mu.Unlock()
	}
	photos.begin() // photos has a request in flight
	photos.mu.Lock()
	photos.last = old
	photos.mu.Unlock()

	g.reapOnce(context.Background())
	if n := h.updates.Load(); n != 1 || h.lastSet.Load() != 0 {
		t.Fatalf("updates=%d lastSet=%d; want only books scaled to 0", n, h.lastSet.Load())
	}
	if !books.down.Load() || photos.down.Load() {
		t.Error("wrong down state")
	}
	if n := h.gets.Load(); n != 1 {
		t.Errorf("GetScale called %d times; wiki, already stopped, should not query the API", n)
	}

	// Before the watch delivers the scale, /status already shows books stopping.
	st := g.status(context.Background())
	if s := st.Apps[0]; s.Name != "books" || s.DesiredReplicas != 0 {
		t.Errorf("books in status: %+v", s)
	}

	// A new request wakes it up again, even with a stale cache.
	if w := h.do("books.site.com", "/", ""); w.Code != 200 {
		t.Fatalf("wake again: %d", w.Code)
	}
	if h.lastSet.Load() != 1 || books.down.Load() {
		t.Errorf("did not go back to 1 (lastSet=%d)", h.lastSet.Load())
	}

	// Recently used: the reaper leaves it alone.
	before := h.updates.Load()
	g.reapOnce(context.Background())
	if h.updates.Load() != before {
		t.Error("reaper shut down a recently used app")
	}
}

func TestStatus(t *testing.T) {
	stopping := deployment("default", "photos", "photos.site.com", "8000", 0, 1)
	h := newHarness(t, []string{"default", "personal"},
		deployment("default", "books", "books.site.com", "8000", 3, 2),
		stopping,
		deployment("personal", "agenda", "agenda.site.com", "3000", 1, 0),
		deployment("personal", "wiki", "wiki.site.com", "8080", 0, 0),
		pod("default", "books", "books-a", true),
		pod("default", "books", "books-b", true),
		pod("default", "books", "books-c", false),
		pod("default", "photos", "photos-a", true),
		pod("personal", "agenda", "agenda-a", false),
		pod("default", "other", "other-a", true),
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

	if got := strings.Join(st.Gateway.Namespaces, ","); got != "default,personal" {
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
	if got := strings.Join(names, " "); got != "default/books default/photos personal/agenda personal/wiki" {
		t.Errorf("order %s", got)
	}
	for name, want := range map[string]string{"books": "running", "photos": "stopping", "agenda": "waking", "wiki": "stopped"} {
		if byName[name].State != want {
			t.Errorf("%s: state %s, want %s", name, byName[name].State, want)
		}
	}

	b := byName["books"]
	if b.ReadyReplicas != 2 || b.DesiredReplicas != 3 || b.ActiveRequests != 1 || b.IdleShutdownInSeconds != nil || b.LastRequestAt == nil {
		t.Errorf("books %+v", b)
	}
	if b.Resources.Limits["cpu"] != "500m" || b.Resources.Limits["memory"] != "256Mi" {
		t.Errorf("limits %v", b.Resources.Limits)
	}
	if len(b.Pods) != 3 || b.Pods[0].Name != "books-a" || !b.Pods[0].Ready || b.Pods[2].Ready {
		t.Errorf("pods %+v", b.Pods)
	}
	if u := b.Pods[0].Usage; u == nil || u.CPU != "145m" || u.Memory != "151Mi" {
		t.Errorf("books-a usage %+v", u)
	}
	if b.Pods[2].Usage != nil {
		t.Error("books-c without metrics should be null")
	}
	if b.Usage == nil || b.Usage.CPU != "245m" || b.Usage.Memory != "252Mi" {
		t.Errorf("books usage %+v", b.Usage)
	}

	a := byName["agenda"]
	if a.Usage != nil || len(a.Pods) != 1 || a.IdleShutdownInSeconds == nil || *a.IdleShutdownInSeconds < 590 {
		t.Errorf("agenda %+v", a)
	}
	w := byName["wiki"]
	if w.LastRequestAt != nil || w.IdleShutdownInSeconds != nil || len(w.Pods) != 0 {
		t.Errorf("wiki %+v", w)
	}

	// Raw JSON: null fields and empty lists, as the dashboard expects.
	raw, _ := json.Marshal(w)
	for _, want := range []string{`"usage":null`, `"pods":[]`, `"lastRequestAt":null`, `"idleShutdownInSeconds":null`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("wiki missing %s: %s", want, raw)
		}
	}
}

func TestStatusMatchesExampleContract(t *testing.T) {
	// The Go fields must match the dashboard's status.example.json.
	example, err := os.ReadFile(filepath.Join("testdata", "status.example.json"))
	if err != nil {
		t.Skip("testdata/status.example.json missing")
	}
	var st StatusResponse
	dec := json.NewDecoder(strings.NewReader(string(example)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		t.Fatalf("example has a field Go does not know: %v", err)
	}
	if len(st.Apps) == 0 {
		t.Fatal("example has no apps")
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
		t.Errorf("meta not injected: %s", body)
	}
	resp, _ = client.Get(srv.URL + "/ui/js/app.js")
	body, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "console.log(1)" {
		t.Errorf("js: %d %s", resp.StatusCode, body)
	}
	resp, _ = client.Get(srv.URL + "/readyz")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("readyz without cache: %d", resp.StatusCode)
	}
}

func TestConfig(t *testing.T) {
	env := map[string]string{
		"GATEWAY_NAMESPACES":   " default, personal ,,default",
		"GATEWAY_IDLE_TIMEOUT": "5m",
		"GATEWAY_UI_DIR":       "",
	}
	c, err := loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Namespaces, ",") != "default,personal" || c.IdleTimeout != 5*time.Minute || c.UIDir != "" || c.Addr != ":8080" {
		t.Errorf("%+v", c)
	}
	if c.MaxWakeWaiters != defaultMaxWakeWaiters {
		t.Errorf("MaxWakeWaiters = %d, want the default %d", c.MaxWakeWaiters, defaultMaxWakeWaiters)
	}
	env["GATEWAY_MAX_WAKE_WAITERS"] = "25"
	if c, err := loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err != nil || c.MaxWakeWaiters != 25 {
		t.Errorf("GATEWAY_MAX_WAKE_WAITERS=25: %d, %v", c.MaxWakeWaiters, err)
	}
	for _, bad := range []string{"0", "-1", "many"} {
		env["GATEWAY_MAX_WAKE_WAITERS"] = bad
		if _, err := loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err == nil {
			t.Errorf("GATEWAY_MAX_WAKE_WAITERS=%q should fail", bad)
		}
	}
	delete(env, "GATEWAY_MAX_WAKE_WAITERS")
	env["GATEWAY_WAKE_TIMEOUT"] = "ten"
	if _, err := loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err == nil {
		t.Error("invalid duration should fail")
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

func service(ns, name string, ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       corev1.ServiceSpec{Ports: ports},
	}
}

// slice is an EndpointSlice in "default" of Service svc with one port
// (portName → port) and one endpoint per address; ready=nil leaves the
// condition unset ("unknown").
func slice(name, svc string, family discoveryv1.AddressType, portName string, port int32, ready *bool, addrs ...string) *discoveryv1.EndpointSlice {
	s := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{discoveryv1.LabelServiceName: svc}},
		AddressType: family,
		Ports:       []discoveryv1.EndpointPort{{Name: ptr(portName), Port: ptr(port), Protocol: ptr(corev1.ProtocolTCP)}},
	}
	for _, a := range addrs {
		s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Addresses: []string{a}, Conditions: discoveryv1.EndpointConditions{Ready: ready}})
	}
	return s
}

// podServer is a stand-in for one pod: it counts the requests it serves.
func podServer(t *testing.T) (*httptest.Server, *atomic.Int32, int32) {
	t.Helper()
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprintf(w, "ok host=%s", r.Host)
	}))
	t.Cleanup(s.Close)
	_, port, _ := strings.Cut(s.Listener.Addr().String(), ":")
	n, _ := strconv.Atoi(port)
	return s, &hits, int32(n)
}

// Issue #1: with several replicas, requests must reach every ready pod, not
// only the one the first keep-alive connections went to.
func TestBalancesAcrossReadyEndpoints(t *testing.T) {
	_, hitsA, portA := podServer(t)
	_, hitsB, portB := podServer(t)
	_, hitsC, portC := podServer(t)
	v4 := discoveryv1.AddressTypeIPv4
	h := newHarness(t, []string{"default"},
		deployment("default", "books", "books.site.com", "8000", 3, 3),
		service("default", "books",
			corev1.ServicePort{Name: "metrics", Port: 9000},
			corev1.ServicePort{Name: "http", Port: 8000}),
		slice("books-a", "books", v4, "http", portA, ptr(true), "127.0.0.1"),
		slice("books-b", "books", v4, "http", portB, nil, "127.0.0.1"),          // Ready unset counts as ready
		slice("books-c", "books", v4, "http", portC, ptr(false), "127.0.0.1"),   // not ready
		slice("books-m", "books", v4, "metrics", portC, ptr(true), "127.0.0.1"), // another Service port
		slice("other-a", "other", v4, "http", portC, ptr(true), "127.0.0.1"),    // another Service
	)
	for i := range 10 {
		w := h.do("books.site.com", "/", "")
		// The harness backend (the Service address) answers with "path=", the pods without it.
		if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, "host=books.site.com") || strings.Contains(body, "path=") {
			t.Fatalf("request %d: %d %q", i, w.Code, body)
		}
	}
	if hitsA.Load() != 5 || hitsB.Load() != 5 || hitsC.Load() != 0 {
		t.Errorf("hits a=%d b=%d c=%d, want 5 5 0", hitsA.Load(), hitsB.Load(), hitsC.Load())
	}

	// Without endpoint information the gateway falls back to the Service address.
	for _, name := range []string{"books-a", "books-b"} {
		if err := h.cs.DiscoveryV1().EndpointSlices("default").Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "endpoints gone", func() bool { return len(h.g.cache.endpoints("default", "books", 8000)) == 0 })
	if w := h.do("books.site.com", "/", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "path=/") {
		t.Errorf("fallback: %d %q", w.Code, w.Body.String())
	}
}

func TestEndpoints(t *testing.T) {
	v4, v6 := discoveryv1.AddressTypeIPv4, discoveryv1.AddressTypeIPv6
	h := newHarness(t, []string{"default"},
		service("default", "dual", corev1.ServicePort{Port: 80}),
		slice("dual-4", "dual", v4, "", 8080, ptr(true), "10.0.0.2", "10.0.0.1"),
		slice("dual-4b", "dual", v4, "", 8080, ptr(true), "10.0.0.1"), // same address twice
		slice("dual-6", "dual", v6, "", 8080, ptr(true), "fd00::1"),
		service("default", "six", corev1.ServicePort{Port: 80}),
		slice("six-6", "six", v6, "", 8080, ptr(true), "fd00::1"),
		service("default", "udp", corev1.ServicePort{Port: 53, Protocol: corev1.ProtocolUDP}),
	)
	c := h.g.cache
	for _, tc := range []struct {
		name string
		port int
		want string
	}{
		{"dual", 80, "10.0.0.1:8080 10.0.0.2:8080"},
		{"dual", 81, ""}, // no such Service port
		{"six", 80, "[fd00::1]:8080"},
		{"udp", 53, ""},     // not TCP
		{"missing", 80, ""}, // no Service
	} {
		if got := strings.Join(c.endpoints("default", tc.name, tc.port), " "); got != tc.want {
			t.Errorf("%s:%d = %q, want %q", tc.name, tc.port, got, tc.want)
		}
	}
}
