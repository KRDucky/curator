'use strict';

function libraryPicker() {
  const label = element('label','Library');
  const select = element('select');
  for (const [key,name] of Object.entries(libraries)) if (key) select.add(new Option(name,key));
  select.value = library || 'tv';
  label.append(select);
  return {label,select};
}

function action(label, fn) {
  const button = element('button',label);
  button.type = 'button';
  button.onclick = async () => {
    button.disabled = true;
    try { await fn(button); }
    catch (e) { $('notice').textContent = e.message; }
    finally { button.disabled = false; }
  };
  return button;
}

$('roots').onclick = async () => {
  openPanel('Root folders');
  const page = element('div',null,'stack');
  $('content').append(page);
  const picker = libraryPicker();
  const path = localPath(field('Folder inside Curator','text','/data/tv'));
  const roots = element('section');
  const jobs = element('section');
  async function refresh() {
    const data = await api('manage');
    roots.replaceChildren();
    jobs.replaceChildren();
    for (const root of data.roots || []) {
      const scan = action('Adopt folders', async () => {
        await api('manage',{action:'scan',root:root.ID,library:root.Library});
        $('notice').textContent = 'Scan queued. Refresh to see its status.';
        await refresh();
      });
      const line = element('div',null,'line bar');
      line.append(element('span',libraries[root.Library] + ' · ' + root.Path),scan);
      roots.append(line);
    }
    if (!data.roots?.length) roots.append(element('p','No root folders yet.'));
    for (const job of data.jobs || []) jobs.append(element('p',job.Kind + ' · ' + job.State + (job.LastError ? ' · ' + job.LastError : ''),'line'));
  }
  page.append(element('p','Add a mounted folder. Adopt folders checks the titles inside it and records matching files in place.'),
    roots,picker.label,path.label,action('Add root folder',async () => {
      await api('manage',{action:'root',library:picker.select.value,path:path.input.value});
      path.input.value = '';
      $('notice').textContent = 'Folder added.';
      await refresh();
    }),jobs,action('Refresh',async () => { await refresh(); await load(); }));
  try { await refresh(); } catch (e) { $('notice').textContent = e.message; }
};

$('addTitle').onclick = async () => {
  openPanel('Add title');
  const picker = libraryPicker();
  const query = field('Title or provider ID','search','Name or tmdb:123');
  query.input.required = true;
  const rootLabel = element('label','Root folder');
  const root = element('select');
  rootLabel.append(root);
  const trackLabel = element('label','Track');
  const track = element('select');
  for (const [key,label] of Object.entries({all:'All',none:'None',future:'Future episodes',first_season:'First season'})) track.add(new Option(label,key));
  trackLabel.append(track);
  const search = element('button','Search','primary');
  const form = element('form');
  const results = element('section');
  form.append(picker.label,rootLabel,trackLabel,query.label,search);
  search.disabled = true;
  form.onsubmit = event => event.preventDefault();
  $('content').append(form,results);
  let data;
  try { data = await api('manage'); } catch (e) { $('notice').textContent = e.message; return; }
  function selectLibrary() {
    root.replaceChildren();
    results.replaceChildren();
    track.value = 'all';
    track.options[2].disabled = track.options[3].disabled = picker.select.value.includes('movies');
    for (const folder of data.roots || []) if (folder.Library === picker.select.value) root.add(new Option(folder.Path,folder.ID));
    search.disabled = !root.value;
    $('notice').textContent = search.disabled ? 'Add a root for this library using Adopt folder first.' : '';
  }
  picker.select.onchange = selectLibrary;
  selectLibrary();
  form.onsubmit = async event => {
    event.preventDefault();
    if (!root.value) return;
    const lib = picker.select.value;
    results.replaceChildren();
    search.disabled = picker.select.disabled = true;
    $('notice').textContent = 'Searching metadata providers…';
    try {
      const matches = await api('manage',{action:'search',library:lib,query:query.input.value});
      if (!form.isConnected) return;
      $('notice').textContent = matches.Results?.length ? 'Choose the matching provider result.' : 'No results. Check the spelling and provider keys.';
      for (const hit of matches.Results || []) {
        const line = element('section',null,'line stack');
        line.append(element('b',hit.Name + (hit.Year ? ' (' + hit.Year + ')' : '')),
          element('small',hit.ID.Provider.toUpperCase() + ' · ' + hit.ID.Value),element('p',hit.Overview),
          action('Add to ' + libraries[lib],async () => {
            if (lib !== picker.select.value) return;
            const added = await api('manage',{action:'add',id:hit.ID,root:root.value,library:lib,track:track.value});
            if (!form.isConnected) return load();
            library = lib;
            offset = 0;
            $('tracked').value = $('search').value = '';
            dialog.close();
            await load();
            await detail(added.Title);
            if (added.Notes?.length && $('detailName').textContent === added.Title.Name) $('notice').textContent = added.Notes.join(' ');
          }));
        results.append(line);
      }
      for (const skip of matches.Skipped || []) results.append(element('p',skip.Provider + ' · ' + skip.Reason,'line'));
    } catch (e) { $('notice').textContent = e.message; }
    finally { search.disabled = picker.select.disabled = false; }
  };
};

