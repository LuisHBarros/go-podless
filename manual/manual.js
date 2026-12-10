// The go-podless manual: builds the contents sidebar and the previous/next links from the list
// below, and adds the keyboard shortcuts (← → between chapters, / to filter the contents).
// Plain static files, no build step. To add a chapter: copy any chapter's .html file, change its
// <title>, data-page and <article>, then add it to CHAPTERS here and to the contents on index.html.
// Do the same in pt-br/ with the Portuguese text (same file name), and add its title to TITLES_PT.
//
// Languages: English pages live in this folder, Portuguese (Brazil) in pt-br/ with the same file
// names. The page's <html lang> says which one it is. The EN | PT switch in the sidebar saves the
// choice in localStorage under go-podless:lang, the same key as the demo dashboard
// (gateway-status/js/i18n.js). Once a choice is saved, every page sends the reader to its counterpart
// in that language; with none saved, a page stays in its own language, so a shared link opens as sent.
// ?lang=en or ?lang=pt-BR in a link wins over the saved choice (and replaces it).
const CHAPTERS = [
  ['basics', [
    ['index', 'Welcome to go-podless'],
    ['how-it-works', 'How it works'],
    ['getting-started', 'Getting started'],
    ['registering-apps', 'Registering an app'],
    ['trying-it', 'Taking it for a spin'],
    ['dashboard', 'The dashboard'],
    ['cheat-sheet', 'Cheat sheet'],
  ]],
  ['running', [
    ['configuration', 'Configuration'],
    ['admin-endpoints', 'Admin endpoints'],
    ['going-public', 'Going public'],
    ['namespaces', 'More namespaces'],
    ['updating', 'Updating the gateway'],
  ]],
  ['hood', [
    ['development', 'Hacking on it'],
    ['limitations', 'Limitations'],
    ['troubleshooting', 'Troubleshooting'],
    ['faq', 'FAQ'],
  ]],
];
const TITLES_PT = {
  'index': 'Boas-vindas ao go-podless',
  'how-it-works': 'Como funciona',
  'getting-started': 'Primeiros passos',
  'registering-apps': 'Registrando um app',
  'trying-it': 'Colocando para rodar',
  'dashboard': 'O dashboard',
  'cheat-sheet': 'Cola rápida',
  'configuration': 'Configuração',
  'admin-endpoints': 'Endpoints de administração',
  'going-public': 'Indo para a internet',
  'namespaces': 'Mais namespaces',
  'updating': 'Atualizando o gateway',
  'development': 'Mexendo no código',
  'limitations': 'Limitações',
  'troubleshooting': 'Solução de problemas',
  'faq': 'Perguntas frequentes',
};
const TEXT = {
  en: {
    parts: { basics: 'The basics', running: 'Running it', hood: 'Under the hood' },
    nav: 'Manual', contents: 'Contents', filter: 'Filter chapters  /', filterLabel: 'Filter chapters',
    tagline: 'Scale-to-zero for plain Kubernetes Deployments', demo: 'Open the live demo →',
    skip: 'Skip to the chapter', empty: 'No chapter matches.', pager: 'Previous and next chapter',
    prev: '← Previous', next: 'Next →', language: 'Language',
    footer: (github, demo) => ['go-podless is MIT licensed. Source on ', github, ', ', demo, ' on mock data.'], liveDemo: 'live demo',
  },
  'pt-BR': {
    parts: { basics: 'O básico', running: 'No dia a dia', hood: 'Por dentro' },
    nav: 'Manual', contents: 'Sumário', filter: 'Filtrar capítulos  /', filterLabel: 'Filtrar capítulos',
    tagline: 'Scale-to-zero para Deployments comuns do Kubernetes', demo: 'Abrir a demo ao vivo →',
    skip: 'Pular para o capítulo', empty: 'Nenhum capítulo encontrado.', pager: 'Capítulo anterior e próximo',
    prev: '← Anterior', next: 'Próximo →', language: 'Idioma',
    footer: (github, demo) => ['O go-podless tem licença MIT. Código no ', github, ', ', demo, ' com dados fictícios.'], liveDemo: 'demo ao vivo',
  },
};
const LANGS = [['en', 'EN', 'English'], ['pt-BR', 'PT', 'Português (Brasil)']];
const STORAGE_KEY = 'go-podless:lang';
const lang = document.documentElement.lang === 'pt-BR' ? 'pt-BR' : 'en';
const T = TEXT[lang];
const current = document.body.dataset.page;
// path from this page to the manual's root folder, and to this chapter in each language
const root = lang === 'en' ? '' : '../';
const pageIn = (code) => `${root}${code === 'en' ? '' : 'pt-br/'}${current}.html`;
// the demo dashboard sits above the manual; ?lang= makes it open in this page's language
const demoHref = `${root}../?lang=${lang}`;

// Language: ?lang= in the address, else the saved choice, else this page's own.
const store = {
  get() { try { return localStorage.getItem(STORAGE_KEY); } catch { return null; } },
  set(v) { try { localStorage.setItem(STORAGE_KEY, v); } catch { /* private mode: this visit only */ } },
};
// Only one of LANGS' own codes ever reaches storage or the address bar: pick() hands back the
// constant from the list, never the string it was given.
const pick = (v) => LANGS.find(([code]) => code === v)?.[0] ?? null;
const asked = pick(new URLSearchParams(location.search).get('lang'));
if (asked) {
  store.set(asked);
  history.replaceState(null, '', location.pathname + location.hash);
}
const wanted = asked || pick(store.get()) || lang;
if (wanted !== lang && current) {
  // keep a #section only when this page has that section (the other language has the same ids)
  let target = null;
  try { target = location.hash && document.getElementById(decodeURIComponent(location.hash.slice(1))); } catch { /* bad %-escape */ }
  location.replace(pageIn(wanted) + (target ? `#${target.id}` : ''));
}

