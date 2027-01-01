'use strict';

// The page of one title: what it is, where it lives, and what every file holds.

const icons = {
  tracked: '<path d="M6 3h12v18l-6-4.5L6 21z" fill="currentColor"/>',
  untracked: '<path d="M6 3h12v18l-6-4.5L6 21z"/>',
  search: '<circle cx="10.5" cy="10.5" r="6.5"/><path d="M15.5 15.5 21 21"/>',
  more: '<path d="m6 9 6 6 6-6"/>'
};
function icon(name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  for (const [key, value] of Object.entries({ viewBox: '0 0 24 24', width: 17, height: 17, fill: 'none', stroke: 'currentColor',
    'stroke-width': 1.8, 'stroke-linejoin': 'round', 'stroke-linecap': 'round', 'aria-hidden': 'true' })) svg.setAttribute(key, value);
  svg.innerHTML = icons[name]; // only the constants above
  return svg;
}
function iconButton(name, label, fn) {
  const button = action('', fn);
  button.className = 'icon';
  face(button, name, label);
  return button;
}
function face(button, name, label) {
  button.replaceChildren(icon(name));
  button.title = label;
  button.setAttribute('aria-label', label);
}

function resolution(width, height) {
  if (!height) return '';
  if (width >= 3200 || height >= 1800) return '2160p';
  if (width >= 2300 || height >= 1300) return '1440p';
  if (width >= 1800 || height >= 1000) return '1080p';
  if (width >= 1200 || height >= 700) return '720p';
  return height > 500 ? '576p' : height > 400 ? '480p' : height + 'p';
}
const codecs = { hevc: 'HEVC', h264: 'H.264', av1: 'AV1', vp9: 'VP9', mpeg2video: 'MPEG-2', mpeg4: 'MPEG-4', vc1: 'VC-1',
  eac3: 'EAC3', ac3: 'AC3', aac: 'AAC', dts: 'DTS', flac: 'FLAC', truehd: 'TrueHD', opus: 'Opus', mp3: 'MP3', vorbis: 'Vorbis' };
const codecName = (codec) => codecs[codec] || (codec || '').toUpperCase();
function videoTags(video) {
  if (!video) return [];
  return [resolution(video.width, video.height), codecName(video.codec), video.bitDepth && video.bitDepth + '-bit', video.hdr].filter(Boolean);
}
let languageNames;
function language(code) {
  if (!code || code === 'und') return 'Unknown';
  try {
    languageNames ||= new Intl.DisplayNames(['en'], { type: 'language' });
    return languageNames.of(code);
  } catch { return code.toUpperCase(); }
}

function tag(text, title, cls = '') {
  const t = element('span', text, 'tag ' + cls);
  if (title) t.title = title;
  return t;
}
/** What a file holds, as short tags. Everything comes from reading the file, except the source. */
function fileTags(file) {
  const tags = [];
  if (!file.Missing && file.Probe && !file.ProbeNeeded && !file.ProbeError) {
    const { video, audio, subtitles } = file.Probe;
    videoTags(video).forEach((text, i) => tags.push(tag(text, '', i ? '' : 'strong')));
    const spoken = new Map();
    for (const a of audio || []) {
      // One for each language. Tracks without one can be anything, so each of them counts.
      const key = a.language && a.language !== 'und' ? a.language : a;
      if (!a.comment && !spoken.has(key)) spoken.set(key, a);
    }
    const list = [...spoken.values()];
    for (const a of list.slice(0, 3))
      tags.push(tag([language(a.language), codecName(a.codec), a.channels].filter(Boolean).join(' '), 'Audio'));
    if (list.length > 3) tags.push(tag('+' + (list.length - 3) + ' audio', list.slice(3).map((a) => language(a.language)).join(', ')));
    const written = [...new Set((subtitles || []).map((s) => language(s.language)))];
    if (written.length) tags.push(tag('Subs ' + written.slice(0, 2).join(', ') + (written.length > 2 ? ' +' + (written.length - 2) : ''), 'Subtitles: ' + written.join(', ')));
  } else if (file.Quality) {
    tags.push(tag(file.Quality, 'From the file name. The file has not been read.', 'guess'));
  }
  if (file.Size) tags.push(tag(releaseSize(file.Size), 'Size', 'quiet'));
  return tags;
}

