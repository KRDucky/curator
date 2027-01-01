'use strict';

function artwork(images, cls, alt = '') {
  const img = element('img', null, cls);
  img.alt = alt;
  img.loading = 'lazy';
  img.referrerPolicy = 'no-referrer';
  const urls = [
    ...new Set(
      images.filter((url) =>
        /^https:\/\/(image\.tmdb\.org|artworks\.thetvdb\.com|s4?\.anilist\.co)\//.test(url)
      )
    )
  ];
  function next() {
    if (!urls.length) {
      img.hidden = true;
      return;
    }
    img.src = urls.shift();
  }
  img.onerror = next;
  next();
  return img;
}

function providerLink(id, kind) {
  const series = kind === 'series';
  const bases = {
    anilist: 'https://anilist.co/anime/',
    anidb: 'https://anidb.net/anime/',
    mal: 'https://myanimelist.net/anime/',
    tmdb: 'https://www.themoviedb.org/' + (series ? 'tv/' : 'movie/'),
    imdb: 'https://www.imdb.com/title/',
    tvdb: 'https://thetvdb.com/dereferrer/' + (series ? 'series/' : 'movie/'),
    tvmaze: 'https://www.tvmaze.com/shows/'
  };
  const base = Object.hasOwn(bases, id.Provider) && bases[id.Provider];
  const link = element(base ? 'a' : 'span', id.Provider.toUpperCase() + ' ' + id.Value);
  if (base) {
    link.href = base + encodeURIComponent(id.Value);
    link.target = '_blank';
    link.rel = 'noreferrer';
  }
  return link;
}

async function showMetadata(box, title, path) {
  const endpoint = path + '/presentation';
  let data;
  try {
    data = await api(endpoint);
  } catch (e) {
    box.textContent = 'Metadata unavailable. ' + e.message;
    return {};
  }
  if (!box.isConnected) return {};
  let source, facts;
  function render() {
    const sourceOpen = source?.open;
    const factsOpen = facts?.open;
    const sources = data.Sources || [];
    const local = data.Local || [];
    const info = element('section', null, 'synopsis');
    const first = (key) => sources.find((s) => (Array.isArray(s[key]) ? s[key].length : s[key]))?.[key];
    const original = first('OriginalName') || local[0]?.OriginalTitle;
    if (original && original !== title.Name) info.append(element('h3', original));
    const minutes = first('Runtime') || local[0]?.Runtime;
    const tags = [
      title.Year,
      first('Status') || local[0]?.Status,
      minutes && minutes + ' min',
      first('OriginalLanguage'),
      ...(first('Genres') || local[0]?.Genres || [])
    ].filter(Boolean);
    if (tags.length) info.append(element('small', tags.join(' · ')));
    const overview = first('Overview') || local[0]?.Plot;
    if (overview) info.append(element('p', overview));
    facts = element('details');
    facts.open = !!factsOpen;
    facts.append(element('summary', 'Metadata & artwork'));
    function line(label, values) {
      const text = [...new Set(values.filter(Boolean))].join(' · ');
      if (text) facts.append(element('h3', label), element('p', text));
    }
    line(
      'Alternative titles',
      sources
        .flatMap((s) => (s.Aliases || []).map((a) => a.Name))
        .concat(local.flatMap((r) => r.Aliases || []))
    );
    const collection = sources.find((s) => s.Source === 'tmdb' && s.Collection)?.Collection;
    if (collection && title.Kind === 'movie') {
      line('TMDB collection', [collection.Name]);
      const targets = element('section', null, 'stack');
      facts.append(
        action('Match Jellyfin collection', async () => {
          targets.replaceChildren();
          const data = await api('connections');
          for (const c of data.connections || []) {
            if (!c.Enabled || c.Kind !== 'jellyfin' || c.Library !== title.Library) continue;
            targets.append(
              action(c.Name, async () => {
                const body = { action: 'collection', id: c.ID, title: title.ID };
                const match = await api('connections', body);
                if (
                  !targets.isConnected ||
                  !confirm(
                    'Add “' +
                      match.MovieName +
                      '” to the existing collection “' +
                      match.CollectionName +
                      '” on ' +
                      c.Name +
                      '? Other members stay unchanged.'
                  )
                )
                  return;
                await api('connections', { ...body, approval: match });
                targets.textContent = 'Jellyfin accepted the addition.';
              })
            );
          }
          if (!targets.childElementCount)
            targets.textContent = 'Enable a Jellyfin connection for this library in Settings.';
        }),
        targets
      );
    }
    line(
      'Studios & networks',
      sources.flatMap((s) => [...(s.Studios || []), ...(s.Networks || [])])
    );
    for (const role of ['Cast', 'Crew'])
      line(
        role,
        (first(role) || []).map((person) => [person.Name, person.Role].filter(Boolean).join(' · '))
      );
    line(
      'Audience rating',
      sources.filter((s) => s.Rating).map((s) => s.Source.toUpperCase() + ' ' + s.Rating + ' / 10')
    );
    line(
      'Ratings',
      sources
        .flatMap((s) => (s.Certifications || []).map((c) => c.Country + ' ' + c.Rating))
        .concat(
          local.flatMap((r) => [
            r.MPAA,
            r.LegacyRating,
            ...(r.Ratings || []).map((v) => v.Name + ' ' + v.Value)
          ])
        )
    );
    line('Metadata from', [
      ...sources.map((s) => s.Source.toUpperCase()),
      local.length ? 'Verified local NFO' : ''
    ]);
    const links = element('div', null, 'source-links');
    for (const id of data.IDs || []) links.append(providerLink(id, title.Kind));
    facts.append(links);
    source = element('details');
    source.open = !!sourceOpen;
    source.append(
      element('summary', 'Metadata source · ' + title.SourceProvider.toUpperCase()),
      sourceActions(title, data, path, async () => {
        data = await api(endpoint);
        if (box.isConnected) {
          render();
          if (source.open) (source.querySelector('select') || source.querySelector('summary')).focus();
        }
      })
    );
    const hero = element('div', null, 'title-art');
    for (const [kind, label] of Object.entries({ background: 'Backdrop', poster: 'Poster', logo: 'Logo' })) {
      const options = sources.flatMap((s) =>
        (s.Artwork || []).filter((a) => a.Type === kind).map((a) => ({ ...a, source: s.Source }))
      );
      if (!options.length) continue;
      const selected = data.Selected?.[kind];
      const urls = options.map((a) => a.URL);
      if (urls.includes(selected)) urls.unshift(selected);
      hero.append(artwork(urls, 'art-' + kind));
      const chooser = element('details');
      chooser.append(element('summary', label + ' · ' + options.length));
      async function choose(url) {
        data = await api(endpoint, { kind, url });
        if (box.isConnected) {
          render();
          $('notice').textContent = label + ' saved.';
        }
      }
      const grid = element('div', null, 'art-options');
      for (const [i, a] of options.entries()) {
        const button = action(
          a.source.toUpperCase() + ' ' + (i + 1) + (a.Language ? ' · ' + a.Language : ''),
          () => choose(a.URL)
        );
        button.setAttribute('aria-pressed', String(a.URL === selected));
        button.prepend(artwork([a.URL], 'preview-art'));
        grid.append(button);
      }
      chooser.append(
        action('Use source order', () => choose('')),
        grid
      );
      facts.append(chooser);
    }
    box.classList.add('title-summary');
    box.replaceChildren();
    if (hero.children.length) box.append(hero);
    box.append(info, source, facts);
  }
  render();
  return {
    get Seasons() { return data.Seasons; },
    get episodeCount() {
      return data.Sources?.find(s => s.Source === title.SourceProvider && s.SourceID === title.SourceID)?.EpisodeCount;
    }
  };
}

