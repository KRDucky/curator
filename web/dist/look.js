'use strict';

// The look of the interface: theme, backdrop and posters. Nothing here
// changes data, and every screen works without it.

function remembered(key, fallback) {
  try { return localStorage.getItem('curator.' + key) || fallback; } catch { return fallback; }
}
function remember(key, value) {
  try { localStorage.setItem('curator.' + key, value); } catch { /* private window */ }
}

function setTheme(name) {
  const root = document.documentElement;
  root.dataset.theme = name;
  const button = document.getElementById('theme');
  const other = name === 'light' ? 'Dark theme' : 'Light theme';
  button.title = other;
  button.setAttribute('aria-label', other);
  button.querySelector('span').textContent = other;
}
setTheme(remembered('theme', 'dark'));
document.getElementById('theme').onclick = () => {
  const name = document.documentElement.dataset.theme === 'light' ? 'dark' : 'light';
  remember('theme', name);
  setTheme(name);
};

// The sidebar folds to icons, and each of its menus folds to its heading.
function setRail(name) {
  const icons = name === 'icons';
  document.documentElement.dataset.rail = name;
  const button = document.getElementById('narrow');
  button.title = icons ? 'Expand sidebar' : 'Collapse sidebar';
  button.setAttribute('aria-label', button.title);
  button.setAttribute('aria-expanded', String(!icons));
}
setRail(remembered('rail', 'full'));
document.getElementById('narrow').onclick = () => {
  const name = document.documentElement.dataset.rail === 'icons' ? 'full' : 'icons';
  remember('rail', name);
  setRail(name);
};
for (const button of document.querySelectorAll('#rail .fold')) {
  const group = button.closest('div');
  const fold = (shut) => {
    group.classList.toggle('shut', shut);
    button.setAttribute('aria-expanded', String(!shut));
  };
  fold(remembered('menu.' + group.id, 'open') === 'shut');
  button.onclick = () => {
    const shut = !group.classList.contains('shut');
    remember('menu.' + group.id, shut ? 'shut' : 'open');
    fold(shut);
  };
}

const posters = new Map(); // title ID to address
const artHosts = /^https:\/\/(image\.tmdb\.org|artworks\.thetvdb\.com|s4?\.anilist\.co)\//;

