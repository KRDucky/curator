'use strict';
const $ = id => document.getElementById(id);
const dialog = document.querySelector('dialog');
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
    if (response.status === 401 && !$('library').hidden) location.reload();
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
      document.title = 'Library · Curator';
      await load();
      if (degraded && $('error').hidden) error('Some settings are unavailable. Reload to retry.');
      watchImport();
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
  $('menu').setAttribute('aria-expanded',String(open));
}
$('menu').onclick = () => menu(!$('rail').classList.contains('open'));
$('rail').addEventListener('click',event => {
  if (event.target.closest('button')) menu(false);
});
document.addEventListener('click',event => {
  if (!event.target.closest('#rail,#menu')) menu(false);
});
$('find').onclick = () => { $('search').focus(); $('search').select(); };
document.addEventListener('keydown', event => {
  if (dialog.open || $('library').hidden) return;
  if (event.key === 'Escape' && $('rail').classList.contains('open')) {
    menu(false);
    $('menu').focus();
  }
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault();
    $('find').click();
  }
});
for (const tab of $('tabs').children) {
  tab.onclick = () => { library = tab.dataset.library; offset = 0; load(); };
}

function row(t) {
  const button = element('button', null, 'row');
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
  button.append(name, element('span', libraries[t.Library]),
    element('span', t.Files + (t.Files === 1 ? ' file' : ' files') + (t.Missing ? ' · ' + t.Missing + ' missing' : ''), t.Missing ? 'bad' : ''),
    element('span', t.Tracked ? 'Tracked' : 'Not tracked', t.Tracked ? 'good' : ''),
    element('span', '›'));
  button.onclick = () => detail(t);
  return button;
}

