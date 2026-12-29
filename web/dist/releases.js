'use strict';

function releaseSize(bytes) {
  if (!bytes) return 'Unknown size';
  return bytes < 1073741824 ? Math.round(bytes/1048576) + ' MiB' : (bytes/1073741824).toFixed(2) + ' GiB';
}

function releaseSearch(title,options = {}) {
  openPanel(title.Name);
  const panel = element('section',null,'stack');
  $('content').append(panel);
  const scope = element('div',null,'tools');
  let season;
  if (title.Kind === 'series' && !options.episodes) {
    const f = field('Season (optional)','number','All seasons');
    season = f.input;
    if (options.season != null) season.value = options.season;
    season.min = 0;
    season.max = 10000;
    scope.append(f.label);
  }
  const trigger = element('div',null,'tools');
  const results = element('section',null,'stack');
  const note = element('p','Choose releases lists results for review. Search and download sends the best eligible releases to your client.');
  panel.append(action('Back to title',() => detail(title)),element('h3',options.description || (options.episodes ? options.episodes.length + ' selected episodes' : 'Search releases')),scope,note,trigger,results);
  let generation = 0, starting = false;
  async function show(id) {
    const token = ++generation;
    results.replaceChildren(element('p','Reading search…'));
    try {
      while (panel.isConnected && token === generation) {
        const data = await api('searches?id=' + encodeURIComponent(id));
        if (!panel.isConnected || token !== generation) return;
        const run = data.search;
        results.replaceChildren(element('p',run.Summary || ('Search ' + run.State + '. You can reopen it from Downloads.'),run.State === 'failed' ? 'bad' : ''));
        if (run.State !== 'queued' && run.State !== 'running') {
          searchReport(results,run.Report);
          if (data.offers?.length) releaseOffers(results,data.offers);
          if (run.Trigger !== 'choose') results.append(action('View downloads',() => $('downloads').click()));
          return;
        }
        await new Promise(resolve => setTimeout(resolve,2000));
      }
    } catch (e) {
      if (token === generation) results.replaceChildren(element('p',e.message,'bad'),action('Refresh search',() => show(id)));
    }
  }
  async function start(mode) {
    if (starting || (season && !season.reportValidity())) return;
    const number = season?.value ? Number(season.value) : null;
    const target = options.description || (number == null ? title.Name : title.Name + ' · Season ' + number);
    if (mode === 'download' && !confirm('Search and send eligible releases for '+target+' to the download client?')) return;
    starting = true;
    for (const button of trigger.children) button.disabled = true;
    try {
      const queued = await api('searches',{action:mode,title:title.ID,season:number,episodes:options.episodes});
      if (panel.isConnected) await show(queued.id);
    } finally {
      starting = false;
      for (const button of trigger.children) button.disabled = false;
    }
  }
  trigger.append(action('Choose releases',() => start('choose')),action('Search and download',() => start('download')));
  if (options.id) show(options.id);
}

function searchReport(container,report) {
  if (!report) return;
  const box = element('details');
  box.append(element('summary',report.found + ' found · ' + report.others + ' unrelated'));
  for (const ix of report.indexers || []) {
    box.append(element('p',ix.name + ' · ' + ix.requests + ' requests · ' + ix.found + ' found' + (ix.problem ? ' · ' + ix.problem : ''),'line'));
  }
  for (const text of report.samples || []) box.append(element('p',text));
  container.append(box);
  for (const text of report.problems || []) container.append(element('p',text,'bad'));
}