function episodeExtras(season, ep, line) {
  const item = season?.Episodes?.find(
    (e) => e.Season === ep.Season && e.Number === ep.Number && (!ep.SourceID || e.SourceID === ep.SourceID)
  );
  if (!item) return;
  if (item.Still) line.prepend(artwork([item.Still], 'episode-still'));
  if (item.Overview) line.append(element('p', item.Overview));
}

function sourceActions(title, data, path, redraw) {
  const box = element('div', null, 'stack');
  const plan = element('div');
  box.append(
    element('p', 'This title uses ' + title.SourceProvider.toUpperCase() + ' ' + title.SourceID + '.'),
    action('Check linked providers', async () => {
      const result = await api(path + '/source', { action: 'check' });
      if (!box.isConnected) return;
      await redraw();
      $('notice').textContent = result.notes?.join(' ') || 'Linked provider details checked.';
    })
  );
  const alternatives = (data.IDs || []).filter(
    (id) =>
      ['tmdb', 'tvdb', 'anilist'].includes(id.Provider) &&
      id.Provider !== title.SourceProvider &&
      (title.Kind === 'movie' || id.Provider !== 'anilist')
  );
  if (alternatives.length) {
    const select = choice(
      'Change metadata source',
      Object.fromEntries(alternatives.map((id, i) => [i, id.Provider.toUpperCase() + ' ' + id.Value])),
      '0'
    );
    select.select.onchange = () => plan.replaceChildren();
    box.append(
      select.label,
      action('Preview source change', async () => {
        plan.replaceChildren();
        const to = alternatives[select.select.value];
        const preview = await api(path + '/source', { action: 'preview', to });
        if (to !== alternatives[select.select.value]) return;
        sourcePreview(plan, title, path, preview);
      }),
      plan
    );
  } else {
    box.append(element('p', 'No other verified source is linked. Check linked providers to look for alternatives.' +
      (title.Kind === 'series' ? ' Episodes require a TVDB or TMDB listing.' : '')));
  }
  return box;
}