/** On phones and tablets only the first two tags show. The rest wait behind a count. */
function foldTags(box, inSummary) {
  const extra = [...box.children].slice(2);
  if (extra.length < 2) return box;
  for (const t of extra) t.classList.add('extra');
  if (inSummary) { // opening the file shows them
    box.append(element('span', '+' + extra.length, 'tag quiet tagCount'));
    return box;
  }
  const button = element('button', null, 'tag tagCount');
  const fold = (shut) => {
    box.classList.toggle('unfolded', !shut);
    button.textContent = shut ? '+' + extra.length : 'Less';
    button.setAttribute('aria-label', shut ? '+' + extra.length + ' more file details' : 'Less file detail');
    button.setAttribute('aria-expanded', String(!shut));
  };
  button.onclick = () => fold(box.classList.contains('unfolded'));
  fold(true);
  box.append(button);
  return box;
}

/** Everything that is known about a file, for when the tags aren't enough. */
function fileFacts(file) {
  const box = element('div', null, 'facts');
  const join = (parts) => parts.filter(Boolean).join(' · ');
  const line = (label, text) => {
    if (!text) return;
    const row = element('p');
    row.append(element('b', label), ' ', text);
    box.append(row);
  };
  box.append(element('code', file.Path.split('/').pop()));
  line('Name says', file.Quality);
  if (!file.Missing && file.ProbeError) {
    box.append(element('p', file.ProbeError + ' · ' + (file.ProbeNeeded ? 'Curator will retry automatically.' : 'Curator will retry when the file changes.'), 'why'));
    return box;
  }
  if (file.Missing || file.ProbeNeeded || !file.Probe) return box;
  const { container, duration, video, audio, subtitles } = file.Probe;
  const seconds = Math.round(duration / 1e9);
  const [frames, per] = (video?.frameRate || '').split('/').map(Number);
  if (video) line('Video', join([video.codec, video.profile, video.width && video.height && video.width + ' × ' + video.height,
    video.bitDepth && video.bitDepth + '-bit', video.hdr, video.dvProfile && 'DV profile ' + video.dvProfile,
    video.interlaced && 'Interlaced', frames && (frames / (per || 1)).toFixed(3).replace(/\.?0+$/, '') + ' fps']));
  line('Length', join([seconds > 0 && Math.floor(seconds / 60) + ' min ' + (seconds % 60) + ' s', container]));
  for (const a of audio || [])
    line('Audio', join([a.language, a.codec, a.profile, a.channels, a.title, a.default && 'Default', a.comment && 'Commentary']));
  line('Subtitles', (subtitles || []).map((s) => {
    const notes = [s.codec, s.title, s.default && 'Default', s.forced && 'Forced', s.impaired && 'SDH'].filter(Boolean).join(', ');
    return (s.language || 'und') + (notes ? ' (' + notes + ')' : '');
  }).join(' · '));
  return box;
}
function fileState(file) {
  if (file.Missing) return 'File missing';
  if (file.ProbeNeeded && !file.ProbeError) return 'Probe' in file ? 'Media details pending' : 'Media probing unavailable in this build';
  return file.ProbeError ? 'File could not be read' : '';
}
/** A file that stands alone: a movie, an extra, or one without an episode. */
function mediaFileRow(file, folder = '') {
  const row = element('details', null, 'file');
  const head = element('summary');
  const inside = folder && file.Path.startsWith(folder + '/') ? file.Path.slice(folder.length + 1) : file.Path.split('/').pop();
  const tags = element('span', null, 'tags');
  tags.append(...fileTags(file));
  head.append(element('b', inside), foldTags(tags, true));
  const state = fileState(file);
  if (state) head.append(element('span', state, file.Missing || file.ProbeError ? 'state warn' : 'state'));
  row.append(head, fileFacts(file));
  return row;
}

