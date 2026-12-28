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
      if (input.disabled) input.placeholder = 'Set by environment';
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

$('guide').onclick = () => {
  openPanel('Migrate');
  const form = element('form');
  const source = element('select');
  const sourceLabel = element('label','Source');
  sourceLabel.append(source);
  for (const name of ['Sonarr','Radarr','Scryer']) source.add(new Option(name,name.toLowerCase()));
  const url = field('Server URL','url','http://sonarr:8989');
  const key = field('API key','password');
  key.input.required = url.input.required = true;
  const roots = element('div');
  const add = element('button','Add folder mapping');
  add.type = 'button';
  function mapping() {
    const row = element('div',null,'mapping');
    const from = field('Source root','text','/tv');
    const to = field('Mounted in Curator','text','/data/tv');
    const remove = element('button','Remove');
    remove.type = 'button';
    remove.onclick = () => { row.remove(); invalidate(); };
    row.append(from.label,to.label,remove);
    roots.append(row);
  }
  const profiles = field('Copy profiles and custom formats','checkbox');
  const history = field('Copy history','checkbox');
  const anime = field('Import as Anime Movies','checkbox');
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
  let revision = '', rows = [], busy = false;
  function invalidate() {
    revision = '';
    apply.hidden = download.hidden = true;
    details.replaceChildren();
    progress.textContent = '';
    $('notice').textContent = '';
  }
  function options() {
    profiles.label.hidden = history.label.hidden = source.value === 'scryer';
    anime.label.hidden = source.value !== 'radarr';
    url.input.placeholder = {sonarr:'http://sonarr:8989',radarr:'http://radarr:7878',scryer:'https://scryer.example.com'}[source.value];
  }
  options();
  source.onchange = () => {
    options();
    url.input.value = key.input.value = '';
    roots.replaceChildren();
    mapping();
    invalidate();
  };
  form.oninput = invalidate;
  add.onclick = () => { mapping(); invalidate(); };
  mapping();
  form.append(element('p','Media stays in place. After import starts, closing the tab loses the report but the import continues. Restarting Curator interrupts it. Use an address reachable from Curator. Your source API key is used only for this import.'),
    sourceLabel,url.label,key.label,roots,add,profiles.label,history.label,anime.label,preview);
  report.append(progress,details,apply,download);
  $('content').append(form,report);
  download.onclick = () => {
    const link = element('a');
    link.href = URL.createObjectURL(new Blob([JSON.stringify(rows,null,2)],{type:'application/json'}));
    link.download = source.value + '-migration.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 5000);
  };
  const prevent = event => { if (busy) event.preventDefault(); };
  dialog.addEventListener('cancel',prevent);
  dialog.addEventListener('close', () => dialog.removeEventListener('cancel',prevent), {once:true});

  async function run(applying) {
    if (busy || (applying && !revision)) return;
    const mappings = Object.create(null);
    for (const row of roots.children) {
      const [from,to] = Array.from(row.querySelectorAll('input'), input => input.value.trim());
      if (!from && !to) continue;
      if (!from || !to || mappings[from]) {
        $('notice').textContent = 'Enter a unique source root and its mounted path.';
        return;
      }
      mappings[from] = to;
    }
    const request = {
      source:{app:source.value,url:url.input.value.trim(),roots:mappings,
        importProfiles:!profiles.label.hidden && profiles.input.checked,
        importHistory:!history.label.hidden && history.input.checked,
        library:!anime.label.hidden && anime.input.checked ? 'anime_movies' : ''},
      key:key.input.value,revision:applying ? revision : ''
    };
    busy = true;
    invalidate();
    rows = [];
    const controls = [...form.elements, $('close')];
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
          revision = data.revision;
          apply.textContent = 'Import ' + ready + (ready === 1 ? ' ready title' : ' ready titles');
          apply.hidden = false;
        }
      }
    }
    try {
      const response = await fetch('/api/v1/migration',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(request)});
      if (!response.ok) throw new Error((await response.json()).error);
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
      rows.sort((a,b) => Number(!!b.Problem) - Number(!!a.Problem));
      for (const row of rows.slice(0,100)) {
        const line = element('div',null,'line');
        line.append(element('b',row.Name),element('p',row.SourcePath + (row.Folder ? ' → ' + row.Folder : '')),
          element('p',row.Problem || row.Status,row.Problem ? 'bad' : 'good'));
        details.append(line);
      }
      if (rows.length > 100) details.append(element('p','Download the report for all titles.'));
      if (applying) await load();
      progress.scrollIntoView({block:'start'});
    }
  }
  form.onsubmit = event => { event.preventDefault(); run(false); };
  apply.onclick = () => run(true);
};
