'use strict';

let display = {},
  features = {};
async function loadDisplay() {
  const [prefs, available] = await Promise.allSettled([api('preferences'), api('features')]);
  features = available.status === 'fulfilled' ? available.value : {};
  $('manual').hidden = !features['manual-import'];
  display = prefs.status === 'fulfilled' ? prefs.value.display : {};
  library = display.Library || '';
  return prefs.status === 'rejected' || available.status === 'rejected';
}

function browserZone(zone) {
  if (!zone) return undefined;
  try {
    return new Intl.DateTimeFormat(undefined, { timeZone: zone }).resolvedOptions().timeZone;
  } catch {
    return undefined;
  }
}
function displayDate(value, withTime = false, zone = display.Zone, full = false) {
  const date = new Date(value);
  const locale = { iso: 'sv-SE', day: 'en-GB', month: 'en-US' }[display.Date];
  const timeZone = browserZone(zone);
  const day = date.toLocaleDateString(undefined, { timeZone, dateStyle: full ? 'full' : 'short' });
  const numeric = locale
    ? date.toLocaleDateString(locale, { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' })
    : day;
  return numeric + (withTime ? ' · ' + displayClock(date, timeZone) : '');
}
function displayClock(date, zone = display.Zone) {
  return date.toLocaleTimeString(undefined, {
    timeZone: browserZone(zone),
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: display.Clock24 ? 'h23' : 'h12'
  });
}
function choice(name, options, current) {
  const label = element('label', name);
  const select = element('select');
  for (const [value, text] of Object.entries(options)) select.add(new Option(text, value));
  select.value = current;
  label.append(select);
  return { label, select };
}
document.getElementById('librarySettings').onclick = () => {
  openPanel('Library settings');
  const panel = element('section', null, 'stack');
  panel.append(element('h3', libraries[library] || 'Libraries'),
    action('Metadata providers', () => preferencesPage('Metadata providers')),
    action('Files & folders', () => preferencesPage('Files & folders')),
    action('Quality profiles', () => $('profiles').click()));
  $('content').append(panel);
};

async function preferencesPage(section) {
  openPanel(section);
  const box = element('div', null, 'stack');
  box.append(action('All settings', settingsHome));
  $('content').append(box);
  const data = await api('preferences');
  if (!box.isConnected) return;
  const note = (text) => box.append(element('p', text));
  const setting = (name, text) => box.append(element('code', name), element('p', text));
  if (section === 'General') {
    const p = data.display;
    const zones = new Set(['UTC', ...(Intl.supportedValuesOf?.('timeZone') || []), p.Zone]);
    zones.delete('');
    const zone = choice(
      'Time zone',
      { '': 'Browser time', ...Object.fromEntries(Array.from(zones, (z) => [z, z])) },
      p.Zone
    );
    const date = choice(
      'Date format',
      { '': 'Browser format', iso: 'YYYY-MM-DD', day: 'DD/MM/YYYY', month: 'MM/DD/YYYY' },
      p.Date
    );
    const shelf = choice('Opening shelf', libraries, p.Library);
    const clock = field('Use a 24-hour clock (off uses 12-hour time)', 'checkbox');
    clock.input.checked = p.Clock24;
    note('Display settings save automatically for everyone using this Curator server.');
    for (const [key, input] of Object.entries({
      Zone: zone.select,
      Date: date.select,
      Clock24: clock.input,
      Library: shelf.select
    })) {
      input.onchange = async () => {
        const checked = input.type === 'checkbox';
        const value = checked ? input.checked : input.value;
        input.disabled = true;
        try {
          const result = await api('preferences', { display: { [key]: value } });
          display[key] = result.display[key];
          if (box.isConnected) $('notice').textContent = 'Saved · ' + displayDate(Date.now(), true);
        } catch (e) {
          if (checked) input.checked = display[key];
          else input.value = display[key];
          if (box.isConnected) $('notice').textContent = e.message;
        } finally {
          input.disabled = false;
        }
      };
    }
    box.append(zone.label, date.label, clock.label, shelf.label, element('h3', 'Container settings'));
    note('Change these in the deployment and recreate the container.');
    setting(
      'CURATOR_LOG_FORMAT',
      'Logs go to stdout. Current format is ' + data.log + '. Choose text or json.'
    );
    setting('CURATOR_PORT · CURATOR_BIND', 'Listening port and address inside the container.');
    setting('CURATOR_CONFIG_DIR', 'Persistent configuration and encryption key.');
  } else if (section === 'Files & folders') {
    box.append(action('Root folders', () => $('roots').click()));
    setting('CURATOR_BROWSE_ROOTS', 'Allowed container mounts · ' + (data.roots.join(' · ') || 'None'));
    note('Separate mount paths with a colon and recreate the container after changes.');
    setting('PUID · PGID · UMASK', 'Container user, group and permissions for new files.');
    libraryPreferences(box, false);
  } else if (section === 'Metadata providers') {
    box.append(action('Provider keys', () => $('providers').click()));
    libraryPreferences(box, true);
    anidbSettings(box);
  } else if (section === 'Custom formats & guides') {
    const guide = choice('Default guide', { trash: 'TRaSH-Guides', dictionarry: 'Dictionarry' }, data.guide);
    note('Changing the default leaves existing profile scores intact.');
    guide.select.onchange = async () => {
      guide.select.disabled = true;
      try {
        const result = await api('preferences', { guide: guide.select.value });
        data.guide = result.guide;
        if (box.isConnected) $('notice').textContent = 'Guide saved.';
      } catch (e) {
        guide.select.value = data.guide;
        if (box.isConnected) $('notice').textContent = e.message;
      } finally {
        guide.select.disabled = false;
      }
    };
    box.append(
      guide.label,
      action('Edit format scores in a profile', () => $('profiles').click())
    );
  } else if (section === 'Users & security') {
    note(
      'Signed in as ' + $('username').textContent + '. This installation uses a local administrator account.'
    );
    box.append(action('Sign out', () => $('logout').click()));
    note('Planned · Additional accounts and identity providers.');
  } else if (section === 'Remote access') {
    setting(
      'CURATOR_TRUSTED_PROXIES',
      data.proxyCount +
        ' trusted proxy addresses or networks. Configure only the reverse proxy that terminates HTTPS. Recreate the container after changes.'
    );
    note('Planned · Built-in tailnet access.');
  }
}

function settingsHome() {
  openPanel('Settings');
  const filter = field('Find a setting', 'search');
  const groups = element('div', null, 'settings-grid');
  const result = element('p');
  result.setAttribute('role', 'status');
  $('content').append(filter.label, groups, result);
  const open = (id) => () => $(id).click();
  const areas = [
    [
      'Curator',
      [
        ['General', preferencesPage],
        ['Users & security', preferencesPage],
        ['Remote access', preferencesPage],
        ['API access', window.apiAccess]
      ]
    ],
    [
      'Library',
      [
        ['Files & folders', preferencesPage],
        ['Naming', features.naming && namingPage],
        ['Categories & tags'],
        ['Metadata providers', preferencesPage]
      ]
    ],
    [
      'Releases',
      [
        ['Quality profiles', open('profiles')],
        ['Custom formats & guides', preferencesPage],
        ['Indexers', open('indexers')],
        ['Download clients', open('clients')]
      ]
    ],
    [
      'Automation',
      [['Import lists'], ['External processing'], ['Connections & notifications', window.connectionsPage]]
    ]
  ];
  function draw() {
    groups.replaceChildren();
    for (const [name, items] of areas) {
      const area = element('section', null, 'settings-area');
      area.append(element('h3', name));
      for (const [label, fn] of items) {
        if (!(name + ' ' + label).toLowerCase().includes(filter.input.value.trim().toLowerCase())) continue;
        const row = fn ? action(label, () => fn(label)) : element('p', label);
        row.append(element('span', fn ? '›' : 'Planned'));
        area.append(row);
      }
      if (area.childElementCount > 1) groups.append(area);
    }
    result.textContent = groups.children.length ? '' : 'No settings found.';
  }
  filter.input.oninput = draw;
  draw();
  filter.input.focus();
}
document.addEventListener('DOMContentLoaded', () => {
  $('settingsHome').onclick = settingsHome;
});

function libraryPreferences(box, providers) {
  const picker = libraryPicker();
  const body = element('div', null, 'stack');
  box.append(element('h3', providers ? 'Provider order' : 'Local NFO files'), picker.label, body);
  let revision = 0;
  async function show() {
    const token = ++revision;
    const path = 'library-preferences?library=' + picker.select.value;
    body.replaceChildren(element('p', 'Loading…'));
    try {
      const data = await api(path);
      if (token !== revision || !box.isConnected) return;
      body.replaceChildren();
      if (providers) {
        body.append(
          element(
            'p',
            'Used for new titles. Existing titles keep their selected source. Episodes come from TVDB or TMDB, or from AniDB for anime added from AniList.'
          )
        );
        const inputs = data.available.map((p, i) => {
          const values = {
            '': 'Skip',
            ...Object.fromEntries(
              data.available.map((id) => [id, id === 'anilist' ? 'AniList' : id.toUpperCase()])
            )
          };
          const control = choice(i ? 'Fallback ' + i : 'First choice', values, data.priority[i] || '');
          body.append(control.label);
          return control.select;
        });
        // Choosing an occupied position swaps priorities instead of creating a duplicate.
        for (const input of inputs) {
          input.dataset.previous = input.value;
          input.onchange = () => {
            const duplicate = inputs.find(other => other !== input && input.value && other.value === input.value);
            if (duplicate) duplicate.dataset.previous = duplicate.value = input.dataset.previous;
            input.dataset.previous = input.value;
          };
        }
        body.append(
          action('Save provider order', async () => {
            await api(path, { priority: inputs.map((s) => s.value).filter(Boolean) });
            if (token === revision) {
              await show();
              $('notice').textContent = 'Provider order saved.';
            }
          })
        );
      } else {
        const read = field('Read NFO files', 'checkbox');
        const write = field('Write NFO files automatically', 'checkbox');
        read.input.checked = data.nfo.read;
        write.input.checked = data.nfo.autoWrite;
        const level = choice(
          'Write details',
          { 0: 'Full metadata', 1: 'Identification only' },
          String(data.nfo.detail)
        );
        body.append(
          read.label,
          write.label,
          level.label,
          action('Save NFO settings', async () => {
            if (
              write.input.checked &&
              !data.nfo.autoWrite &&
              !confirm(
                'Enable automatic sidecar writes for ' +
                  libraries[picker.select.value] +
                  '? This needs writable media folders.'
              )
            )
              return;
            await api(path, {
              nfo: {
                read: read.input.checked,
                autoWrite: write.input.checked,
                detail: Number(level.select.value)
              }
            });
            if (token === revision) {
              await show();
              $('notice').textContent = 'NFO settings saved.';
            }
          })
        );
      }
    } catch (e) {
      if (token === revision) body.replaceChildren(element('p', e.message, 'bad'));
    }
  }
  picker.select.onchange = show;
  show();
}

/** AniDB allows few requests, so its queue and pauses are shown here. */
async function anidbSettings(box) {
  const body = element('div', null, 'stack');
  box.append(element('h3', 'AniDB'), body);
  const state = element('div', null, 'stack');
  state.setAttribute('role', 'status');
  const on = field('Use AniDB for anime', 'checkbox');
  const cap = field('Requests a day', 'number');
  cap.input.min = 1;
  cap.input.step = 1;
  const client = field('Your AniDB client (optional)', 'text', 'Curator’s own');
  client.input.maxLength = 32;
  const version = field('Client version', 'number');
  version.input.min = 1;
  version.input.step = 1;
  let saved;
  // What's typed for the client stays until it's saved itself.
  function show(data, withClient) {
    saved = data;
    on.input.checked = data.Enabled;
    cap.input.max = data.MaxCap;
    cap.input.value = data.DailyCap;
    if (withClient) {
      client.input.value = data.Client;
      version.input.value = data.ClientVersion || '';
    }
    const lines = [data.Used + ' of ' + data.DailyCap + ' requests used in the last 24 hours',
      data.Waiting + (data.Waiting === 1 ? ' title' : ' titles') + ' waiting',
      data.Titles
        ? 'Title list from ' + displayDate(data.Titles, true) + ', ' + data.Entries + ' anime'
        : 'Title list not downloaded yet'];
    state.replaceChildren(element('p', lines.join(' · ')));
    if (!data.Ready) state.append(element('p', 'AniDB can’t be asked: ' + data.Problem + '.', 'warning'));
    if (data.PausedUntil) {
      state.append(element('p', 'Paused until ' + displayDate(data.PausedUntil, true) + '. ' + data.PauseReason + '.', 'warning'));
    } else if (data.FullUntil) {
      state.append(element('p', 'Daily limit reached. The next request can go out on ' + displayDate(data.FullUntil, true) + '.'));
    }
  }
  async function save(input, change) {
    input.disabled = true;
    try {
      show(await api('anidb', change));
      if (box.isConnected) $('notice').textContent = 'Saved · ' + displayDate(Date.now(), true);
    } catch (e) {
      show(saved);
      if (box.isConnected) $('notice').textContent = e.message;
    } finally {
      input.disabled = false;
    }
  }
  on.input.onchange = () => save(on.input, { enabled: on.input.checked });
  cap.input.onchange = () => save(cap.input, { dailyCap: Math.trunc(Number(cap.input.value)) });
  try {
    show(await api('anidb'), true);
  } catch (e) {
    body.append(element('p', 'AniDB settings unavailable. ' + e.message, 'bad'));
    return;
  }
  const own = action('Save client', async () => {
    show(await api('anidb', { client: client.input.value, clientVersion: Math.trunc(Number(version.input.value)) }), true);
    if (box.isConnected) $('notice').textContent = 'Saved · ' + displayDate(Date.now(), true);
  });
  const why = element('p', 'If you registered an HTTP client at AniDB, its name and version can be used in place of Curator’s. Curator’s limits and any pause stay the same. AniDB needs no login for this.');
  const site = element('a', 'AniDB');
  site.href = 'https://anidb.net/';
  site.target = '_blank';
  site.rel = 'noreferrer';
  const credit = element('p', 'Anime names, episodes and artwork from ');
  credit.append(site, '. It answers few requests, at most ' + saved.MaxCap + ' a day and one every 5 minutes for titles you haven’t opened, so new details can take a day or more.');
  body.append(credit, on.label, cap.label, state, client.label, version.label, why, own);
}