function sourcePreview(plan, title, path, preview) {
  const to = preview.To;
  plan.append(element('h3', preview.Name), element('code', preview.Folder));
  if (title.Ordering && !preview.Ordering)
    plan.append(element('p', 'The new provider will use its default episode order. Check the episode mapping before applying.', 'warning'));
  if (preview.Folder !== preview.NewFolder)
    plan.append(element('p', 'Folder will move to'), element('code', preview.NewFolder));
  for (const note of preview.Notes || []) plan.append(element('p', note));
  for (const row of [...(preview.Files || []), ...(preview.Films || [])]) {
    plan.append(
      element(
        'p',
        [row.Path, row.From, row.To, row.Outcome, row.Reason].filter(Boolean).join(' · '),
        row.Outcome === 'needs_you' ? 'bad' : 'line'
      )
    );
  }
  plan.append(
    action('Apply source change', async () => {
      if (
        !confirm(
          'Apply these metadata and folder changes? Files marked needs_you will require manual review.'
        )
      )
        return;
      const next = await api(path + '/source', { action: 'change', to, token: preview.Token });
      if (plan.isConnected) {
        if (next.Name) await detail(next);
        else $('content').replaceChildren(action('Reload title', () => detail(title)));
        if (next.NotificationWarning) $('notice').textContent = next.NotificationWarning;
      }
      await load();
    })
  );
}

function missingEpisodeList(title, path, count) {
  const box = element('div', null, 'stack');
  const result = element('div', null, 'stack');
  result.setAttribute('role','status');
  const source = title.SourceProvider === 'anilist' ? 'AniList' : title.SourceProvider.toUpperCase();
  if (count > 0) box.append(element('p', source + ' reports ' + count + (count === 1 ? ' episode.' : ' episodes.')));
  box.append(element('p', title.SourceProvider === 'anilist'
    ? 'Curator uses AniList for title details. Episode names, numbers and air dates need a linked TVDB or TMDB listing.'
    : 'The episode list is unavailable. This does not tell us how many episodes aired.'),
    action('Find episode listing', async () => {
      result.replaceChildren(element('p','Checking episode providers…'));
      try {
        const report = await api(path + '/source', {action:'recover-episodes'});
        if (!box.isConnected) return;
        result.replaceChildren();
        for (const note of report.Notes || []) result.append(element('p', note));
        if (report.Preview) {
          const preview = report.Preview;
          result.append(element('p', preview.To.Provider.toUpperCase() + ' lists ' + report.Count +
            ' episodes including specials. Review this source change before applying it.'));
          sourcePreview(result, title, path, preview);
        } else if (report.Count > 0) {
          await detail(title);
          $('notice').textContent = ['Episode list restored. Open Episodes to review it.', ...(report.Notes || [])].join(' ');
          await load();
        } else {
          result.append(action('Metadata providers', () => preferencesPage('Metadata providers')));
        }
      } catch (e) { result.replaceChildren(element('p',e.message,'bad')); }
    }),result);
  return box;
}

// Show only the stored probe for this file version. A filename label is
// evidence from the release parser and must stay visually separate.
function mediaFileRow(file) {
  const row = element('div', null, 'line');
  row.append(element('code', file.Path));
  const join = (parts) => parts.filter(Boolean).join(' · ');
  row.append(
    element(
      'p',
      join([
        releaseSize(file.Size),
        file.Quality && 'Filename · ' + file.Quality,
        file.Missing ? 'Missing' : file.ProbeNeeded && !file.ProbeError &&
          ('Probe' in file ? 'Media details pending' : 'Media probing unavailable in this build')
      ])
    )
  );
  if (!file.Missing && file.ProbeError) {
    const retry = file.ProbeNeeded ? 'Curator will retry automatically.' : 'Curator will retry when the file changes.';
    row.append(element('p', file.ProbeError + ' · ' + retry));
    return row;
  }
  if (file.Missing || file.ProbeNeeded || !file.Probe) return row;
  const { container, duration, video, audio, subtitles } = file.Probe;
  const tracks = element('details');
  const seconds = Math.round(duration / 1e9);
  const videoFacts =
    video &&
    join([
      video.codec,
      video.profile,
      video.width && video.height && video.width + ' × ' + video.height,
      video.bitDepth && video.bitDepth + ' bit',
      video.hdr,
      video.dvProfile && 'DV profile ' + video.dvProfile,
      video.interlaced && 'Interlaced',
      video.frameRate && video.frameRate + ' fps'
    ]);
  tracks.append(element('summary', join(['Media details', videoFacts])));
  tracks.append(
    element('p', join([container, seconds > 0 && Math.floor(seconds / 60) + ' min ' + (seconds % 60) + ' s']))
  );
  for (const [kind, streams] of [
    ['Audio', audio],
    ['Subtitles', subtitles]
  ]) {
    for (const [i, stream] of (streams || []).entries()) {
      tracks.append(
        element(
          'p',
          join([
            kind + ' ' + (i + 1),
            stream.language,
            stream.codec,
            stream.profile,
            stream.channels,
            stream.title,
            stream.default && 'Default',
            stream.comment && 'Commentary',
            stream.forced && 'Forced',
            stream.impaired && 'SDH'
          ])
        )
      );
    }
  }
  row.append(tracks);
  return row;
}