// Providers without airtimes use midnight UTC. Preserve that calendar day
// even west of UTC. The stored value cannot distinguish exact midnight.
function airingDate(value) {
  const stamp = new Date(value);
  const dateOnly = stamp.toISOString().endsWith('T00:00:00.000Z');
  const day = dateOnly ? new Date(stamp.getUTCFullYear(),stamp.getUTCMonth(),stamp.getUTCDate()) : stamp;
  const clock = dateOnly ? '' : displayClock(day) + ' · ';
  return {day,clock};
}

function titleActions(panel,title,path,presentation) {
  const group = element('div',null,'bar');
  const episodes = element('section');
  if (features['manual-import']) group.append(action('Manual import',()=>manualImport(title)));
  group.append(action('Rescan files',async () => {
    await api(path,{action:'rescan'});
    $('notice').textContent = 'Rescan queued. Open Adopt folder for progress.';
  }));
  if (title.Kind === 'series') group.append(action('Episodes',async button => {
    if (episodes.children.length) { episodes.replaceChildren(); button.textContent = 'Episodes'; return; }
    const data = await api(path + '/episodes');
    const metadata = await presentation;
    const extras = new Map((metadata?.Seasons || []).map(s=>[s.Number,s]));
    const seasons = new Map();
    for (const ep of data.episodes || []) {
      if (!seasons.has(ep.Season)) {
        const section = element('details');
        section.append(element('summary',ep.Season ? 'Season ' + ep.Season : 'Specials'));
        const season = extras.get(ep.Season);
        if (season?.Artwork?.length) section.append(artwork(season.Artwork.map(a=>a.URL),'season-art'));
        if (season?.Overview) section.append(element('p',season.Overview));
        seasons.set(ep.Season,section);
        episodes.append(section);
      }
      const line = element('div',null,'line bar');
      line.append(element('span',ep.Number + ' · ' + (ep.Name || 'Episode')));
      if (!data.linked?.[ep.ID]) {
        const date = ep.Aired && !ep.Aired.startsWith('0001-') ? airingDate(ep.Aired).day : null;
        line.append(element('small',(date ? displayDate(date,false,new Date(ep.Aired).toISOString().endsWith('T00:00:00.000Z') ? '' : display.Zone) + ' · ' : '') +
          (data.present[ep.ID] ? 'On disk' : date && date > new Date() ? 'Upcoming' : 'No file')));
      }
      if (data.linked?.[ep.ID]) line.append(element('small','Linked film'));
      else line.append(action(ep.Tracked ? 'Stop tracking' : 'Track',async toggle => {
        await api(path,{action:'episodes',episodes:[ep.ID],tracked:!ep.Tracked});
        const current = await api(path + '/episodes');
        const saved = current.episodes?.find(row => row.ID === ep.ID);
        if (!saved || current.linked?.[ep.ID] || saved.Tracked === ep.Tracked) throw new Error('Episode changed. Reopen Episodes to refresh.');
        ep.Tracked = saved.Tracked;
        toggle.textContent = ep.Tracked ? 'Stop tracking' : 'Track';
      }));
      if (!data.linked?.[ep.ID]) line.append(action("Find release",() => releaseSearch(title,{episodes:[ep.ID],description:"S"+ep.Season+"E"+ep.Number})));
      episodeExtras(extras.get(ep.Season),ep,line);
      seasons.get(ep.Season).append(line);
    }
    if (!(data.episodes || []).some(ep => !ep.Pending)) {
      episodes.prepend(missingEpisodeList(title, path, metadata?.episodeCount));
      if (seasons.size) episodes.prepend(element('p','The entries below are pending identification from local files.'));
    }
    button.textContent = 'Hide episodes';
  }));
  group.append(action("Search releases",() => releaseSearch(title)));
  panel.append(group,episodes);
}

