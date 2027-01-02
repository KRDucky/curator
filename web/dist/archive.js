'use strict';
const $ = id => document.getElementById(id);
const libraries = {'':'All libraries', tv:'TV', anime:'Anime', movies:'Movies', anime_movies:'Anime Movies'};
let setup = false, library = '', offset = 0, generation = 0, timer;

function element(tag, text, cls) {
  const el = document.createElement(tag);
  if (text != null) el.textContent = text;
  if (cls) el.className = cls;
  return el;
}

function error(message = '') {
  $('error').hidden = !message;
  $('error').textContent = message;
}

async function api(path, body) {
  const options = {cache:'no-store'};
  if (body) Object.assign(options, {
    method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)
  });
  const response = await fetch('/api/v1/' + path, options);
  const data = await response.json();
  if (!response.ok) {
    // There it can also mean a wrong password beside a form that isn't saved yet.
    if (response.status === 401 && path !== 'sign-in' && !$('library').hidden) location.reload();
    const error = new Error(data.error || 'Request failed.');
    error.status = response.status;
    if (Array.isArray(data.conflicts)) error.conflicts = data.conflicts;
    throw error;
  }
  return data;
}

async function start() {
  try {
    const state = await api('session');
    $('status').textContent = '';
    if (state.username) {
      $('login').hidden = true;
      let degraded = false;
      try {
        degraded = await loadDisplay();
      } catch {
        display = {};
        features = {};
        library = '';
        degraded = true;
      }
      $('account').hidden = $('library').hidden = false;
      $('username').textContent = state.username;
      $('logout').hidden = state.local; // without a password there is nothing to sign out of
      home = library;
      library = libraryOf(location.hash.slice(1)) ?? library;
      await load();
      if (degraded && $('error').hidden) error('Some settings are unavailable. Reload to retry.');
      watchImport();
      watchStaging();
      openAddress();
    } else {
      setup = state.setup;
      const fields = $('login').elements;
      fields.password.autocomplete = setup ? 'new-password' : 'current-password';
      fields.password.minLength = setup ? 12 : 1;
      fields.confirm.required = setup;
      $('confirm').hidden = !setup;
      $('heading').textContent = setup ? 'Create the admin account' : 'Sign in';
      $('host').textContent = setup ? 'Use at least 12 characters for your password.' : location.host;
      $('submit').textContent = setup ? 'Create account' : 'Sign in';
      $('login').hidden = false;
      fields.username.focus();
    }
  } catch (e) {
    $('status').textContent = '';
    error(e.message + ' Reload to try again.');
  }
}

$('login').onsubmit = async event => {
  event.preventDefault();
  const form = event.target;
  const {username, password, confirm} = form.elements;
  if (setup && password.value !== confirm.value) return error('Passwords do not match.');
  $('submit').disabled = true;
  error();
  try {
    await api(setup ? 'setup' : 'login', {username:username.value, password:password.value});
    form.reset();
    await start();
  } catch (e) { error(e.message); }
  finally { $('submit').disabled = false; }
};

$('logout').onclick = async () => {
  try { await api('logout', {}); location.reload(); }
  catch (e) { error(e.message); }
};

function menu(open) {
  $('rail').classList.toggle('open',open);
  for (const button of document.querySelectorAll('.menu')) button.setAttribute('aria-expanded',String(open));
}
for (const button of document.querySelectorAll('.menu')) button.onclick = () => menu(!$('rail').classList.contains('open'));
$('rail').addEventListener('click',event => {
  if (event.target.closest('button:not(.fold)')) menu(false);
});
document.addEventListener('click',event => {
  if (!event.target.closest('#rail,.menu')) menu(false);
});
$('find').onclick = () => {
  if (!mayLeave()) return;
  if (!pane.hidden) toLibrary();
  $('search').focus();
  $('search').select();
};
document.addEventListener('keydown', event => {
  if ($('library').hidden || document.querySelector('dialog[open]')) return;
  if (event.key === 'Escape' && $('rail').classList.contains('open')) {
    menu(false);
    return $(pane.hidden ? 'menu' : 'pageMenu').focus();
  }
  // Other pages can hold something typed, so Escape leaves only a title.
  if (page && event.key === 'Escape') return go(libraryAddress());
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault();
    $('find').click();
  }
});
for (const tab of $('tabs').children) {
  tab.onclick = () => {
    // The library that is already open starts over.
    if (pane.hidden && tab.dataset.library === library) { offset = 0; load(); }
    else go(libraryAddress(tab.dataset.library));
  };
}

function row(t) {
  const button = element('button', null, 'row');
  button.dataset.title = t.ID;
  const name = element('b', t.Name);
  const sort = $('titleSort').value;
  if (sort.startsWith('episode')) {
    if (t.SortDate) {
      const {day, clock} = airingDate(t.SortDate);
      name.append(element('small', 'Last aired ' + displayDate(day, false, clock ? display.Zone : '')));
    } else if (['tv','anime'].includes(t.Library)) name.append(element('small','No known air date'));
  } else if (sort.startsWith('release') && t.SortDate?.length === 10) {
    name.append(element('small', displayDate(t.SortDate, false, 'UTC')));
  } else if (t.Year) name.append(element('small', t.Year));
  button.append(name, element('span', libraries[t.Library], 'inLibrary'));
  button.onclick = () => detail(t);
  return button;
}

