package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// config vem de variáveis de ambiente, todas opcionais.
type config struct {
	Namespaces        []string      // GATEWAY_NAMESPACES (lista separada por vírgula)
	Addr              string        // GATEWAY_ADDR: tráfego dos apps
	AdminAddr         string        // GATEWAY_ADMIN_ADDR: /status, /ui/, /healthz
	NodePort          int           // GATEWAY_NODE_PORT: só informativo, aparece no /status
	IdleTimeout       time.Duration // GATEWAY_IDLE_TIMEOUT: tempo sem requisições até escalar para 0
	WakeTimeout       time.Duration // GATEWAY_WAKE_TIMEOUT: quanto uma requisição espera o pod subir
	ReapInterval      time.Duration // GATEWAY_REAP_INTERVAL: de quanto em quanto tempo procura apps ociosos
	DiscoveryInterval time.Duration // GATEWAY_DISCOVERY_INTERVAL: resync do cache (as mudanças chegam na hora pelo watch)
	MetricsTTL        time.Duration // GATEWAY_METRICS_TTL: cache das métricas do metrics-server
	UIDir             string        // GATEWAY_UI_DIR: pasta do painel; vazio desliga o /ui/
	CORSOrigin        string        // GATEWAY_CORS_ORIGIN: Access-Control-Allow-Origin do /status
}

func defaultConfig() config {
	return config{
		Namespaces:        []string{"default"},
		Addr:              ":8080",
		AdminAddr:         ":8081",
		NodePort:          30080,
		IdleTimeout:       10 * time.Minute,
		WakeTimeout:       time.Minute,
		ReapInterval:      30 * time.Second,
		DiscoveryInterval: 15 * time.Second,
		MetricsTTL:        10 * time.Second,
		UIDir:             "/ui",
	}
}

// loadConfig recebe os.LookupEnv (ou um substituto nos testes).
func loadConfig(lookupEnv func(string) (string, bool)) (config, error) {
	getenv := func(k string) string { v, _ := lookupEnv(k); return v }
	c := defaultConfig()
	if v := getenv("GATEWAY_NAMESPACES"); v != "" {
		c.Namespaces = splitList(v)
		if len(c.Namespaces) == 0 {
			return c, fmt.Errorf("GATEWAY_NAMESPACES vazio")
		}
	}
	str := func(key string, dst *string) {
		if v, ok := lookupEnv(key); ok {
			*dst = v
		}
	}
	if v := getenv("GATEWAY_ADDR"); v != "" {
		c.Addr = v
	}
	if v := getenv("GATEWAY_ADMIN_ADDR"); v != "" {
		c.AdminAddr = v
	}
	str("GATEWAY_UI_DIR", &c.UIDir)
	str("GATEWAY_CORS_ORIGIN", &c.CORSOrigin)

	if v := getenv("GATEWAY_NODE_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return c, fmt.Errorf("GATEWAY_NODE_PORT: %w", err)
		}
		c.NodePort = n
	}
	for key, dst := range map[string]*time.Duration{
		"GATEWAY_IDLE_TIMEOUT":       &c.IdleTimeout,
		"GATEWAY_WAKE_TIMEOUT":       &c.WakeTimeout,
		"GATEWAY_REAP_INTERVAL":      &c.ReapInterval,
		"GATEWAY_DISCOVERY_INTERVAL": &c.DiscoveryInterval,
		"GATEWAY_METRICS_TTL":        &c.MetricsTTL,
	} {
		v := getenv(key)
		if v == "" {
			continue
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return c, fmt.Errorf("%s=%q: use uma duração positiva, como 10m ou 30s", key, v)
		}
		*dst = d
	}
	return c, nil
}

func splitList(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
