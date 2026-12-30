'use strict';

// The server resolves files and identities. A selected set always needs a
// fresh preview before it can be submitted, including after any correction.
async function manualImport(title) {
  openPanel('Manual import');
  const page = element('section', null, 'stack');
  $('content').append(page);
  const endpoint = 'manual-import';
  const [schema, folders] = await Promise.all([api(endpoint), api('manage')]);
  if (!page.isConnected) return;
  const folder = localPath(field('Source folder', 'text', '/data/downloads'));
  const shelf = libraryPicker();
  if (title) {
    shelf.select.value = title.Library;
    shelf.select.disabled = true;
  }
  const root = choice('Destination root', {}, '');
  const extra = element('div', null, 'stack');
  function addFile() {
    const file = localPath(field('Source file', 'text'), true);
    const row = element('div', null, 'stack');
    row.append(
      file.label,
      action('Remove file', () => {
        row.remove();
        invalidate();
      })
    );
    extra.append(row);
    browsePath(file.input, true);
  }
  const labels = { adopt: 'Adopt in place', copy: 'Copy', move: 'Move', hardlink: 'Hardlink' };
  const methods = Object.fromEntries(
    schema.modes.filter((m) => Object.hasOwn(labels, m)).map((m) => [m, labels[m]])
  );
  const mode = choice('Import method', methods, methods.copy ? 'copy' : schema.modes[0]);
  const explanation = element('p');
  const recursive = field('Include subfolders', 'checkbox');
  const rename = field('Use library naming', 'checkbox');
  const sidecars = field('Include associated sidecars', 'checkbox');
  const settings = element('fieldset', null, 'stack');
  const review = element('section', null, 'stack');
  const status = element('p');
  status.setAttribute('role', 'status');
  const progress = element('section', null, 'stack');
  let version = 0;
  function invalidate() {
    version++;
    review.replaceChildren();
    status.textContent = '';
    progress.replaceChildren();
  }
  function configure() {
    invalidate();
    const adopt = mode.select.value === 'adopt';

    root.label.hidden = adopt;
    root.select.replaceChildren(new Option('Automatic', ''));
    for (const r of folders.roots || [])
      if (r.Library === shelf.select.value) root.select.add(new Option(r.Path, r.ID));
    if (title) {
      root.select.value = title.RootFolderID;
      root.select.disabled = true;
    }
    rename.input.disabled = adopt || !features.naming;
    if (rename.input.disabled) rename.input.checked = false;
    explanation.textContent = {
      adopt: 'Index existing files under a library root. Files stay where they are.',
      copy: 'Keep the originals and use additional space for copies.',
      move: 'Move files into the library. Originals leave the source folder.',
      hardlink: 'Keep both paths on one filesystem. Changes to the file affect both links.'
    }[mode.select.value];
  }
  settings.append(
    element('legend', title ? 'Import for ' + title.Name : 'Choose files'),
    folder.label,
    recursive.label,
    extra,
    action('Add a file', addFile),
    shelf.label,
    mode.label,
    explanation,
    root.label,
    rename.label,
    sidecars.label
  );
  settings.oninput = invalidate;
  mode.select.onchange = shelf.select.onchange = configure;
  configure();
  async function preview() {
    const paths = [folder.input.value, ...Array.from(extra.querySelectorAll('input'), (i) => i.value)].filter(
      Boolean
    );
    if (!paths.length || paths.some((p) => !p.startsWith('/')))
      throw new Error('Choose files or a folder inside Curator.');
    const token = ++version;
    review.replaceChildren();
    progress.replaceChildren();
    status.textContent = 'Starting scan…';
    const job = await api(endpoint, {
      action: 'preview',
      paths: [...new Set(paths)],
      root: mode.select.value === 'adopt' ? undefined : root.select.value || undefined,
      title: title?.ID,
      mode: mode.select.value,
      recursive: recursive.input.checked,
      library: shelf.select.value,
      rename: rename.input.checked,
      sidecars: sidecars.input.checked
    });
    if (token === version) await follow(job.id);
  }
  async function follow(id, prior = null) {
    const token = ++version;
    review.replaceChildren();
    progress.replaceChildren();
    const current = () => token === version && page.isConnected;
    const active = () => current() && settings.isConnected;
    const stop = action('Cancel job', async () => {
      if (!current() || !confirm('Cancel remaining work? Completed files may stay in place.')) return;
      await api(endpoint, { action: 'cancel', id });
      if (current()) await follow(id);
    });
    async function update(offset = 0, expected) {
      if (!current()) return;
      const job = await api(endpoint + '?' + new URLSearchParams({ id, offset }));
      if (!active()) return;
      status.textContent = [job.state, job.completed + ' of ' + job.total, job.message]
        .filter(Boolean)
        .join(' · ');
      if (['scanning', 'importing', 'queued', 'pending'].includes(job.state)) {
        progress.replaceChildren(stop);
        await new Promise((resolve) => setTimeout(resolve, 1500));
        if (active()) await update();
        return;
      }
      progress.replaceChildren();
      if (offset && expected !== job.revision) return follow(id, selections());
      const rows = job.rows || [];
      if (job.state === 'ready') renderReview(rows, job, offset);
      else {
        for (const row of rows)
          review.append(
            element(
              'p',
              [row.file, row.state, row.problem || row.destination].filter(Boolean).join(' · '),
              row.problem ? 'bad' : 'line'
            )
          );
        if (job.state === 'failed')
          progress.append(
            action('Retry', async () => {
              if (!confirm('Retry failed work?')) return;
              const retry = await api(endpoint, { action: 'retry', id });
              if (current()) await follow(retry.id || id);
            })
          );
        if (job.state === 'done') await load();
      }
      if (job.more && rows.length)
        progress.append(action('Load more', () => update(offset + rows.length, job.revision)));
    }
    const checks = [];
    let selectNewRows = prior === null;
    function selections() {
      const saved = new Map(prior);
      for (const check of checks) saved.set(check.file, check.input.checked);
      return saved;
    }
    const selected = new Set();
    const all = field('Select all', 'checkbox');
    const lines = element('div', null, 'stack');
    let revision,
      complete = false;
    const execute = action('Confirm import', async () => {
      if (!current() || !complete || !revision || !selected.size) return;
      if (
        !confirm(
          'Import ' + selected.size + ' reviewed files? Check the destination names before continuing.'
        )
      )
        return;
      settings.disabled = true;
      review.replaceChildren();
      try {
        const result = await api(endpoint, { action: 'apply', id, revision, selected: [...selected] });
        if (current()) await follow(result.id || id);
      } catch (e) {
        if (current()) status.textContent = e.message + ' Check recent imports before retrying.';
      } finally {
        if (current()) settings.disabled = false;
      }
    });
    function refresh() {
      all.input.checked = selected.size === checks.length;
      all.input.indeterminate = !!selected.size && !all.input.checked;
      const conflicts = checks.filter((c) => c.problem && selected.has(c.file)).length;
      execute.disabled = !complete || !revision || !selected.size || !!conflicts;
      status.textContent =
        selected.size +
        ' selected · ' +
        conflicts +
        ' unresolved in selection' +
        (prior ? ' · Review updated matches. New files start unselected.' : '') +
        (complete ? '' : ' · Review remaining files before importing.');
    }
    all.input.onchange = () => {
      prior = null;
      selectNewRows = all.input.checked;
      for (const c of checks) {
        c.input.checked = all.input.checked;
        if (c.input.checked) selected.add(c.file);
        else selected.delete(c.file);
      }
      refresh();
    };
    function renderReview(rows, job, offset) {
      revision = job.revision;
      complete = !job.more;
      if (!offset) review.append(all.label, lines, execute, stop);
      const episodeLists = new Map();
      function describe(row, line) {
        if (!row.episodes?.length) return;
        const detail = element('p', row.episodes.join(' · '));
        line.append(detail);
        if (!row.title) return;
        if (!episodeLists.has(row.title))
          episodeLists.set(
            row.title,
            api('titles/' + encodeURIComponent(row.title) + '/episodes').then(
              (data) =>
                new Map(
                  (data.episodes || []).map((ep) => [
                    ep.ID,
                    'S' + ep.Season + 'E' + ep.Number + ' ' + ep.Name
                  ])
                )
            )
          );
        episodeLists
          .get(row.title)
          .then((names) => {
            detail.textContent = row.episodes.map((id) => names.get(id) || id).join(' · ');
          })
          .catch(() => {
            detail.textContent = 'Episode details unavailable · ' + row.episodes.join(' · ');
          });
      }
      for (const row of rows) {
        const line = element('section', null, 'line');
        const pick = field(row.file, 'checkbox');
        const problem =
          row.problem ||
          (!row.title
            ? 'Unidentified title'
            : title && row.title !== title.ID
              ? 'Different title. Review the match.'
              : '');
        checks.push({ file: row.file, input: pick.input, problem });
        pick.input.checked = prior?.get(row.file) ?? selectNewRows;
        if (pick.input.checked) selected.add(row.file);
        pick.input.onchange = () => {
          if (pick.input.checked) selected.add(row.file);
          else selected.delete(row.file);
          refresh();
        };
        line.append(
          pick.label,
          element('b', [row.name, row.quality, libraries[row.library]].filter(Boolean).join(' · '))
        );
        describe(row, line);
        if (row.destination) line.append(element('code', row.destination));
        if (row.existing) line.append(element('p', 'Existing · ' + row.existing));
        if (problem) line.append(element('p', problem, 'bad'));
        for (const warning of row.warnings || []) line.append(element('p', warning, 'warning'));
        for (const file of row.sidecars || []) line.append(element('small', file));
        const lib = row.library || shelf.select.value;
        line.append(
          correctImport(row, lib, title, async (fix) => {
            if (!current()) return;
            execute.disabled = true;
            revision = null;
            await api(endpoint, { action: 'correct', id, corrections: [{ ...fix, library: lib }] });
            if (current()) await follow(id, selections());
          })
        );
        lines.append(line);
      }
      refresh();
    }
    settings.disabled = true;
    try {
      await update();
    } catch (e) {
      if (current()) status.textContent = e.message + ' Check recent imports before retrying.';
    } finally {
      if (current()) settings.disabled = false;
    }
  }
  settings.append(action('Preview files', preview));
  page.append(settings, status, review, progress);
  if (schema.jobs?.length) {
    const history = element('details');
    history.append(element('summary', 'Recent imports'));
    for (const j of schema.jobs)
      history.append(
        action(j.state + ' · ' + j.completed + ' of ' + j.total + ' · ' + j.id, () => follow(j.id))
      );
    page.append(history);
  }
}
function correctImport(row, lib, fixed, save) {
  const panel = element('details');
  const term = field('Find a library title', 'search');
  const matches = element('div');
  const episodes = element('div', null, 'results');
  panel.append(element('summary', 'Review title and episodes'));
  let revision = 0;
  async function choose(t) {
    const token = ++revision;
    episodes.replaceChildren(element('h3', t.Name));
    const ids = new Set(t.ID === row.title ? row.episodes || [] : []);
    if (!lib.includes('movies')) {
      const data = await api('titles/' + t.ID + '/episodes');
      if (token !== revision) return;
      for (const ep of data.episodes || []) {
        const option = field('S' + ep.Season + 'E' + ep.Number + ' · ' + ep.Name, 'checkbox');
        option.input.checked = ids.has(ep.ID);
        option.input.onchange = () => {
          if (option.input.checked) ids.add(ep.ID);
          else ids.delete(ep.ID);
        };
        episodes.append(option.label);
      }
    }
    episodes.append(
      action('Use this match', async () => {
        if (!lib.includes('movies') && !ids.size) throw new Error('Choose at least one episode.');
        await save({ file: row.file, title: t.ID, episodes: [...ids] });
        panel.open = false;
      })
    );
  }
  if (fixed) panel.append(action(fixed.Name, () => choose(fixed)));
  else
    panel.append(
      term.label,
      action('Find titles', async () => {
        const data = await api('titles?' + new URLSearchParams({ library: lib, search: term.input.value }));
        matches.replaceChildren();
        for (const t of data.titles || [])
          matches.append(action(t.Name + ' · ' + (t.Year || '') + ' · ' + t.ID, () => choose(t)));
        if (!matches.children.length) matches.textContent = 'No matches in this library.';
      }),
      matches
    );
  panel.append(episodes);
  return panel;
}
document.addEventListener('DOMContentLoaded', () => {
  $('manual').onclick = () =>
    manualImport().catch((e) => {
      $('notice').textContent = e.message;
    });
});