async function detail(t) {
  openPage(t);
  lightTitle(t.ID);
  const path = 'titles/' + t.ID;
  const root = element('article', null, 'title');
  $('content').append(root);
  $('notice').textContent = 'Loading…';
  let data, listing;
  try {
    data = await api(path);
    if (data.title.Kind === 'series') listing = await api(path + '/episodes');
  } catch (e) {
    if (root.isConnected) {
      $('notice').textContent = e.message;
      root.append(action('Try again', () => detail(t)));
    }
    return;
  }
  if (!root.isConnected) return;
  const title = data.title, files = data.files || [];
  page = title;
  $('notice').textContent = '';
  $('detailName').textContent = title.Name;

  const hero = element('header', null, 'titleHero');
  const art = element('div', null, 'titleArt');
  const cover = element('i', null, 'cover');
  cover.dataset.tone = tone(title.Name);
  cover.setAttribute('aria-hidden', 'true');
  cover.append(element('em', title.Name));
  const info = element('div');
  const about = element('div', null, 'about');
  const big = element('p', title.Name, 'big');
  big.setAttribute('aria-hidden', 'true');
  const more = element('div', null, 'more');
  about.append(big, info);
  hero.append(cover, art, about);
  const presentation = showMetadata({ art, info, more }, title, path);

  // What is there, where it is, and what to do with it.
  const present = files.filter((f) => !f.Missing);
  const totals = element('p', null, 'tags');
  const missing = files.length - present.length;
  totals.append(tag(libraries[title.Library]), tag(present.length === 1 ? '1 file' : present.length + ' files'));
  const size = present.reduce((n, f) => n + f.Size, 0);
  if (size) totals.append(tag(releaseSize(size)));
  if (missing) totals.append(element('span', missing + (missing === 1 ? ' file' : ' files') + ' missing', 'state warn'));
  const place = element('p', null, 'folder');
  place.append(element('b', 'Folder'), element('code', title.Path));
  if (navigator.clipboard) place.append(action('Copy', async (b) => { await navigator.clipboard.writeText(title.Path); b.textContent = 'Copied'; }));

  const track = element('button');
  const drawTrack = () => track.replaceChildren(icon(title.Tracked ? 'tracked' : 'untracked'), title.Tracked ? 'Stop tracking' : 'Track title');
  drawTrack();
  const select = element('select');
  select.add(new Option(data.assigned === 'library' ? 'Default · ' + data.profiles[data.profile] : 'Library default', ''));
  for (const [id, name] of Object.entries(data.profiles)) select.add(new Option(name, id));
  select.value = data.assigned === 'title' ? data.profile : '';
  const label = element('label', 'Quality profile');
  label.append(select);
  const future = element('input');
  const save = async (body, success, failure) => {
    future.disabled = track.disabled = select.disabled = true;
    $('notice').textContent = 'Saving…';
    try { await api(path, body); success(); $('notice').textContent = 'Saved'; await load(); }
    catch (e) { failure(); $('notice').textContent = e.message; }
    finally { future.disabled = track.disabled = select.disabled = false; }
  };
  track.onclick = () => save({ action: 'track', tracked: !title.Tracked }, () => { title.Tracked = !title.Tracked; drawTrack(); }, () => {});
  let previous = select.value;
  select.onchange = () => save({ action: 'profile', profile: select.value || null },
    () => { previous = select.value; }, () => { select.value = previous; });
  const actions = element('div', null, 'actions');
  actions.append(track, action('Search releases', () => releaseSearch(title)));
  if (features['manual-import']) actions.append(action('Manual import', () => manualImport(title)));
  actions.append(action('Rescan files', async () => {
    await api(path, { action: 'rescan' });
    $('notice').textContent = 'Rescan queued. Open Adopt folder for progress.';
  }), label);
  about.append(totals, place, actions);
  root.append(hero);

  if (title.Kind === 'series') {
    future.type = 'checkbox';
    future.checked = title.TrackNew;
    const option = element('label', 'Track newly discovered episodes while tracking this series (except specials)', 'check');
    option.prepend(future);
    future.onchange = () => save({ action: 'trackNew', tracked: future.checked },
      () => { title.TrackNew = future.checked; }, () => { future.checked = title.TrackNew; });
    const seasons = element('section', null, 'seasons');
    root.append(seasons, option);
    drawSeasons(seasons, title, path, listing, files, presentation);
  } else {
    const list = element('section', null, 'files');
    list.append(element('h3', 'Files'), ...files.map((f) => mediaFileRow(f, title.Path)));
    if (!files.length) list.append(element('p', 'No files recorded.'));
    root.append(list);
  }

  more.append(element('p', 'Reading metadata…'));
  const tools = element('section', null, 'tools-below');
  tools.append(more, releaseTester(path), decisionHistory(path));
  if (data.merges?.length) tools.append(seasonHistory(title, path, data.merges));
  if (data.replaced?.length) {
    const box = element('details');
    box.append(element('summary', 'Replaced files'), element('p', 'The last 100 moves to the recycle folder are listed here. Check the mount before recovering a file.'));
    for (const old of data.replaced) {
      const row = element('div', null, 'line');
      row.append(element('b', old.Was), element('p', old.Root + '/' + old.Path),
        element('small', releaseSize(old.Size) + ' · ' + displayDate(old.CreatedAt, true)));
      box.append(row);
    }
    tools.append(box);
  }
  if (data.history?.length) {
    const box = element('details');
    box.append(element('summary', 'Recent imported history'));
    for (const e of data.history) box.append(element('div', displayDate(e.OccurredAt) + ' · ' + e.EventType + ' · ' + e.ReleaseName, 'line'));
    tools.append(box);
  }
  root.append(tools);
}

