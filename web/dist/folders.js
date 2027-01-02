'use strict';

// Importing a folder. Curator first lists what a folder holds; nothing is
// added until the user has checked the titles and chosen the folders.

const folderPage = 100; // folders drawn at once

function folderImport(box, open) {
  const lists = element('section', null, 'stack');
  const list = element('section', null, 'stack foundList');
  const picker = libraryPicker();
  const path = localPath(field('Folder inside Curator', 'text', '/data/tv'));
  const adding = element('form');
  const add = element('button', 'Add and scan');
  adding.append(element('h3', 'Add a folder'), picker.label, path.label, add);
  const recent = element('details');
  const jobs = element('div');
  recent.append(element('summary', 'Recent file jobs'), jobs);
  box.append(element('p', 'Curator first lists what is in a folder, then you choose what to import. Your files stay where they are and keep their names.', 'lead'),
    lists, adding, list, recent);
  let roots = [], turn = 0, timer;
  const back = action('All folders', async () => {
    turn++;
    clearTimeout(timer);
    list.replaceChildren();
    whole(true);
    await drawRoots();
  });
  const whole = (on) => { lists.hidden = adding.hidden = recent.hidden = !on; };
  const alive = (token) => box.isConnected && !box.hidden && token === turn;

  async function drawRoots() {
    const data = await api('manage');
    roots = data.roots || [];
    lists.replaceChildren();
    for (const root of roots) {
      const line = element('div', null, 'line bar');
      const name = element('span');
      name.append(element('b', libraries[root.Library]), ' ', element('code', root.Path, 'path'));
      const buttons = element('div', null, 'tools');
      if (root.Staged) buttons.append(mark('warn', 'Waits in Staging'));
      else {
        const look = action('Scan', () => scan(root));
        look.setAttribute('aria-label', 'Scan ' + root.Path);
        const show = action('Show list', () => read(root));
        show.setAttribute('aria-label', 'Show list for ' + root.Path);
        buttons.append(show, look);
      }
      line.append(name, buttons);
      lists.append(line);
    }
    if (!roots.length) lists.append(element('p', 'No folders yet. Add the folder that holds your titles, one folder for each title.'));
    jobs.replaceChildren(...(data.jobs || []).map((job) => element('p', job.Kind + ' · ' + job.State + (job.LastError ? ' · ' + job.LastError : ''), 'line')));
    if (!data.jobs?.length) jobs.append(element('p', 'None yet.'));
  }

  adding.onsubmit = async (event) => {
    event.preventDefault();
    add.disabled = true;
    $('notice').textContent = '';
    try {
      const at = path.input.value.trim();
      const known = roots.find((r) => r.Path === at && r.Library === picker.select.value);
      const root = known || await api('manage', { action: 'root', library: picker.select.value, path: at });
      path.input.value = '';
      await scan(root);
    } catch (e) { $('notice').textContent = e.message; }
    finally { add.disabled = false; }
  };
  path.input.required = true;

  async function scan(root) {
    await api('folder-import', { action: 'look', root: root.ID });
    await read(root);
  }

  /** Read a folder's list, and keep reading while Curator works on it. */
  async function read(root) {
    const token = ++turn;
    clearTimeout(timer);
    whole(false);
    list.replaceChildren(back, element('p', 'Reading the list…'));
    let retry; // offered while the last read has failed
    const failed = (e, step) => {
      $('notice').textContent = e.message;
      retry?.remove();
      retry = action('Try again', () => { $('notice').textContent = ''; return step(); });
      back.after(retry);
    };
    let profiles;
    try {
      profiles = await api('profiles?library=' + root.Library);
    } catch (e) {
      if (!alive(token)) return;
      list.replaceChildren(back);
      failed(e, () => read(root));
      return;
    }
    const rows = new Map();
    let scanned = null, counts = {}, checking = 0, wasImporting = false;
    const view = foundTable(root, profiles, rows, () => scan(root), async (choices) => {
      await api('folder-import', { action: 'import', scan: scanned.id, rows: choices });
      await read(root);
    });
    async function more(offset = rows.size) {
      for (;;) {
        const page = await api('folder-import?' + new URLSearchParams({ root: root.ID, offset }));
        if (!alive(token)) return false;
        if (scanned && page.scan?.id !== scanned.id) { // scanned again elsewhere
          read(root).catch((e) => { $('notice').textContent = e.message; });
          return false;
        }
        scanned = page.scan;
        counts = page.counts;
        checking = page.checking;
        offset += page.rows.length;
        for (const row of page.rows) rows.set(row.id, row);
        if (!page.more) return true;
      }
    }
    async function follow(again) {
      try {
        if (!await more(again ? 0 : undefined)) return;
      } catch (e) {
        if (!alive(token)) return;
        // A list already on the page stays there, with what the user chose.
        if (!list.contains(view.node)) list.replaceChildren(back);
        failed(e, () => follow(true));
        return;
      }
      retry?.remove();
      if (!scanned) {
        list.replaceChildren(back, element('h3', root.Path), element('p', 'Not scanned yet.'), action('Scan', () => scan(root)));
        return;
      }
      const busy = scanned.state === 'looking' || scanned.state === 'importing';
      if (!busy && wasImporting) { // the rows changed on the way
        wasImporting = false;
        load();
        return follow(true);
      }
      wasImporting = scanned.state === 'importing';
      if (!list.contains(view.node)) list.replaceChildren(back, view.node);
      view.draw(scanned, counts, busy, checking);
      // The check of files at AniDB goes on for a while and changes rows as it goes.
      if (!busy && checking) timer = setTimeout(() => { if (alive(token)) follow(true); }, 10000);
      if (busy) timer = setTimeout(() => { if (alive(token)) follow(); }, 1500);
    }
    await follow();
  }

  return async () => {
    turn++;
    try {
      list.replaceChildren();
      whole(true);
      await drawRoots();
      const first = roots.find((r) => r.ID === open);
      if (first) await read(first);
    } catch (e) { $('notice').textContent = e.message; }
  };
}

