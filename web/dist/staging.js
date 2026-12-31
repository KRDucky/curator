'use strict';

// An imported library waits here until the user applies it. The server
// decides what is ready and what changes; this page never guesses.

let stagedRoots = [];

/** Show the entry in the rail while an import waits or can be undone. */
async function watchStaging() {
  let roots;
  try { roots = (await api('manage')).roots || []; } catch { return; }
  // A library that went live stays reachable for as long as it can be undone.
  const undoable = await Promise.all(roots.map(async (r) => {
    if (r.Staged) return true;
    try {
      const { undo } = await api('staging?' + new URLSearchParams({ root: r.ID, show: 'needs' }));
      return !!undo && !undo.problem;
    } catch { return false; }
  }));
  stagedRoots = roots.filter((r, i) => undoable[i]);
  const button = $('staging');
  button.hidden = !stagedRoots.length;
  const waiting = stagedRoots.reduce((n, r) => n + (r.StagedTitles || 0), 0);
  const name = element('span', 'Staging library');
  button.replaceChildren(button.querySelector('svg'), name);
  if (waiting) button.append(' ', element('small', waiting.toLocaleString()));
  button.setAttribute('aria-label', 'Staging library' + (waiting ? ' ' + count(waiting, 'title') : ''));
}

function mark(kind, text) { return element('span', text, 'state ' + kind); }
function count(n, word) { return n.toLocaleString() + ' ' + word + (n === 1 ? '' : 's'); }

