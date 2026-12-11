// Languages of the dashboard. The choice is kept in localStorage under the same key as the manual's
// (manual/manual.js), so on GitHub Pages, where both share an origin, picking a language in one
// carries over to the other. ?lang= in the address wins; with no choice saved, a browser set to
// Portuguese gets Portuguese.
//
// Static text in index.html carries data-i18n (text), data-i18n-html (markup) or
// data-i18n-aria (aria-label) with a key from the tables below; app.js calls t() for the rest.
// To add a language: add it to LANGS, copy the en table and translate the values.

export const STORAGE_KEY = 'go-podless:lang';
export const LANGS = { en: 'English', 'pt-BR': 'Português (Brasil)' };
const SHORT = { en: 'EN', 'pt-BR': 'PT' };
const MANUAL = 'https://luishbarros.github.io/go-podless/manual/';

// One of LANGS' own codes, or null. Hands back the constant, never the string it was given.
const pick = (v) => Object.keys(LANGS).find((code) => code === v) ?? null;

function saved() {
  try { return pick(localStorage.getItem(STORAGE_KEY)); } catch { return null; }
}
function save(v) {
  try { localStorage.setItem(STORAGE_KEY, v); } catch { /* private mode: this visit only */ }
}
// ?lang=en or ?lang=pt-BR in a link wins over the saved choice, and replaces it
function asked() {
  try {
    const v = pick(new URLSearchParams(location.search).get('lang'));
    if (v) { save(v); return v; }
  } catch { /* no URL */ }
  return null;
}
const fromBrowser = () => (/^pt\b/i.test(navigator.language || '') ? 'pt-BR' : 'en');

// current language; only mountSwitcher changes it
let lang = asked() || saved() || fromBrowser();

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