/** The list of one folder: check the titles, choose how, import. */
function foundTable(root, profiles, rows, again, send) {
  const movies = root.Library.includes('movies');
  const tracks = movies ? { all: 'Track', none: 'Don’t track' } :
    { all: 'All episodes', future: 'Future episodes', first_season: 'First season', none: 'Don’t track' };
  const standard = (profiles.profiles || []).find((p) => p.ID === profiles.default);
  const named = { '': 'Default · ' + (standard ? standard.Name : 'none set') };
  for (const p of profiles.profiles || []) named[p.ID] = p.Name;

  const choices = new Map(); // what the user decided, by folder
  const drawn = new Map(); // the lines on the page, and the rows they show
  const node = element('section', null, 'stack');
  const head = element('div', null, 'foundHead'), notice = element('div', null, 'notices');
  const filters = element('div', null, 'views');
  filters.setAttribute('role', 'group');
  filters.setAttribute('aria-label', 'Show folders');
  const bulk = element('fieldset', null, 'bulk');
  const found = element('ul', null, 'found');
  const status = element('p');
  const prev = action('Previous ' + folderPage, () => { start -= folderPage; body(); });
  const next = action('Next ' + folderPage, () => { start += folderPage; body(); });
  const pages = element('div', null, 'tools');
  pages.append(prev, status, next);
  const foot = element('div', null, 'foundFoot');
  const say = element('p');
  say.setAttribute('role', 'status');
  const go = action('', () => send([...rows.values()].filter(picked).map((row) => {
    const c = decide(row), out = { id: row.id, track: c.track };
    if (c.profile) out.profile = c.profile;
    if (c.match) out.match = { provider: c.match.provider, value: c.match.value };
    return out;
  })));
  go.className = 'primary';
  foot.append(say, go);
  node.append(head, notice, filters, bulk, found, pages, foot);
  let show = 'all', start = 0, busy = false, last = '', first = true;

  // Ticked unless the user says otherwise. A folder that still waits for AniDB
  // may turn out to be another title.
  const ready = (row) => first && row.state === 'found' && row.files > 0 && row.fileCheck !== 'waiting';
  const set = (c, on) => { c.on = on; c.own = true; };
  const open = (row) => ['found', 'unsure', 'failed'].includes(row.state);
  function decide(row) {
    if (!choices.has(row.id)) choices.set(row.id, { on: ready(row), track: row.track || 'all', profile: named[row.profile] ? row.profile : '', match: null });
    return choices.get(row.id);
  }
  const titled = (row) => !!(decide(row).match || row.provider);
  const picked = (row) => open(row) && decide(row).on && titled(row);
  const groups = {
    all: ['All', () => true],
    ready: ['Ready', (r) => open(r) && titled(r)],
    needs: ['Needs a title', (r) => open(r) && !titled(r)],
    imported: ['Imported', (r) => r.state === 'imported'],
  };
  const shown = () => [...rows.values()].filter(groups[show][1]);
  const base = (path) => path.slice(path.lastIndexOf('/') + 1);

  function bar(done, total, label) {
    const p = element('progress');
    p.max = total || 1;
    p.value = done;
    p.setAttribute('aria-label', label);
    return p;
  }

  function drawTop(scan, counts, checking) {
    const rescan = action('Scan again', again);
    rescan.hidden = busy;
    const top = element('div', null, 'bar');
    top.append(element('h3', libraries[root.Library] + ' · ' + root.Path), rescan);
    head.replaceChildren(top);
    const facts = [count(scan.total - (counts.imported || 0), 'new folder')];
    const here = scan.existing + (counts.imported || 0);
    if (here) facts.push(here.toLocaleString() + ' already in Curator');
    if (scan.state !== 'looking') head.append(element('p', facts.join(' · ')));
    notice.replaceChildren();
    const message = (cls, title, ...rest) => {
      const b = element('div', null, 'message ' + cls);
      b.append(element('b', title), ...rest.map((x) => (typeof x === 'string' ? element('p', x) : x)));
      notice.append(b);
    };
    if (scan.state === 'looking') message('', 'Looking through the folder', bar(rows.size, scan.total, rows.size + ' of ' + scan.total),
      rows.size.toLocaleString() + ' of ' + count(scan.total, 'folder') + '. Curator only reads. You can close this window.');
    if (scan.state === 'importing') {
      const left = (counts.waiting || 0) + (counts.importing || 0), done = (counts.imported || 0) + (counts.failed || 0);
      message('', 'Importing', bar(done, done + left, left + ' left'), count(left, 'folder') + ' left. You can close this window.');
    }
    if (scan.state === 'failed') message('bad', 'The last step failed', scan.message + '.', 'Scan the folder again, or import from the list below.');
    if (checking && !busy) message('', 'Checking files at AniDB · ' + count(checking, 'folder') + ' left', 'Curator reads one file of each folder and asks AniDB which anime it is. That is slow on purpose. You can import other folders meanwhile, or close this window.');
    if (counts.failed && !busy) message('warn', count(counts.failed, 'folder') + ' couldn’t be imported', 'The reason is with each folder. Nothing on disk was changed.');
    if (scan.loose) message('warn', count(scan.loose, 'video') + ' directly in this folder', 'Each title needs a folder of its own. Curator leaves these alone.');
  }

  function drawFilters() {
    filters.replaceChildren(...Object.entries(groups).map(([key, [label, is]]) => {
      const b = action(label + ' ' + [...rows.values()].filter(is).length.toLocaleString(), () => { show = key; start = 0; body(); drawFilters(); filters.querySelector('[aria-pressed=true]').focus(); });
      b.setAttribute('aria-pressed', String(show === key));
      return b;
    }));
  }

  function drawBulk() {
    const every = field('Tick every folder shown that has a title', 'checkbox');
    const can = shown().filter((r) => open(r) && titled(r));
    every.input.checked = can.length > 0 && can.every(picked);
    every.input.indeterminate = !every.input.checked && can.some(picked);
    every.input.disabled = busy || !can.length;
    every.input.onchange = () => { for (const r of can) set(decide(r), every.input.checked); body(); };
    const many = (name, options, key) => {
      const pick = choice(name, { _: 'Choose…', ...options }, '_');
      pick.select.disabled = busy;
      pick.select.onchange = () => {
        if (pick.select.value === '_') return;
        for (const r of rows.values()) if (picked(r)) decide(r)[key] = pick.select.value;
        body();
      };
      return pick.label;
    };
    bulk.replaceChildren(element('legend', 'For all ticked folders'), every.label, many('Track', tracks, 'track'), many('Quality profile', named, 'profile'));
  }

  function drawFoot() {
    const n = [...rows.values()].filter(picked).length;
    const wait = [...rows.values()].filter((r) => open(r) && !titled(r)).length;
    go.textContent = 'Import ' + count(n, 'title');
    go.disabled = busy || !n;
    say.textContent = busy ? 'You can import when Curator is done with this folder.' :
      (wait ? count(wait, 'folder') + (wait === 1 ? ' needs' : ' need') + ' a title first and will stay here. ' : '') + 'Importing starts no search itself. Tracked titles join automatic searches if those are on.';
  }

  function body() {
    const all = shown();
    start = Math.max(0, start >= all.length ? Math.floor(Math.max(0, all.length - 1) / folderPage) * folderPage : start);
    found.replaceChildren(...all.slice(start, start + folderPage).map(line));
    if (!all.length) found.append(element('li', busy ? 'Nothing found yet.' : show === 'all' ? 'No new folders here. Everything is in Curator already.' : 'No folders in this view.', 'none'));
    pages.hidden = all.length <= folderPage;
    status.textContent = (start + 1) + '–' + Math.min(all.length, start + folderPage) + ' of ' + all.length;
    prev.hidden = !start;
    next.hidden = start + folderPage >= all.length;
    drawBulk();
    drawFoot();
  }

  function line(row) {
    const c = decide(row), item = element('li'), name = base(row.path);
    const tick = element('input');
    tick.type = 'checkbox';
    tick.checked = picked(row);
    if (!open(row)) tick.style.visibility = 'hidden';
    tick.disabled = busy || !open(row) || !titled(row);
    tick.setAttribute('aria-label', 'Import ' + name);
    tick.onchange = () => { set(c, tick.checked); drawBulk(); drawFoot(); };
    const redraw = (focus) => { const fresh = line(row); item.replaceWith(fresh); if (focus) fresh.querySelector(focus)?.focus(); drawFilters(); drawBulk(); drawFoot(); };
    const folder = element('div', null, 'folder');
    folder.append(element('b', name), element('small', row.files ? count(row.files, 'video') : 'No videos'));

    const title = element('div', null, 'match');
    const chosen = c.match || (row.provider && { provider: row.provider, value: row.providerID, name: row.name, year: row.year });
    const states = { imported: ['ok', 'Imported'], failed: ['bad', 'Not imported'], waiting: ['none', 'Waiting'], importing: ['act', 'Importing'], found: ['ok', 'Ready'], unsure: ['warn', 'Needs a title'] };
    const [kind, word] = states[open(row) && row.state !== 'failed' ? (chosen ? 'found' : 'unsure') : row.state];
    if (chosen) {
      const b = element('b', chosen.name || chosen.provider.toUpperCase() + ' ' + chosen.value);
      if (chosen.year) b.append(' ', element('small', chosen.year));
      title.append(b, element('small', chosen.provider.toUpperCase() + ' ' + chosen.value + ' · ' + (c.match ? 'your choice' : row.matchedBy)));
    }
    if (row.message) title.append(element('p', sentence(row.message), row.state === 'failed' ? 'why' : ''));
    else if (!chosen && row.reason) title.append(element('p', sentence(row.reason), 'why'));
    if (open(row) && row.fileCheck === 'waiting') title.append(element('small', 'A file of this folder still has to be checked at AniDB.'));
    else if (row.checkNote && row.state !== 'imported' && row.fileCheck !== 'matched') title.append(element('small', sentence(row.checkNote)));
    if (open(row) && !busy) {
      if (!chosen && row.candidates.length) {
        const pick = element('select');
        pick.setAttribute('aria-label', 'Title for ' + name);
        pick.add(new Option('Pick a title…', ''));
        row.candidates.forEach((x, i) => pick.add(new Option(x.name + (x.year ? ' (' + x.year + ')' : '') + ' · ' + x.id.Provider.toUpperCase() + ' ' + x.id.Value, i)));
        pick.onchange = () => {
          const x = row.candidates[pick.value];
          if (x) { c.match = { provider: x.id.Provider, value: x.id.Value, name: x.name, year: x.year }; set(c, true); redraw('button'); }
        };
        title.append(pick);
      }
      const tools = element('div', null, 'tools');
      const find = action(chosen ? 'Change title' : 'Search for the title', () => finder(row, c, title, tools, redraw));
      find.setAttribute('aria-label', find.textContent + ' for ' + name);
      tools.append(find);
      if (c.match) tools.append(action(row.provider ? 'Use the match again' : 'Clear', () => { c.match = null; set(c, !!row.provider); redraw('button'); }));
      title.append(tools);
    }
    if (row.state === 'imported' && row.title) title.append(action('Open title', () => detail({ ID: row.title, Name: row.name })));

    const how = element('div', null, 'how');
    if (open(row)) {
      const track = choice('Track', tracks, c.track);
      track.select.onchange = () => { c.track = track.select.value; };
      const profile = choice('Quality profile', named, named[c.profile] ? c.profile : '');
      profile.select.onchange = () => { c.profile = profile.select.value; };
      track.select.disabled = profile.select.disabled = busy;
      for (const [label, select] of [[track.label, track.select], [profile.label, profile.select]]) select.setAttribute('aria-label', label.firstChild.textContent + ' for ' + name);
      how.append(track.label, profile.label);
    }
    item.append(tick, folder, title, how, mark(kind, word));
    drawn.set(row.id, { item, is: JSON.stringify(row) });
    return item;
  }

  function finder(row, c, title, tools, redraw) {
    const form = element('form', null, 'finder');
    const query = field('Title or provider ID', 'search', 'Name or tmdb:123');
    query.input.value = base(row.path).replace(/[\[{(].*$/, '').trim();
    query.input.required = true;
    const results = element('ul');
    const button = element('button', 'Search');
    const cancel = action('Cancel', () => redraw('button'));
    const line = element('div', null, 'tools');
    line.append(button, cancel);
    form.append(query.label, line, results);
    form.onsubmit = async (event) => {
      event.preventDefault();
      button.disabled = true;
      results.replaceChildren(element('li', 'Searching metadata providers…'));
      try {
        const data = await api('manage', { action: 'search', library: root.Library, query: query.input.value });
        if (!form.isConnected) return;
        const hits = (data.Results || []).slice(0, 12).map((hit) => {
          const li = element('li');
          const words = element('span');
          words.append(element('b', hit.Name + (hit.Year ? ' (' + hit.Year + ')' : '')), ' ', element('small', hit.ID.Provider.toUpperCase() + ' ' + hit.ID.Value));
          const use = action('Use this title', () => {
            c.match = { provider: hit.ID.Provider, value: hit.ID.Value, name: hit.Name, year: hit.Year };
            set(c, true);
            redraw('button');
          });
          use.setAttribute('aria-label', 'Use ' + words.textContent);
          li.append(words, use);
          return li;
        });
        results.replaceChildren(...hits, ...(data.Skipped || []).map((s) => element('li', s.Provider + ' · ' + s.Reason)));
        if (!hits.length) results.prepend(element('li', 'No results. Check the spelling and provider keys.'));
      } catch (e) { results.replaceChildren(element('li', e.message, 'bad')); }
      finally { button.disabled = false; }
    };
    tools.replaceWith(form);
    query.input.focus();
  }

  // Draw the rows that changed since. One that's being used waits its turn.
  function renew() {
    let changed = false;
    for (const row of rows.values()) {
      const old = drawn.get(row.id);
      if (!old || old.is === JSON.stringify(row)) continue;
      if (old.item.isConnected && (old.item.contains(document.activeElement) || old.item.querySelector('.finder'))) continue;
      const c = decide(row);
      if (!c.own) c.on = ready(row);
      changed = true;
      if (old.item.isConnected) old.item.replaceWith(line(row));
      else drawn.delete(row.id);
    }
    if (changed) { drawFilters(); drawBulk(); drawFoot(); }
  }

  const sentence = (s) => (s[0].toUpperCase() + s.slice(1)).replace(/([^.!?])$/, '$1.');

  return {
    node,
    draw(scan, counts, working, checking) {
      busy = working;
      // What was left out of an import isn't ticked again by itself.
      first = !counts.imported && !counts.failed && scan.state !== 'importing';
      drawTop(scan, counts, checking);
      // While Curator works only the numbers move, unless folders were added.
      const now = scan.state + rows.size;
      if (now === last) return renew();
      last = now;
      drawFilters();
      body();
    },
  };
}