function releaseOffers(container,offers) {
  const filter = field('Filter releases','search','Name, quality or indexer');
  const accepted = field('Only passing releases','checkbox');
  const list = element('div',null,'stack');
  const total = element('p');
  const more = action('Show more releases',() => append());
  container.append(filter.label,accepted.label,total,list,more);
  let visible, shown;
  const sent = new Map();
  let sending = 0;
  function append() {
    const end = Math.min(visible.length,shown+40);
    for (;shown<end;shown++) {
      const o = visible[shown];
      const d = o.result;
      const card = element('section',null,'line stack');
      const checks = element('details');
      checks.append(element('summary',d.reason));
      for (const check of d.checks || []) checks.append(element('p',check.kind.replaceAll('_',' ')+' · '+check.outcome+' · '+check.reason));
      const tags = [o.indexer,o.protocol,o.quality,releaseSize(o.size)];
      if (o.seeders != null) tags.push(o.seeders+' seeders');
      if (o.published) tags.push(new Date(o.published).toLocaleString());
      card.append(element('b',o.name),element('small',tags.filter(Boolean).join(' · ')),
        element('p',d.verdict === 'grabbed' ? 'Passes · Score '+d.score : d.verdict.replaceAll('_',' ')+' · Score '+d.score,d.verdict === 'grabbed' ? 'good' : ''),checks);
      if (o.match || o.verified) card.append(element('small','Matches · ' + (o.match || 'Provider ID')));
      if (o.decision) checks.append(action('View scoring details',async button => {
        const trace = await api('titles/'+o.title+'/decisions?decision='+o.decision);
        checks.replaceChildren(element('summary',d.reason));
        explainDecision(checks,trace);
      }));
      const reason = field('Override reason','text');
      reason.input.maxLength = 250;
      if (sent.has(o.id)) card.append(element('p',sent.get(o.id)));
      else if (o.allowed) {
        if (d.verdict !== 'grabbed') card.append(reason.label);
        else {
          const exception = element('details');
          exception.append(element('summary','If the decision changes'),element('p','Curator checks again before sending. Only enter a reason if you want to override a new rejection that allows an override.'),reason.label);
          card.append(exception);
        }
        card.append(action('Send to client',async button => {
          if (sent.has(o.id)) return;
          if (d.verdict !== 'grabbed' && !reason.input.value.trim()) throw new Error('Give a reason to override this decision.');
          if (!confirm('Send '+o.name+' to your download client?')) return;
          $('notice').textContent = '';
          sent.set(o.id,'Sending…');
          button.textContent = 'Sending…';
          sending++;
          filter.input.disabled = accepted.input.disabled = true;
          try {
            const data = await api('searches',{action:'take',offer:o.id,reason:reason.input.value.trim()});
            sent.set(o.id,data.message || 'Submitted. Check Downloads for progress.');
          } catch (e) {
            sent.set(o.id,e.message+' Check Downloads before retrying.');
          }
          sending--;
          filter.input.disabled = accepted.input.disabled = sending > 0;
          button.replaceWith(element('p',sent.get(o.id)));
          (d.verdict === 'grabbed' ? reason.label.parentElement : reason.label).remove();
        }));
      }
      list.append(card);
    }
    more.hidden = shown >= visible.length;
  }
  function refresh() {
    const term = filter.input.value.trim().toLowerCase();
    visible = offers.filter(o => (!accepted.input.checked || o.result.verdict === 'grabbed') &&
      [o.name,o.quality,o.indexer].join(' ').toLowerCase().includes(term));
    shown = 0;
    total.textContent = visible.length + (visible.length === 1 ? ' release' : ' releases');
    list.replaceChildren();
    append();
  }
  filter.input.oninput = accepted.input.onchange = refresh;
  refresh();
}