const en = {
  'doc.title': 'Gateway status',
  'lang.group': 'Language',
  'summary.loading': 'Loading app status…',
  'src.connecting': 'Connecting…',
  'src.live': ({ url }) => `Live · ${url}`,
  'src.static': 'Pasted JSON',
  'src.demo': 'Demo · mock data',
  'updated': ({ time }) => `Updated ${time}`,
  'btn.refresh': 'Refresh',
  'btn.pause': 'Pause',
  'btn.resume': 'Resume',
  'btn.manual': 'Manual',
  'card.running': 'Running',
  'card.running.sub': 'with a ready replica',
  'card.waking': 'Waking',
  'card.stopped': 'Stopped',
  'card.stopped.sub': 'scaled to 0',
  'card.stopping.sub': ({ names }) => `${names} stopping now`,
  'card.rps': 'Requests per second',
  'card.rps.sub': 'average over the last 10 s',
  'card.rps.flight': ({ n }) => `${n} in flight now`,
  'card.cpu': 'CPU in use',
  'card.mem': ({ mem }) => `${mem} of memory`,
  'card.next': 'Next shutdown',
  'card.next.none': 'no idle app',
  'none': 'none',
  'no.metrics': 'no metrics',
  'scene.aria': 'Isometric diagram of the cluster: Internet, Caddy, gateway and the apps of each namespace with their states',
  'legend.run': 'running',
  'legend.wake': 'waking or replica starting',
  'legend.stop': 'stopping',
  'legend.off': 'stopped',
  'legend.pkt': 'request',
  'legend.hold': 'held until the port answers',
  'legend.lvl': 'container level = pod usage (the higher of CPU and memory)',
  'apps.title': 'Registered apps',
  'th.app': 'App', 'th.host': 'Host', 'th.port': 'Port', 'th.state': 'State', 'th.replicas': 'Replicas',
  'th.cpu': 'CPU in use', 'th.mem': 'Memory in use', 'th.rps': 'Req/s', 'th.stops': 'Stops in',
  'apps.empty': 'No app with the gateway=enabled label was found.',
  'row.flight': ({ n }) => `${n} in flight`,
  'row.inuse': 'in use',
  'row.stopping': 'stopping now',
  'use.limit': ({ lim }) => `limit ${lim}`,
  'use.nolimit': 'no limit',
  'use.pct': ({ pct, lim }) => `${pct}% of limit (${lim})`,
  'use.hot': 'pod near its limit',
  'state.running': 'running',
  'state.waking': 'waking',
  'state.stopping': 'stopping',
  'state.stopped': 'stopped',
  'state.starting': 'starting',
  'st.waking': ({ n }) => `waking · holding ${n}`,
  'st.stopped': 'stopped · 0 replicas',
  'st.stopping': ({ n }) => `stopping · terminating ${plural(n, 'pod', 'pods')}`,
  'st.running.pods': ({ ready, desired }) => `running · ${ready}/${desired} pods`,
  'st.reqs': ({ n }) => plural(n, 'req', 'reqs'),
  'st.stopsin': ({ t }) => `stops in ${t}`,
  'gw.waiting': ({ held, total }) => `${held} waiting · ${total} active`,
  'gw.active': ({ n }) => plural(n, 'active request', 'active requests'),
  'gw.none': 'no requests',
  'scene.cluster': ({ port }) => `K3s cluster · NodePort ${port}`,
  'scene.ns': ({ name, n }) => `namespace ${name}${n ? ` · ${plural(n, 'app', 'apps')}` : ''}`,
  'scene.unstacked': ({ n }) => `+${n} pods not stacked`,
  'sum.running': ({ on, total }) => `${on} of ${plural(total, 'app', 'apps')} running.`,
  'sum.waking': ({ names, many }) => ` ${names} ${many ? 'are' : 'is'} waking up.`,
  'sum.stopping': ({ names, many }) => ` ${names} ${many ? 'are' : 'is'} stopping.`,
  'sum.next': ({ name, t }) => ` ${name} stops in ${t} if no requests arrive.`,
  'err.read': ({ msg }) => `Could not read the status: ${msg}`,
  'tip.clients': 'Clients',
  'tip.internet.desc': 'Whoever reaches the apps through their hosts. Every request arrives at Caddy over HTTPS.',
  'tip.inflight': 'In flight',
  'tip.rps': 'Req/s',
  'tip.edge': 'Edge proxy',
  'tip.caddy.desc': 'Terminates HTTPS and forwards every request to the gateway through the cluster NodePort.',
  'tip.target': 'Target',
  'tip.gw': 'Scale-to-zero gateway',
  'tip.gw.desc': ({ idle }) => `Picks the app by Host, wakes the Deployment when it is at 0 replicas and holds the request until the port answers. Stops apps with no traffic for ${idle}.`,
  'tip.apps': 'Apps',
  'tip.apps.running': ({ on, total }) => `${on} of ${total} running`,
  'tip.requests': 'Requests',
  'tip.namespaces': 'Namespaces',
  'tip.ns': 'Namespace',
  'tip.ns.desc': 'Namespace watched by the gateway. Every app with the gateway=enabled label shows up here.',
  'tip.svc.desc': 'Stable address of the app inside the cluster. Spreads traffic across the ready pods; each ring segment is one endpoint.',
  'tip.port': 'Port',
  'tip.endpoints': 'Ready endpoints',
  'tip.endpoints.n': ({ ready, total }) => `${ready} of ${total}`,
  'tip.host': 'Host',
  'tip.state': 'State',
  'tip.replicas': 'Replicas',
  'tip.cpu': 'CPU',
  'tip.mem': 'Memory',
  'tip.stopsin': 'Stops in',
  'tip.app': 'App',
  'tip.pod': ({ n }) => `Pod · replica ${n}`,
  'tip.pod.title': ({ app, n }) => `${app} (replica ${n})`,
  'tip.use': ({ used, lim, pct }) => `${used} of ${lim} (${pct}%)`,
  'tip.nodesc': 'No description. Add the kubernetes.io/description annotation to the Deployment.',
  'dur.h': ({ n }) => `${n} h`, 'dur.min': ({ n }) => `${n} min`, 'dur.s': ({ n }) => `${n} s`,
  'ep.title': 'Endpoint /status',
  'ep.summary': 'Expected JSON format',
  'ep.intro': 'The gateway already lists Deployments for discovery, so almost everything comes from what it keeps in memory. CPU and memory usage come from the K3s metrics-server and need one extra rule in the gateway\'s Role: <code>get</code> and <code>list</code> on <code>pods</code> in the <code>metrics.k8s.io</code> group. <code>state</code> is optional: without it, the page derives it from the replica counts.',
  'ep.th.field': 'Field', 'ep.th.type': 'Type', 'ep.th.source': 'Source',
  'ep.name': 'Deployment name and the <code>gateway/host</code> and <code>gateway/port</code> annotations',
  'ep.state': 'Desired 0 and ready 0 = stopped; desired 0 with a pod still up = stopping; desired ≥ 1 and ready 0 = waking; ready ≥ 1 = running',
  'ep.replicas': 'The Deployment\'s <code>status.readyReplicas</code> and <code>spec.replicas</code>',
  'ep.active': 'Counter of requests in flight in the proxy',
  'ep.rps': 'Finished requests per second, averaged over the last 10 closed seconds (1 decimal place). Without the field, the card shows —',
  'ep.last': 'Start of the most recent request; null if none since the gateway started',
  'ep.idle': 'idleTimeout minus the idle time; null if there are active requests or the app is stopped',
  'ep.limits': 'Pod limits (sum of the containers), as written in the manifest',
  'ep.pods': '<code>name</code>, <code>ready</code> and <code>usage</code> of each pod of the Deployment. <code>usage</code> comes from <code>metrics.k8s.io</code> and is optional',
  'ep.usage': 'Sum of the pods\' usage. If missing, the page sums <code>pods[].usage</code>',
  'ep.ns': 'The Deployment\'s namespace. The scene draws one plate per namespace. If missing, the first of <code>gateway.namespaces</code> is used',
  'ep.gw': 'Watched namespaces (<code>namespaces</code>), NodePort and idle timeout',
  'type.strnum': 'string, number', 'type.number': 'number', 'type.numornot': 'number or missing',
  'type.dateornull': 'ISO date or null', 'type.numornull': 'number or null', 'type.string': 'string',
  'type.list': 'list', 'type.strornot': 'string or missing', 'type.object': 'object',
  'btn.copy': 'Copy', 'btn.copied': 'Copied', 'btn.copyfail': 'Could not copy',
  'ep.full': 'Full example, also in status.example.json',
  'ep.missing': 'See status.example.json next to this page.',
  'try.summary': 'Try it with your own JSON',
  'try.intro': 'Paste the output of <code>curl localhost:8081/status</code> to see the scene with your apps. Live polling stops while the pasted JSON is on screen.',
  'try.label': '/status JSON',
  'try.apply': 'Show this JSON',
  'try.back': 'Back to live',
  'try.showing': 'Showing the pasted JSON.',
  'try.invalid': ({ msg }) => `Invalid JSON: ${msg}`,
  // manual scaling
  'btn.unlock': 'Manage', 'btn.lock': 'Lock controls',
  'th.ctl': 'Controls',
  'st.held': 'held by hand', 'st.heldstop': 'stopped by hand',
  'row.held': ({ n }) => `held at ${n} by hand`,
  'ctl.title': 'Manage the apps',
  'ctl.intro': 'Enter the control token to scale apps by hand. The token stays in this tab only and is sent only to this page\'s own gateway.',
  'ctl.label': 'Control token', 'ctl.unlock': 'Unlock', 'ctl.cancel': 'Cancel',
  'ctl.down': ({ app, n }) => `Scale ${app} down to ${n} and hold it`,
  'ctl.up': ({ app, n }) => `Scale ${app} up to ${n} and hold it`,
  'ctl.stop': 'Stop', 'ctl.stop.aria': ({ app }) => `Stop ${app} and keep it stopped`,
  'ctl.auto': 'Auto', 'ctl.auto.aria': ({ app }) => `Let the gateway scale ${app} on its own again`,
  'ctl.confirmstop': ({ app }) => `Stop ${app}? It will answer 503 to every request until you press Auto.`,
  'ctl.done.hold': ({ app, n }) => `${app} is held at ${n} ${n === 1 ? 'replica' : 'replicas'}. Press Auto to hand it back to the gateway.`,
  'ctl.done.auto': ({ app }) => `The gateway scales ${app} on its own again.`,
  'ctl.err': ({ app, msg }) => `Could not change ${app}: ${msg}`,
  'ctl.err.token': 'The control token is no longer accepted. Press Manage to unlock again.',
  'ctl.err.badtoken': 'That token is not right.',
  'ctl.err.check': ({ msg }) => `Could not check the token: ${msg}`,
  // load test
  'lt.btn': 'Load test', 'lt.btn.aria': ({ app }) => `Send a load test to ${app}`,
  'lt.busy': 'A load test is already running. Stop it or wait for it to finish.',
  'lt.title': ({ app }) => `Load test ${app}`,
  'lt.intro': 'The gateway sends the requests itself, to its own app port with this host:',
  'lt.n': 'Number of requests', 'lt.n.hint': ({ minutes }) => `1 or more, with no upper limit; the gateway stops a run after ${minutes} minutes. The first one goes alone: if the app is asleep, its time is the cold start.`,
  'lt.c': 'Requests in flight at once', 'lt.path': 'Path', 'lt.start': 'Start',
  'lt.bad.n': 'Enter a whole number, 1 or more.',
  'lt.bad.c': ({ max }) => `Enter a whole number from 1 to ${max} for the requests in flight.`,
  'lt.bad.path': 'The path must start with a single /.',
  'lt.confirm': ({ n, app }) => `Send ${n} requests to ${app}? It wakes the app if it is asleep and keeps it busy until the run ends.`,
  'lt.head': ({ app }) => `Load test · ${app}`,
  'lt.state.running': 'running', 'lt.state.done': 'finished', 'lt.state.stopped': 'stopped',
  'lt.what': ({ n, c, host, path }) => `${n} requests, ${c} in flight, to ${host}${path}`,
  'lt.stop': 'Stop', 'lt.stopping': 'Stopping…',
  'lt.progress': ({ done, total }) => `${done} / ${total}`,
  'lt.running': ({ t, rps }) => `${t} so far, about ${rps} req/s`,
  'lt.sent': 'Sent', 'lt.sent.v': ({ sent, total }) => `${sent} of ${total}`,
  'lt.failed': 'Failed', 'lt.first': 'First request (cold start)',
  'lt.first.ok': ({ code, t }) => `HTTP ${code} in ${t}`, 'lt.first.err': ({ err }) => `error: ${err}`,
  'lt.rps': 'Throughput', 'lt.rps.v': ({ rps }) => `${rps} req/s`, 'lt.took': 'Took',
  'lt.none': 'No responses.',
  'lt.note': 'Sent from inside the gateway, so the times leave out the network and TLS in front of it. 2xx and 3xx count as ok; 400 and up, and transport errors, as failed.',
  'lt.err': ({ msg }) => `Load test: ${msg}`,
  'ep.manual': 'The replica count someone held the app at from the dashboard, or null when the gateway scales it on its own. <code>gateway.controls</code> says whether the gateway has the controls on',
};