$('unmatched').onclick = () => {
  openPanel('Unmatched files');
  const scope = element('select');
  scope.setAttribute('aria-label','Library');
  for (const [key,label] of Object.entries(libraries)) scope.add(new Option(label,key));
  scope.value = library;
  const search = field('Filter by path','search');
  const results = element('section',null,'stack');
  const status = element('p');
  status.setAttribute('role','status');
  let start = 0, version = 0, delay;
  const prev = action('Previous',() => { start = Math.max(0,start - 50); return refresh(); });
  const next = action('Next',() => { start += 50; return refresh(); });
  const controls = element('div',null,'bar');
  controls.append(prev,action('Refresh',() => refresh()),next);
  $('content').append(scope,search.label,status,controls,results);
  async function refresh() {
    const token = ++version;
    next.disabled = prev.disabled = true;
    status.textContent = 'Checking unmatched files…';
    results.replaceChildren();
    try {
      const data = await api('unmatched?' + new URLSearchParams({library:scope.value,search:search.input.value,offset:start}));
      if (token !== version || !results.isConnected) return;
      if (start && start >= data.total) { start = 0; return refresh(); }
      status.textContent = data.total ? (start + 1) + '–' + Math.min(start + 50,data.total) + ' of ' + data.total :
        'No unmatched files in this view. Open Adopt folder for scan progress.';
      prev.hidden = !start;
      next.hidden = start + 50 >= data.total;
      for (const row of data.rows || []) {
        const item = element('section',null,'line stack');
        item.append(element('small',libraries[row.Library] + ' · ' + row.Kind),element('b',row.Path),element('p',row.Reason));
        if (row.Kind === 'folder') item.append(matchFolder(row,refresh));
        else for (const match of row.Candidates || []) {
          item.append(element('small',match.name + (match.year ? ' (' + match.year + ')' : '') + ' · ' + match.id.Provider + ' ' + match.id.Value));
        }
        async function change(op) {
          await api('unmatched',{action:op,id:row.ID,updated:row.UpdatedAt});
          if (!results.isConnected) return;
          $('notice').textContent = op === 'retry' ? 'Scan queued. Refresh after it finishes.' : 'Dismissed. A future scan may list it again.';
          await refresh();
        }
        const retry = row.Kind === 'folder' ? 'Retry folder' :
          row.TitleID === '00000000-0000-0000-0000-000000000000' ? 'Rescan root' : 'Rescan title';
        const actions = element('div',null,'bar');
        actions.append(action(retry,() => change('retry')),action('Dismiss',() => {
          if (confirm('Dismiss this entry until the next scan? The file stays in place.')) return change('dismiss');
        }));
        item.append(actions);
        results.append(item);
      }
    } catch (e) { if (token === version) status.textContent = e.message; }
    finally { if (token === version) prev.disabled = next.disabled = false; }
  }
  scope.onchange = () => { start = 0; refresh(); };
  search.input.oninput = () => { clearTimeout(delay); start = 0; delay = setTimeout(refresh,250); };
  refresh();
};

$('fileFilter').onchange = () => { offset = 0; load(); };

function editPage(titles) {
  openPanel('Edit titles');
  const page = element('section',null,'stack');
  $('content').append(page);
  const all = field('Select this page','checkbox');
  const list = element('div',null,'results');
  const checks = titles.map(t => {
    const name = t.Name + (t.Year ? ' (' + t.Year + ')' : '');
    const box = field(name + ' · ' + libraries[t.Library],'checkbox');
    list.append(box.label);
    return [box.input,t];
  });
  const count = element('p');
  const label = element('label','Change');
  const op = element('select');
  label.append(op);
  op.add(new Option('Choose a change',''));
  op.add(new Option('Track titles','track'));
  op.add(new Option('Stop tracking titles','stop'));
  op.add(new Option('Use each library’s default profile','default'));
  if (library) op.add(new Option('Assign a quality profile','assign'));
  const target = element('label','Quality profile');
  const profiles = element('select');
  target.append(profiles);
  const selected = () => checks.filter(([el]) => el.checked).map(([,t]) => t.ID);
  const submit = action('Apply changes', async () => {
    const ids = selected();
    const change = op.value === 'assign' ? profiles.selectedOptions[0].text : op.selectedOptions[0].text;
    if (!confirm('Apply “' + change + '” to ' + ids.length + ' selected titles?')) return;
    await api('selection',{ids,action:op.value,profile:op.value === 'assign' ? profiles.value : null});
    if (page.isConnected) dialog.close();
    await load();
  });
  function update() {
    const n = selected().length;
    count.textContent = n + ' of ' + titles.length + ' selected';
    all.input.indeterminate = n > 0 && n < titles.length;
    all.input.checked = n === titles.length;
    target.hidden = op.value !== 'assign';
    submit.disabled = !n || !op.value || (!target.hidden && !profiles.value);
  }
  all.input.onchange = () => {
    for (const [el] of checks) el.checked = all.input.checked;
    update();
  };
  list.onchange = profiles.onchange = op.onchange = update;
  page.append(element('p','Tracking changes keep individual episode choices. Files stay in place.'),all.label,list,count,label,target,submit);
  update();
  if (library) {
    profiles.add(new Option('Choose a profile',''));
    api('profiles?library=' + library).then(data => {
      for (const p of data.profiles) profiles.add(new Option(p.Name,p.ID));
      if (!data.profiles.length) profiles.options[0].text = 'No profiles available';
      if (page.isConnected) update();
    }).catch(e => { if (page.isConnected) $('notice').textContent = e.message; });
  } else page.append(element('p','Open a single library to assign a specific profile.'));
}