let importWatcher = 0;
function watchImport(started = false) {
  const button = $('importStatus');
  button.onclick = () => { if (button.dataset.done) button.hidden = true; go('settings/migrate'); };
  const token = ++importWatcher;
  let failures = 0;
  async function update() {
    if (token !== importWatcher) return;
    try {
      const data = await api('migration?active=true');
      if (token !== importWatcher) return;
      if (!data.App) {
        if (started) {
          button.hidden = false;
          button.dataset.done = 'yes';
          button.textContent = 'Import ended · Review report';
          watchStaging();
          await load();
        }
        return;
      }
      started = true;
      delete button.dataset.done;
      button.hidden = false;
      button.textContent = data.App+' · '+data.Completed+' of '+data.Total+' titles · View import';
    } catch {
      if (token !== importWatcher || $('library').hidden) return;
      if (!started) {
        if (++failures <= 3) setTimeout(update,4000);
        return;
      }
      button.hidden = false;
      button.textContent = 'Check import progress';
    }
    setTimeout(update,4000);
  }
  update();
}

let shown = [];
async function load() {
  const current = ++generation;
  $("editPage").disabled = true;
  $('where').textContent = $('shelfName').textContent = libraries[library];
  markMenu();
  const search = $('search').value.trim(), tracked = $('tracked').value;
  const movies = ['movies','anime_movies'].includes(library);
  const sort = $('titleSort');
  for (const option of sort.options) if (option.value.startsWith('episode')) option.hidden = option.disabled = movies;
  if (movies && sort.value.startsWith('episode')) sort.value = 'name';
  const query = new URLSearchParams({library, search, tracked, sort:sort.value, files: $("fileFilter").value, offset});
  $('count').textContent = 'Loading…';
  error();
  try {
    const data = await api('titles?' + query);
    if (current !== generation) return;
    const titles = data.titles || [];
    if (!titles.length && offset) { offset = 0; return load(); }
    const total = titles[0]?.Total || 0;
    $("editPage").disabled = !titles.length;
    shown = titles;
    $("editPage").onclick = () => editPage(shown);
    $('count').textContent = total.toLocaleString() + (total === 1 ? ' title' : ' titles');
    $('earlier').hidden = !offset;
    $('list').replaceChildren(...titles.map(row));
    dressShelf(titles);
    letters(query, total);
    continueShelf(query, total, () => current === generation);
    if (!titles.length) {
      const empty = element('section',null,'emptyShelf');
      if (search || tracked || $('fileFilter').value) {
        empty.append(element('p','No titles match these filters.'),action('Clear filters',() => {
          $('search').value = $('tracked').value = $('fileFilter').value = '';
          offset = 0;
          return load();
        }));
      } else {
        const choices = element('div',null,'tools');
        const preview = action('Preview a library',() => go('settings/migrate'));
        preview.className = 'primary';
        choices.append(preview,action('Set provider keys',() => go('settings/provider-keys')));
        empty.append(element('h2','Bring your library into Curator'),
          element('p','Preview titles from Sonarr, Radarr or Scryer. Your files stay in place. You can try one title before importing the rest.'),choices,
          element('p','Starting with files on disk? Choose Adopt folder above.'));
      }
      $('list').append(empty);
    }
  } catch (e) {
    if (current === generation) {
      $('count').textContent = '';
      $('list').replaceChildren();
      error(e.message);
    }
  }
}

$('earlier').onclick = () => { offset = Math.max(0, offset - 60); load(); };

/** Read on when the end of the shelf comes into view. */
let ahead;
function continueShelf(query, total, valid) {
  ahead?.disconnect();
  const end = $('shelfEnd');
  end.hidden = offset + shown.length >= total;
  end.textContent = 'Loading more titles…';
  if (end.hidden) return;
  ahead = new IntersectionObserver(async ([entry]) => {
    if (!entry.isIntersecting) return;
    ahead.disconnect();
    query.set('offset', offset + shown.length);
    try {
      const more = (await api('titles?' + query)).titles || [];
      if (!valid()) return;
      const known = new Set(shown.map((t) => t.ID));
      const fresh = more.filter((t) => !known.has(t.ID));
      shown = shown.concat(fresh);
      $('list').append(...fresh.map(row));
      dressShelf(fresh);
      if (fresh.length) continueShelf(query, total, valid);
      else end.hidden = true;
    } catch {
      if (valid()) end.replaceChildren(action('Load more titles', () => continueShelf(query, total, valid)));
    }
  }, { rootMargin: '900px' });
  ahead.observe(end);
}
$('titleSort').onchange = $('tracked').onchange = () => { offset = 0; load(); };
$('search').oninput = () => {
  clearTimeout(timer);
  offset = 0;
  timer = setTimeout(load, 180);
};

