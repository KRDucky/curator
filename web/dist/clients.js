'use strict';

$('clients').onclick = async () => {
  openPanel('Download clients');
  const page = element('section',null,'stack');
  $('content').append(page);
  function select(label,options,value) {
    const el = element('select');
    const wrap = element('label',label);
    for (const [key,name] of Object.entries(options)) el.add(new Option(name,key));
    el.value = value;
    wrap.append(el);
    return {label:wrap,input:el};
  }
  async function submit(body) {
    const {report,warnings} = await api('clients',body);
    if (!page.isConnected) return;
    let msg = body.action === 'delete' ? 'Client removed.' : 'Saved.';
    if (report) {
      msg = (body.action === 'create' ? 'Client added. ' : '') + (/^(NZBGet|Weaver) /.test(report.Version) ? 'Connected to ' : 'Connected to version ') + report.Version + '.';
      if (report.Folder) msg += ' Completed folder ' + report.Folder + '.';
      if (report.Missing?.length) msg += ' Add these categories in the client before downloading: ' + report.Missing.join(', ') + '.';
    }
    $('notice').textContent = [msg,...(warnings || [])].join(' ');
    if (body.action !== 'test') await refresh();
  }
  function editor(parent,kind,s,c,draft) {
    const qb = kind === 'qbittorrent';
    const nzb = kind === 'nzbget';
    const name = field('Client name','text');
    name.input.value = c?.Name || draft?.Name || (qb ? 'qBittorrent' : nzb ? 'NZBGet' : 'SABnzbd');
    const url = field('Server URL','url',qb ? 'http://qbittorrent:8080' : nzb ? 'http://nzbget:6789' : 'http://sabnzbd:8080');
    url.input.value = c?.URL || draft?.URL || '';
    const user = field('Username','text');
    user.input.value = c?.Username || draft?.Username || '';
    const secret = field(qb ? 'Password' : nzb ? 'Password or Weaver API key' : 'API key','password',c ? 'Leave blank to keep current' : '');
    const clear = field('Remove saved password','checkbox');
    const priority = field('Priority (1–50)','number');
    priority.input.value = s.priority;
    parent.append(name.label,url.label);
    if (nzb) parent.append(element('p','NZBGet usually listens at http://nzbget:6789. For Weaver, leave the username empty and use an API key with “Control the queue” permission.'));
    if (qb || nzb) parent.append(user.label);
    parent.append(secret.label);
    if (qb && c) parent.append(clear.label);
    parent.append(priority.label,element('h3','Categories'));
    const grid = element('div',null,'mapping');
    const categories = Object.entries(s.categories).map(([key,value]) => {
      const f = field(libraries[key],'text');
      f.input.value = value;
      grid.append(f.label);
      return [key,f.input];
    });
    parent.append(grid);
    const methods = {move_now:qb ? 'Move now and stop seeding' : 'Move',copy:'Copy'};
    if (qb) Object.assign(methods,{move_after_seeding:'Move after seeding',hardlink_now:'Hardlink now'});
    const method = select('Import method',methods,s.import);
    parent.append(method.label);
    const stop = select('Stop seeding after',{either:'Either goal',both:'Both goals',time:'Time only',ratio:'Ratio only'},s.stop_when);
    const ratio = field('Ratio','number');
    ratio.input.step = 'any';
    ratio.input.value = s.ratio || 0;
    const minutes = field('Seed minutes','number');
    minutes.input.value = s.seed_minutes || 0;
    if (qb) parent.append(stop.label,ratio.label,minutes.label);
    const maps = element('section',null,'stack');
    function mapping(m = {}) {
      const row = element('div',null,'mapping');
      const from = field('Client folder','text','/downloads');
      const to = localPath(field('Curator folder','text','/data/downloads'));
      from.input.value = m.remote || '';
      to.input.value = m.local || '';
      const buttons = element('div',null,'stack');
      buttons.append(action('Use same path',() => {
        const path = from.input.value.trim();
        if (!path.startsWith('/') || path === '/') {
          from.input.focus();
          throw new Error('Enter a dedicated absolute client folder such as /data/downloads.');
        }
        to.input.value = path;
        to.input.focus();
        $('notice').textContent = 'Check that Curator can see this download folder.';
      }),action('Remove mapping',() => row.remove()));
      row.append(from.label,to.label,buttons);
      maps.append(row);
    }
    for (const m of s.mappings || []) mapping(m);
    if (!maps.children.length) mapping();
    parent.append(element('h3','Path mappings'),element('p','Map a dedicated download folder before sending releases. Use the same path if both apps see it there. Leave library folders outside this mapping.'),maps,action('Add mapping',() => mapping()));
    const send = op => {
      if (clear.input.checked && secret.input.value) throw new Error('Choose a new password or remove the old one.');
      const settings = {priority:Number(priority.input.value),import:method.input.value,
        categories:Object.fromEntries(categories.map(([key,input]) => [key,input.value])),
        mappings:[...maps.children].map(row => {
          const [remote,local] = [...row.querySelectorAll('input')].map(el => el.value.trim());
          if (!remote && !local) return null;
          if (!remote || !local) throw new Error('Complete both sides of each mapping or remove the row.');
          return {remote,local};
        }).filter(Boolean)};
      if (op !== 'test' && !settings.mappings.length) throw new Error('Add a download folder mapping first. Use Test connection to check the client without saving.');
      if (qb) Object.assign(settings,{stop_when:stop.input.value,ratio:Number(ratio.input.value),seed_minutes:Number(minutes.input.value)});
      return submit({action:op,kind,id:c?.ID,name:name.input.value.trim(),url:url.input.value.trim(),
        username:user.input.value,password:secret.input.value,clearPassword:clear.input.checked,settings});
    };
    if (c) parent.append(action('Save changes',() => send('update')));
    else parent.append(action('Test connection',() => send('test')),action('Test and add',() => send('create')));
  }
  async function refresh() {
    const data = await api('clients');
    page.replaceChildren();
    for (const c of data.clients) {
      const box = element('details');
      const fields = element('div',null,'stack');
      box.append(element('summary',c.Name + ' · ' + c.Status.replaceAll('_',' ') + (c.Settings.mappings?.length ? '' : ' · Add a folder mapping')),fields);
      if (c.Reason) fields.append(element('p',c.Reason));
      const send = op => submit({action:op,id:c.ID});
      const paused = c.Status === 'paused';
      fields.append(action('Test saved connection',() => send('check')),action(paused ? 'Resume' : 'Pause',() => send(paused ? 'resume' : 'pause')));
      if (c.Settings.mappings?.length) fields.append(mountTest(c));
      editor(fields,c.Kind,c.Settings,c);
      fields.append(action('Remove client',() => {
        if (confirm('Remove ' + c.Name + ' from Curator?')) return send('delete');
      }));
      page.append(box);
    }
    const kinds = {sabnzbd:'SABnzbd',qbittorrent:'qBittorrent'};
    if (data.defaults.nzbget) kinds.nzbget = 'NZBGet or Weaver';
    const kind = select('New client',kinds,'sabnzbd');
    const fields = element('div',null,'stack');
    kind.input.onchange = () => {
      fields.replaceChildren();
      editor(fields,kind.input.value,data.defaults[kind.input.value]);
    };
    kind.input.onchange();
    const lookup = element('details');
    const source = select('Copy settings from',{sonarr:'Sonarr',radarr:'Radarr'},'sonarr');
    const url = field('Manager URL','url');
    const key = field('Manager API key','password');
    const found = element('div',null,'stack');
    let revision = 0;
    function sameAddress(a,b) {
      try {
        const normalized = value => new URL(value).href.replace(/\/+$/, '');
        return normalized(a) === normalized(b);
      } catch { return a === b; }
    }
    const read = action('Find clients',async () => {
      const requested = ++revision;
      found.replaceChildren();
      const request = {action:'drafts',source:{app:source.input.value,url:url.input.value.trim()},key:key.input.value};
      key.input.value = '';
      const {drafts} = await api('clients',request);
      if (requested !== revision || !found.isConnected) return;
      if (!drafts?.length) found.append(element('p','No supported clients found.'));
      for (const draft of drafts || []) {
        const duplicate = (data.clients || []).find(c => c.Kind === draft.Kind && sameAddress(c.URL,draft.URL));
        const row = element('div',null,'line');
        row.append(element('b',draft.Name+(draft.Enabled ? '' : ' · Disabled at source')),element('p',draft.URL),
          element('p',libraries[draft.Library]+' · '+(draft.Category || 'Default category')));
        if (duplicate) row.append(element('p','Already configured as '+duplicate.Name+'. Review its categories above.'));
        else row.append(action('Fill new client',() => {
          kind.input.value = draft.Kind;
          const settings = structuredClone(data.defaults[draft.Kind]);
          if (draft.Category) settings.categories[draft.Library] = draft.Category;
          fields.replaceChildren(element('p','Verify the server address and categories before entering credentials. Pause the old manager before sharing a category.'));
          editor(fields,draft.Kind,settings,null,draft);
          fields.scrollIntoView({block:'start'});
        }));
        found.append(row);
      }
    });
    source.input.onchange = url.input.oninput = () => { revision++; key.input.value = ''; found.replaceChildren(); };
    key.input.oninput = () => { revision++; found.replaceChildren(); };
    lookup.append(element('summary','Copy client settings from Sonarr or Radarr'),element('p','Preview supported client settings. Enter client credentials separately. Nothing is saved until Test and add succeeds.'),source.label,url.label,key.label,read,found);
    page.append(lookup,kind.label,fields);
  }
  try { await refresh(); } catch (e) { $('notice').textContent = e.message; }
};