const ptBR = {
  'doc.title': 'Status do gateway',
  'lang.group': 'Idioma',
  'summary.loading': 'Carregando o status dos apps…',
  'src.connecting': 'Conectando…',
  'src.live': ({ url }) => `Ao vivo · ${url}`,
  'src.static': 'JSON colado',
  'src.demo': 'Demo · dados fictícios',
  'updated': ({ time }) => `Atualizado às ${time}`,
  'btn.refresh': 'Atualizar',
  'btn.pause': 'Pausar',
  'btn.resume': 'Continuar',
  'btn.manual': 'Manual',
  'card.running': 'Rodando',
  'card.running.sub': 'com uma réplica pronta',
  'card.waking': 'Acordando',
  'card.stopped': 'Parados',
  'card.stopped.sub': 'escalados para 0',
  'card.stopping.sub': ({ names }) => `${names} parando agora`,
  'card.rps': 'Requisições por segundo',
  'card.rps.sub': 'média dos últimos 10 s',
  'card.rps.flight': ({ n }) => `${n} em andamento agora`,
  'card.cpu': 'CPU em uso',
  'card.mem': ({ mem }) => `${mem} de memória`,
  'card.next': 'Próximo desligamento',
  'card.next.none': 'nenhum app ocioso',
  'none': 'nenhum',
  'no.metrics': 'sem métricas',
  'scene.aria': 'Diagrama isométrico do cluster: Internet, Caddy, gateway e os apps de cada namespace com seus estados',
  'legend.run': 'rodando',
  'legend.wake': 'acordando ou réplica subindo',
  'legend.stop': 'parando',
  'legend.off': 'parado',
  'legend.pkt': 'requisição',
  'legend.hold': 'segurada até a porta responder',
  'legend.lvl': 'nível do contêiner = uso do pod (o maior entre CPU e memória)',
  'apps.title': 'Apps registrados',
  'th.app': 'App', 'th.host': 'Host', 'th.port': 'Porta', 'th.state': 'Estado', 'th.replicas': 'Réplicas',
  'th.cpu': 'CPU em uso', 'th.mem': 'Memória em uso', 'th.rps': 'Req/s', 'th.stops': 'Desliga em',
  'apps.empty': 'Nenhum app com o label gateway=enabled foi encontrado.',
  'row.flight': ({ n }) => `${n} em andamento`,
  'row.inuse': 'em uso',
  'row.stopping': 'parando agora',
  'use.limit': ({ lim }) => `limite ${lim}`,
  'use.nolimit': 'sem limite',
  'use.pct': ({ pct, lim }) => `${pct}% do limite (${lim})`,
  'use.hot': 'pod perto do limite',
  'state.running': 'rodando',
  'state.waking': 'acordando',
  'state.stopping': 'parando',
  'state.stopped': 'parado',
  'state.starting': 'subindo',
  'st.waking': ({ n }) => `acordando · segurando ${n}`,
  'st.stopped': 'parado · 0 réplicas',
  'st.stopping': ({ n }) => `parando · encerrando ${plural(n, 'pod', 'pods')}`,
  'st.running.pods': ({ ready, desired }) => `rodando · ${ready}/${desired} pods`,
  'st.reqs': ({ n }) => plural(n, 'req', 'reqs'),
  'st.stopsin': ({ t }) => `desliga em ${t}`,
  'gw.waiting': ({ held, total }) => `${held} aguardando · ${total} ativas`,
  'gw.active': ({ n }) => plural(n, 'requisição ativa', 'requisições ativas'),
  'gw.none': 'nenhuma requisição',
  'scene.cluster': ({ port }) => `Cluster K3s · NodePort ${port}`,
  'scene.ns': ({ name, n }) => `namespace ${name}${n ? ` · ${plural(n, 'app', 'apps')}` : ''}`,
  'scene.unstacked': ({ n }) => `+${n} pods não empilhados`,
  'sum.running': ({ on, total }) => `${on} de ${plural(total, 'app', 'apps')} rodando.`,
  'sum.waking': ({ names, many }) => ` ${names} ${many ? 'estão' : 'está'} acordando.`,
  'sum.stopping': ({ names, many }) => ` ${names} ${many ? 'estão' : 'está'} parando.`,
  'sum.next': ({ name, t }) => ` ${name} desliga em ${t} se nenhuma requisição chegar.`,
  'err.read': ({ msg }) => `Não foi possível ler o status: ${msg}`,
  'tip.clients': 'Clientes',
  'tip.internet.desc': 'Quem acessa os apps pelos seus hosts. Toda requisição chega ao Caddy por HTTPS.',
  'tip.inflight': 'Em andamento',
  'tip.rps': 'Req/s',
  'tip.edge': 'Proxy de borda',
  'tip.caddy.desc': 'Termina o HTTPS e encaminha cada requisição ao gateway pela NodePort do cluster.',
  'tip.target': 'Destino',
  'tip.gw': 'Gateway scale-to-zero',
  'tip.gw.desc': ({ idle }) => `Escolhe o app pelo Host, acorda o Deployment quando ele está com 0 réplicas e segura a requisição até a porta responder. Desliga apps sem tráfego há ${idle}.`,
  'tip.apps': 'Apps',
  'tip.apps.running': ({ on, total }) => `${on} de ${total} rodando`,
  'tip.requests': 'Requisições',
  'tip.namespaces': 'Namespaces',
  'tip.ns': 'Namespace',
  'tip.ns.desc': 'Namespace observado pelo gateway. Todo app com o label gateway=enabled aparece aqui.',
  'tip.svc.desc': 'Endereço estável do app dentro do cluster. Distribui o tráfego entre os pods prontos; cada segmento do anel é um endpoint.',
  'tip.port': 'Porta',
  'tip.endpoints': 'Endpoints prontos',
  'tip.endpoints.n': ({ ready, total }) => `${ready} de ${total}`,
  'tip.host': 'Host',
  'tip.state': 'Estado',
  'tip.replicas': 'Réplicas',
  'tip.cpu': 'CPU',
  'tip.mem': 'Memória',
  'tip.stopsin': 'Desliga em',
  'tip.app': 'App',
  'tip.pod': ({ n }) => `Pod · réplica ${n}`,
  'tip.pod.title': ({ app, n }) => `${app} (réplica ${n})`,
  'tip.use': ({ used, lim, pct }) => `${used} de ${lim} (${pct}%)`,
  'tip.nodesc': 'Sem descrição. Adicione a annotation kubernetes.io/description ao Deployment.',
  'dur.h': ({ n }) => `${n} h`, 'dur.min': ({ n }) => `${n} min`, 'dur.s': ({ n }) => `${n} s`,
  'ep.title': 'Endpoint /status',
  'ep.summary': 'Formato esperado do JSON',
  'ep.intro': 'O gateway já lista os Deployments para descobrir os apps, então quase tudo vem do que ele mantém em memória. O uso de CPU e memória vem do metrics-server do K3s e precisa de uma regra a mais na Role do gateway: <code>get</code> e <code>list</code> em <code>pods</code> no grupo <code>metrics.k8s.io</code>. <code>state</code> é opcional: sem ele, a página deduz o estado pela contagem de réplicas.',
  'ep.th.field': 'Campo', 'ep.th.type': 'Tipo', 'ep.th.source': 'Origem',
  'ep.name': 'Nome do Deployment e as annotations <code>gateway/host</code> e <code>gateway/port</code>',
  'ep.state': 'Desejadas 0 e prontas 0 = stopped; desejadas 0 com um pod ainda de pé = stopping; desejadas ≥ 1 e prontas 0 = waking; prontas ≥ 1 = running',
  'ep.replicas': '<code>status.readyReplicas</code> e <code>spec.replicas</code> do Deployment',
  'ep.active': 'Contador de requisições em andamento no proxy',
  'ep.rps': 'Requisições concluídas por segundo, na média dos últimos 10 segundos fechados (1 casa decimal). Sem o campo, o card mostra —',
  'ep.last': 'Início da requisição mais recente; null se não houve nenhuma desde que o gateway subiu',
  'ep.idle': 'idleTimeout menos o tempo ocioso; null se há requisições ativas ou o app está parado',
  'ep.limits': 'Limites do pod (soma dos contêineres), como escritos no manifesto',
  'ep.pods': '<code>name</code>, <code>ready</code> e <code>usage</code> de cada pod do Deployment. <code>usage</code> vem de <code>metrics.k8s.io</code> e é opcional',
  'ep.usage': 'Soma do uso dos pods. Se faltar, a página soma <code>pods[].usage</code>',
  'ep.ns': 'Namespace do Deployment. A cena desenha uma placa por namespace. Se faltar, usa o primeiro de <code>gateway.namespaces</code>',
  'ep.gw': 'Namespaces observados (<code>namespaces</code>), NodePort e tempo de ociosidade',
  'type.strnum': 'string, número', 'type.number': 'número', 'type.numornot': 'número ou ausente',
  'type.dateornull': 'data ISO ou null', 'type.numornull': 'número ou null', 'type.string': 'string',
  'type.list': 'lista', 'type.strornot': 'string ou ausente', 'type.object': 'objeto',
  'btn.copy': 'Copiar', 'btn.copied': 'Copiado', 'btn.copyfail': 'Não foi possível copiar',
  'ep.full': 'Exemplo completo, também em status.example.json',
  'ep.missing': 'Veja o status.example.json ao lado desta página.',
  'try.summary': 'Teste com o seu próprio JSON',
  'try.intro': 'Cole a saída de <code>curl localhost:8081/status</code> para ver a cena com os seus apps. A consulta ao vivo para enquanto o JSON colado estiver na tela.',
  'try.label': 'JSON do /status',
  'try.apply': 'Mostrar este JSON',
  'try.back': 'Voltar aos dados ao vivo',
  'try.showing': 'Mostrando o JSON colado.',
  'try.invalid': ({ msg }) => `JSON inválido: ${msg}`,
  // escala manual
  'btn.unlock': 'Gerenciar', 'btn.lock': 'Bloquear controles',
  'th.ctl': 'Controles',
  'st.held': 'fixado à mão', 'st.heldstop': 'parado à mão',
  'row.held': ({ n }) => `fixado em ${n} à mão`,
  'ctl.title': 'Gerenciar os apps',
  'ctl.intro': 'Digite o token de controle para escalar os apps à mão. O token fica só nesta aba e só é enviado ao gateway desta própria página.',
  'ctl.label': 'Token de controle', 'ctl.unlock': 'Desbloquear', 'ctl.cancel': 'Cancelar',
  'ctl.down': ({ app, n }) => `Reduzir ${app} para ${n} e fixar`,
  'ctl.up': ({ app, n }) => `Aumentar ${app} para ${n} e fixar`,
  'ctl.stop': 'Parar', 'ctl.stop.aria': ({ app }) => `Parar ${app} e mantê-lo parado`,
  'ctl.auto': 'Auto', 'ctl.auto.aria': ({ app }) => `Deixar o gateway escalar ${app} sozinho de novo`,
  'ctl.confirmstop': ({ app }) => `Parar ${app}? Ele vai responder 503 a toda requisição até você clicar em Auto.`,
  'ctl.done.hold': ({ app, n }) => `${app} está fixado em ${n} ${n === 1 ? 'réplica' : 'réplicas'}. Clique em Auto para devolvê-lo ao gateway.`,
  'ctl.done.auto': ({ app }) => `O gateway volta a escalar ${app} sozinho.`,
  'ctl.err': ({ app, msg }) => `Não foi possível alterar ${app}: ${msg}`,
  'ctl.err.token': 'O token de controle não é mais aceito. Clique em Gerenciar para desbloquear de novo.',
  'ctl.err.badtoken': 'Esse token não está certo.',
  'ctl.err.check': ({ msg }) => `Não foi possível verificar o token: ${msg}`,
  // load test
  'lt.btn': 'Teste de carga', 'lt.btn.aria': ({ app }) => `Enviar um teste de carga para ${app}`,
  'lt.busy': 'Já há um teste de carga rodando. Pare-o ou espere ele terminar.',
  'lt.title': ({ app }) => `Teste de carga em ${app}`,
  'lt.intro': 'O próprio gateway envia as requisições, para a sua porta de apps com este host:',
  'lt.n': 'Número de requisições', 'lt.n.hint': ({ minutes }) => `1 ou mais, sem limite máximo; o gateway encerra um teste depois de ${minutes} minutos. A primeira vai sozinha: se o app estiver dormindo, o tempo dela é o cold start.`,
  'lt.c': 'Requisições simultâneas', 'lt.path': 'Caminho', 'lt.start': 'Iniciar',
  'lt.bad.n': 'Digite um número inteiro, 1 ou mais.',
  'lt.bad.c': ({ max }) => `Digite um número inteiro de 1 a ${max} para as requisições simultâneas.`,
  'lt.bad.path': 'O caminho precisa começar com uma única /.',
  'lt.confirm': ({ n, app }) => `Enviar ${n} requisições para ${app}? Isso acorda o app se ele estiver dormindo e o mantém ocupado até o fim do teste.`,
  'lt.head': ({ app }) => `Teste de carga · ${app}`,
  'lt.state.running': 'rodando', 'lt.state.done': 'concluído', 'lt.state.stopped': 'parado',
  'lt.what': ({ n, c, host, path }) => `${n} requisições, ${c} simultâneas, para ${host}${path}`,
  'lt.stop': 'Parar', 'lt.stopping': 'Parando…',
  'lt.progress': ({ done, total }) => `${done} / ${total}`,
  'lt.running': ({ t, rps }) => `${t} até agora, cerca de ${rps} req/s`,
  'lt.sent': 'Enviadas', 'lt.sent.v': ({ sent, total }) => `${sent} de ${total}`,
  'lt.failed': 'Falharam', 'lt.first': 'Primeira requisição (cold start)',
  'lt.first.ok': ({ code, t }) => `HTTP ${code} em ${t}`, 'lt.first.err': ({ err }) => `erro: ${err}`,
  'lt.rps': 'Vazão', 'lt.rps.v': ({ rps }) => `${rps} req/s`, 'lt.took': 'Duração',
  'lt.none': 'Nenhuma resposta.',
  'lt.note': 'Enviadas de dentro do gateway, então os tempos não incluem a rede e o TLS na frente dele. 2xx e 3xx contam como ok; 400 ou mais e erros de transporte, como falha.',
  'lt.err': ({ msg }) => `Teste de carga: ${msg}`,
  'ep.manual': 'O número de réplicas em que alguém fixou o app pelo painel, ou null quando o gateway o escala sozinho. <code>gateway.controls</code> diz se o gateway está com os controles ligados',
};

