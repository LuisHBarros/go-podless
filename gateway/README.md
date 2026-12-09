# Gateway scale-to-zero (K3s)

Identifica o app pelo `Host`, escala o Deployment para 1 quando chega requisição, segura a requisição até o pod responder (máx. 1 min) e escala para 0 depois de 10 min sem requisições ativas. Também serve o `/status` e o painel `gateway-status`.

```
*.site.com → Caddy (HTTPS) → gateway :8080 (NodePort 30080) → <app>.<namespace>.svc.cluster.local:<porta>
painel     → Caddy (HTTPS) → gateway :8081 (NodePort 30081) → /ui/ e /status
```

## Arquivos

| Arquivo | O que faz |
|---|---|
| `main.go` | Configuração do cliente, dois servidores HTTP, encerramento gracioso (SIGTERM) |
| `config.go` | Variáveis de ambiente |
| `cache.go` | Informers (watch) de Deployments `gateway=enabled` e Pods, por namespace |
| `gateway.go` | Rotas por host, proxy, acordar (scale 0→1), reaper (scale →0) |
| `status.go` | `/status` no formato de `gateway-status/status.example.json`, métricas do metrics-server com cache |
| `admin.go` | Porta de administração: `/ui/`, `/status`, `/healthz`, `/readyz` |
| `gateway_test.go` | Testes com fake clientset |
| `Dockerfile` | Imagem distroless com o binário e o painel |
| `deploy/rbac.yaml` | ServiceAccount, Role e RoleBinding |
| `deploy/gateway.yaml` | Deployment (1 réplica, Recreate) e Service NodePort 30080/30081 |
| `deploy/example-app.yaml` | App de exemplo (`books`) |

## O que mudou em relação ao protótipo

- **Cache por watch.** Com o app ligado, a requisição não chama a API do Kubernetes: o estado vem dos informers. A API só é chamada para escalar. O reaper também só consulta quem o cache mostra ligado. A descoberta de apps novos ou removidos chega na hora pelo watch (o resync de 15 s é só garantia).
- **Vários namespaces** (`GATEWAY_NAMESPACES`), com o Service chamado por `<nome>.<namespace>.svc.cluster.local`.
- **Corrida acordar × desligar resolvida:** a decisão de escala de cada app é serializada, e um app que o gateway acabou de desligar é tratado como desligado mesmo antes de o watch confirmar.
- `/status`, painel, health checks, timeouts do servidor e do proxy, `Retry-After` no 503, host duplicado ou annotations inválidas são ignorados com aviso no log (uma vez).

## Configuração (variáveis de ambiente)

| Variável | Padrão | |
|---|---|---|
| `GATEWAY_NAMESPACES` | `default` | Lista separada por vírgula. Cada um precisa da Role e do RoleBinding |
| `GATEWAY_IDLE_TIMEOUT` | `10m` | Tempo sem requisições até escalar para 0 |
| `GATEWAY_WAKE_TIMEOUT` | `1m` | Quanto a requisição espera o pod subir (depois, 503) |
| `GATEWAY_REAP_INTERVAL` | `30s` | De quanto em quanto tempo procura apps ociosos |
| `GATEWAY_DISCOVERY_INTERVAL` | `15s` | Resync do cache |
| `GATEWAY_METRICS_TTL` | `10s` | Cache das métricas do metrics-server |
| `GATEWAY_ADDR` / `GATEWAY_ADMIN_ADDR` | `:8080` / `:8081` | Portas |
| `GATEWAY_NODE_PORT` | `30080` | Só informativo, aparece no `/status` |
| `GATEWAY_UI_DIR` | `/ui` | Pasta do painel; vazio desliga o `/ui/` |
| `GATEWAY_CORS_ORIGIN` | vazio | `Access-Control-Allow-Origin` do `/status`, se o painel estiver em outra origem |
| `KUBECONFIG` | vazio | Para rodar fora do cluster; dentro usa a ServiceAccount |

## Registrar um app

Deployment com o label `gateway: enabled` e as annotations `gateway/host` e `gateway/port`, e um Service com o mesmo nome do Deployment (veja `deploy/example-app.yaml`). Opcional: `gateway/replicas: "3"` faz o app acordar com 3 réplicas em vez de 1 (de 1 a 10; valor inválido vale 1). Opcional: `kubernetes.io/description` com um texto livre sobre o app, que o painel mostra abaixo do nome. O gateway só escala quem está em 0: um `kubectl scale` manual num app ligado é respeitado até o desligamento por ociosidade. O host precisa ser único no cluster. Defina `resources.limits` para o painel mostrar o uso contra o limite.

## Build e deploy

```sh
gateway/deploy/deploy.sh        # tag opcional: gateway/deploy/deploy.sh v2
```

O script faz o build (contexto: a pasta acima de `gateway/`, para a imagem levar o painel junto), carrega a imagem no cluster do contexto atual do `kubectl` (kind: `kind load docker-image`; minikube: `minikube image load`; k3s: `k3s ctr images import`), aplica `rbac.yaml` e `gateway.yaml`, espera o rollout e mostra os logs (`"observando default; N app(s)…"`).

A imagem `dev.local/...` não existe em nenhum registry: sem a carga no cluster o pod fica em `ErrImagePull`. O mesmo vale para o app de exemplo (`dev.local/books:v1`), que precisa ser carregado do mesmo jeito antes do `kubectl apply`.

Para mais namespaces: repita a Role e o RoleBinding de `rbac.yaml` em cada um (só muda `metadata.namespace`) e ajuste `GATEWAY_NAMESPACES` em `gateway.yaml`.

## Caddy

```
books.site.com, agenda.site.com {
    reverse_proxy host.docker.internal:30080
}

status.site.com {
    basic_auth {
        admin <hash gerado com: caddy hash-password>
    }
    reverse_proxy host.docker.internal:30081
}
```

No serviço do Caddy no compose: `extra_hosts: ["host.docker.internal:host-gateway"]`. O painel abre em `/` (redireciona para `/ui/`), já ligado ao `/status` real.

**Bloqueie o acesso externo às portas 30080 e 30081** no firewall do host: só o Caddy deve alcançá-las. A 30081 não tem autenticação própria.

## Testes

```sh
cd gateway
go vet ./... && go test -race ./...
```

Os testes cobrem descoberta (vários namespaces, host duplicado, annotations inválidas, watch), app ligado sem chamar a API, cold start com 20 requisições simultâneas (uma única escala), timeout do acordar, reaper (ociosos, ativos, já desligados, reacordar antes do watch), `/status` com métricas e os quatro estados, compatibilidade com `status.example.json`, painel e upload de 64 MiB por streaming.

## Cuidados

- Só **uma réplica** do gateway: contadores e estado ficam em memória (o manifesto usa `strategy: Recreate`).
- Se o gateway cair, todos os apps atrás dele caem. Ao reiniciar, cada app ligado ganha 10 min antes de ser desligado.
- Robôs e checagens externas acordam os apps.
- A Role permite escalar qualquer Deployment dos namespaces observados.
- Sem metrics-server, `usage` vem `null` e o painel mostra sem uso.
