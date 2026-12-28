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
      msg = (body.action === 'create' ? 'Client added. ' : '') + 'Connected to version ' + report.Version + '.';
      if (report.Folder) msg += ' Completed folder ' + report.Folder + '.';
      if (report.Missing?.length) msg += ' Add these categories in SABnzbd before downloading: ' + report.Missing.join(', ') + '.';
    }
    $('notice').textContent = [msg,...(warnings || [])].join(' ');
    if (body.action !== 'test') await refresh();
  }
  function editor(parent,kind,s,c) {
    const qb = kind === 'qbittorrent';
    const name = field('Client name','text');
    name.input.value = c?.Name || (qb ? 'qBittorrent' : 'SABnzbd');
    const url = field('Server URL','url',qb ? 'http://qbittorrent:8080' : 'http://sabnzbd:8080');
    url.input.value = c?.URL || '';
    const user = field('Username','text');
    user.input.value = c?.Username || '';
    const secret = field(qb ? 'Password' : 'API key','password',c ? 'Leave blank to keep current' : '');
    const clear = field('Remove saved password','checkbox');
    const priority = field('Priority (1–50)','number');
    priority.input.value = s.priority;
    parent.append(name.label,url.label);
    if (qb) parent.append(user.label);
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
      const to = field('Curator folder','text','/data/downloads');
      from.input.value = m.remote || '';
      to.input.value = m.local || '';
      row.append(from.label,to.label,action('Remove mapping',() => row.remove()));
      maps.append(row);
    }
    for (const m of s.mappings || []) mapping(m);
    parent.append(element('h3','Path mappings'),element('p','Only needed when the same folder has different paths in each container.'),maps,action('Add mapping',() => mapping()));
    const send = op => {
      if (clear.input.checked && secret.input.value) throw new Error('Choose a new password or remove the old one.');
      const settings = {priority:Number(priority.input.value),import:method.input.value,
        categories:Object.fromEntries(categories.map(([key,input]) => [key,input.value])),
        mappings:[...maps.children].map(row => {
          const [remote,local] = [...row.querySelectorAll('input')].map(el => el.value.trim());
          return {remote,local};
        })};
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
      box.append(element('summary',c.Name + ' · ' + c.Status.replaceAll('_',' ')),fields);
      if (c.Reason) fields.append(element('p',c.Reason));
      const send = op => submit({action:op,id:c.ID});
      const paused = c.Status === 'paused';
      fields.append(action('Test saved connection',() => send('check')),action(paused ? 'Resume' : 'Pause',() => send(paused ? 'resume' : 'pause')));
      editor(fields,c.Kind,c.Settings,c);
      fields.append(action('Remove client',() => {
        if (confirm('Remove ' + c.Name + ' from Curator?')) return send('delete');
      }));
      page.append(box);
    }
    const kind = select('New client',{sabnzbd:'SABnzbd',qbittorrent:'qBittorrent'},'sabnzbd');
    const fields = element('div',null,'stack');
    kind.input.onchange = () => {
      fields.replaceChildren();
      editor(fields,kind.input.value,data.defaults[kind.input.value]);
    };
    kind.input.onchange();
    page.append(kind.label,fields);
  }
  try { await refresh(); } catch (e) { $('notice').textContent = e.message; }
};
