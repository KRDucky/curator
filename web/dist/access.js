'use strict';
async function apiAccess() {
  openPanel('API access');
  const box = element('div', null, 'stack');
  box.append(action('All settings', settingsHome));
  $('content').append(box);
  const name = field('Service name', 'text', 'e.g. Bazarr');
  name.input.maxLength = 80;
  const scope = choice(
    'Read access',
    { sonarr: 'TV & Anime', radarr: 'Movies & Anime Movies', both: 'All libraries' },
    'sonarr'
  );
  const requests = field('Allow adding new titles under configured roots', 'checkbox');
  const warning = element(
    'p',
    'Request keys also allow Seerr’s apikey URL parameter. Connect directly over a trusted network or HTTPS and redact query strings in proxy logs.',
    'warning'
  );
  warning.hidden = true;
  requests.input.onchange = () => {
    warning.hidden = !requests.input.checked;
  };
  const reveal = element('section');
  const list = element('fieldset');
  const log = element('details');
  async function refresh() {
    const { keys, events } = await api('access');
    list.replaceChildren(element('legend', 'Service keys'));
    for (const key of keys) {
      const row = element('div', null, 'bar line');
      row.append(
        element('b', key.Name),
        element(
          'small',
          key.Scope + ' · ' + (key.Active ? (key.Requests ? 'Read & add' : 'Read only') : 'Revoked')
        )
      );
      if (key.Active)
        for (const verb of ['Rotate', 'Revoke']) {
          row.append(
            action(verb, async () => {
              if (
                confirm(
                  verb + ' the key for ' + key.Name + '? Its current key will stop working immediately.'
                )
              )
                await change({ action: verb.toLowerCase(), id: key.ID });
            })
          );
        }
      list.append(row);
    }
    if (!keys.length) list.append(element('p', 'No service keys yet.'));
    log.replaceChildren(element('summary', 'Access log · Latest 100 events in 7 days'));
    for (const event of events) {
      const parts = [displayDate(event.At, true), event.Name, event.Event, event.Status];
      if (event.Status === 401) parts.push(event.Attempts + (event.Attempts === 1 ? ' attempt' : ' attempts') + ' during the displayed minute');
      log.append(element('p', parts.join(' · '), 'line'));
    }
  }
  let saving = false;
  async function change(body) {
    if (saving) throw new Error('A key change is in progress. Wait for it to finish and try again.');
    saving = true;
    create.disabled = list.disabled = true;
    box.setAttribute('aria-busy', 'true');
    try {
      const { key } = await api('access', body);
      reveal.replaceChildren();
      if (key) {
        const token = field('Copy this key now. It will only be shown once.', 'text');
        token.input.readOnly = true;
        token.input.value = key;
        reveal.append(
          token.label,
          action('Copy key', async () => {
            token.input.select();
            if (!navigator.clipboard) throw new Error('Key selected. Use your device’s Copy command.');
            await navigator.clipboard.writeText(key);
            $('notice').textContent = 'Key copied.';
          }),
          action('Hide key', () => reveal.replaceChildren())
        );
        token.input.select();
      }
      if (body.action === 'create' && name.input.value === body.name && requests.input.checked === body.requests) {
        name.input.value = '';
        requests.input.checked = false;
        warning.hidden = true;
      }
      try {
        await refresh();
      } catch {
        $('notice').textContent = 'Key change saved. The list could not reload. Do not repeat the change.';
        list.replaceChildren(action('Reload service keys', async () => {
          create.disabled = true;
          try {
            await refresh();
          } finally {
            create.disabled = false;
          }
        }));
      }
    } finally {
      create.disabled = list.disabled = false;
      box.removeAttribute('aria-busy');
      saving = false;
    }
  }
  const instructions = element('details');
  instructions.append(
    element('summary', 'Connect a service'),
    element(
      'p',
      'Select Sonarr for TV or Radarr for movies. Use the address reachable from the service. Include the base path and send the key in X-Api-Key.'
    ),
    element('code', location.origin + '/sonarr'),
    element('code', location.origin + '/radarr'),
    element(
      'p',
      'Read-only v3 endpoints include system/status, rootfolder, qualityprofile, series, movie, episode and file listings. For Jellyseerr or Overseerr enable adding titles, choose an existing root and turn off immediate searches. Only new requests by provider ID are supported. Changes to existing titles and subtitle updates are unavailable. Prowlarr sync uses a separate key in Indexers.'
    )
  );
  instructions.open = true;
  const create = action('Create key', () =>
      change({
        action: 'create',
        name: name.input.value,
        scope: scope.select.value,
        requests: requests.input.checked
      })
    );
  box.append(
    instructions,
    name.label,
    scope.label,
    requests.label,
    warning,
    create,
    reveal,
    list,
    log
  );
  create.disabled = true;
  try {
    await refresh();
  } finally {
    create.disabled = false;
  }
}