let importWatcher = 0;
function watchImport(started = false) {
  const button = $('importStatus');
  button.onclick = () => { if (button.dataset.done) button.hidden = true; $('guide').click(); };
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

async function load() {
  const current = ++generation;
  $("editPage").disabled = true;
  $('where').textContent = $('shelfName').textContent = libraries[library];
  document.title = libraries[library] + ' · Curator';
  for (const tab of $('tabs').children) {
    tab.setAttribute('aria-current', tab.dataset.library === library ? 'page' : 'false');
  }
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
    $("editPage").onclick = () => editPage(titles);
    $('count').textContent = total.toLocaleString() + (total === 1 ? ' title' : ' titles');
    $('pages').hidden = total <= 60;
    $('page').textContent = (offset + 1) + '–' + (offset + titles.length) + ' of ' + total;
    $('prev').disabled = !offset;
    $('next').disabled = offset + titles.length >= total;
    $('list').replaceChildren(...titles.map(row));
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
        const preview = action('Preview a library',() => $('guide').click());
        preview.className = 'primary';
        choices.append(preview,action('Set provider keys',() => $('providers').click()));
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

$('prev').onclick = () => { offset -= 60; load(); };
$('next').onclick = () => { offset += 60; load(); };
$('titleSort').onchange = $('tracked').onchange = () => { offset = 0; load(); };
$('search').oninput = () => {
  clearTimeout(timer);
  offset = 0;
  timer = setTimeout(load, 180);
};

function openPanel(name) {
  $('detailName').textContent = name;
  $('notice').textContent = '';
  $('content').replaceChildren();
  if (!dialog.open) dialog.showModal();
}
$('close').onclick = () => dialog.close();
dialog.onclose = () => { $('content').replaceChildren(); };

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
          $('notice').textContent = 'Undo queued. You can close this window.';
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

async function detail(t) {
  openPanel(t.Name);
  const path = 'titles/' + t.ID;
  const content = element('div');
  $('content').append(content);
  $('notice').textContent = 'Loading…';
  try {
    const data = await api(path);
    if (!content.isConnected) return;
    content.remove();
    $('notice').textContent = '';
    const title = data.title;
    const track = element('button', title.Tracked ? 'Stop tracking' : 'Track title');
    const select = element('select');
    select.add(new Option(data.assigned === 'library' ? 'Default · ' + data.profiles[data.profile] : 'Library default', ''));
    for (const [id, name] of Object.entries(data.profiles)) select.add(new Option(name, id));
    select.value = data.assigned === 'title' ? data.profile : '';
    const label = element('label', 'Quality profile');
    label.append(select);
    const future = element('input');
    const save = async (body, success, failure) => {
      future.disabled = track.disabled = select.disabled = true;
      $('notice').textContent = 'Saving…';
      try { await api(path, body); success(); $('notice').textContent = 'Saved'; await load(); }
      catch (e) { failure(); $('notice').textContent = e.message; }
      finally { future.disabled = track.disabled = select.disabled = false; }
    };
    track.onclick = () => save({action:'track',tracked:!title.Tracked}, () => {
      title.Tracked = !title.Tracked;
      track.textContent = title.Tracked ? 'Stop tracking' : 'Track title';
    }, () => {});
    let previous = select.value;
    select.onchange = () => save({action:'profile',profile:select.value || null},
      () => { previous = select.value; }, () => { select.value = previous; });
    const panel = $('content');
    const hero = element('div');
    panel.append(hero);
    const presentation = showMetadata(hero,title,path);
    panel.append(element('p', [libraries[title.Library],title.Year || '',title.SourceProvider.toUpperCase() + ' ' + title.SourceID].filter(Boolean).join(' · ')),
      element('code',title.Path), track, label);
    if (title.Kind === 'series') {
      future.type = 'checkbox';
      future.checked = title.TrackNew;
      const option = element('label', 'Track newly discovered episodes while tracking this series (except specials)');
      option.prepend(future);
      future.onchange = () => save({action:'trackNew',tracked:future.checked},
        () => { title.TrackNew = future.checked; }, () => { future.checked = title.TrackNew; });
      panel.append(option);
    }
    titleActions(panel, title, path, presentation);
    const test = element('form');
    const release = element('input');
    release.placeholder = 'Paste a release name';
    release.setAttribute('aria-label','Release name');
    release.required = true;
    release.maxLength = 300;
    const submit = element('button', 'Test release', 'primary');
    const output = element('div');
    output.setAttribute('aria-live','polite');
    test.append(release,submit,output);
    test.onsubmit = async event => {
      event.preventDefault();
      submit.disabled = true;
      output.textContent = 'Checking…';
      try {
        const d = await api(path,{action:'test',release:release.value});
        output.replaceChildren(element('b', d.verdict.replaceAll('_',' ') + ' · Score ' + d.score),element('p',d.reason));
        explainDecision(output,d);
      } catch (e) { output.textContent = e.message; }
      finally { submit.disabled = false; }
    };
    panel.append(element('h3','Release tester'),test,decisionHistory(path),element('h3','Files'));
    for (const file of data.files || []) panel.append(mediaFileRow(file));
    if (!data.files?.length) panel.append(element('p','No files recorded.'));
    if (data.merges?.length) panel.append(seasonHistory(title,path,data.merges));
    if (data.replaced?.length) {
      const previous = element('details');
      previous.append(element('summary','Replaced files'),element('p','The last 100 moves to the recycle folder are listed here. Check the mount before recovering a file.'));
      for (const old of data.replaced) {
        const row = element('div',null,'line');
        row.append(element('b',old.Was),element('p',old.Root+'/'+old.Path),
          element('small',releaseSize(old.Size)+' · '+displayDate(old.CreatedAt,true)));
        previous.append(row);
      }
      panel.append(previous);
    }
    if (data.history?.length) {
      panel.append(element('h3','Recent imported history'));
      for (const e of data.history) panel.append(element('div', displayDate(e.OccurredAt) + ' · ' + e.EventType + ' · ' + e.ReleaseName,'line'));
    }
  } catch (e) { $('notice').textContent = e.message; }
}

start();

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