const flat = CHAPTERS.flatMap(([, list]) => list).map(([slug, title]) => [slug, lang === 'en' ? title : TITLES_PT[slug] || title]);
const at = flat.findIndex(([slug]) => slug === current);
const href = (slug) => `${slug}.html`;
const el = (tag, props = {}, ...kids) => {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...kids);
  return n;
};

// Page frame: skip link, sidebar, previous/next and footer. Each page only carries its own
// chapter plus a link home, so the shared markup lives here once.
const side = document.getElementById('side');
const brand = side.querySelector('.brand');
const menu = el('button', { className: 'menu', id: 'menu', type: 'button', textContent: T.contents });
menu.setAttribute('aria-expanded', 'false');
menu.setAttribute('aria-controls', 'toc-body');
const filter = el('input', { className: 'filter', id: 'filter', type: 'search', placeholder: T.filter });
filter.setAttribute('aria-label', T.filterLabel);
const toc = el('div', { className: 'toc', id: 'toc' });
side.setAttribute('aria-label', T.nav);
// EN | PT: links to this chapter in each language; following one saves the choice
const switcher = el('div', { className: 'lang' });
switcher.setAttribute('role', 'group');
switcher.setAttribute('aria-label', T.language);
for (const [code, short, name] of LANGS) {
  const a = el('a', { href: pageIn(code), textContent: short, title: name, lang: code, hreflang: code });
  a.setAttribute('aria-label', name);
  if (code === lang) a.setAttribute('aria-current', 'true');
  a.addEventListener('click', () => store.set(code));
  switcher.append(a);
}
side.replaceChildren(
  el('div', { className: 'side-head' }, brand, menu),
  el('p', { className: 'brand-sub', textContent: T.tagline }),
  el('div', { className: 'side-row' }, el('a', { className: 'side-demo', href: demoHref, textContent: T.demo }), switcher),
  el('div', { className: 'toc-body', id: 'toc-body' }, filter, toc),
);
document.body.prepend(el('a', { className: 'skip', href: '#main', textContent: T.skip }));

let number = 0;
for (const [part, list] of CHAPTERS) {
  const ol = el('ol');
  for (const [slug] of list) {
    const title = flat.find(([s]) => s === slug)[1];
    number++;
    const a = el('a', { href: href(slug) }, el('span', { className: 'n', textContent: String(number).padStart(2, '0') }), title);
    if (slug === current) a.setAttribute('aria-current', 'page');
    ol.append(el('li', {}, a));
  }
  toc.append(el('h3', { textContent: T.parts[part] }), ol);
}
toc.append(el('p', { className: 'empty', hidden: true, textContent: T.empty }));

// Filter the contents by title
filter.addEventListener('input', () => {
  const q = filter.value.trim().toLowerCase();
  let shown = 0;
  for (const ol of toc.querySelectorAll('ol')) {
    let inPart = 0;
    for (const li of ol.children) {
      const hit = !q || li.textContent.toLowerCase().includes(q);
      li.hidden = !hit;
      if (hit) inPart++;
    }
    ol.hidden = inPart === 0;
    ol.previousElementSibling.hidden = inPart === 0;
    shown += inPart;
  }
  toc.querySelector('.empty').hidden = shown > 0;
});
filter.addEventListener('keydown', (e) => {
  if (e.key === 'Enter') toc.querySelector('li:not([hidden]) a')?.click();
  if (e.key === 'Escape') { filter.value = ''; filter.dispatchEvent(new Event('input')); filter.blur(); }
});

// Contents button on small screens
menu.addEventListener('click', () => {
  const open = side.classList.toggle('open');
  menu.setAttribute('aria-expanded', String(open));
});

// Previous and next, then the footer
const main = document.getElementById('main');
const pager = el('nav', { className: 'pager' });
pager.setAttribute('aria-label', T.pager);
const link = (i, cls, label) => {
  if (at < 0 || !flat[i]) return;
  pager.append(el('a', { href: href(flat[i][0]), className: cls, rel: cls }, el('small', { textContent: label }), flat[i][1]));
};
link(at - 1, 'prev', T.prev);
link(at + 1, 'next', T.next);
const github = el('a', { href: 'https://github.com/LuisHBarros/go-podless', textContent: 'GitHub' });
const demo = el('a', { href: demoHref, textContent: T.liveDemo });
main.append(pager, el('footer', {}, ...T.footer(github, demo)));

// Keyboard
addEventListener('keydown', (e) => {
  if (e.altKey || e.ctrlKey || e.metaKey || e.target.closest('input, textarea, select, [contenteditable]')) return;
  if (e.key === '/') {
    e.preventDefault();
    if (!side.classList.contains('open') && getComputedStyle(menu).display !== 'none') menu.click();
    filter.focus();
  } else if (e.key === 'ArrowLeft' && flat[at - 1]) {
    location.href = href(flat[at - 1][0]);
  } else if (e.key === 'ArrowRight' && flat[at + 1]) {
    location.href = href(flat[at + 1][0]);
  }
});
