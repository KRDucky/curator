'use strict';

function field(name, type, hint = '') {
  const label = element('label', name);
  const input = element('input');
  input.type = type;
  input.placeholder = hint;
  input.autocomplete = type === 'password' ? 'new-password' : 'off';
  label.append(input);
  return {label,input};
}

$('providers').onclick = async () => {
  openPanel('Provider keys');
  const form = element('form');
  $('content').append(form);
  try {
    const statuses = await api('providers');
    const fields = {};
    for (const [name, title] of Object.entries({'tmdb.api_key':'TMDB API key or token','tvdb.api_key':'TVDB API key','tvdb.pin':'TVDB PIN (optional)'})) {
      const {input,label} = field(title,'password',statuses[name] === 'not set' ? 'Not set' : 'Set · leave blank to keep');
      input.disabled = statuses[name] === 'environment';
      if (input.disabled) input.placeholder = 'Set by '+({'tmdb.api_key':'CURATOR_TMDB_API_KEY','tvdb.api_key':'CURATOR_TVDB_API_KEY','tvdb.pin':'CURATOR_TVDB_PIN'})[name];
      fields[name] = input;
      form.append(label);
    }
    const button = element('button','Save keys','primary');
    form.append(button);
    form.onsubmit = async event => {
      event.preventDefault();
      button.disabled = true;
      const values = {};
      for (const [name,input] of Object.entries(fields)) if (input.value) values[name] = input.value;
      try {
        await api('providers', values);
        for (const name of Object.keys(values)) fields[name].placeholder = 'Set · leave blank to keep';
        form.reset();
        $('notice').textContent = 'Saved';
      } catch (e) { $('notice').textContent = e.message; }
      finally { button.disabled = false; }
    };
  } catch (e) { $('notice').textContent = e.message; }
};

function migrationReport(container, rows, trial) {
  if (!rows.length) return;
  const search = field('Search report','search','Title, folder or issue');
  const review = field('Only titles needing review','checkbox');
  const count = element('p');
  count.setAttribute('role','status');
  const page = element('div');
  const ordered = [...rows].sort((a,b) => Number(!!b.Problem) - Number(!!a.Problem));
  let matches, start;
  function draw() {
    count.textContent = matches.length ? (start + 1) + '–' + Math.min(matches.length,start + 100) + ' of ' + matches.length : 'No matching titles';
    page.replaceChildren();
    for (const row of matches.slice(start,start + 100)) {
      const line = element('div',null,'line');
      line.append(element('b',row.Name),element('small',libraries[row.Library] || 'Review'),
        element('p',row.SourcePath + (row.Folder ? ' → ' + row.Folder : '')),
        element('p',row.Problem || (row.Wanted ? row.Status + ' · Wanted, no files' : row.Status),row.Problem ? 'bad' : 'good'));
      if (row.PresentFiles != null) line.append(element('small',row.PresentFiles + ' files present · ' + row.Counts.Files + ' newly indexed · ' + row.Counts.Unmatched + ' unmatched'));
      for (const note of row.Notes || []) line.append(element('p',note));
      if (trial && !row.Problem && row.SourcePath) {
        line.append(action('Preview only this title',() => trial(row.SourcePath)));
      }
      page.append(line);
    }
    prev.hidden = !start;
    next.hidden = start + 100 >= matches.length;
  }
  function filter() {
    const term = search.input.value.trim().toLowerCase();
    matches = ordered.filter(r => (!review.input.checked || r.Problem) &&
      (!term || [r.Name,r.Folder,r.SourcePath,r.Problem,...(r.Notes || [])].join(' ').toLowerCase().includes(term)));
    start = 0;
    draw();
  }
  function turn(step) {
    start += step;
    draw();
    search.input.focus();
    search.label.scrollIntoView({block:'nearest'});
  }
  const prev = action('Previous 100',() => turn(-100));
  const next = action('Next 100',() => turn(100));
  search.input.oninput = review.input.onchange = filter;
  container.append(search.label,review.label,count,page,prev,next);
  filter();
}

