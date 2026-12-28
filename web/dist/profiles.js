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
      page.append(editLabel,panel);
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
        const language = field('Language key','text','original');
        language.input.value = settings.language;
        panel.append(language.label,element('p','Use original, any or a language key. Updating a profile affects all titles using it.'),action(row ? 'Save profile' : 'Create profile',async () => {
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
          settings.language = language.input.value.trim();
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
