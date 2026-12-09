# Painel de status do gateway

Frontend estático (HTML, CSS e JavaScript em módulos ES, sem build) que mostra o estado dos apps do gateway scale-to-zero numa cena isométrica.

## Arquivos

| Arquivo | O que faz |
|---|---|
| `index.html` | Página: cabeçalho, cartões, cena, tabela, documentação do `/status` |
| `css/app.css` | Tema claro/escuro e cores dos estados (`.t-run`, `.t-wake`, `.t-off`…) |
| `js/iso.js` | Primitivas isométricas: `P` (projeção), `box`, `roundBox`, `container`, `topIcon`, `flatIcon`, `plate`, `shadow`, `pill`, `arrow`, `label` |
| `js/k8s.js` | Ícones (`ICONS`: internet, caddy, gateway) e componentes: `Node`, `Hero` (bloco com ícone e nome retos no centro; `round: true` arredonda os cantos), `Gateway` (aparelho de rede com uma luz por app no painel), `Client` (globo), `Caddy` (cadeado), `Gateway`, `Namespace`, `Service` (disco com anel de endpoints), `Deployment`, `Pod` (container de carga, um por réplica, empilhados de 4 em 4 até 12; acima disso mostra "+N pods fora da pilha") |
| `js/units.js` | Quantidades do Kubernetes: `parseCpu`, `parseMem` (lê o formato do Kubernetes), `showCpu`, `fmtMem` (mostra no estilo do btop: CPU em % de um núcleo, memória em KB/MB/GB, base 1024) |
| `js/source.js` | Fontes de dados: `httpSource`, `staticSource`, `normalize`, `pickSource` |
| `js/app.js` | Monta a cena a partir do status e atualiza cartões e tabela |
| `status.example.json` | Contrato do `/status` com exemplo dos quatro estados (ligado, acordando, desligando, desligado) e descrições |

## Ligar no gateway real

1. Sirva a pasta pelo próprio gateway (por exemplo `http.FileServer` em `/ui/`) ou por qualquer servidor no mesmo host do `/status`.
2. Aponte a página para o endpoint, de um destes jeitos:
   - `<meta name="status-url" content="/status">` no `<head>` do `index.html`;
   - ou abra com `?status=/status`.
3. Sem nenhum dos dois, a página lê `/status` na mesma origem. A busca é a cada 2 s (`httpSource(url, { intervalMs })`).

Se o `/status` estiver em outra origem, o gateway precisa mandar `Access-Control-Allow-Origin`.

## Contrato do /status (Go)

Quase tudo vem do que o gateway já tem: a lista de Deployments da descoberta e os contadores em memória. A exceção é o uso de CPU e memória (`usage`), que vem do metrics-server do K3s e pede mais uma regra na Role do gateway:

```yaml
- apiGroups: ["metrics.k8s.io"]
  resources: ["pods"]
  verbs: ["get", "list"]
```

No Go, liste `PodMetricsList` (`k8s.io/metrics/pkg/client/clientset/versioned`) com o mesmo seletor de labels do Deployment, some os containers de cada pod e devolva as quantidades com `.String()`. As métricas chegam com uns 15 s de atraso, e um pod recém-criado fica sem elas no começo. A tela aceita `usage: null`.

```go
type StatusResponse struct {
	GeneratedAt time.Time   `json:"generatedAt"`
	Gateway     GatewayInfo `json:"gateway"`
	Apps        []AppStatus `json:"apps"`
}

type GatewayInfo struct {
	Namespaces               []string `json:"namespaces"`
	NodePort                 int    `json:"nodePort"`
	IdleTimeoutSeconds       int    `json:"idleTimeoutSeconds"`
	DiscoveryIntervalSeconds int    `json:"discoveryIntervalSeconds"`
}

type AppStatus struct {
	Name                  string     `json:"name"`
	Namespace             string     `json:"namespace"`
	Host                  string     `json:"host"`
	Description           string     `json:"description,omitempty"` // annotation kubernetes.io/description
	Port                  int        `json:"port"`
	State                 string     `json:"state"` // running | waking | stopping | stopped (opcional)
	ReadyReplicas         int32      `json:"readyReplicas"`
	DesiredReplicas       int32      `json:"desiredReplicas"`
	ActiveRequests        int64      `json:"activeRequests"`
	RequestsPerSecond     float64    `json:"requestsPerSecond"` // média dos últimos 10 s; opcional
	LastRequestAt         *time.Time `json:"lastRequestAt"`
	IdleShutdownInSeconds *int       `json:"idleShutdownInSeconds"` // null se há requisições ativas ou está desligado
	Resources             struct {
		Limits map[string]string `json:"limits"` // "cpu", "memory", como no manifesto
	} `json:"resources"`
	Usage *Usage     `json:"usage"` // soma dos pods; opcional (a tela soma pods[].usage)
	Pods  []PodStatus `json:"pods"`
}

type PodStatus struct {
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	Usage *Usage `json:"usage"` // null até o metrics-server ter dados do pod
}

type Usage struct {
	CPU    string `json:"cpu"`    // ex.: "180m"
	Memory string `json:"memory"` // ex.: "210Mi"
}
```

Regra de `state` quando o campo não vem: `desiredReplicas == 0` e `readyReplicas == 0` → `stopped`; `desiredReplicas == 0` com pod ainda pronto → `stopping`; `desiredReplicas >= 1` e `readyReplicas == 0` → `waking`; `readyReplicas >= 1` → `running`.

## Reaproveitar os componentes

Cada componente de `k8s.js` devolve uma peça `{ layer, depth, svg, labels, c, r }`. Para um item novo (por exemplo um banco de dados ou um CronJob), crie uma função que use `box`/`plate` e devolva o mesmo formato; a cena desenha placas, depois blocos por profundidade, depois setas e etiquetas. Cores novas entram em `app.css` como uma classe `.t-<tom>` com as três faces (`.ft`, `.fr`, `.fl`).

Na cena, cada container enche até a maior fração entre CPU e memória usadas sobre o limite do pod. Na tabela, o uso somado do app aparece contra `limite × réplicas prontas`, e a barra fica vermelha acima de 85%.

## Mais de um namespace

O gateway pode observar vários namespaces. Há dois jeitos:

- **Lista fixa (recomendado):** passe os namespaces por configuração (ex.: `GATEWAY_NAMESPACES=default,pessoal,comercio`) e crie a Role e o RoleBinding do gateway em cada um deles. O gateway faz a descoberta em cada namespace e chama o Service como `<nome>.<namespace>.svc.cluster.local:<porta>`.
- **Todos os namespaces:** troque a Role por ClusterRole e ClusterRoleBinding e liste os Deployments de todos os namespaces com o seletor `gateway=enabled`. É mais simples, mas dá ao gateway permissão de escalar Deployments do cluster inteiro.

O host (`gateway/host`) precisa ser único no cluster todo, não só dentro do namespace. No `/status`, cada app traz `namespace`, e `gateway.namespaces` lista os observados. A tela desenha uma placa por namespace, na ordem dessa lista.