const TABLES = { en, 'pt-BR': ptBR };

/** Text for key in the current language, falling back to English, then to the key itself. */
export function t(key, vars = {}) {
  const v = TABLES[lang][key] ?? en[key] ?? key;
  return typeof v === 'function' ? v(vars) : v;
}

/** Numbers and times in the current language's format. */
export const fmtNum = (n, opts) => n.toLocaleString(lang, opts);
export const fmtTime = (d) => d.toLocaleTimeString(lang);

/** Link to the manual in the current language. */
export const manualUrl = () => (lang === 'pt-BR' ? `${MANUAL}pt-br/` : MANUAL);

/** Fills the page's static text in the current language. */
export function applyStatic(root = document) {
  document.documentElement.lang = lang;
  document.title = t('doc.title');
  for (const el of root.querySelectorAll('[data-i18n]')) el.textContent = t(el.dataset.i18n);
  for (const el of root.querySelectorAll('[data-i18n-html]')) el.innerHTML = t(el.dataset.i18nHtml);
  for (const el of root.querySelectorAll('[data-i18n-aria]')) el.setAttribute('aria-label', t(el.dataset.i18nAria));
}

/**
 * Builds the EN | PT switcher inside `box` and calls onChange(lang) after a switch.
 * The choice is saved, so the next visit (and the manual, on the same origin) opens in it.
 */
export function mountSwitcher(box, onChange) {
  box.replaceChildren(...Object.keys(LANGS).map((code) => {
    const b = document.createElement('button');
    b.type = 'button';
    b.lang = code;
    b.textContent = SHORT[code];
    b.title = LANGS[code];
    b.setAttribute('aria-label', LANGS[code]);
    b.addEventListener('click', () => {
      if (code === lang) return;
      lang = code;
      save(code);
      sync();
      onChange(code);
    });
    return b;
  }));
  const sync = () => { for (const b of box.children) b.setAttribute('aria-pressed', String(b.lang === lang)); };
  sync();
}