$('downloads').onclick = () => {
  openPanel('Downloads');
  const panel = element('section',null,'stack');
  const list = element('div',null,'stack');
  const automation = element('div',null,'stack');
  const filter = field('Filter downloads','search','Title, release or client');
  const recent = element('details');
  const state = element('p');
  state.setAttribute('role','status');
  const controls = element('div',null,'tools');
  controls.append(action('Refresh downloads',() => refresh()),state);
  const group = element('select');
  group.setAttribute('aria-label','Download status');
  for (const [name,id] of [['All downloads',''],['Active','active'],['Needs attention','attention'],['Imported or removed','finished']]) group.add(new Option(name,id));
  const more = action('Show older downloads',() => refresh(true));
  more.hidden = true;
  panel.append(controls,automation,recent,filter.label,group,list,more);
  $('content').append(panel);
  let downloads = [], generation = 0;
  function render() {
    list.replaceChildren();
    if (!downloads.length) list.append(element('p',filter.input.value || group.value ? 'No matching downloads.' : 'No downloads yet. Open a title and choose Search releases.'));
    for (const d of downloads) {
      const card = element('section',null,'line stack');
      card.append(element('b',d.Title),element('p',d.ReleaseName),element('small',[d.Protocol,d.Indexer,d.Client,releaseSize(d.Size),new Date(d.UpdatedAt).toLocaleString()].filter(Boolean).join(' · ')),
        element('p',d.State + (d.Reason ? ' · '+d.Reason : ''),['blocked','failed','unclear'].includes(d.State) ? 'bad' : ''));
      if (d.State === 'downloading' && d.ClientState) {
        const line = element('div',null,'tools');
        if (d.Size > 0 && d.Remaining > 0 && d.Remaining <= d.Size) {
          const meter = element('progress');
          meter.max = d.Size;
          meter.value = d.Size - d.Remaining;
          meter.setAttribute('aria-label','Download progress for '+d.ReleaseName);
          line.append(meter,element('small',Math.floor(100 * meter.value / meter.max)+'% · '+releaseSize(d.Remaining)+' left'));
        }
        if (d.ClientState !== d.State) line.append(element('small',d.ClientState));
        card.append(line);
      }
      if (d.Note) card.append(element('p',d.Note));
      if (d.TitleID) card.append(action('View title',() => detail({ID:d.TitleID,Name:d.Title})));
      async function change(action,options = {}) {
        await api('searches',{action,download:d.ID,...options});
        await refresh();
      }
      if (d.InLibrary) card.append(element('p','Recorded in the library.','good'));
      if (d.State === 'blocked' && d.CanRetry) card.append(action('Retry import',() => change('retry')));
      if (d.State === 'seeding' && !d.ImportNow) card.append(action(d.InLibrary ? 'Stop seeding' : 'Import now',async () => {
        const effect = d.InLibrary ? '' : ' and move the files into the library';
        if (confirm('Stop seeding '+d.ReleaseName+effect+' now? Check any tracker requirements first.')) await change('importNow');
      }));
      if (['downloading','seeding','blocked','unclear'].includes(d.State) && d.CanRemove) {
        const remove = element('details');
        const files = field('Delete the client’s downloaded files','checkbox');
        const block = field('Never grab this release again','checkbox');
        remove.append(element('summary','Remove from client'),files.label,block.label,
          action('Remove download',async () => {
            const options = {files:files.input.checked,neverAgain:block.input.checked};
            const effect = options.files ? 'Delete its downloaded files. This cannot be undone.' : 'Keep its downloaded files.';
            const question = 'Remove '+d.ReleaseName+' from '+d.Client+'? '+effect+(options.neverAgain ? ' Block future grabs of this release.' : '');
            if (options.files) {
              const typed = prompt(question+' Reported size · '+releaseSize(d.Size)+'. Type the title to confirm.\n'+d.Title);
              if (typed === null) return;
              if (!typed || typed !== d.Title) throw new Error('Title did not match. Nothing was removed.');
              options.confirmTitle = typed;
            } else if (!confirm(question)) return;
            await change('remove',options);
          }));
        card.append(remove);
      }
      if (d.State === 'blocked' && !d.CanRetry) card.append(element('p','Check the client and folder mappings. Curator will check again automatically.'));
      if (d.State === 'unclear') card.append(element('p','Check the client before sending another copy. It may already have this release.'));
      if (['downloading','unclear','blocked','seeding'].includes(d.State)) card.append(action('Stop following',async () => {
        if (!confirm('Stop following '+d.ReleaseName+' in Curator? This leaves the client and its files alone. A new search could send another copy.')) return;
        await change('forget');
      }));
      list.append(card);
    }
  }
  let timer, poll;
  function watch() {
    clearTimeout(poll);
    poll = setTimeout(() => {
      if (!panel.isConnected) return;
      if (document.hidden || panel.querySelector('details[open],button:disabled') || list.contains(document.activeElement)) {
        watch();
        return;
      }
      refresh(false,true);
    },15000);
  }
  dialog.addEventListener('close',() => { clearTimeout(timer); clearTimeout(poll); },{once:true});
  filter.input.oninput = () => {
    clearTimeout(timer);
    clearTimeout(poll);
    generation++;
    more.hidden = true;
    timer = setTimeout(() => refresh(),250);
  };
  group.onchange = () => refresh();
  async function refresh(append = false,quiet = false) {
    clearTimeout(poll);
    clearTimeout(timer);
    if (!panel.isConnected) return;
    if (!quiet) more.hidden = true;
    const params = new URLSearchParams({group:group.value,filter:filter.input.value.trim()});
    if (append && downloads.length) params.set('before',downloads.at(-1).ID);
    const seq = ++generation;
    if (!quiet) state.textContent = 'Checking downloads…';
    try {
      const data = await api('searches?' + params);
      if (!panel.isConnected || seq !== generation) return;
      if (quiet && (panel.querySelector('details[open],button:disabled') || list.contains(document.activeElement))) {
        watch();
        return;
      }
      const on = data.automatic;
      automation.replaceChildren(element('p',on ? 'Automatic searches enabled' : 'Automatic searches off'),
        action(on ? 'Disable automatic searches' : 'Enable automatic searches',async () => {
          if (!confirm(on ? 'Stop scheduling automatic searches? Existing jobs and downloads can still finish.' :
            'Enable automatic searches and downloads? First pause your other managers to avoid sending duplicates.')) return;
          await api('searches',{action:'automatic',enabled:!on});
          await refresh();
        }));
      recent.replaceChildren(element('summary','Recent searches'));
      for (const run of data.recent || []) {
        recent.append(action(run.Name+' · '+run.State+' · '+new Date(run.CreatedAt).toLocaleString(),
          () => releaseSearch({ID:run.TitleID,Name:run.Name,Kind:run.Kind},{id:run.ID,episodes:run.Want?.length ? run.Want : undefined,season:run.Season})));
      }
      if (!data.recent?.length) recent.append(element('p','No searches yet.'));
      downloads = (append ? downloads : []).concat(data.downloads || []);
      more.hidden = !data.more;
      state.textContent = downloads.length + (downloads.length === 1 ? ' download' : ' downloads') + (data.more ? ' shown' : '');
      render();
      if (!append && downloads.some(d => ['sending','downloading','importing','seeding','blocked'].includes(d.State))) watch();
    } catch (e) {
      if (seq === generation) state.textContent = e.message;
    }
  }
  refresh();
};