// Import a library: from a folder, unless the user picks another app.
function importPage(from = 'folder', root = '') {
  openPanel('Import a library',true);
  const source = element('select');
  const sourceLabel = element('label','Import from');
  sourceLabel.append(source);
  source.add(new Option('A folder','folder'));
  for (const name of ['Sonarr','Radarr','Scryer']) source.add(new Option(name,name.toLowerCase()));
  source.value = from;
  const folders = element('section',null,'stack');
  const apps = element('section',null,'stack');
  $('content').append(sourceLabel,folders,apps);
  const readFolders = folderImport(folders,root);
  const latest = element('section',null,'stack');
  apps.append(latest);
  let watcher = 0;
  async function follow(id) {
    const token = ++watcher;
    const saved = [];
    const status = element('p','Checking import progress…');
    status.setAttribute('role','status');
    latest.replaceChildren(status);
    try {
      while (latest.isConnected && token === watcher) {
        const current = await api('migration?offset=' + saved.length + (id ? '&id=' + id : ''));
        if (!latest.isConnected || token !== watcher) return;
        if (!current.ID) { latest.replaceChildren(); return; }
        id = current.ID;
        saved.push(...(current.Rows || []));
        const label = current.App + ' · ' + saved.length + ' of ' + current.Total + ' titles';
        status.textContent = label + ' · Import in progress. You can close this window.';
        if (current.Rows?.length === 250) continue;
        if (current.Done) {
          const added = saved.filter(row => row.Added).length;
          const review = saved.filter(row => row.Problem).length;
          status.textContent = label + ' · ' + added + ' added · ' + review + ' need review';
          if (current.Summary?.History?.Added) status.textContent += ' · ' + current.Summary.History.Added + ' new history events';
          if (current.Problem) latest.append(element('p',current.Problem,'bad'));
          const results = element('details');
          results.append(element('summary','Import report'));
          migrationReport(results,saved);
          latest.append(action('Download import report',() => saveReport(saved,current.App)),results);
          if (token > 1) { results.open = true; await load(); }
          return;
        }
        await new Promise(resolve => setTimeout(resolve,1500));
      }
    } catch (e) {
      if (token === watcher) status.textContent = 'Could not read import progress. Reopen this page to retry.';
    }
  }
  const form = element('form');
  const url = field('Server URL','url','http://sonarr:8989');
  const key = field('API key','password');
  key.input.required = url.input.required = true;
  const roots = element('div');
  const add = element('button','Add folder mapping');
  add.type = 'button';
  const mounted = element('datalist');
  mounted.id = 'mountedPaths';
  function mapping(path = '', mountedPath = '', destinationID = '') {
    const row = element('div',null,'mapping');
    const from = field('Source root','text','/tv');
    const to = localPath(field('Mounted in Curator','text','/data/tv'));
    from.input.value = path;
    to.input.value = mountedPath;
    to.input.setAttribute('list',mounted.id);
    const remove = element('button','Remove');
    remove.type = 'button';
    remove.onclick = () => { row.remove(); invalidate(); };
    const destination = element('label','Destination library');
    const choice = element('select');
    const unset = new Option('Choose a library…','');
    unset.disabled = true;
    choice.add(unset);
    choice.add(new Option('Use source library','source'));
    for (const [id,label] of Object.entries(libraries)) {
      if (!id || (source.value === 'radarr' && !id.includes('movies')) ||
          (source.value === 'sonarr' && id.includes('movies'))) continue;
      choice.add(new Option(label,id));
    }
    choice.value = destinationID;
    destination.append(choice);
    destination.className = 'destination';
    row.append(from.label,to.label,remove,destination);
    roots.append(row);
  }
  function rootKey(path) {
    const normalized = path.replaceAll('\\','/').replace(/\/+$/,'');
    return /^[A-Za-z]:/.test(normalized) || normalized.startsWith('//') ? normalized.toLowerCase() : normalized;
  }
  const discover = action('Find source folders',async () => {
    if (!url.input.reportValidity() || !key.input.reportValidity()) return;
    invalidate();
    const controls = [...form.elements, source].filter(el => !el.disabled);
    controls.forEach(el => el.disabled = true);
    $('notice').textContent = 'Reading source folders…';
    try {
      const data = await api('migration/roots',{source:{app:source.value,url:url.input.value.trim()},key:key.input.value});
      if (!form.isConnected) return;
      mounted.replaceChildren(...(data.mounted || []).map(path => new Option(path,path)));
      const seen = new Set();
      for (const row of [...roots.children]) {
        const [from,to] = [...row.querySelectorAll('input')].map(el => el.value.trim());
        if (!from && !to && data.roots.length) row.remove();
        else seen.add(rootKey(from));
      }
      for (const path of data.roots) {
        if (!seen.has(rootKey(path))) mapping(path,data.mounted?.includes(path) ? path : '');
      }
      $('notice').textContent = data.roots.length ?
        'Check each mounted path. Remove any folders you want to skip.' : 'No source folders found. Enter the paths manually.';
    } catch (e) { if (form.isConnected) throw e; } finally { controls.forEach(el => el.disabled = false); }
  });
  const profiles = field('Copy profiles and custom formats','checkbox');
  const wanted = field('Include monitored titles with no files or folder','checkbox');
  const history = field('Copy history','checkbox');
  const preview = element('button','Preview library','primary');
  const apply = element('button','Import ready titles','primary');
  apply.hidden = true;
  apply.type = 'button';
  const report = element('section');
  const progress = element('p');
  progress.setAttribute('role','status');
  const details = element('div',null,'results');
  const download = element('button','Download report');
  download.hidden = true;
  download.type = 'button';
  let onlyPath = '', revision = '', rows = [], busy = false;
  function invalidate() {
    onlyPath = revision = '';
    apply.hidden = download.hidden = true;
    details.replaceChildren();
    progress.textContent = '';
    $('notice').textContent = '';
  }
  function options() {
    folders.hidden = source.value !== 'folder';
    apps.hidden = !folders.hidden;
    if (apps.hidden) return;
    profiles.label.hidden = wanted.label.hidden = history.label.hidden = source.value === 'scryer';
    url.input.placeholder = {sonarr:'http://sonarr:8989',radarr:'http://radarr:7878',scryer:'https://scryer.example.com'}[source.value];
  }
  options();
  if (from === 'folder') readFolders();
  source.onchange = () => {
    options();
    if (source.value === 'folder') { $('notice').textContent = ''; readFolders(); return; }
    url.input.value = key.input.value = '';
    mounted.replaceChildren();
    roots.replaceChildren();
    mapping();
    invalidate();
  };
  form.oninput = invalidate;
  add.onclick = () => { mapping(); invalidate(); };
  mapping();
  form.append(element('p','Media stays in place. Imports run in the background. Reopen this page to check progress. Use an address reachable from Curator. Curator encrypts the source key while importing and removes it when the job ends.'),
    url.label,key.label,discover,mounted,roots,add,wanted.label,profiles.label,history.label,preview);
  report.append(progress,details,apply,download);
  const archive = element('details');
  const past = element('section',null,'stack');
  archive.append(element('summary','Previous imports and mappings'),past);
  apps.append(form,report,archive);
  let serial = 0;
  async function previous(start) {
    const request = ++serial;
    past.replaceChildren(element('p','Reading previous imports…'));
    try {
      const {runs} = await api('migration?runs=true&offset=' + start);
      if (request !== serial || !past.isConnected) return;
      past.replaceChildren();
      if (!runs?.length) past.append(element('p','No more imports.'));
      for (const run of runs || []) {
        const s = run.Source;
        const item = element('section',null,'line');
        item.append(element('b',s.App + ' · ' + displayDate(run.CreatedAt,true)),
          element('p',s.URL + ' · ' + run.Total + ' titles' + (run.Done ? '' : ' · Running')),
          action('View report',() => {
            follow(run.ID);
            latest.scrollIntoView({block:'start'});
          }),action('Reuse mappings',() => {
            if (busy) throw new Error('Wait for the current request to finish.');
            if (!confirm('Replace the current form and clear its API key?')) return;
            source.value = s.App;
            source.onchange();
            url.input.value = s.URL;
            roots.replaceChildren();
            for (const [path,to] of Object.entries(s.Roots || {})) mapping(path,to,s.RootLibraries?.[path] || s.Library);
            if (!roots.children.length) mapping();
            profiles.input.checked = !!s.ImportProfiles;
            history.input.checked = !!s.ImportHistory;
            wanted.input.checked = !!s.IncludeWanted;
            key.input.focus();
            $('notice').textContent = 'Check the saved server and folders, enter the API key and preview again.';
          }));
        past.append(item);
      }
      if (start) past.append(action('Newer imports',() => previous(start-25)));
      if (runs?.length === 25) past.append(action('Older imports',() => previous(start+25)));
    } catch (e) { if (request === serial) past.replaceChildren(element('p',e.message,'bad')); }
  }
  archive.ontoggle = () => { if (archive.open) previous(0); };
  follow();
  download.onclick = () => saveReport(rows,source.value);
  function saveReport(records,app) {
    const link = element('a');
    link.href = URL.createObjectURL(new Blob([JSON.stringify(records,null,2)],{type:'application/json'}));
    link.download = app + '-migration.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 5000);
  };
  const prevent = event => { if (busy) event.preventDefault(); };
  dialog.addEventListener('cancel',prevent);
  dialog.addEventListener('close', () => dialog.removeEventListener('cancel',prevent), {once:true});

  async function run(applying, selected = '') {
    if (busy || (applying && !revision)) return;
    const mappings = Object.create(null), rootLibraries = Object.create(null);
    for (const row of roots.children) {
      const [from,to] = Array.from(row.querySelectorAll('input'), input => input.value.trim());
      if (!from && !to) continue;
      if (!from || !to || mappings[from]) {
        $('notice').textContent = 'Enter a unique source root and its mounted path.';
        return;
      }
      mappings[from] = to;
      const destination = row.querySelector('select').value;
      if (!destination) {
        $('notice').textContent = 'Choose a destination library for ' + from + '.';
        return;
      }
      rootLibraries[from] = destination;
    }
    const request = {
      source:{app:source.value,url:url.input.value.trim(),roots:mappings,onlyPath:applying ? onlyPath : selected,
        includeWanted:!wanted.label.hidden && wanted.input.checked,importProfiles:!profiles.label.hidden && profiles.input.checked,
        importHistory:!history.label.hidden && history.input.checked,
        rootLibraries},
      key:key.input.value,revision:applying ? revision : ''
    };
    busy = true;
    invalidate();
    rows = [];
    const controls = [...form.elements, source, $('close')];
    controls.forEach(el => el.disabled = true);
    progress.textContent = applying ? 'Checking the reviewed inventory…' : 'Reading titles…';
    progress.scrollIntoView({block:'start'});
    let total = 0, ready = 0, imported = 0, done = false, extras = '';
    function receive(data) {
      if (data.error) throw new Error(data.error);
      if ('total' in data) {
        total = data.total;
        if (request.source.importProfiles) extras = ' · ' + data.profiles + ' profiles · ' + data.formats + ' formats';
      }
      if (data.row) {
        const r = data.row;
        rows.push(r);
        if (!r.Problem) ready++;
        if (r.Added) imported++;
        if (rows.length % 10 === 0) progress.textContent = rows.length + ' of ' + total + ' titles';
      }
      if (data.summary) {
        done = true;
        const h = data.summary.History;
        if (applying && request.source.importHistory) extras += ' · ' + h.Added + ' new history events';
        progress.textContent = (applying ? imported + ' added' : ready + ' ready') + ' · ' + data.summary.Review + ' need review' + extras;
        if (!applying && ready) {
          onlyPath = selected;
          revision = data.revision;
          if (selected) {
            progress.textContent += ' · Only this title will be imported. Preview library returns to the full list.';
            if (request.source.importProfiles) progress.textContent += ' All selected source profiles and formats will be copied.';
          }
          apply.textContent = 'Import ' + ready + (ready === 1 ? ' ready title' : ' ready titles');
          apply.hidden = false;
        }
      }
    }
    try {
      const response = await fetch('/api/v1/migration',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(request)});
      if (!response.ok) throw new Error((await response.json()).error);
      if (applying) {
        const queued = await response.json();
        key.input.value = '';
        progress.textContent = '';
        archive.open = false;
        watchImport(true);
        follow(queued.id);
        latest.scrollIntoView({block:'start'});
        return;
      }
      const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = '';
      for (;;) {
        const part = await reader.read();
        if (part.done) break;
        const lines = (buffer + part.value).split('\n');
        buffer = lines.pop();
        for (const line of lines) receive(JSON.parse(line));
      }
      if (buffer.trim()) receive(JSON.parse(buffer));
      if (!done) throw new Error('Connection lost. Check your report and preview again.');
    } catch (e) { progress.textContent = e.message; }
    finally {
      busy = false;
      controls.forEach(el => el.disabled = false);
      download.hidden = !rows.length;
      migrationReport(details,rows,done && !selected && rows.length > 1 ? path => run(false,path) : null);
      if (!applying || progress.textContent) progress.scrollIntoView({block:'start'});
    }
  }
  form.onsubmit = event => { event.preventDefault(); run(false); };
  apply.onclick = () => run(true);
}
$('guide').onclick = $('importLibrary').onclick = () => importPage();

