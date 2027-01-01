'use strict';

// Upcoming: what aired and what is to come, and which of it is on disk.

const dayKey = (d) => d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
/** The calendar day of a moment in the time zone of General settings. */
function dayOf(value, exactTime = false) {
  const { day, clock } = airingDate(value, exactTime);
  if (!clock) return { key: dayKey(day), clock };
  return { key: day.toLocaleDateString('sv-SE', { timeZone: browserZone(display.Zone) }), clock: clock.replace(' · ', '') };
}
const fromKey = (key) => { const [y, m, d] = key.split('-').map(Number); return new Date(y, m - 1, d); };
const plusDays = (date, n) => new Date(date.getFullYear(), date.getMonth(), date.getDate() + n);
function firstWeekday() {
  try {
    const locale = new Intl.Locale(navigator.language);
    return (locale.weekInfo || locale.getWeekInfo()).firstDay % 7;
  } catch { return 0; }
}
const episodeCode = (row) => (row.ScheduleOnly ? 'AniList · Episode ' + row.Number : row.Movie ? 'Release' : 'S' + String(row.Season).padStart(2, '0') + 'E' + String(row.Number).padStart(2, '0'));
/** On disk, still to come, or aired and not here. */
function placeOf(row, key, today) {
  if (row.ScheduleOnly) return ['act', 'Scheduled'];
  return row.Present ? ['ok', 'On disk'] : key > today || (key === today && new Date(row.Aired) > new Date()) ? ['act', 'Upcoming']
    : key === today ? ['act', row.Movie ? 'Out today' : 'Airs today'] : ['warn', 'Missing'];
}

