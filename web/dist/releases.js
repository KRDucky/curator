'use strict';

function releaseSize(bytes) {
  if (!bytes) return 'Unknown size';
  return bytes < 1073741824 ? Math.round(bytes/1048576) + ' MiB' : (bytes/1073741824).toFixed(2) + ' GiB';
}

function releaseSearch(title,options = {}) {
  openPanel('Releases', { address: titleAddress(title) + '/releases', parent: { name: title.Name, address: titleAddress(title) }, state: { search: options } });
  const panel = element('section',null,'stack releases');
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
  const head = element('div',null,'releaseHead');
  const heading = element('h3','Choose a release' + (options.description ? ' · ' + options.description : options.episodes ? ' · ' + options.episodes.length + ' selected episodes' : ''));
  head.append(heading,scope,trigger);
  panel.append(head,results);
  let generation = 0, starting = false;
  async function show(id) {
    const token = ++generation;
    results.replaceChildren(element('p','Asking your indexers…'));
    try {
      while (panel.isConnected && token === generation) {
        const data = await api('searches?id=' + encodeURIComponent(id));
        if (!panel.isConnected || token !== generation) return;
        const run = data.search;
        results.replaceChildren(element('p',run.Summary || ('Search ' + run.State + '. You can reopen it from the queue.'),run.State === 'failed' ? 'bad' : ''));
        if (run.State !== 'queued' && run.State !== 'running') {
          searchReport(results,run.Report);
          if (data.offers?.length) releaseOffers(results,data.offers);
          else if (run.Trigger === 'choose' && run.State === 'done') results.append(element('p','No releases to show. Check the indexers above, or try the whole season.'));
          if (run.Trigger !== 'choose') results.append(action('View queue',() => go('activity/queue')));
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
      if (!panel.isConnected) return;
      // Coming back shows what was found, without asking the indexers again.
      history.replaceState({search:{...options,season:number ?? undefined,id:queued.id}},'');
      await show(queued.id);
    } finally {
      starting = false;
      for (const button of trigger.children) button.disabled = false;
    }
  }
  const list = action('Show releases',() => start('choose'));
  list.className = 'primary';
  list.title = 'Lists what the indexers have. Nothing is downloaded.';
  const best = action('Grab the best',() => start('download'));
  best.title = 'Searches, and sends the best releases that pass to your client.';
  trigger.append(list,best);
  if (options.id) show(options.id);
  // A movie, a season or an episode says what to look for. A whole series may want a season first.
  else if (!season || season.value) start('choose').catch((e) => { $('notice').textContent = e.message; });
}

/** Which indexers answered, and what each one brought. */
function searchReport(container,report) {
  if (!report) return;
  const strip = element('p',null,'asked');
  for (const ix of report.indexers || []) {
    const chip = element('span',null,'state ' + (ix.problem ? 'warn' : ix.found ? 'ok' : ''));
    chip.append(ix.name + ' · ' + (ix.problem ? 'problem' : ix.found));
    chip.title = ix.requests + (ix.requests === 1 ? ' request' : ' requests');
    strip.append(chip);
  }
  container.append(strip);
  for (const ix of report.indexers || []) if (ix.problem) container.append(element('p',ix.name + ' · ' + ix.problem,'bad'));
  for (const text of report.problems || []) container.append(element('p',text,'bad'));
  if (report.others) {
    const box = element('details',null,'unrelated');
    box.append(element('summary',report.others + ' of ' + report.found + ' left out as another title or episode'));
    for (const text of report.samples || []) box.append(element('p',text));
    container.append(box);
  }
}

// Each verdict's word and mark. Only a rule that said no is red.
const verdicts = {
  grabbed: ['Passes','ok'], not_needed: ['Not needed',''], waiting: ['Waiting','warn'],
  rejected: ['Rejected','bad'], override: ['Override','warn']
};
const points = (n) => (n > 0 ? '+' : n < 0 ? '−' : '') + Math.abs(n).toLocaleString();
function age(iso) {
  const days = (Date.now() - new Date(iso)) / 864e5;
  if (!(days >= 0) || days > 20000) return '';
  return days < 1 / 24 ? 'under 1 h old' : days < 2 ? Math.round(days * 24) + ' h old' : days < 730 ? Math.round(days) + ' days old' : (days / 365).toFixed(1) + ' years old';
}
/** The file a release would replace, when there is exactly one. */
const rival = (o) => { const files = (o.files || []).filter((f) => !f.ignored); return files.length === 1 ? files[0] : null; };

/** The points of a score as bars, largest first, then what matched and didn't count. */
function scoreBars(formats) {
  const list = element('ul',null,'bars');
  const counted = formats.filter((f) => f.counted && f.score).sort((a,b) => Math.abs(b.score) - Math.abs(a.score));
  const most = Math.max(1,...counted.map((f) => Math.abs(f.score)));
  for (const f of counted) {
    const row = element('li'), bar = element('i',null,f.score < 0 ? 'minus' : '');
    bar.style.width = Math.max(2,100 * Math.abs(f.score) / most) + '%';
    const track = element('span',null,'track');
    track.append(bar);
    row.title = f.why;
    row.append(element('span',f.name),element('b',points(f.score)),track);
    list.append(row);
  }
  if (!counted.length) list.append(element('li','No format with points matched.','none'));
  const rest = formats.filter((f) => !f.counted || !f.score);
  for (const f of rest) {
    const row = element('li',null,'none');
    row.append(element('span',f.name),element('b',f.undecided ? '? ' + points(f.score) : f.score ? points(f.score) : '0'));
    if (f.score || f.undecided) row.append(element('small',f.undecided ? 'Undecided · ' + f.why : 'Not counted · ' + f.why));
    list.append(row);
  }
  return list;
}

/** Everything behind one verdict: points, checks, and the file there now. */
function offerDetails(o) {
  const box = element('div',null,'because'), d = o.result;
  const score = element('section'), checks = element('section'), against = element('section');
  score.append(element('h4','Format score ' + points(d.score)));
  if (o.low !== o.high) score.append(element('p','Between ' + points(o.low) + ' and ' + points(o.high) + ', depending on the undecided formats.'));
  score.append(scoreBars(o.formats || []));
  if (o.profile?.name) score.append(element('p','Profile · ' + o.profile.name + (o.profile.min ? ' · needs at least ' + points(o.profile.min) : '')));
  checks.append(element('h4','Checks'));
  const list = element('ul',null,'checks');
  const marks = { passed: ['Passed','ok'], failed: ['Failed','bad'], undecided: ['Undecided','warn'], skipped: ['Skipped',''] };
  for (const check of d.checks || []) {
    const row = element('li'), [word,mark] = marks[check.outcome] || [check.outcome,''];
    const name = check.kind.replaceAll('_',' ');
    row.append(element('span',word,'state ' + mark),element('b',name[0].toUpperCase() + name.slice(1)),element('span',check.reason));
    list.append(row);
  }
  checks.append(list);
  for (const note of o.notes || []) checks.append(element('p',note));
  if (o.files?.length) {
    against.append(element('h4',o.files.length === 1 ? 'The file you have' : 'The files you have'));
    for (const f of o.files) {
      const file = element('div',null,'stack');
      file.append(element('p',f.name,'fileName'),element('p',f.ignored ? 'Not compared · ' + f.ignored : [f.quality,'score ' + points(f.score),f.size && releaseSize(f.size)].filter(Boolean).join(' · ')));
      if (!f.ignored && f.formats?.length) file.append(scoreBars(f.formats));
      for (const note of f.notes || []) file.append(element('p',note));
      against.append(file);
    }
  }
  box.append(score,checks);
  if (o.files?.length) box.append(against);
  return box;
}

const offerOrders = {
  best: ['Best match',null],
  score: ['Format score',(a,b) => b.result.score - a.result.score],
  large: ['Largest first',(a,b) => (b.size || 0) - (a.size || 0)],
  small: ['Smallest first',(a,b) => (a.size || Infinity) - (b.size || Infinity)],
  newest: ['Newest first',(a,b) => new Date(b.published || 0) - new Date(a.published || 0)],
  seeders: ['Most seeders',(a,b) => (b.seeders ?? -1) - (a.seeders ?? -1)]
};

function releaseOffers(container,offers) {
  const filter = element('input');
  filter.type = 'search';
  filter.placeholder = 'Filter by name, group or indexer';
  filter.setAttribute('aria-label',filter.placeholder);
  const counts = {};
  for (const o of offers) counts[o.result.verdict] = (counts[o.result.verdict] || 0) + 1;
  let wanted = '';
  const kinds = element('div',null,'views');
  kinds.setAttribute('role','group');
  kinds.setAttribute('aria-label','Verdict');
  for (const [key,text] of [['','All · ' + offers.length],...Object.keys(verdicts).filter((v) => counts[v]).map((v) => [v,verdicts[v][0] + ' · ' + counts[v]])]) {
    const button = element('button',text);
    button.setAttribute('aria-pressed',String(key === wanted));
    button.onclick = () => {
      wanted = key;
      for (const b of kinds.children) b.setAttribute('aria-pressed',String(b === button));
      refresh();
    };
    kinds.append(button);
  }
  const names = Object.fromEntries(Object.entries(offerOrders).filter(([key]) => key !== 'seeders' || offers.some((o) => o.seeders != null)).map(([key,[text]]) => [key,text]));
  const order = choice('Sort',names,'best');
  const protocols = [...new Set(offers.map((o) => o.protocol).filter(Boolean))];
  const protocol = choice('Protocol',{'':'Any',...Object.fromEntries(protocols.map((p) => [p,p[0].toUpperCase() + p.slice(1)]))},'');
  const bar = element('div',null,'offerTools');
  bar.append(filter,kinds,order.label);
  if (protocols.length > 1) bar.append(protocol.label);
  const list = element('ol',null,'offers');
  const total = element('p');
  total.setAttribute('role','status');
  const more = action('Show more releases',() => append());
  const files = new Map(offers.map(rival).filter(Boolean).map((f) => [f.id,f]));
  if (files.size === 1 && offers.every((o) => !o.files?.length || rival(o))) {
    const [f] = files.values();
    const have = element('p',null,'have');
    have.append(element('b','On disk now'),tag(f.quality || 'Unknown quality','','strong'),tag('Score ' + points(f.score)));
    if (f.size) have.append(tag(releaseSize(f.size),'Size','quiet'));
    container.append(have);
  }
  container.append(bar,total,list,more);
  let visible, shown;
  const sent = new Map();
  let sending = 0;
  const controls = [filter,order.select,protocol.select,...kinds.children];

  function offerRow(o) {
    const d = o.result, [word,mark] = verdicts[d.verdict] || [d.verdict.replaceAll('_',' '),''];
    const row = element('li',null,'offer');
    const passes = d.verdict === 'grabbed';
    const number = element('div',null,'score');
    number.append(element('b',points(d.score)));
    const now = rival(o);
    if (now) {
      const gain = d.score - now.score;
      number.append(element('small',gain ? points(gain) + ' vs yours' : 'same as yours'));
    }
    const main = element('div',null,'main');
    main.append(element('b',o.name));
    const tags = element('span',null,'tags');
    tags.append(tag(o.quality || 'Unknown quality','','strong'));
    if (o.pack) tags.append(tag(o.numbers ? 'Pack ' + o.numbers : 'Pack'));
    else if (o.numbers) tags.append(tag(o.numbers));
    if (o.version > 1) tags.append(tag('v' + o.version));
    if (o.edition) tags.append(tag(o.edition));
    if (o.languages?.length) tags.append(tag(o.languages.slice(0,2).join(', ') + (o.languages.length > 2 ? ' +' + (o.languages.length - 2) : ''),'Languages: ' + o.languages.join(', ')));
    if (o.group) tags.append(tag(o.group,'Release group'));
    const why = element('p',null,'verdict');
    why.append(element('span',word,'state ' + mark),element('span',d.reason));
    main.append(tags,why);
    const from = element('div',null,'from');
    from.append(element('b',releaseSize(o.size)),element('span',o.indexer),
      element('small',[o.protocol && o.protocol[0].toUpperCase() + o.protocol.slice(1),o.seeders != null && o.seeders + (o.seeders === 1 ? ' seeder' : ' seeders'),o.published && age(o.published)].filter(Boolean).join(' · ')));
    if (o.published) from.title = displayDate(o.published,true);
    const act = element('div',null,'act');
    row.append(number,main,from,act);

    const reason = field('Why grab it anyway?','text');
    reason.input.maxLength = 250;
    let details, toggle;
    function open(show = true) {
      if (!details) {
        details = offerDetails(o);
        if (o.allowed && !sent.has(o.id)) {
          const exception = element('section',null,'override');
          exception.append(element('h4',passes ? 'If the decision changes' : 'Override'),
            element('p',passes ? 'Curator checks again before sending. A reason here overrides a new rejection, if that rule can be overridden.'
              : 'This goes against your profile. Your reason is kept with the decision, and your rules stay as they are.'),reason.label);
          if (!passes) exception.append(action('Grab anyway',take));
          details.append(exception);
        }
        if (o.decision) details.append(action('Full trace',async (button) => {
          const trace = await api('titles/' + o.title + '/decisions?decision=' + o.decision);
          const box = element('section',null,'stack');
          explainDecision(box,trace);
          button.replaceWith(box);
        }));
        row.append(details);
      }
      details.hidden = !show;
      toggle.setAttribute('aria-expanded',String(show));
      row.classList.toggle('open',show);
    }
    async function take(button) {
      if (sent.has(o.id)) return;
      if (!passes && !reason.input.value.trim()) {
        reason.input.focus();
        throw new Error('Give a reason to override this decision.');
      }
      if (!confirm('Send ' + o.name + ' to your download client?')) return;
      $('notice').textContent = '';
      sent.set(o.id,'Sending…');
      button.textContent = 'Sending…';
      sending++;
      for (const control of controls) control.disabled = true;
      try {
        const data = await api('searches',{action:'take',offer:o.id,reason:reason.input.value.trim()});
        sent.set(o.id,data.message || 'Submitted. Check Downloads for progress.');
      } catch (e) {
        sent.set(o.id,e.message + ' Check Downloads before retrying.');
      }
      sending--;
      for (const control of controls) control.disabled = sending > 0;
      row.querySelector('.override')?.remove();
      settle();
    }
    function settle() {
      act.replaceChildren(toggle);
      if (sent.has(o.id)) {
        row.querySelector('.sent')?.remove();
        const note = element('p',sent.get(o.id),'sent');
        note.setAttribute('role','status');
        main.append(note);
      } else if (!o.allowed) act.prepend(element('small','Can’t be grabbed'));
      else if (passes) {
        const button = action('Grab',take);
        button.className = 'primary';
        button.setAttribute('aria-label','Grab ' + o.name);
        act.prepend(button);
      } else {
        const button = action('Override…',() => { open(); reason.input.focus(); });
        button.setAttribute('aria-label','Override… ' + o.name);
        act.prepend(button);
      }
    }
    toggle = iconButton('more','Why ' + o.name + ' scored ' + d.score,() => open(!details || details.hidden));
    toggle.setAttribute('aria-expanded','false');
    settle();
    return row;
  }
  function append() {
    const end = Math.min(visible.length,shown + 40);
    for (; shown < end; shown++) list.append(offerRow(visible[shown]));
    more.hidden = shown >= visible.length;
  }
  function refresh() {
    const term = filter.value.trim().toLowerCase();
    visible = offers.filter((o) => (!wanted || o.result.verdict === wanted) && (!protocol.select.value || o.protocol === protocol.select.value) &&
      [o.name,o.quality,o.indexer,o.group].join(' ').toLowerCase().includes(term));
    const compare = offerOrders[order.select.value][1];
    if (compare) visible = visible.toSorted(compare);
    shown = 0;
    total.textContent = visible.length === offers.length ? '' : visible.length + ' of ' + offers.length + ' releases';
    list.replaceChildren();
    append();
  }
  filter.oninput = order.select.onchange = protocol.select.onchange = refresh;
  refresh();
}

function queuePage() {
  openPanel('Queue');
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
      card.append(element('b',d.Title),element('p',d.ReleaseName),element('small',[d.Protocol,d.Indexer,d.Client,releaseSize(d.Size),displayDate(d.UpdatedAt,true)].filter(Boolean).join(' · ')),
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
        const block = field('Add this release to the Blocklist','checkbox');
        remove.append(element('summary','Remove from client'),files.label,block.label,
          action('Remove download',async () => {
            const options = {files:files.input.checked,neverAgain:block.input.checked};
            const effect = options.files ? 'Delete its downloaded files. This cannot be undone.' : 'Keep its downloaded files.';
            const question = 'Remove '+d.ReleaseName+' from '+d.Client+'? '+effect+(options.neverAgain ? ' The release goes on the Blocklist, so it isn’t grabbed again.' : '');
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
  onLeave(() => { clearTimeout(timer); clearTimeout(poll); });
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
        recent.append(action(run.Name+' · '+run.State+' · '+displayDate(run.CreatedAt,true),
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
}