function mountTest(client) {
  const panel = element('details');
  const paths = element('select');
  const media = element('select');
  const from = element('label','Saved download mapping');
  const to = element('label','Media root');
  from.append(paths);
  to.append(media);
  for (const m of client.Settings.mappings) paths.add(new Option(m.remote+' → '+m.local,m.local));
  const output = element('section',null,'stack');
  const button = action('Test mounts',async () => {
    if (!media.value) return;
    if (!confirm('Create and remove temporary test files in '+paths.value+' and '+media.selectedOptions[0].text+' to check write access and hardlinks?')) return;
    output.replaceChildren(element('p','Testing mounts…'));
    try {
      const data = await api('mount-check',{client:client.ID,local:paths.value,root:media.value});
      output.replaceChildren();
      for (const dir of [data.Download,data.Media]) {
        output.append(element('code',dir.Path),element('p',(dir.Volume || 'Unknown volume')+
          (dir.TotalBytes ? ' · '+(dir.FreeBytes/1073741824).toFixed(1)+' GiB free' : '')+
          (dir.Writable ? ' · Writable' : '')));
        for (const problem of dir.Problems || []) output.append(element('p',problem,'bad'));
      }
      output.append(element('p',data.Hardlinks ? 'Hardlinks work between these folders.' : data.Reason,data.Hardlinks ? 'good' : 'bad'));
    } catch (e) { output.replaceChildren(element('p',e.message,'bad')); }
  });
  button.disabled = true;
  panel.append(element('summary','Check storage and hardlinks'),from,to,button,output);
  panel.ontoggle = async () => {
    if (!panel.open || media.options.length) return;
    try {
      const {roots} = await api('manage');
      for (const root of roots || []) media.add(new Option(root.Path,root.ID));
      button.disabled = !media.options.length;
      if (button.disabled) output.replaceChildren(element('p','Add a media folder under Import library first.'));
    } catch (e) { output.replaceChildren(element('p',e.message,'bad')); }
  };
  return panel;
}