function releaseTester(path) {
  const box = element('details');
  const test = element('form');
  const release = element('input');
  release.placeholder = 'Paste a release name';
  release.setAttribute('aria-label', 'Release name');
  release.required = true;
  release.maxLength = 300;
  const submit = element('button', 'Test release', 'primary');
  const output = element('div');
  output.setAttribute('aria-live', 'polite');
  test.append(release, submit, output);
  test.onsubmit = async (event) => {
    event.preventDefault();
    submit.disabled = true;
    output.textContent = 'Checking…';
    try {
      const d = await api(path, { action: 'test', release: release.value });
      output.replaceChildren(element('b', d.verdict.replaceAll('_', ' ') + ' · Score ' + d.score), element('p', d.reason));
      explainDecision(output, d);
    } catch (e) { output.textContent = e.message; }
    finally { submit.disabled = false; }
  };
  box.append(element('summary', 'Release tester'), test);
  return box;
}

function drawSeasons(box, title, path, listing, files, presentation) {
  const byEpisode = new Map();
  const loose = [];
  for (const file of files) {
    if (!file.Episodes?.length) loose.push(file);
    for (const id of file.Episodes || []) byEpisode.set(id, [...(byEpisode.get(id) || []), file]);
  }
  const seasons = new Map();
  for (const ep of listing.episodes || []) {
    if (!seasons.has(ep.Season)) seasons.set(ep.Season, []);
    seasons.get(ep.Season).push(ep);
  }
  // AniList only counts episodes, so a fuller list may still be found.
  const listed = (listing.episodes || []).filter((ep) => !ep.Pending);
  if (listed.every((ep) => ep.SourceID.startsWith('anilist-')) && !(listed.length && listed.every((ep) => ep.Name && airDay(ep)))) {
    const notice = element('div', null, 'stack');
    box.append(notice);
    presentation.then((metadata) => {
      if (!notice.isConnected) return;
      notice.append(missingEpisodeList(title, path, metadata?.episodeCount, seasons.size > 0 && !listed.length));
    });
  }
  // The newest season first, specials last, as Sonarr has it.
  const order = [...seasons.keys()].sort((a, b) => (a === 0) - (b === 0) || b - a);
  for (const number of order) {
    const episodes = seasons.get(number).sort((a, b) => b.Number - a.Number);
    const section = element('details', null, 'season');
    const head = element('summary');
    const counted = episodes.filter((ep) => !listing.linked?.[ep.ID] && (listing.present[ep.ID] || (ep.Tracked && aired(ep))));
    const have = counted.filter((ep) => listing.present[ep.ID]).length;
    const held = [...new Set(episodes.flatMap((ep) => byEpisode.get(ep.ID) || []))].filter((f) => !f.Missing);
    const tags = element('span', null, 'tags');
    tags.append(...commonTags(held));
    const size = held.reduce((n, f) => n + f.Size, 0);
    if (size) tags.append(tag(releaseSize(size), 'Size', 'quiet'));
    const lack = counted.length - have;
    head.append(element('b', number ? 'Season ' + number : 'Specials'),
      element('span', have + ' / ' + counted.length, 'state ' + (lack ? 'warn' : have ? 'ok' : '')), tags);
    section.append(head);
    let drawn = false;
    const draw = () => {
      if (drawn) return;
      drawn = true;
      const intro = element('div', null, 'seasonIntro');
      const list = element('ul', null, 'episodes');
      const rows = new Map(episodes.map((ep) => [ep, episodeRow(title, path, ep, listing, byEpisode.get(ep.ID) || [])]));
      list.append(...rows.values());
      const bar = element('div', null, 'actions');
      bar.append(action('Search season', () => releaseSearch(title, { season: number })));
      intro.append(bar);
      section.append(intro, list);
      presentation.then((metadata) => {
        const season = metadata?.Seasons?.find((s) => s.Number === number);
        if (!season || !section.isConnected) return;
        if (season.Overview) intro.prepend(element('p', season.Overview));
        if (season.Artwork?.length) intro.prepend(artwork(season.Artwork.map((a) => a.URL), 'season-art'));
        for (const [ep, row] of rows) {
          const item = season.Episodes?.find((e) => e.Season === ep.Season && e.Number === ep.Number && (!ep.SourceID || e.SourceID === ep.SourceID));
          if (item?.Still) {
            list.classList.add('stills');
            row.querySelector('.still').append(artwork([item.Still], ''));
          }
          if (item?.Overview) row.querySelector('.name').append(element('p', item.Overview));
        }
      });
    };
    section.ontoggle = () => { if (section.open) draw(); };
    if (number === order[0]) { section.open = true; draw(); }
    box.append(section);
  }
  if (loose.length) {
    const section = element('details', null, 'season');
    section.append(element('summary', 'Files without an episode · ' + loose.length), ...loose.map((f) => mediaFileRow(f, title.Path)));
    section.open = !seasons.size;
    box.append(section);
  }
}
/** The tags that every read file of a season shares. */
function commonTags(files) {
  const read = files.filter((f) => f.Probe && !f.ProbeNeeded).map((f) => videoTags(f.Probe.video));
  return read.length ? read[0].filter((text) => read.every((r) => r.includes(text))).map((text) => tag(text)) : [];
}
function airDay(ep) { return ep.Aired && !ep.Aired.startsWith('0001-') ? airingDate(ep.Aired) : null; }
function aired(ep) { return !!airDay(ep) && airDay(ep).day <= new Date(); }

