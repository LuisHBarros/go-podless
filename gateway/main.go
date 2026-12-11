// Scale-to-zero gateway for K3s: picks the app by the Host header, scales its
// Deployment up when a request arrives, holds the request until the pod
// answers, and scales it back to 0 after a period without traffic.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	cfg, err := loadConfig(os.LookupEnv)
	if err != nil {
		log.Fatal(err)
	}

	rc, err := restConfig()
	if err != nil {
		log.Fatal(err)
	}
	k8s, err := kubernetes.NewForConfig(rc)
	if err != nil {
		log.Fatal(err)
	}
	mc, err := metricsclient.NewForConfig(rc)
	if err != nil {
		log.Fatal(err)
	}

	if cfg.ControlWarning != "" {
		log.Printf("WARNING: %s", cfg.ControlWarning)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	g := newGateway(cfg, k8s, nil, newMetricsCache(mc, cfg.MetricsTTL))
	cc, err := newClusterCache(k8s, cfg.Namespaces, cfg.DiscoveryInterval, g.rebuild)
	if err != nil {
		log.Fatal(err)
	}
	g.cache = cc
	cc.start(ctx)

	syncCtx, cancel := context.WithTimeout(ctx, time.Minute)
	ok := cc.waitForSync(syncCtx)
	cancel()
	if !ok {
		log.Fatal("Kubernetes cache did not sync; check the RBAC in every namespace of GATEWAY_NAMESPACES")
	}
	g.rebuild()
	log.Printf("watching %s; %d app(s); idle after %s", strings.Join(cfg.Namespaces, ", "), len(g.snapshot()), cfg.IdleTimeout)
	if g.controlsEnabled() {
		log.Print("manual controls on: /control/ needs the control token")
	} else {
		log.Print("manual controls off: no control token")
	}

	if cfg.UIDir != "" {
		if _, err := os.Stat(cfg.UIDir); err != nil {
			log.Printf("dashboard unavailable: %v", err)
		}
	}

	go g.reap(ctx)

	servers := []*http.Server{
		{Addr: cfg.Addr, Handler: g, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute},
		{Addr: cfg.AdminAddr, Handler: g.adminHandler(), ReadHeaderTimeout: 10 * time.Second},
	}
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("listening on %s", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("%s: %v", s.Addr, err)
				stop()
			}
		}()
	}

	<-ctx.Done()
	log.Print("shutting down")
	g.load.stop() // a load test does not outlive the gateway
	shutdown, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
	wg.Wait()
}

// restConfig uses the ServiceAccount inside the cluster, or KUBECONFIG outside it.
func restConfig() (*rest.Config, error) {
	if path := os.Getenv("KUBECONFIG"); path != "" {
		return clientcmd.BuildConfigFromFlags("", path)
	}
	return rest.InClusterConfig()
}
