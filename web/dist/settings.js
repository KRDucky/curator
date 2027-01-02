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
    const log = choice('Log format', { text: 'Text', json: 'JSON' }, data.log);
    log.select.disabled = data.logFrom === 'environment';
    log.select.onchange = async () => {
      log.select.disabled = true;
      try {
        data.log = (await api('preferences', { log: log.select.value })).log;
        if (box.isConnected) $('notice').textContent = 'Saved · ' + displayDate(Date.now(), true);
      } catch (e) {
        log.select.value = data.log;
        if (box.isConnected) $('notice').textContent = e.message;
      } finally {
        log.select.disabled = false;
      }
    };
    box.append(zone.label, date.label, clock.label, shelf.label, log.label);
    if (log.select.disabled) note('CURATOR_LOG_FORMAT sets the log format. Remove it from the compose file to change it here.');
    box.append(element('h3', 'Container settings'));
    note('Change these in the deployment and recreate the container.');
    setting('CURATOR_PORT · CURATOR_BIND', 'Listening port and address inside the container.');
    setting('CURATOR_CONFIG_DIR', 'Persistent configuration and encryption key.');
  } else if (section === 'Files & folders') {
    box.append(action('Root folders', () => rootFolders()));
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
    if ($('logout').hidden) note('You are in without a password, because you came from a local address.');
    else box.append(action('Sign out', () => $('logout').click()));
    box.append(action('Reverse proxies and local addresses', () => preferencesPage('Remote access')));
    note('Planned · Additional accounts and identity providers.');
  } else if (section === 'Remote access') {
    await signInSettings(box);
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

// Where a library's series get their seasons and episodes, apart from their
// other details. Titles already there change only through the preview.
function episodeSource(box, path, library, saved) {
  const pick = choice('Seasons and episodes from', {
    '': 'Each title’s own provider',
    'tvdb,tmdb': 'TVDB, then TMDB',
    'tmdb,tvdb': 'TMDB, then TVDB',
    tvdb: 'TVDB only',
    tmdb: 'TMDB only'
  }, saved.join(','));
  const list = element('div', null, 'stack');
  list.setAttribute('role', 'status');
  const url = 'episode-source?library=' + library;
  const states = { waiting: 'Checking', ready: 'Ready', review: 'Needs you', applying: 'Applying', applied: 'Applied' };
  let timer;
  function render(titles) {
    clearTimeout(timer);
    if (!list.isConnected) return;
    list.replaceChildren();
    if (!titles.length) return;
    const count = (state) => titles.filter((t) => t.State === state).length;
    const busy = count('waiting') + count('applying');
    list.append(element('p', busy
      ? (titles.length - busy) + ' of ' + titles.length + ' titles done.'
      : count('ready') + ' ready, ' + count('applied') + ' applied, ' + count('review') + (count('review') === 1 ? ' needs you.' : ' need you.')));
    if (!busy && count('ready')) {
      const ready = count('ready') + (count('ready') === 1 ? ' title' : ' titles');
      list.append(action('Apply to ' + ready, async () => {
        if (!confirm('Take seasons and episodes for ' + ready + ' from the chosen provider? Names and folders stay as they are.')) return;
        render((await api(url, { action: 'apply' })).titles);
      }));
    }
    for (const t of titles.filter((t) => t.State !== 'waiting')) {
      list.append(element('p', [
        t.Name, t.Provider.toUpperCase(), states[t.State],
        t.Files > 0 && t.Files + (t.Files === 1 ? ' file' : ' files') + (t.Moved ? ', ' + t.Moved + ' renumbered' : ''),
        t.Reason
      ].filter(Boolean).join(' · '), t.State === 'review' ? 'bad' : 'line'));
    }
    if (busy) timer = setTimeout(load, 3000);
  }
  async function load() {
    if (!list.isConnected) return; // another library is shown by now
    try { render((await api(url)).titles); } catch (e) {
      if (!list.isConnected) return;
      list.replaceChildren(element('p', e.message, 'bad'));
      clearTimeout(timer);
      timer = setTimeout(load, 3000);
    }
  }
  const save = async () => {
    const episodes = pick.select.value ? pick.select.value.split(',') : [];
    await api(path, { episodes });
  };
  box.append(
    element('h3', 'Seasons and episodes'),
    element('p', 'One provider can describe a title while another numbers, names and dates its episodes. Only linked providers are used. Folders keep their names and tags.'),
    pick.label,
    action('Save episode source', async () => {
      await save();
      if (box.isConnected) $('notice').textContent = 'Episode source saved. It applies to new titles.';
    }),
    action('Preview for existing titles', async () => {
      await save();
      render((await api(url, { action: 'preview' })).titles);
    }),
    list
  );
  load();
}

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
            'Used for new titles. Existing titles keep their selected source. Episodes come from TVDB or TMDB. Anime added from AniList gets them from AniDB, or numbered by AniList until AniDB has them.'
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
        if (['tv', 'anime'].includes(picker.select.value)) episodeSource(body, path, picker.select.value, data.episodes);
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
  const client = field('Your HTTP client (optional)', 'text', 'Curator’s own');
  client.input.maxLength = 32;
  const version = field('HTTP client version', 'number');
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
  const own = action('Save HTTP client', async () => {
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
  body.append(credit, on.label, cap.label, state, element('h4', 'HTTP API · names, episodes and artwork'), client.label, version.label, why, own);
  fileCheckSettings(body, saved.Files);
}
// Files are looked up over AniDB's other API, with the user's own account.
function fileCheckSettings(body, saved) {
  const form = element('form');
  const mode = choice('Check files at AniDB', { off: 'Off', unsure: 'Only when a folder’s title isn’t sure', all: 'Every anime folder' }, 'off');
  const user = field('AniDB user name', 'text');
  const password = field('AniDB password', 'password');
  const key = field('UDP API key (optional)', 'password');
  const client = field('UDP client name', 'text');
  const version = field('UDP client version', 'number');
  const port = field('Local port', 'number');
  user.input.maxLength = 64;
  client.input.maxLength = 32;
  version.input.min = 1;
  version.input.step = port.input.step = 1;
  port.input.min = 1025;
  port.input.max = 65535;
  const state = element('div', null, 'stack');
  state.setAttribute('role', 'status');
  const noPassword = action('Remove password', () => save({ password: '', mode: 'off' }));
  const noKey = action('Remove key', () => save({ key: '' }));
  function show(data) {
    saved = data;
    mode.select.value = data.Mode;
    user.input.value = data.Username;
    client.input.value = data.Client;
    version.input.value = data.ClientVersion || '';
    port.input.value = data.Port;
    password.input.value = key.input.value = '';
    password.input.placeholder = data.HasPassword ? 'Set · leave blank to keep' : 'Not set';
    key.input.placeholder = data.HasKey ? 'Set · leave blank to keep' : 'Not set';
    noPassword.hidden = !data.HasPassword;
    noKey.hidden = !data.HasKey;
    state.replaceChildren();
    if (data.Mode !== 'off') state.append(element('p', data.Used + ' of ' + data.MaxCap + ' files looked up in the last 24 hours'));
    if (data.PausedUntil) state.append(element('p', 'The file check waits until ' + displayDate(data.PausedUntil, true) + '. ' + data.PauseReason + '.', 'warning'));
    if (data.HasPassword && !data.HasKey) state.append(element('p', 'Without a UDP API key, AniDB’s API sends your password unencrypted. Set a key in your AniDB profile and enter it here.', 'warning'));
  }
  async function save(change) {
    show((await api('anidb', { files: change })).Files);
    if (form.isConnected) $('notice').textContent = 'Saved · ' + displayDate(Date.now(), true);
  }
  const button = element('button', 'Save file check', 'primary');
  form.onsubmit = async (event) => {
    event.preventDefault();
    button.disabled = true;
    const change = { mode: mode.select.value, username: user.input.value, client: client.input.value, port: Math.trunc(Number(port.input.value)) };
    if (client.input.value.trim()) change.clientVersion = Math.trunc(Number(version.input.value));
    if (password.input.value) change.password = password.input.value;
    if (key.input.value) change.key = key.input.value;
    try { await save(change); }
    catch (e) { if (form.isConnected) $('notice').textContent = e.message; }
    finally { button.disabled = false; }
  };
  const more = element('details');
  more.append(element('summary', 'Advanced'), port.label, element('p', 'AniDB wants each installation to keep using one port.'));
  const remove = element('div', null, 'tools');
  remove.append(noPassword, noKey);
  form.append(element('h4', 'UDP API · look up files'),
    element('p', 'When you import an anime folder, Curator can read one of its files and ask AniDB which anime it belongs to. Only the file’s hash and size are sent. Needs your own AniDB account and a UDP client you registered there.'),
    mode.label, user.label, password.label, key.label, client.label, version.label, more, state, remove, button);
  show(saved);
  body.append(form);
}

/** Which proxies are believed, and who gets in without a password. Saving takes the password. */
async function signInSettings(box) {
  const form = element('form', null, 'stack');
  box.append(form);
  const split = (input) => input.value.split(/[\s,]+/).filter(Boolean);
  const you = element('div', null, 'stack');
  you.setAttribute('role', 'status');
  const proxies = field('Reverse proxies, separated by commas', 'text', 'e.g. 172.18.0.5');
  const hosts = field('Names Curator is opened at through them', 'text', 'e.g. curator.example.com');
  const open = field('No password for local addresses', 'checkbox');
  const none = field('No reverse proxy leads to Curator', 'checkbox');
  const password = field('Your password', 'password');
  password.input.autocomplete = 'current-password';
  password.input.required = true;
  const risk = element('p', 'List your reverse proxy above, or confirm that there is none. Through a proxy that isn’t listed, visitors from the internet may get in without a password.', 'warning');
  let saved;
  function draw() {
    const fixed = saved.proxiesFrom === 'environment';
    none.label.hidden = fixed || !open.input.checked || split(proxies.input).length > 0;
    risk.hidden = none.label.hidden || none.input.checked;
  }
  function show(data) {
    saved = data;
    proxies.input.value = data.proxies.join(', ');
    proxies.input.readOnly = data.proxiesFrom === 'environment';
    hosts.input.value = data.hosts.join(', ');
    open.input.checked = data.noPassword;
    none.input.checked = data.noProxy;
    password.input.value = '';
    you.replaceChildren(element('p', 'You are at ' + data.you.address + (data.you.proxied ? ', through your reverse proxy.' : '.')),
      element('p', data.you.local
        ? (data.noPassword ? 'From here you need no password.' : 'With “No password for local addresses” on, you would need no password from here.')
        : 'From here a password is always needed. ' + data.you.reason + '.'));
    draw();
  }
  try {
    show(await api('sign-in'));
  } catch (e) {
    form.append(element('p', 'Sign-in settings unavailable. ' + e.message, 'bad'));
    return;
  }
  proxies.input.oninput = open.input.onchange = none.input.onchange = draw;
  const save = element('button', 'Save', 'primary');
  form.onsubmit = async (event) => {
    event.preventDefault();
    save.disabled = true;
    try {
      show(await api('sign-in', {
        noPassword: open.input.checked,
        proxies: saved.proxiesFrom === 'environment' ? saved.proxies : split(proxies.input),
        hosts: split(hosts.input),
        noProxy: !none.label.hidden && none.input.checked,
        password: password.input.value
      }));
      if (box.isConnected) $('notice').textContent = 'Saved · ' + displayDate(Date.now(), true);
    } catch (e) {
      if (box.isConnected) $('notice').textContent = e.message;
    } finally {
      save.disabled = false;
    }
  };
  form.append(you, proxies.label);
  if (saved.proxiesFrom === 'environment') {
    form.append(element('p', 'CURATOR_TRUSTED_PROXIES sets the proxies. Remove it from the compose file to change them here.'));
  } else {
    form.append(element('p', 'List only your own reverse proxy, as an IP address or a network such as 172.18.0.0/16. Curator believes what it says about where visitors come from.'));
  }
  form.append(hosts.label, open.label,
    element('p', 'Anyone on your network then gets in as the administrator. That can include devices that join it through a VPN.'),
    none.label, risk, password.label, save);
}
