'use strict';

$('profiles').onclick = () => {
  openPanel('Quality profiles');
  const picker = libraryPicker();
  const page = element('section',null,'stack');
  $('content').append(picker.label,page);
  let generation = 0;
  async function refresh(selected) {
    const token = ++generation;
    const path = 'profiles?library=' + picker.select.value;
    page.replaceChildren(element('p','Loading profiles…'));
    try {
      const data = await api(path);
      if (!page.isConnected || generation !== token) return;
      const label = element('label','Library default');
      const defaults = element('select');
      defaults.add(new Option('No default',''));
      for (const row of data.profiles) defaults.add(new Option(row.Name,row.ID));
      defaults.value = data.profiles.some(row => row.ID === data.default) ? data.default : '';
      label.append(defaults);
      page.replaceChildren(label,element('p','Titles with their own profile keep it.'),action('Save default',async () => {
        await api(path,{action:'default',id:defaults.value || null});
        if (token === generation) $('notice').textContent = 'Default saved.';
      }));
      const edit = element('select');
      const editLabel = element('label','Profile');
      edit.add(new Option('New profile',''));
      for (const row of data.profiles) edit.add(new Option(row.Name,row.ID));
      edit.value = selected || defaults.value;
      editLabel.append(edit);
      const panel = element('div',null,'stack');
      page.append(action('Profile wizard', () => wizard(null)), editLabel, panel);
      function wizard(existing) {
        const host = element('section', null, 'stack');
        page.replaceChildren(host);
        const back = () => refresh(existing?.ID);
        profileWizard(host, data, path, picker.select.value, existing, back, async id => {
          if (token !== generation || !host.isConnected) return;
          $('notice').textContent = 'Profile saved.';
          await refresh(id);
        });
      }
      edit.onchange = () => {
        const row = data.profiles.find(p => p.ID === edit.value);
        const name = field('Profile name','text','My 1080p profile');
        name.input.value = row?.Name || '';
        const settings = structuredClone(row?.Settings || {
          qualities:['bluray-1080p','webdl-1080p','webrip-1080p','hdtv-1080p'].map(name => ({name,allowed:true,qualities:[name]})),
          upgrades_allowed:true,upgrade_until:'webdl-1080p',language:'original',
          min_score:0,upgrade_until_score:10000,min_upgrade_score:1
        });
        panel.replaceChildren();
        if (row) panel.append(element('p',Object.keys(row.Scores).length + ' custom format scores · ' + (row.Local ? 'Saved locally' : 'Managed by a guide')));
        const changed = {};
        const formats = Object.entries(data.formats).sort((a,b) => a[1].localeCompare(b[1]));
        if (formats.length) {
          const box = element('details');
          const search = field('Find custom formats','search');
          const assigned = field('Scored only','checkbox');
          assigned.input.checked = !!row && Object.keys(row.Scores).length > 0;
          const group = element('div',null,'mapping');
          box.append(element('summary','Custom format scores'),element('p','Zero keeps the format. Clear the field to remove it from this profile.'),search.label,assigned.label,group);
          panel.append(box);
          const inputs = formats.map(([id,label]) => {
            const f = field(label,'number','Unscored');
            const before = row?.Scores[id] ?? null;
            f.input.value = before ?? '';
            f.input.min = -2147483648;
            f.input.max = 2147483647;
            f.input.readOnly = !!row && !row.Local;
            f.input.oninput = () => {
              const value = f.input.value === '' ? null : Number(f.input.value);
              if (before === value) delete changed[id];
              else changed[id] = value;
            };
            group.append(f.label);
            return f;
          });
          function filter() {
            inputs.forEach(f => {
              f.label.hidden = (assigned.input.checked && f.input.value === '') ||
                !f.label.textContent.toLowerCase().includes(search.input.value.toLowerCase());
            });
          }
          search.input.oninput = assigned.input.onchange = filter;
          filter();
        }
        if (row && !row.Local) {
          if (['trash','dictionarry'].includes(row.Origin))
            panel.prepend(action('Rerun wizard', () => wizard(row)));
          for (const group of settings.qualities) panel.append(element('p',group.name + (group.allowed ? ' · Allowed' : ' · Blocked')));
          return;
        }
        const list = element('div');
        const cutoff = element('select');
        const cutoffLabel = element('label','Upgrade until');
        cutoffLabel.append(cutoff);
        const upgrades = field('Allow upgrades','checkbox');
        upgrades.input.checked = settings.upgrades_allowed;
        const extra = element('select');
        extra.setAttribute('aria-label','Additional quality');
        const controls = element('div',null,'bar');
        controls.append(extra,action('Add quality',() => {
          if (!extra.value) return;
          settings.qualities.push({name:extra.value,qualities:[extra.value],allowed:true});
          draw();
        }));
        function draw() {
          const choice = cutoff.value || settings.upgrade_until;
          list.replaceChildren();
          cutoff.replaceChildren();
          extra.replaceChildren();
          const used = new Set(settings.qualities.flatMap(group => group.qualities));
          for (const q of data.choices) if (!used.has(q)) extra.add(new Option(q,q));
          controls.hidden = !extra.options.length;
          settings.qualities.forEach((group,i) => {
            const line = element('div',null,'bar line');
            const check = field(group.name,'checkbox');
            check.input.checked = group.allowed;
            check.input.onchange = () => { group.allowed = check.input.checked; draw(); };
            if (group.allowed) cutoff.add(new Option(group.name,group.name));
            line.append(check.label);
            if (i) line.append(action('Move up',() => {
              settings.qualities.splice(i,1);
              settings.qualities.splice(i-1,0,group);
              draw();
            }));
            list.append(line);
            if (group.qualities.length > 1) list.append(element('small',group.qualities.join(' · ')));
          });
          if ([...cutoff.options].some(opt => opt.value === choice)) cutoff.value = choice;
        }
        draw();
        panel.append(name.label,element('h3','Qualities, best first'),list,controls,upgrades.label,cutoffLabel);
        const scores = Object.entries({min_score:'Minimum score',upgrade_until_score:'Upgrade until score',min_upgrade_score:'Minimum upgrade gain'}).map(([key,label]) => {
          const f = field(label,'number');
          f.input.value = settings[key];
          f.input.required = true;
          panel.append(f.label);
          return [key,f.input];
        });
        const language = profileLanguage(data.languages, settings.language);
        panel.append(language.label,element('p','Updating a profile affects all titles using it.'),action(row ? 'Save profile' : 'Create profile',async () => {
          const invalid = panel.querySelector('input:invalid');
          if (invalid) {
            const box = invalid.closest('details');
            if (box) box.open = true;
            invalid.closest('label').hidden = false;
            invalid.reportValidity();
            return;
          }
          for (const [key,el] of scores) {
            if (!el.reportValidity()) return;
            settings[key] = Number(el.value);
          }
          settings.language = language.select.value;
          settings.upgrades_allowed = upgrades.input.checked;
          settings.upgrade_until = cutoff.value;
          const result = await api(path,{action:row ? 'update' : 'create',name:name.input.value,settings,scores:changed,id:row?.ID,revision:row?.Revision});
          if (!panel.isConnected || token !== generation) return;
          $('notice').textContent = 'Profile saved.';
          await refresh(result.id);
        }));
      };
      edit.onchange();
    } catch (e) { if (token === generation) page.replaceChildren(element('p',e.message,'bad')); }
  }
  picker.select.onchange = () => { $('notice').textContent = ''; refresh(); };
  refresh();
};

