'use strict';
async function connectionsPage() {
  openPanel('Connections & notifications');
  const box = element('div', null, 'stack');
  $('content').append(box);
  const list = element('section');
  const types = {
    jellyfin: 'Jellyfin',
    plex: 'Plex',
    emby: 'Emby',
    kodi: 'Kodi',
    webhook: 'Webhook (including Notifiarr)',
    discord: 'Discord',
    ntfy: 'ntfy'
  };
  const type = choice('Service', types, 'jellyfin');
  const shelf = libraryPicker();
  const name = field('Connection name', 'text');
  const dynamic = element('section', null, 'stack');
  const enabled = field('Enable after saving', 'checkbox');
  const status = element('p');
  status.setAttribute('role', 'status');
  const form = element('details');
  form.append(
    element('summary', 'Add connection'),
    name.label,
    type.label,
    shelf.label,
    dynamic,
    enabled.label
  );
  box.append(action('All settings', settingsHome), list, form, status);
  let fields;
  function configure() {
    const kind = type.select.value;
    const media = ['jellyfin', 'emby', 'plex', 'kodi'].includes(kind);
    dynamic.replaceChildren();
    fields = {};
    function add(id, control) {
      fields[id] = control.input;
      dynamic.append(control.label);
    }
    add(
      'URL',
      field(
        media ? 'Server URL' : kind === 'ntfy' ? 'Topic URL' : 'Webhook URL',
        media ? 'url' : 'password',
        'https://'
      )
    );
    if (kind === 'kodi') add('Username', field('Username', 'text'));
    if (kind !== 'discord')
      add(
        'Credential',
        field(kind === 'kodi' ? 'Password' : media ? 'Server token' : 'Bearer token (optional)', 'password')
      );
    if (kind === 'plex') add('Section', field('Plex section ID', 'number'));
    if (media) {
      add('Local', localPath(field('Library root inside Curator', 'text', '/data/movies')));
      add('Remote', field('Same folder on ' + types[kind] + ' (POSIX path)', 'text', '/movies'));
      dynamic.append(
        element(
          'p',
          'Refresh only matching title folders after download imports. Use absolute paths as each server sees them.'
        )
      );
    } else
      dynamic.append(
        element(
          'p',
          'Testing sends a message. Enabled connections receive download import notifications for this library.'
        )
      );
  }
  type.select.onchange = configure;
  configure();
  function show(rows) {
    list.replaceChildren();
    if (!rows.length) list.append(element('p', 'No connections yet.'));
    for (const c of rows) {
      const item = element('div', null, 'line');
      item.append(
        element('b', c.Name),
        element('p', [types[c.Kind], libraries[c.Library], c.Enabled ? 'Enabled' : 'Disabled'].join(' · ')),
        element('small', c.Health + (c.CheckedAt ? ' · ' + displayDate(c.CheckedAt, true) : ''))
      );
      const buttons = element('div', null, 'bar');
      async function update(verb) {
        if (verb === 'remove' && !confirm('Remove ' + c.Name + ' and its saved credentials?')) return;
        status.textContent = verb === 'test' ? 'Testing…' : 'Saving…';
        try {
          show((await api('connections', { action: verb, id: c.ID, enabled: !c.Enabled })).connections);
          status.textContent = verb === 'test' ? 'Test succeeded.' : 'Saved.';
        } catch (e) {
          status.textContent = e.message;
          try {
            show((await api('connections')).connections);
          } catch (refreshError) {
            status.textContent += ' Could not reload connections. ' + refreshError.message;
          }
        }
      }
      buttons.append(
        action('Test connection', () => update('test')),
        action(c.Enabled ? 'Disable' : 'Enable', () => update('toggle')),
        action('Remove', () => update('remove'))
      );
      item.append(buttons);
      list.append(item);
    }
  }
  form.append(
    action('Save connection', async () => {
      const destination = {
        name: name.input.value,
        kind: type.select.value,
        library: shelf.select.value,
        enabled: enabled.input.checked
      };
      for (const [key, input] of Object.entries(fields)) destination[key] = input.value;
      const result = await api('connections', { action: 'create', destination });
      configure();
      enabled.input.checked = false;
      name.input.value = '';
      form.open = false;
      status.textContent = 'Saved. Test the connection before enabling automatic delivery.';
      show(result.connections);
    })
  );
  show((await api('connections')).connections);
}