$('agenda').onclick = () => {
  openPanel('Upcoming', true);
  const today = dayOf(new Date().toISOString()).key;
  let view = remembered('upcoming', 'list'), anchor = fromKey(today), seq = 0, cursor = 0;
  const page = element('section', null, 'upcoming');
  const bar = element('div', null, 'upBar'), span = element('h3'), body = element('div', null, 'upBody'), undatedBox = element('div');
  span.setAttribute('aria-live', 'polite');
  const kinds = element('div', null, 'views');
  kinds.setAttribute('role', 'group');
  kinds.setAttribute('aria-label', 'View');
  for (const [name, text] of Object.entries({ list: 'Days', month: 'Month', missing: 'All missing' })) {
    const button = element('button', text);
    button.dataset.view = name;
    button.onclick = () => { view = name; remember('upcoming', name); cursor = 0; draw(); };
    kinds.append(button);
  }
  const lib = choice('Library', { ...libraries, '': 'All' }, library);
  const step = (n) => () => {
    anchor = view === 'month' ? new Date(anchor.getFullYear(), anchor.getMonth() + n, 1) : plusDays(anchor, n * 21);
    return draw();
  };
  const moves = element('div', null, 'moves');
  const back = action('‹', step(-1)), now = action('Today', () => { anchor = fromKey(today); return draw(); }), on = action('›', step(1));
  back.setAttribute('aria-label', 'Earlier');
  on.setAttribute('aria-label', 'Later');
  moves.append(back, now, on);
  bar.append(moves, span, kinds, lib.label);
  page.append(bar, undatedBox, body);
  $('content').append(page);

  const covers = new Map();
  async function dress(rows) {
    const ids = [...new Set(rows.map((r) => r.ID))].filter((id) => !covers.has(id));
    for (let i = 0; i < ids.length; i += 60) {
      try {
        const found = (await api('shelf?' + new URLSearchParams(ids.slice(i, i + 60).map((id) => ['id', id])))).titles || [];
        for (const t of found) covers.set(t.ID, t.Poster || '');
      } catch { return; }
    }
    if (!body.isConnected) return;
    for (const cover of body.querySelectorAll('.cover[data-id]')) {
      const url = covers.get(cover.dataset.id);
      if (url && artHosts.test(url) && !cover.querySelector('img')) cover.append(artwork([small(url)], ''));
    }
  }

  function entry(row, key, clock) {
    const line = element('button', null, 'airing');
    const cover = element('i', null, 'cover');
    cover.dataset.id = row.ID;
    cover.dataset.tone = tone(row.Name);
    cover.setAttribute('aria-hidden', 'true');
    const words = element('span', null, 'words');
    words.append(element('b', row.Name), element('span', episodeCode(row) + (row.Episode ? ' · ' + row.Episode : '')));
    const [kind, word] = placeOf(row, key, today);
    line.append(cover, words, element('span', [clock, libraries[row.Library]].filter(Boolean).join(' · '), 'when'), element('span', word, 'state ' + kind));
    line.onclick = () => detail(row);
    return line;
  }

  function days(rows, from, to) {
    const byDay = Map.groupBy(rows, (r) => r.key);
    const keys = [...byDay.keys()];
    if (from <= today && today < to && !byDay.has(today)) keys.push(today);
    for (const key of keys.sort()) {
      const section = element('section', null, 'day' + (key === today ? ' today' : key < today ? ' past' : ''));
      const head = element('h4', fromKey(key).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' }));
      if (key === today) head.prepend(element('b', 'Today'), ' · ');
      section.append(head);
      for (const row of byDay.get(key) || []) section.append(entry(row, key, row.clock));
      if (!byDay.has(key)) section.append(element('p', 'Nothing today.'));
      body.append(section);
    }
    if (!rows.length) body.append(element('p', 'Nothing with a date in these weeks.'));
    const mark = body.querySelector('.today');
    if (mark?.previousElementSibling) mark.scrollIntoView({ block: 'center' });
  }

  function month(rows, from) {
    const byDay = Map.groupBy(rows, (r) => r.key);
    const scroll = element('div', null, 'monthScroll'), grid = element('div', null, 'month');
    scroll.tabIndex = 0;
    scroll.setAttribute('role', 'region');
    scroll.setAttribute('aria-label', 'Month');
    for (let i = 0; i < 7; i++) grid.append(element('span', plusDays(from, i).toLocaleDateString(undefined, { weekday: 'short' }), 'weekday'));
    const last = new Date(anchor.getFullYear(), anchor.getMonth() + 1, 0);
    for (let d = from; d <= last || d.getDay() !== from.getDay(); d = plusDays(d, 1)) {
      const key = dayKey(d), cell = element('div', null, 'cell' + (key === today ? ' today' : '') + (d.getMonth() === anchor.getMonth() ? '' : ' other'));
      cell.append(element('b', d.getDate(), 'date'));
      const list = byDay.get(key) || [];
      const add = (row) => {
        const [kind, word] = placeOf(row, key, today);
        const button = element('button', null, 'event');
        button.append(element('span', row.Name, 'state ' + kind), element('small', [row.clock, episodeCode(row)].filter(Boolean).join(' · ')));
        button.title = [row.Name, episodeCode(row), row.Episode, libraries[row.Library], word].filter(Boolean).join(' · ');
        button.setAttribute('aria-label', button.title);
        button.onclick = () => detail(row);
        cell.append(button);
      };
      const first = list.length > 4 ? list.slice(0, 3) : list;
      first.forEach(add);
      if (first.length < list.length) {
        const rest = element('button', (list.length - 3) + ' more', 'rest');
        rest.onclick = () => { rest.remove(); list.slice(3).forEach(add); };
        cell.append(rest);
      }
      grid.append(cell);
    }
    scroll.append(grid);
    const legend = element('p', null, 'legend');
    for (const [kind, word] of [['ok', 'On disk'], ['act', 'Upcoming'], ['warn', 'Missing']]) legend.append(element('span', word, 'state ' + kind));
    body.append(legend, scroll);
  }

  // Why a show isn't here, rather than an empty page.
  function undated(list) {
    undatedBox.replaceChildren();
    if (!list?.length) return;
    const box = element('details', null, 'undated'), airing = list.filter((t) => t.Airing).length;
    box.append(element('summary', (list.length === 1 ? '1 tracked series has' : list.length + ' tracked series have') + ' no air dates, so ' + (list.length === 1 ? 'it' : 'they') + ' can’t be shown here' +
      (airing ? ' · ' + airing + ' still airing' : '')),
      element('p', 'No broadcast dates are available yet. Open a title and use Find episode listing to check linked providers.'));
    const links = element('div', null, 'links');
    for (const t of list.slice(0, 200)) {
      const button = element('button', t.Name);
      if (t.Airing) button.append(' ', element('small', 'Airing'));
      button.onclick = () => detail(t);
      links.append(button);
    }
    box.append(links);
    if (list.length > 200) box.append(element('p', 'And ' + (list.length - 200) + ' more.'));
    undatedBox.append(box);
  }

  async function missing(n) {
    const only = ['tv', 'anime'].includes(lib.select.value) ? lib.select.value : '';
    const rows = (await api('agenda?' + new URLSearchParams({ view: 'missing', library: only, offset: cursor }))).rows || [];
    if (!page.isConnected || n !== seq) return;
    if (cursor && !rows.length) { cursor = 0; return missing(n); }
    const total = rows[0]?.Total || 0;
    span.textContent = total ? (cursor + 1) + '–' + (cursor + rows.length) + ' of ' + total + ' aired without a file' : 'Nothing missing';
    body.replaceChildren();
    undatedBox.replaceChildren();
    if (!rows.length) body.append(element('p', 'Every tracked episode that aired is on disk.'));
    for (const row of rows) {
      const { key, clock } = dayOf(row.Aired);
      const line = entry(row, key, clock);
      line.querySelector('.when').prepend(displayDate(fromKey(key), false, '') + ' · ');
      body.append(line);
    }
    const nav = element('div', null, 'bar');
    if (cursor) nav.append(action('Newer', () => { cursor -= 100; return draw(); }));
    if (cursor + rows.length < total) nav.append(action('Older', () => { cursor += 100; return draw(); }));
    if (nav.childElementCount) body.append(nav);
    dress(rows);
  }

  async function draw() {
    const n = ++seq;
    if (!['list', 'month', 'missing'].includes(view)) view = 'list';
    for (const b of kinds.children) b.setAttribute('aria-pressed', String(b.dataset.view === view));
    moves.hidden = view === 'missing';
    body.setAttribute('aria-busy', 'true');
    try {
      if (view === 'missing') return await missing(n);
      const first = new Date(anchor.getFullYear(), anchor.getMonth(), 1);
      const from = view === 'month' ? plusDays(first, -((first.getDay() - firstWeekday() + 7) % 7)) : plusDays(anchor, -7);
      const to = plusDays(from, view === 'month' ? 42 : 21);
      const data = await api('agenda?' + new URLSearchParams({ view: 'calendar', library: lib.select.value, from: dayKey(from), to: dayKey(to) }));
      if (!page.isConnected || n !== seq) return;
      const rows = (data.rows || []).map((r) => ({ ...r, ...dayOf(r.Aired, r.ScheduleOnly) })).filter((r) => r.key >= dayKey(from) && r.key < dayKey(to));
      const short = { day: 'numeric', month: 'short' };
      span.textContent = view === 'month' ? anchor.toLocaleDateString(undefined, { month: 'long', year: 'numeric' })
        : from.toLocaleDateString(undefined, short) + ' – ' + plusDays(to, -1).toLocaleDateString(undefined, { ...short, year: 'numeric' });
      body.replaceChildren();
      undated(data.undated);
      if (data.more) body.append(element('p', 'Only the first 2,000 are shown. Choose one library to see the rest.'));
      if (view === 'month') month(rows, from);
      else { days(rows, dayKey(from), dayKey(to)); dress(rows); }
    } catch (e) {
      if (n === seq) body.replaceChildren(element('p', e.message, 'bad'), action('Retry', draw));
    } finally {
      if (n === seq) body.removeAttribute('aria-busy');
    }
  }
  lib.select.onchange = () => { cursor = 0; draw(); };
  draw();
};