function episodeRow(title, path, ep, listing, files) {
  const row = element('li', null, 'episode');
  const linked = listing.linked?.[ep.ID], day = airDay(ep);
  const name = element('div', null, 'name');
  name.append(element('b', ep.Name || 'Episode ' + ep.Number));
  if (day) name.append(element('small', displayDate(day.day, false, day.clock ? display.Zone : '')));
  const tags = element('div', null, 'tags');
  for (const file of files) tags.append(...fileTags(file));
  foldTags(tags);
  const problem = files.map(fileState).find(Boolean);
  const [kind, word] = linked ? ['', 'Linked film']
    : listing.present[ep.ID] ? ['ok', 'On disk']
    : files.some((f) => f.Missing) ? ['warn', 'File missing']
    : !day ? ['', 'No air date'] : !aired(ep) ? ['act', 'Upcoming']
    : ep.Tracked ? ['warn', 'No file'] : ['', 'Not tracked'];
  const state = element('div', null, 'where');
  state.append(element('span', word, 'state ' + kind));
  if (problem && problem !== word) state.append(element('small', problem));
  const buttons = element('div', null, 'buttons');
  const code = 'S' + ep.Season + 'E' + ep.Number;
  if (!linked) {
    const words = () => (ep.Tracked ? ['tracked', 'Stop tracking ' + code] : ['untracked', 'Track ' + code]);
    buttons.append(iconButton(...words(), async (toggle) => {
      const tracked = !ep.Tracked;
      await api(path, { action: 'episodes', episodes: [ep.ID], tracked });
      // It is saved now. Only a list that says otherwise is a problem, not one that can't be read.
      const current = await api(path + '/episodes').catch(() => null);
      const saved = current?.episodes?.find((e) => e.ID === ep.ID);
      if (current && (!saved || current.linked?.[ep.ID] || saved.Tracked !== tracked)) throw new Error('Episode changed. Reopen this title to refresh.');
      ep.Tracked = tracked;
      face(toggle, ...words());
    }), iconButton('search', 'Find release for ' + code, () => releaseSearch(title, { episodes: [ep.ID], description: code })));
  }
  if (files.length) {
    let facts;
    const open = iconButton('more', 'File details for ' + code, () => {
      if (facts) facts.hidden = !facts.hidden;
      else {
        facts = element('div', null, 'allFacts');
        facts.append(...files.map(fileFacts));
        row.append(facts);
      }
      open.setAttribute('aria-expanded', String(!facts.hidden));
    });
    open.setAttribute('aria-expanded', 'false');
    buttons.append(open);
  }
  row.append(element('span', ep.Number, 'number'), element('i', null, 'still'), name, tags, state, buttons);
  return row;
}
