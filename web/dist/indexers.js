'use strict';

function feedSettings(parent, settings, torrent) {
  const grid = element('div',null,'mapping');
  parent.append(grid);
  function check(name, enabled) {
    const f = field(name,'checkbox');
    f.input.checked = enabled;
    grid.append(f.label);
    return f.input;
  }
  const libs = Object.keys(libraries).filter(Boolean).map(k => [k,check(libraries[k],settings.libraries.includes(k))]);
  const flags = Object.entries({rss:'RSS',automatic:'Automatic',interactive:'Interactive'})
    .map(([k,name]) => [k,check(name,settings[k])]);
  const labels = {priority:'Priority (1–50)',request_limit:'Requests per day',grab_limit:'Grabs per day'};
  if (torrent) Object.assign(labels,{min_seeders:'Minimum seeders',seed_ratio:'Seed ratio',seed_minutes:'Seed minutes'});
  const numbers = Object.entries(labels).map(([k,name]) => {
    const f = field(name,'number');
    f.input.min = k === 'priority' ? 1 : 0;
    if (k === 'priority') f.input.max = 50;
    if (k === 'seed_ratio') f.input.step = 'any';
    f.input.value = settings[k] || 0;
    grid.append(f.label);
    return [k,f.input];
  });
  const cats = field('Category IDs','text','Library defaults');
  cats.input.value = (settings.categories || []).join(', ');
  parent.append(cats.label,element('p','Separate categories with commas. Zero leaves a limit unset.'));
  return () => {
    const s = {libraries:libs.filter(([,el]) => el.checked).map(([k]) => k)};
    for (const [k,el] of flags) s[k] = el.checked;
    for (const [k,el] of numbers) {
      if (!el.reportValidity()) throw new Error('Check the limits.');
      s[k] = Number(el.value);
    }
    if (cats.input.value.trim()) s.categories = cats.input.value.split(',').map(Number);
    if (s.categories?.some(n => !Number.isSafeInteger(n) || n < 1)) throw new Error('Enter positive category IDs.');
    return s;
  };
}

$('indexers').onclick = async () => {
  openPanel('Indexers');
  const page = element('div',null,'stack');
  $('content').append(page);
  async function save(body) {
    const result = await api('indexers',body);
    $('notice').textContent = result.message;
    if (body.action !== 'test') await refresh();
  }
  async function refresh() {
    const data = await api('indexers');
    const kind = element('select');
    kind.setAttribute('aria-label','Connection type');
    for (const [id,name] of Object.entries({usenet:'Newznab',torrent:'Torznab',jackett:'Jackett',nzbhydra2:'NZBHydra2'})) kind.add(new Option(name,id));
    const name = field('Feed name','text');
    const url = field('Endpoint URL','url','https://indexer.example/api');
    const key = field('API key','password');
    const buttons = element('div',null,'bar');
    function change() {
      const manager = ['jackett','nzbhydra2'].includes(kind.value);
      name.label.hidden = manager;
      url.input.placeholder = manager ? 'http://manager:9117' : 'https://indexer.example/api';
      const submit = op => save({action:op,name:name.input.value.trim(),url:url.input.value.trim(),
        key:key.input.value,manager:manager ? kind.value : '',protocol:manager ? '' : kind.value,settings:data.defaults});
      buttons.replaceChildren();
      if (!manager) buttons.append(action('Test connection',() => submit('test')));
      buttons.append(action(manager ? 'Save and sync' : 'Test and add',async () => {
        try { await submit(manager ? 'manager' : 'create'); }
        catch (e) { if (e.message.startsWith('Manager saved')) await refresh(); throw e; }
      }));
    }
    kind.onchange = change;
    change();
    page.replaceChildren(kind,name.label,url.label,key.label,buttons);
    await prowlarrPanel(page);
    for (const m of data.managers || []) {
      const key = field('Replacement key','password','Keep current key');
      page.append(element('h3',m.Name+' · '+m.Host),key.label);
      if (m.Reason) page.append(element('p',m.Reason));
      page.append(action('Sync now',() => save({action:'sync',id:m.ID,key:key.input.value})),
        action('Disconnect',() => {
          if (confirm('Remove this manager and all its feeds and settings?')) return save({action:'disconnect',id:m.ID});
        }));
    }
    for (const f of data.feeds) {
      const box = element('details',null,'stack');
      box.append(element('summary',f.Name+' · '+f.Status.replaceAll('_',' ')),
        element('p',f.Protocol+' · '+f.Requests+' requests · '+f.Grabs+' grabs'));
      if (f.Reason) box.append(element('p',f.Reason));
      const send = op => save({action:op,id:f.ID});
      const paused = f.Status === 'paused';
      if (f.Status !== 'gone') box.append(action(paused ? 'Resume' : 'Pause',() => send(paused ? 'resume' : 'pause')));
      if (f.Status === 'duplicate') box.append(action('Prefer this copy',() => send('prefer')));
      if (['bad_key','backing_off','limit_hit'].includes(f.Status)) box.append(action('Retry now',() => send('retry')));
      const read = feedSettings(box,f.Settings,f.Protocol === 'torrent');
      const replacement = field('Replacement key','password','Keep current key');
      if (f.Prowlarr) box.append(element('p','Managed by Prowlarr ('+f.Prowlarr+'). Sync may overwrite settings. Pauses and daily limits are kept.'));
      if (!f.Synced && !f.Prowlarr) box.append(replacement.label);
      box.append(action('Save settings',() => save({action:'update',id:f.ID,settings:read(),key:replacement.input.value})));
      if (!f.Synced || f.Status === 'gone') box.append(action('Remove feed',() => {
        if (confirm('Remove '+f.Name+' and its settings?')) return send('delete');
      }));
      page.append(box);
    }
  }
  try { await refresh(); } catch (e) { $('notice').textContent = e.message; }
};