$('agenda').onclick = () => {
  openPanel('Upcoming');
  const controls = element('div',null,'tools');
  const view = element('select');
  view.setAttribute('aria-label','Episode dates');
  view.add(new Option('Next 7 days','upcoming'));
  view.add(new Option('Past 7 days','recent'));
  view.add(new Option('Aired without files','missing'));
  const lib = element('select');
  lib.setAttribute('aria-label','Series library');
  lib.add(new Option('TV and Anime',''));
  lib.add(new Option('TV','tv'));
  lib.add(new Option('Anime','anime'));
  if (['tv','anime'].includes(library)) lib.value = library;
  controls.append(view,lib);
  const list = element('section');
  $('content').append(controls,element('p','Tracked episodes with an air date. Times follow General settings.'),list);
  let cursor = 0, seq = 0;
  async function draw() {
    const n = ++seq;
    list.replaceChildren(element('p','Loading episodes…'));
    try {
      const data = await api('agenda?' + new URLSearchParams({view:view.value,library:lib.value,offset:cursor}));
      if (!list.isConnected || n !== seq) return;
      const rows = data.rows || [];
      if (cursor && !rows.length) { cursor = 0; return draw(); }
      list.replaceChildren();
      if (!rows.length) list.append(element('p','No tracked episodes in this view.'));
      const total = rows[0]?.Total || 0;
      if (total > 100) {
        const nav = element('div',null,'bar');
        if (cursor) nav.append(action('Previous',() => { cursor -= 100; return draw(); }));
        nav.append(element('p',(cursor+1)+'–'+(cursor+rows.length)+' of '+total));
        if (cursor+rows.length < total) nav.append(action('Next',() => { cursor += 100; return draw(); }));
        list.append(nav);
      }
      let last;
      const dates = rows.map(row => ({row,...airingDate(row.Aired)}));
      const direction = view.value === 'upcoming' ? 1 : -1;
      dates.sort((a,b) => direction * (a.day - b.day));
      for (const {row,day:when,clock} of dates) {
        const day = displayDate(when,false,clock ? display.Zone : '',true);
        if (last !== day) list.append(element('h3',day));
        last = day;
        const entry = element('div',null,'line');
        const code = 'S'+String(row.Season).padStart(2,'0')+'E'+String(row.Number).padStart(2,'0');
        entry.append(element('small',clock+libraries[row.Library]+' · '+(row.Present ? 'On disk' : 'No file')),
          action(row.Name,() => detail(row)),element('p',code+' '+row.Episode));
        list.append(entry);
      }
    } catch (e) { if (n === seq) list.replaceChildren(element('p',e.message,'bad')); }
  }
  view.onchange = lib.onchange = () => { cursor = 0; draw(); };
  draw();
};


function matchFolder(row,refresh) {
  const panel = element('details');
  const search = field('Search for a title','search');
  search.input.value = row.Path.split('/').pop();
  const track = field('Track this title','checkbox');
  const options = element('div',null,'stack');
  function list(matches) {
    options.replaceChildren();
    for (const hit of matches) {
      const name = hit.Name + (hit.Year ? ' (' + hit.Year + ')' : '');
      const provider = hit.ID.Provider + ' ' + hit.ID.Value;
      const line = element('section',null,'line');
      line.append(element('b',name),element('small',provider));
      if (hit.Overview) line.append(element('p',hit.Overview));
      line.append(action('Match this folder',async () => {
        if (!confirm('Match '+row.Path+' to '+name+' ('+provider+') in '+libraries[row.Library]+'? Files will be scanned in place.')) return;
        const added = await api('unmatched',{action:'match',id:row.ID,updated:row.UpdatedAt,match:hit.ID,tracked:track.input.checked});
        await load();
        if (!panel.isConnected) return;
        $('notice').textContent = added.Title.Name + ' added. ' + (added.Notes || []).join(' ');
        await refresh();
      }));
      options.append(line);
    }
  }
  panel.append(element('summary','Choose the correct title'),element('p','Verify the folder and provider ID first. Matching uses your choice even if the folder name or metadata suggests another title.'),track.label,search.label,
    action('Search providers',async () => {
      const matches = await api('manage',{action:'search',library:row.Library,query:search.input.value.trim()});
      list(matches.Results || []);
      if (!matches.Results?.length) options.append(element('p','No matching titles. Check the name and provider keys.'));
      for (const skip of matches.Skipped || []) options.append(element('p',skip.Provider+' · '+skip.Reason));
    }),options);
  list((row.Candidates || []).map(hit => ({ID:hit.id,Name:hit.name,Year:hit.year})));
  return panel;
}