// TMDB keeps a small copy of every poster. The others are used as they are.
function small(url) {
  return url.replace(/^(https:\/\/image\.tmdb\.org\/t\/p\/)original\//, '$1w342/');
}

let lit = '';
/** Light the backdrop with one picture, or go back to the quiet one. */
function light(url) {
  url = url && artHosts.test(url) ? small(url) : '';
  if (url === lit) return;
  lit = url;
  const layers = [...document.querySelectorAll('#backdrop i')];
  const next = layers.find((layer) => !layer.classList.contains('on')) || layers[0];
  for (const layer of layers) layer.classList.remove('on');
  if (!url) return;
  next.style.backgroundImage = 'url(' + JSON.stringify(url) + ')';
  next.classList.add('on');
}
function lightTitle(id) { light(posters.get(id)); }

const views = { asPosters: 'posters', asOverview: 'overview', asTable: 'table' };
function setView(name) {
  if (!Object.values(views).includes(name)) name = 'posters';
  document.getElementById('list').className = 'panel ' + name;
  document.getElementById('sizer').hidden = name !== 'posters';
  for (const [id, view] of Object.entries(views)) document.getElementById(id).setAttribute('aria-pressed', String(view === name));
}
for (const [id, name] of Object.entries(views))
  document.getElementById(id).onclick = () => { remember('view', name); setView(name); };
setView(remembered('view', 'posters'));

const sizer = document.getElementById('posterSize');
sizer.value = remembered('poster', '150');
sizer.oninput = () => {
  remember('poster', sizer.value);
  document.getElementById('list').style.setProperty('--poster', sizer.value + 'px');
};
sizer.oninput();

function statusName(status) { return status ? status[0].toUpperCase() + status.slice(1) : ''; }
function tone(name) { return [...name].reduce((n, c) => n + c.codePointAt(0), 0) % 6; }

/** How a title stands, in one word and one colour. */
function standing(t, facts) {
  const movie = ['movies', 'anime_movies'].includes(t.Library);
  if (t.SourceIssue) return ['warn', t.SourceIssue === 'dropped' ? 'Dropped by its source' : 'Episode list shrank'];
  if (t.Missing) return ['warn', t.Missing + (t.Missing === 1 ? ' file missing' : ' files missing')];
  if (movie) return t.Files ? ['ok', 'Downloaded'] : t.Tracked ? ['warn', 'Wanted'] : ['', 'Not tracked'];
  const lack = facts.Aired - facts.Have;
  if (lack > 0) return ['warn', lack + ' wanted'];
  if (!facts.Have && !t.Files) return ['', t.Tracked ? 'Nothing aired yet' : 'Not tracked'];
  return facts.Status === 'airing' ? ['act', 'Up to date'] : ['ok', facts.Aired ? 'Complete' : 'On disk'];
}

/** Give every title its cover at once, and what is known about it when it arrives. */
async function dressShelf(titles) {
  const rows = new Map();
  for (const t of titles) {
    const row = document.querySelector('#list [data-title="' + t.ID + '"]');
    const cover = element('i', null, 'cover');
    cover.setAttribute('aria-hidden', 'true');
    cover.dataset.tone = tone(t.Name);
    cover.append(element('em', t.Name));
    row.prepend(cover);
    if (t.Staged) row.querySelector('b').append(element('small', 'Staged'));
    rows.set(t.ID, [t, row, cover]);
  }
  if (!titles.length) return;
  let found = [];
  try {
    found = (await api('shelf?' + new URLSearchParams(titles.map((t) => ['id', t.ID])))).titles || [];
  } catch { /* names and covers are enough to go on */ }
  const known = new Map(found.map((f) => [f.ID, f]));
  for (const [id, [t, row, cover]] of rows) {
    const facts = known.get(id) || { Aired: 0, Have: 0 };
    if (artHosts.test(facts.Poster)) posters.set(id, facts.Poster);
    else posters.delete(id);
    if (!row.isConnected) continue;
    const [kind, word] = standing(t, facts);
    const progress = element('span', null, 'progress ' + kind);
    const bar = element('i');
    bar.style.width = (facts.Aired ? (100 * facts.Have) / facts.Aired : t.Files ? 100 : 0) + '%';
    const track = element('span', null, 'meter');
    track.append(bar);
    progress.append(track, element('span', facts.Aired ? facts.Have + ' / ' + facts.Aired : t.Files + (t.Files === 1 ? ' file' : ' files'), 'num'));
    const about = element('span', [facts.Network, statusName(facts.Status), facts.Seasons > 1 && facts.Seasons + ' seasons', facts.Runtime && facts.Runtime + ' min'].filter(Boolean).join(' · '), 'aboutTitle');
    const tags = element('span', null, 'tags');
    tags.append(...videoTags(facts.Video).map((text) => element('span', text, 'tag')));
    row.append(about, element('span', facts.Overview || '', 'overviewText'), tags,
      element('span', facts.Size ? releaseSize(facts.Size) : '', 'size'), progress, element('span', word, 'state ' + kind));
    if (!t.Tracked) row.classList.add('untracked');
    const url = posters.get(id);
    if (!url) continue;
    const img = element('img');
    img.alt = '';
    img.loading = 'lazy';
    img.referrerPolicy = 'no-referrer';
    img.onload = () => cover.classList.add('shown');
    img.onerror = () => { img.remove(); posters.delete(id); };
    img.src = small(url);
    cover.append(img);
  }
}

/** The letters down the side, for a shelf that is long and sorted by name. */
async function letters(query, total) {
  const nav = document.getElementById('letters');
  nav.hidden = total <= 60 || query.get('sort') !== 'name';
  if (nav.hidden) return;
  const filters = new URLSearchParams(query);
  filters.delete('offset');
  if (nav.dataset.for !== filters.toString() + total) {
    let list;
    try { list = (await api('letters?' + filters)).letters || []; } catch { nav.hidden = true; return; }
    nav.dataset.for = filters.toString() + total;
    nav.replaceChildren(...list.map((l) => {
      const button = element('button', l.Letter);
      button.setAttribute('aria-label', l.Letter === '#' ? 'Numbers and symbols' : l.Letter);
      button.onclick = () => { offset = l.Offset; scrollTo(0, 0); load(); };
      return button;
    }));
  }
}

const still = matchMedia('(prefers-reduced-motion: reduce)');
let hover;
const shelf = document.getElementById('list');
shelf.addEventListener('pointerover', (event) => {
  const row = event.target.closest('.row');
  if (!row || event.pointerType === 'touch' || row.contains(event.relatedTarget)) return;
  clearTimeout(hover);
  if (!still.matches && !document.querySelector('dialog[open]'))
    hover = setTimeout(() => lightTitle(row.dataset.title), 160);
});
shelf.addEventListener('pointerleave', () => {
  clearTimeout(hover);
  if (!document.querySelector('dialog[open]')) light('');
});
shelf.addEventListener('pointermove', (event) => {
  const cover = event.target.closest('.posters .row')?.querySelector('.cover');
  if (!cover || still.matches || event.pointerType === 'touch') return;
  const box = cover.getBoundingClientRect();
  const x = Math.min(1, Math.max(0, (event.clientX - box.left) / box.width));
  const y = Math.min(1, Math.max(0, (event.clientY - box.top) / box.height));
  cover.style.setProperty('--ry', ((x - 0.5) * 12).toFixed(1) + 'deg');
  cover.style.setProperty('--rx', ((0.5 - y) * 9).toFixed(1) + 'deg');
  cover.style.setProperty('--mx', (x * 100).toFixed(0) + '%');
  cover.style.setProperty('--my', (y * 100).toFixed(0) + '%');
});