function profileLanguage(languages, selected) {
  const options = { original: 'Original language', any: 'Any language' };
  for (const item of [...languages].sort((a,b) => a.Name.localeCompare(b.Name))) {
    if (item.Key in options || (item.Key === 'unknown' && selected !== item.Key)) continue;
    const codes = [item.ISO6391, item.ISO6392].filter(Boolean).join(' / ');
    options[item.Key] = item.Name + (codes ? ' · ' + codes : '');
  }
  return choice('Spoken language', options, selected);
}

// The local path needs no guide. Guide-backed recommendations and scores are
// generated on the server, including when rerunning an existing profile.
function profileWizard(host, data, path, libraryID, existing, cancel, saved) {
  const name = field('Profile name', 'text');
  name.input.value = existing?.Name || '';
  name.input.required = true;
  name.input.readOnly = !!existing;
  const guides = { local: 'Local profile', trash: 'TRaSH-Guides', dictionarry: 'Dictionarry' };
  const accepted = data.acceptedGuides || [];
  const initial = accepted.includes(data.guide) ? data.guide : 'local';
  const guide = choice('Start from', guides, existing?.Origin || initial);
  const availability = element('p');
  availability.setAttribute('role','status');
  guide.select.disabled = !!existing;
  const heading = element('h3');
  heading.tabIndex = -1;
  const body = element('div', null, 'stack');
  const nav = element('div', null, 'bar');
  host.append(heading, body, nav);
  let questions = [], answers = {}, local, preview;
  function step(number, title, children, buttons) {
    heading.textContent = number + ' of 3 · ' + title;
    body.replaceChildren(...children);
    nav.replaceChildren(...buttons, action('Cancel wizard', cancel));
    heading.focus();
  }
  function start() {
    step(1, 'Profile for ' + libraries[libraryID], [name.label, guide.label,
      availability],
    [action('Continue', () => {
      if (!name.input.value.trim()) { name.input.value = ''; name.input.reportValidity(); return; }
      if (guide.select.value === 'local') {
        local ||= {
          resolution: choice('Resolution', {'720p':'HD · 720p','1080p':'Full HD · 1080p','2160p':'4K · 2160p'}, '1080p'),
          source: choice('Allowed sources', {web:'WEB only',bluray:'Blu-ray and WEB',remux:'Remux, Blu-ray and WEB'}, 'bluray'),
          language: profileLanguage(data.languages, 'original'),
          upgrades: choice('Upgrades', {best:'Upgrade to best quality',off:'Keep first acceptable file'}, 'best')
        };
      }
      ask();
    })]);
  }
  guide.select.onchange = () => {
    answers = {};
    const origin = guide.select.value;
    availability.textContent = origin === 'local'
      ? 'Choose your own quality and language settings without a guide.'
      : accepted.includes(origin)
        ? 'This profile follows accepted guide updates. You can review the scores before saving.'
        : 'No templates from this guide are accepted for this library yet. Choose Local profile to create one now.';
  };
  guide.select.onchange();
  function ask() {
    const origin = guide.select.value;
    const fields = [];
    if (origin === 'local') {
      const hint = element('small');
      hint.setAttribute('role', 'status');
      const source = local.source.select;
      local.resolution.select.onchange = () => {
        const supported = data.choices.includes('remux-' + local.resolution.select.value);
        source.querySelector('option[value=remux]').disabled = !supported;
        if (!supported && source.value === 'remux') source.selectedIndex = -1;
        hint.textContent = supported ? '' : 'Remux is unavailable at this resolution. Choose WEB or Blu-ray.';
      };
      local.resolution.select.onchange();
      fields.push(...Object.values(local).map(x => x.label), hint,
        element('p', 'Only the chosen resolution will be allowed. You can add more qualities and custom format scores after creation.'));
    } else {
      questions = data.questions.filter(q => !q.libraries || q.libraries.includes(libraryID));
      for (const q of questions) {
        const choices = q.choices.filter(c => !c.unavailable_in?.includes(origin));
        if (!choices.length) continue;
        const select = choice(q.text, {'':existing ? 'Keep current setting' : 'Use guide setting',
          ...Object.fromEntries(choices.map(c => [c.id,c.text]))}, answers[q.id]?.[0] || '');
        const hint = element('small');
        select.select.onchange = () => {
          const id = select.select.value;
          if (id) answers[q.id] = [id]; else delete answers[q.id];
          hint.textContent = choices.find(c => c.id === id)?.help || q.help || '';
        };
        select.select.onchange();
        fields.push(select.label, hint);
      }
    }
    step(2, 'Choose preferences', fields, [action('Back', start), action('Preview profile', async () => {
      const chosen = {};
      if (origin === 'local') {
        for (const [key,control] of Object.entries(local)) chosen[key] = control.select.value;
        if (!chosen.source) throw new Error('Choose an allowed source for this resolution.');
        const sources = {web:['webdl','webrip'],bluray:['bluray','webdl','webrip'],remux:['remux','bluray','webdl','webrip']}[chosen.source];
        const keys = sources.map(s => s + '-' + chosen.resolution).filter(key => data.choices.includes(key));
        if (!keys.length) throw new Error('No matching quality. Choose another source or resolution.');
        preview = {name:name.input.value.trim(), settings:{
          qualities:keys.map(key => ({name:key, qualities:[key], allowed:true})),
          language:chosen.language, upgrades_allowed:chosen.upgrades === 'best', upgrade_until:keys[0],
          min_score:0, upgrade_until_score:10000, min_upgrade_score:1
        }};
      } else {
        const wizard = {guide:origin, name:name.input.value.trim(), answers, id:existing?.ID};
        const controls = host.querySelectorAll('button,select');
        controls.forEach(c => c.disabled = true);
        try {
          preview = await api(path, {action:'preview-wizard',wizard});
          if (!host.isConnected) return;
          preview.wizard = {...wizard, preview:preview.preview};
        } finally { controls.forEach(c => c.disabled = false); }
      }
      review();
    })]);
  }
  function review() {
    const fields = [element('h4',name.input.value.trim() + ' · ' + guides[guide.select.value])];
    const actions = [action('Back', ask)];
    if (preview.conflicts?.length) {
      for (const conflict of preview.conflicts) fields.push(element('p',conflict.text,'bad'));
    } else {
      const s = preview.settings;
      if (preview.template) fields.push(element('p','Template · ' + preview.template));
      fields.push(element('p','Best first · ' + s.qualities.filter(q => q.allowed).map(q => q.name).join(' › ')),
        element('p','Spoken language · ' + s.language),
        element('p',s.upgrades_allowed ? 'Upgrade until ' + s.upgrade_until : 'No upgrades'),
        element('p','Minimum score ' + s.min_score + ' · Upgrade until score ' + s.upgrade_until_score + ' · Minimum gain ' + s.min_upgrade_score));
      function details(label, items) {
        if (!items.length) return;
        const box = element('details');
        box.append(element('summary', label + ' · ' + items.length));
        for (const item of items) box.append(element('p',item));
        fields.push(box);
      }
      const subject = x => x.setting || data.formats[x.format_id] || x.format_id || 'Profile';
      details('Changes', (preview.changes || []).map(x => subject(x) + ' · ' + (x.from || '—') + ' → ' + (x.to || '—')));
      details('Format scores', Object.entries(preview.scores || {}).map(([id,value]) => (data.formats[id] || id) + ' · ' + value));
      details('Reasons', (preview.reasons || []).map(x => subject(x) + ' · ' + x.text));
      if (existing) fields.push(element('p','This updates every title using this profile.'));
      actions.push(action(existing ? 'Apply profile changes' : 'Create profile', async () => {
        const buttons = nav.querySelectorAll('button');
        buttons.forEach(b => b.disabled = true);
        try {
          const result = await api(path,preview.wizard ? {action:'save-wizard',wizard:preview.wizard}
            : {action:'create',name:preview.name,settings:s});
          if (result.conflicts?.length) {preview = result; review(); return;}
          await saved(result.id);
        } catch (error) {
          if (error.status !== 409) throw error;
          preview = {conflicts:error.conflicts?.length ? error.conflicts : [{text:error.message}]};
          if (host.isConnected) review();
        } finally { buttons.forEach(b => b.disabled = false); }
      }));
    }
    step(3, 'Review profile', fields, actions);
  }
  start();
}
