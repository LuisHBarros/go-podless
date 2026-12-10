// The go-podless manual: builds the contents sidebar and the previous/next links from the list
// below, and adds the keyboard shortcuts (← → between chapters, / to filter the contents).
// Plain static files, no build step. To add a chapter: copy any chapter's .html file, change its
// <title>, data-page and <article>, then add it to CHAPTERS here and to the contents on index.html.
const CHAPTERS = [
  ['The basics', [
    ['index', 'Welcome to go-podless'],
    ['how-it-works', 'How it works'],
    ['getting-started', 'Getting started'],
    ['registering-apps', 'Registering an app'],
    ['trying-it', 'Taking it for a spin'],
    ['dashboard', 'The dashboard'],
    ['cheat-sheet', 'Cheat sheet'],
  ]],
  ['Running it', [
    ['configuration', 'Configuration'],
    ['admin-endpoints', 'Admin endpoints'],
    ['going-public', 'Going public'],
    ['namespaces', 'More namespaces'],
    ['updating', 'Updating the gateway'],
  ]],
  ['Under the hood', [
    ['development', 'Hacking on it'],
    ['limitations', 'Limitations'],
    ['troubleshooting', 'Troubleshooting'],
    ['faq', 'FAQ'],
  ]],
];

const flat = CHAPTERS.flatMap(([, list]) => list);
const current = document.body.dataset.page;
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
const menu = el('button', { className: 'menu', id: 'menu', type: 'button', textContent: 'Contents' });
menu.setAttribute('aria-expanded', 'false');
menu.setAttribute('aria-controls', 'toc-body');
const filter = el('input', { className: 'filter', id: 'filter', type: 'search', placeholder: 'Filter chapters  /' });
filter.setAttribute('aria-label', 'Filter chapters');
const toc = el('div', { className: 'toc', id: 'toc' });
side.replaceChildren(
  el('div', { className: 'side-head' }, brand, menu),
  el('p', { className: 'brand-sub', textContent: 'Scale-to-zero for plain Kubernetes Deployments' }),
  el('a', { className: 'side-demo', href: '../', textContent: 'Open the live demo →' }),
  el('div', { className: 'toc-body', id: 'toc-body' }, filter, toc),
);
document.body.prepend(el('a', { className: 'skip', href: '#main', textContent: 'Skip to the chapter' }));

let number = 0;
for (const [part, list] of CHAPTERS) {
  const ol = el('ol');
  for (const [slug, title] of list) {
    number++;
    const a = el('a', { href: href(slug) }, el('span', { className: 'n', textContent: String(number).padStart(2, '0') }), title);
    if (slug === current) a.setAttribute('aria-current', 'page');
    ol.append(el('li', {}, a));
  }
  toc.append(el('h3', { textContent: part }), ol);
}
toc.append(el('p', { className: 'empty', hidden: true, textContent: 'No chapter matches.' }));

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
pager.setAttribute('aria-label', 'Previous and next chapter');
const link = (i, cls, label) => {
  if (at < 0 || !flat[i]) return;
  pager.append(el('a', { href: href(flat[i][0]), className: cls, rel: cls }, el('small', { textContent: label }), flat[i][1]));
};
link(at - 1, 'prev', '← Previous');
link(at + 1, 'next', 'Next →');
const github = el('a', { href: 'https://github.com/LuisHBarros/go-podless', textContent: 'GitHub' });
const demo = el('a', { href: '../', textContent: 'live demo' });
main.append(pager, el('footer', {}, 'go-podless is MIT licensed. Source on ', github, ', ', demo, ' on mock data.'));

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