async function prowlarrPanel(container) {
  const data = await api('prowlarr');
  const panel = element('details');
  const fields = element('div',null,'stack');
  panel.append(element('summary','Prowlarr sync' + (data.base ? ' · Enabled' : '')),fields);
  const server = field('Prowlarr server URL','url','http://prowlarr:9696');
  server.input.value = data.base;
  const note = element('p','Use the same Prowlarr URL in both apps. In Prowlarr, add Sonarr and Radarr with Full Sync. Point them at the Curator addresses below, adjusting the host for your network.');
  const result = element('div',null,'stack');
  const connect = action(data.base ? 'Replace sync key' : 'Create sync key',async button => {
    if (!server.input.value || !server.input.reportValidity()) throw new Error('Enter the Prowlarr server address.');
    if (data.base && !confirm('Replace the key? Both applications will need the new one.')) return;
    const saved = await api('prowlarr',{base:server.input.value.trim()});
    data.base = server.input.value;
    const key = field('Curator sync key','text');
    key.input.readOnly = true;
    key.input.value = saved.key;
    key.input.onclick = () => key.input.select();
    result.replaceChildren(key.label,element('p','Copy this key now. It is shown only once. Use it for both applications.'));
    const callback = field('Curator URL reachable from Prowlarr','url');
    callback.input.value = location.origin;
    const apiKey = field('Prowlarr API key','password');
    apiKey.input.autocomplete = 'off';
    const register = action('Register both apps',async () => {
      if (!apiKey.input.value || !callback.input.value) throw new Error('Enter both the Curator URL and Prowlarr API key.');
      const credentials = {callback:callback.input.value.trim(),apiKey:apiKey.input.value.trim(),token:saved.key};
      apiKey.input.value = '';
      await api('prowlarr',credentials);
      result.replaceChildren(element('p','Both applications saved. Check Indexers after Prowlarr syncs.'));
    });
    result.append(element('p','Or let Curator create both Full Sync apps. Existing Curator apps at these addresses keep their sync settings. The Prowlarr key is used once for registration. Synced feeds store their own encrypted credentials.'),callback.label,apiKey.label,register);
    button.textContent = 'Replace sync key';
    revoke.hidden = false;
    panel.querySelector('summary').textContent = 'Prowlarr sync · Enabled';
  });
  const revoke = action('Revoke sync key',async () => {
    if (!confirm('Stop Prowlarr sync? Existing feeds will remain configured.')) return;
    await api('prowlarr',{revoke:true});
    result.replaceChildren();
    data.base = '';
    revoke.hidden = true;
    connect.textContent = 'Create sync key';
    panel.querySelector('summary').textContent = 'Prowlarr sync';
  });
  revoke.hidden = !data.base;
  fields.append(note,element('code',location.origin+'/sonarr'),element('code',location.origin+'/radarr'),server.label,connect,result,revoke);
  container.prepend(panel);
}