function stagingPage(rootID) {
  openPanel('Staging library', true);
  const page = element('section', null, 'staging');
  $('content').append(page);
  if (!stagedRoots.length) {
    page.append(element('p', 'Nothing is staged. A library that you import from another app waits here until you apply it.'),
      action('Import a library', () => $('guide').click()));
    return;
  }
  let root = rootID || stagedRoots[0].ID;
  let show = 'all', names = 'keep', picking = false, unread = 0, asked = false, working = false, turn = 0, timer;
  const picked = new Set();
  const intro = element('p', 'Look through your library as it will be. Curator changes nothing on disk until you apply it.', 'lead');
  const folders = element('div', null, 'folders');
  const notice = element('section', null, 'notices');
  const filters = element('div', null, 'views');
  filters.setAttribute('role', 'group');
  filters.setAttribute('aria-label', 'Show titles');
  const list = element('ul', null, 'stagedTitles');
  const more = action('Load more', () => read(list.childElementCount));
  const finish = element('section', null, 'finish');
  page.append(intro, folders, notice, element('div', null, 'stagingBody'));
  const left = element('div'), body = page.querySelector('.stagingBody');
  left.append(filters, list, more);
  body.append(left, finish);
  more.hidden = true;

  const send = (action, fields = {}) => api('staging', { action, root, ...fields });
  const alive = (token) => page.isConnected && token === turn;
  const again = (token, wait) => { clearTimeout(timer); timer = setTimeout(() => { if (alive(token)) read(); }, wait); };

  if (stagedRoots.length > 1) {
    const pick = choice('Folder', Object.fromEntries(stagedRoots.map((r) => [r.ID, libraries[r.Library] + ' · ' + r.Path])), root);
    pick.select.onchange = () => { root = pick.select.value; picked.clear(); unread = 0; asked = picking = false; read(); };
    folders.append(pick.label);
  }

  async function preview() {
    await send('preview');
    $('notice').textContent = 'Reading the library again…';
    await read();
  }

  /** Read the page. Rows already on screen stay when only the numbers moved. */
  async function read(offset = 0) {
    const token = ++turn;
    clearTimeout(timer);
    let data;
    try {
      data = await api('staging?' + new URLSearchParams({ root, offset, show }));
    } catch (e) {
      if (!alive(token)) return;
      $('notice').textContent = e.message;
      if (!offset) notice.replaceChildren(action('Try again', () => read()));
      return;
    }
    if (!alive(token)) return;
    const busy = ['scanning', 'applying', 'undoing'].includes(data.state);
    if (!busy && $('notice').textContent.endsWith('…')) $('notice').textContent = '';
    // There is nothing to apply until a preview exists, and names that wait
    // for codecs are only known once every file has been read.
    if (!busy && data.state !== 'live' && !asked && (!data.revision || (unread && !data.counts.unread))) {
      asked = true;
      unread = 0;
      try { return await preview(); } catch (e) { $('notice').textContent = e.message; }
    }
    if (busy) asked = false;
    else if (working) watchStaging();
    working = busy;
    unread = data.counts.unread;
    if (!offset) list.replaceChildren();
    list.append(...(data.rows || []).map((row) => title(row, busy)));
    if (!list.childElementCount) list.append(element('li', show === 'needs' ? 'No title needs you.' : show === 'changes' ? 'No name changes.' : 'No titles here.', 'none'));
    more.hidden = !data.more;
    drawFilters(data.counts);
    drawNotice(data);
    drawFinish(data, busy);
    if (busy) again(token, 1500);
    else if (unread) again(token, 6000);
  }

  function drawFilters(c) {
    const waiting = c.needs + c.skipped;
    filters.replaceChildren(...Object.entries({ all: 'All ' + (c.titles - c.live), needs: 'Needs you ' + waiting, changes: 'Name changes' }).map(([key, label]) => {
      const b = action(label, () => { show = key; return read(); });
      b.setAttribute('aria-pressed', String(show === key));
      return b;
    }));
  }

  function drawNotice(d) {
    const box = (cls, head, ...rest) => {
      const b = element('div', null, 'message ' + cls);
      b.append(element('b', head), ...rest.map((x) => (typeof x === 'string' ? element('p', x) : x)));
      notice.append(b);
    };
    const bar = (done, total) => {
      const p = element('progress');
      p.max = total || 1;
      p.value = done;
      p.setAttribute('aria-label', done + ' of ' + total);
      return p;
    };
    notice.replaceChildren();
    if (d.state === 'scanning') box('', 'Working out what would change', 'Curator only reads. You can close this window.');
    if (d.job) {
      const undoing = d.state === 'undoing';
      const row = element('div', null, 'tools');
      if (!undoing) row.append(action('Stop after this title', async (b) => { await send('stop', { id: d.job.id }); b.textContent = 'Stopping'; }),
        element('small', 'Each title is finished completely or not touched at all.'));
      box('', (undoing ? 'Undoing ' : 'Applying ') + (d.job.title || count(d.job.total, 'title')), bar(d.job.completed, d.job.total),
        d.job.completed.toLocaleString() + ' of ' + count(d.job.total, 'title') + ' done. You can close this window.', row);
    }
    if (d.state === 'stopped') box('warn', 'Stopped', d.message || 'The titles that were not started are untouched. Apply them when you are ready.');
    if (d.state === 'failed') box('bad', 'The last step failed', d.message, action('Update the preview', preview));
    if (d.state === 'live') box('ok', 'This library is live', 'Every title joined your library.', action('Open the library', () => { library = d.library; offset0(); dialog.close(); return load(); }));
    if (!d.writable.ok && d.state !== 'live') box('bad', 'Curator can’t write to this folder', d.writable.problem, 'Nothing has begun. Your decisions are kept, also when you recreate the container.', action('Check again', () => read()));
    if (d.counts.unread && !d.job) box('', 'Still reading ' + count(d.counts.unread, 'file'), 'Codecs in the new names come from the files. The preview is updated when this is done.');
    if (d.undo) {
      const again = d.undo.problem ? element('p', d.undo.problem) : action('Undo the last ' + count(d.undo.titles, 'title'), async () => {
        if (!confirm('Give the last ' + count(d.undo.titles, 'title') + ' their old names back and stage them again?')) return;
        await send('undo', { id: d.undo.id });
        await read();
      });
      if (d.state !== 'undoing' && d.state !== 'applying') box('ok', count(d.undo.titles, 'title') + ' joined your library', again);
    }
  }

  function title(row, busy) {
    const item = element('li');
    const head = element('div', null, 'stagedHead');
    const kinds = { ready: ['ok', 'Ready'], needs: ['warn', 'Needs you'], skipped: ['warn', 'Held back'], applying: ['act', 'Applying'], live: ['ok', 'In library'] };
    const [kind, word] = kinds[row.state] || ['none', row.state];
    const name = element('b', row.name);
    if (row.year) name.append(element('small', row.year));
    if (picking && !busy && !['live', 'applying'].includes(row.state)) {
      const pick = element('input');
      pick.type = 'checkbox';
      pick.checked = picked.has(row.title);
      pick.setAttribute('aria-label', 'Include ' + row.name);
      pick.onchange = () => { if (pick.checked) picked.add(row.title); else picked.delete(row.title); label(); };
      head.append(pick);
    }
    head.append(name, mark(kind, word), action('Open title', () => detail({ ID: row.title, Name: row.name })));
    item.append(head);
    if (row.problem) item.append(element('p', row.problem, 'why'));
    const change = element('div', null, 'names');
    if (row.newFolder && row.newFolder !== row.folder) change.append(element('del', row.folder), element('ins', row.newFolder));
    else change.append(element('span', row.folder + ' · folder keeps its name'));
    item.append(change);
    const files = [...(row.files || [])];
    if (files.length || row.filesMore) {
      const box = element('details');
      box.append(element('summary', row.filesMore ? files.length + ' or more files change' : count(files.length, 'file') + (files.length === 1 ? ' changes' : ' change')));
      const lines = (list) => list.map((f) => {
        const line = element('div', null, 'names');
        line.append(element('del', f.path), f.problem ? element('span', f.problem, 'why') : element('ins', f.newPath));
        return line;
      });
      box.append(...lines(files));
      let at = files.length;
      if (row.filesMore) box.append(action('Show more files', async (b) => {
        const next = await api('staging?' + new URLSearchParams({ root, title: row.title, fileOffset: at }));
        at += next.files.length;
        b.before(...lines(next.files));
        b.hidden = !next.more;
      }));
      item.append(box);
    }
    return item;
  }

  let label = () => {};
  function drawFinish(d, busy) {
    finish.replaceChildren();
    if (d.state === 'live' || busy) return;
    const c = d.counts;
    const radio = (value, head, text) => {
      const l = element('label', null, 'option');
      const i = element('input');
      i.type = 'radio';
      i.name = 'stagedNames';
      i.value = value;
      i.checked = names === value;
      i.onchange = () => { names = value; label(); };
      const words = element('span');
      words.append(element('b', head), element('small', text));
      l.append(i, words);
      return l;
    };
    const some = field('Choose the titles myself', 'checkbox');
    some.input.checked = picking;
    some.input.onchange = () => { picking = some.input.checked; picked.clear(); return read(); };
    const go = action('', async () => {
      const titles = picking ? [...picked] : 'all';
      try {
        await send('apply', { revision: d.revision, names, titles });
      } catch (e) {
        await read();
        $('notice').textContent = e.message;
        return;
      }
      picked.clear();
      picking = false;
      await read();
      watchStaging();
    });
    go.className = 'primary';
    label = () => {
      const n = picking ? picked.size : c.ready;
      go.textContent = 'Apply ' + count(n, 'title') + (names === 'keep' ? ', keep all names' : ', use the new names');
      go.disabled = !n || !d.revision || !d.writable.ok;
    };
    finish.append(element('h3', 'What happens to the files'),
      radio('keep', 'Keep names and folders as they are', 'Curator records the files where they are. You can rename them later.'),
      radio('rename', 'Use the new names', count(c.renames, 'name') + ' would change, in the same place on the same disk. Subtitles, artwork and NFOs go along.'),
      some.label, element('p', c.needs + c.skipped ? count(c.needs + c.skipped, 'title') + ' that need you stay here, unless you choose them yourself.' : 'No title needs you.'),
      go, action('Update the preview', preview),
      element('p', 'Applied titles can be undone as a group. Searches and downloads for a title start only once it has joined.'));
    if (features.naming) finish.append(action('Name formats', () => namingPage()));
    label();
  }
  read();
}
function offset0() { offset = 0; }
$('staging').onclick = () => stagingPage();
