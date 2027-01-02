'use strict';

function artwork(images, cls, alt = '') {
  const img = element('img', null, cls);
  img.alt = alt;
  img.loading = 'lazy';
  img.referrerPolicy = 'no-referrer';
  const urls = [
    ...new Set(
      images.filter((url) =>
        /^https:\/\/(image\.tmdb\.org|artworks\.thetvdb\.com|s4?\.anilist\.co|cdn\.anidb\.net)\//.test(url)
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

/** Every backdrop the linked sources have, then AniList's wide banners. */
function backdrops(sources) {
  const of = (s, kind) => (s.Artwork || []).filter((a) => a.Type === kind).map((a) => a.URL);
  return [
    ...sources.flatMap((s) => of(s, 'background')),
    ...sources.filter((s) => s.Source === 'anilist').flatMap((s) => of(s, 'banner'))
  ];
}

// Titles whose linked providers were asked for a backdrop since the page loaded.
const askedForArt = new Set();

/** Fill the three parts of a title page that come from its metadata. */
async function showMetadata({ art, info, more }, title, path) {
  const box = info;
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
    const text = element('section', null, 'synopsis');
    const first = (key) => sources.find((s) => (Array.isArray(s[key]) ? s[key].length : s[key]))?.[key];
    const original = first('OriginalName') || local[0]?.OriginalTitle;
    if (original && original !== title.Name) text.append(element('p', original, 'original'));
    const minutes = first('Runtime') || local[0]?.Runtime;
    const rating = sources.find((s) => s.Rating);
    const words = [
      title.Year,
      statusName(first('Status') || local[0]?.Status),
      minutes && minutes + ' min',
      (first('Networks') || first('Studios') || [])[0],
      (first('Genres') || local[0]?.Genres || []).slice(0, 4).join(', '),
      rating && rating.Source.toUpperCase() + ' ' + rating.Rating.toFixed(1)
    ].filter(Boolean);
    text.append(element('p', words.join(' · '), 'words'));
    const overview = first('Overview') || local[0]?.Plot;
    if (overview) text.append(element('p', overview));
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
      element('summary', 'Metadata source · ' + providerName(title.SourceProvider)),
      sourceActions(title, data, path, async () => {
        data = await api(endpoint);
        if (box.isConnected) {
          render();
          if (source.open) (source.querySelector('select') || source.querySelector('summary')).focus();
        }
      })
    );
    const images = [];
    for (const [kind, label] of Object.entries({ background: 'Backdrop', poster: 'Poster', logo: 'Logo' })) {
      const options = sources.flatMap((s) =>
        (s.Artwork || []).filter((a) => a.Type === kind).map((a) => ({ ...a, source: s.Source }))
      );
      if (!options.length) {
        const wide = kind === 'background' ? backdrops(sources) : [];
        if (wide.length) images.push(artwork(wide, 'art-background'));
        continue;
      }
      const selected = data.Selected?.[kind];
      const urls = kind === 'background' ? backdrops(sources) : options.map((a) => a.URL);
      if (urls.includes(selected)) urls.unshift(selected);
      images.push(artwork(urls, 'art-' + kind));
      if (kind === 'poster') light(urls[0]);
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
    art.replaceChildren(...images);
    info.replaceChildren(...sourceWarning(title, path, () => {
      source.open = true;
      source.querySelector('summary').focus();
    }), text);
    more.replaceChildren(source, facts);
  }
  render();
  // A title identified by one provider can still use pictures from the others
  // it is linked to. This reads them; the title's source and details stay.
  const settle = () => art.parentElement?.classList.add('settled');
  const unread = (data.IDs || []).some((id) => ['tmdb', 'tvdb'].includes(id.Provider) &&
    !(data.Sources || []).some((s) => s.Source === id.Provider));
  const hasArt = () => (data.Sources || []).some((s) => (s.Artwork || []).some((a) => a.Type === 'background'));
  if (!hasArt() && unread && !askedForArt.has(title.ID)) {
    askedForArt.add(title.ID);
    api(path + '/source', { action: 'check' })
      .then(() => api(endpoint))
      .then((fresh) => {
        if (!box.isConnected) return;
        data = fresh;
        if (hasArt()) render();
      })
      .catch(() => { /* pictures are optional; Check linked providers says why */ })
      .finally(settle);
  } else settle();
  return {
    get Seasons() { return data.Seasons; },
    get episodeCount() {
      return data.Sources?.find(s => s.Source === title.SourceProvider && s.SourceID === title.SourceID)?.EpisodeCount;
    }
  };
}

function providerName(p) {
  return { anilist: 'AniList', anidb: 'AniDB' }[p] || p.toUpperCase();
}

/** What the last refresh found wrong with the title's source, if anything. */
function sourceWarning(title, path, choose) {
  if (!title.SourceWarning) return [];
  const box = element('div', null, 'stack');
  box.setAttribute('role', 'status');
  box.append(element('p', title.SourceWarning, 'warning'), action('Choose another source', choose));
  if (title.SourceIssue === 'episodes') {
    box.append(action('Use the new episode list', async () => {
      if (!confirm('Use the provider’s new list? Episodes it no longer has are removed, unless a file holds them.')) return;
      const next = await api(path + '/source', { action: 'accept-episodes' });
      if (box.isConnected) await detail(next);
      await load();
    }));
  }
  return [box];
}

function sourceActions(title, data, path, redraw) {
  const box = element('div', null, 'stack');
  const plan = element('div');
  const name = providerName;
  const numbered = title.EpisodeProvider || title.SourceProvider;
  box.append(
    element('p', 'This title uses ' + name(title.SourceProvider) + ' ' + title.SourceID + '.' +
      (title.EpisodeProvider ? ' Its seasons and episodes come from ' + name(numbered) + ' ' + title.EpisodeID + '.' : '')),
    action('Check linked providers', async () => {
      const result = await api(path + '/source', { action: 'check', refresh: true });
      if (!box.isConnected) return;
      await redraw();
      $('notice').textContent = result.notes?.join(' ') || 'Linked provider details checked.';
    })
  );
  const alternatives = (data.IDs || []).filter(
    (id) =>
      ['tmdb', 'tvdb', 'anilist', ...(title.Kind === 'series' ? ['anidb'] : [])].includes(id.Provider) &&
      id.Provider !== title.SourceProvider
  );
  if (alternatives.length) {
    const select = choice(
      'Change metadata source',
      Object.fromEntries(alternatives.map((id, i) => [i, name(id.Provider) + ' ' + id.Value])),
      '0'
    );
    select.select.onchange = () => plan.replaceChildren();
    box.append(
      select.label,
      element('p', 'Changes the name, details' + (title.Kind === 'series' ? ', episodes' : '') + ' and the provider tag in the folder’s name.' +
        (alternatives.some((id) => ['anilist', 'anidb'].includes(id.Provider)) && title.Kind === 'series'
          ? ' AniList and AniDB list each season as a title of its own.' : '')),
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
    box.append(element('p', 'No other verified source is linked. Check linked providers to look for alternatives.'));
  }
  const listings = title.Kind === 'series'
    ? (data.IDs || []).filter((id) => ['tvdb', 'tmdb'].includes(id.Provider) && id.Provider !== numbered)
    : [];
  // Back to an anime entry's own numbers.
  if (title.EpisodeProvider && ['anilist', 'anidb'].includes(title.SourceProvider))
    listings.push({ Provider: title.SourceProvider, Value: title.SourceID });
  if (listings.length) {
    const plan = element('div');
    const select = choice('Seasons and episodes from', Object.fromEntries(listings.map((id, i) => [i, name(id.Provider) + ' ' + id.Value])), '0');
    select.select.onchange = () => plan.replaceChildren();
    box.append(
      select.label,
      element('p', 'Changes only how episodes are numbered, named and dated. The title, its folder and its artwork stay as they are.'),
      action('Preview episode change', async () => {
        plan.replaceChildren();
        const to = listings[select.select.value];
        const preview = await api(path + '/source', { action: 'preview', episodes: true, to });
        if (to === listings[select.select.value]) sourcePreview(plan, title, path, preview);
      }),
      plan
    );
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
    action(preview.Episodes ? 'Apply episode change' : 'Apply source change', async () => {
      if (
        !confirm(
          preview.Episodes
            ? 'Take seasons and episodes from ' + providerName(to.Provider) + '? Files marked needs_you will require manual review.'
            : 'Apply these metadata and folder changes? Files marked needs_you will require manual review.'
        )
      )
        return;
      const next = await api(path + '/source', { action: 'change', episodes: preview.Episodes, to, token: preview.Token });
      if (plan.isConnected) {
        if (next.Name) await detail(next);
        else $('content').replaceChildren(action('Reload title', () => detail(title)));
        if (next.NotificationWarning) $('notice').textContent = next.NotificationWarning;
      }
      await load();
    })
  );
}

function missingEpisodeList(title, path, count, fromFiles) {
  const box = element('div', null, 'stack noEpisodes');
  const result = element('div', null, 'stack');
  result.setAttribute('role','status');
  const source = providerName(title.SourceProvider);
  box.append(element('p', [
    count > 0 && source + ' reports ' + count + (count === 1 ? ' episode.' : ' episodes.'),
    title.SourceProvider === 'anilist'
      ? 'Names and air dates come from AniDB, or from a linked TVDB or TMDB listing.'
      : 'The episode list is unavailable, so we can’t tell how many aired.',
    fromFiles && 'For now, the episodes below come from your files.'
  ].filter(Boolean).join(' ')),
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
            ' episodes including specials. Review this change before applying it. The title and its folder stay as they are.'));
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