function seasonHistory(title,path,merges) {
  const history = element('details');
  history.open = merges.some(m => ['moving','undoing','stopped'].includes(m.State));
  history.append(element('summary','Season folder merges'));
  for (const m of merges) {
    const row = element('div',null,'line');
    row.append(element('b','Season ' + m.Season + ' · ' + m.State),
      element('p',displayDate(m.UpdatedAt,true)),element('code',m.Folder));
    if (m.Reason) row.append(element('p',m.Reason));
    if (m.Moves?.length) {
      const paths = element('details');
      paths.append(element('summary',m.Moves.length === 1 ? '1 file' : m.Moves.length+' files'));
      for (const move of m.Moves) {
        paths.append(element('code',move.Was + ' → ' + move.Path));
        if (move.SameAs) paths.append(element('p','Identical file at ' + move.SameAs));
      }
      row.append(paths);
    } else if (m.State === 'stopped') {
      row.append(element('p','Curator will check again in an hour.'));
    }
    if (m.Moves?.length && ['done','stopped'].includes(m.State)) {
      const undo = element('button','Undo merge');
      undo.onclick = async () => {
        if (!confirm('Move the files from this merge back to their original folders for '+title.Name+' season '+m.Season+'?')) return;
        undo.disabled = true;
        $('notice').textContent = 'Restoring folders…';
        try {
          await api(path,{action:'undoMerge',merge:m.ID});
          if (!undo.isConnected) return;
          undo.textContent = 'Undoing…';
          $('notice').textContent = 'Undo queued. You can leave this page.';
          for (let attempt = 0; attempt < 30; attempt++) {
            await new Promise(resolve => setTimeout(resolve,2000));
            if (!undo.isConnected) return;
            const {state} = await api(path + '?merge=' + m.ID);
            if (!undo.isConnected) return;
            if (state !== 'undoing') {
              await detail(title);
              if (state === 'undone' && $('detailName').textContent === title.Name) $('notice').textContent = 'Season folders restored.';
              return;
            }
          }
          $('notice').textContent = 'Still queued. Refresh later to check progress.';
          undo.replaceWith(action('Refresh series',() => detail(title)));
        } catch (e) {
          if (undo.isConnected) $('notice').textContent = e.message;
          if (undo.textContent === 'Undo merge') undo.disabled = false;
          else if (undo.isConnected) {
            $('notice').textContent = 'Undo was queued. Could not refresh its status.';
            undo.replaceWith(action('Refresh series',() => detail(title)));
          }
        }
      };
      row.append(undo);
    }
    history.append(row);
  }
  return history;
}

// Once every page's script is there.
addEventListener('DOMContentLoaded', start);

function explainDecision(container,d) {
  const r = d.release || {};
  container.append(element('p',[r.quality,r.numbers,r.group,r.edition,...(r.languages || [])].filter(Boolean).join(' · ')));
  if (d.identity?.name) container.append(element('p','Matches · '+d.identity.name));
  if (d.overridden) container.append(element('p','Override · '+d.overridden.reason+' · Original decision · '+d.overridden.why));
  for (const c of d.checks || []) container.append(element('p',c.kind.replaceAll('_',' ')+' · '+c.outcome+' · '+c.reason,'line'));
  if (d.formats?.length) {
    const box = element('details');
    const matches = d.formats.filter(f => f.outcome !== 'not_met');
    box.append(element('summary',matches.length+' matched or undecided formats'));
    for (const f of matches) {
      const item = element('details');
      item.append(element('summary',f.name+' · '+(f.counted ? f.score+' points' : f.not_counted_reason || f.outcome)),element('p',f.reason));
      for (const c of f.conditions || []) item.append(element('p',c.reason));
      box.append(item);
    }
    container.append(box);
  }
  for (const note of d.notes || []) container.append(element('p',note));
}

function decisionHistory(path) {
  const log = element('details');
  const list = element('div');
  let before = '', started = false;
  const more = action('Older decisions',() => read());
  log.append(element('summary','Release decisions'),list,more);
  async function read() {
    more.hidden = true;
    try {
      const data = await api(path+'/decisions?before='+before);
      if (!data.rows?.length && !before) list.append(element('p','No saved decisions. Testing a release does not start a download or add to this log.'));
      for (const d of data.rows || []) {
        const item = element('section',null,'line stack');
        item.append(element('b',d.ReleaseName),element('small',displayDate(d.DecidedAt,true)+' · '+d.Verdict.replaceAll('_',' ')+' · Score '+d.Score),
          element('p',d.Reason),action('Why?',async button => {
            const detail = await api(path+'/decisions?decision='+d.ID);
            button.remove();
            explainDecision(item,detail);
          }));
        list.append(item);
        before = d.ID;
      }
      more.hidden = !data.more;
    } catch (e) {
      more.hidden = false;
      more.textContent = 'Retry';
      if (log.isConnected) $('notice').textContent = e.message;
    }
  }
  log.ontoggle = () => {
    if (log.open && !started) { started = true; read(); }
  };
  return log;
}