$('cutover').onclick = async () => {
  openPanel('Migration checks');
  const page = element('section',null,'stack');
  page.append(element('p','Checking library records and mounted folders…'));
  $('content').append(page);
  try {
    const data = await api('cutover');
    if (!page.isConnected) return;
    const jump = (text,id) => action(text,() => $(id).click());
    page.replaceChildren(element('p','This checks saved records and configuration. Test your connections and compare files with the source before turning off your existing managers.'),
      element('h3',data.roots + ' root folders · ' + data.unmatched + ' unmatched entries'));
    page.append(element('p',data.automatic ? 'Automatic searches are on. Pause the old managers to avoid duplicate downloads.' : 'Automatic searches are off.',data.automatic ? 'bad' : ''));
    if (data.active) page.append(element('p',data.active + (data.active === 1 ? ' download is still open.' : ' downloads are still open.')+' Check these before switching managers.'),jump('Review downloads','downloads'));
    for (const [path,issue] of Object.entries(data.issues)) {
      page.append(element('code',path),element('p',issue,'bad'));
    }
    if (!data.roots || Object.keys(data.issues).length) page.append(action('Check root folders',() => rootFolders()));
    if (data.unmatched) page.append(jump('Resolve unmatched files','unmatched'));
    if (!data.libraries?.length) page.append(element('p','No titles imported yet.'));
    const routes = (label,paths) => element('p',label + ' · ' +
      (paths?.length ? paths.join(', ') : 'No available indexer and client pair'),paths?.length ? '' : 'bad');
    for (const row of data.libraries || []) {
      const block = element('section',null,'line');
      block.append(element('h3',libraries[row.Library] + ' · ' + row.Titles + ' titles'),
        element('p',row.Tracked + ' tracked · ' + row.Empty + ' without files · ' + row.Unmatched + ' unmatched entries'),
        element('p',row.Present + ' files present · ' + row.Missing + ' recorded files missing',row.Missing ? 'bad' : ''),
        element('p',row.WithoutProfile + ' tracked titles without a profile',row.WithoutProfile ? 'bad' : ''),
        routes('Interactive search',row.Interactive),routes('Automatic search configuration',row.Automatic));
      page.append(block);
    }
    page.append(element('p','An available pair means the feed and client share a protocol, are enabled for that library and the client has a download folder mapping. This does not start searches or downloads.'));
    const links = element('div',null,'tools');
    links.append(action('Review imports',() => importPage('sonarr')),jump('Quality profiles','profiles'),jump('Indexers','indexers'),jump('Download clients','clients'));
    page.append(links);
  } catch (e) { page.replaceChildren(element('p',e.message,'bad')); }
};
