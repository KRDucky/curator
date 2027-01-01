// Pending naming, import and probe contracts are simulated. No disk operations.
const assert = require('node:assert/strict');
module.exports = async function pendingContracts(p) {
  const button = (name) => p.getByRole('button', { name, exact: true });
  const probeChecks = await p.evaluate(() => {
    const file = {
      Path: '/movies/Example.mkv',
      Size: 1024,
      Quality: 'WEB-1080p',
      Probe: {
        container: 'matroska',
        duration: 91000000000,
        video: { codec: 'hevc', width: 3840, height: 2160, hdr: 'DV HDR10', dvProfile: 8 },
        audio: [{ codec: 'eac3', channels: '5.1', language: 'jpn' }],
        subtitles: [{ language: 'eng', forced: true }]
      }
    };
    return [mediaFileRow(file).textContent, mediaFileRow({ ...file, ProbeNeeded: true }).textContent,
      mediaFileRow({ ...file, ProbeError: 'Damaged' }).textContent,
      mediaFileRow({ ...file, ProbeError: 'Busy', ProbeNeeded: true }).textContent];
  });
  assert.match(probeChecks[0], /hevc.*3840 × 2160.*DV HDR10.*1 min 31 s.*jpn.*eac3.*5.1.*eng.*Forced/);
  assert.match(probeChecks[2], /Damaged.*when the file changes/);
  assert.match(probeChecks[3], /Busy.*automatically/);
  assert(!probeChecks[1].includes('hevc'));
  assert.match(probeChecks[1], /Media details pending/);
  assert.match(await p.evaluate(() => mediaFileRow({ Path: '/movie.mkv', Size: 1, ProbeNeeded: true }).textContent), /probing unavailable/);
  // One tag for each spoken language, but tracks without one aren't the same track.
  const audioTags = await p.evaluate(() => ['', 'und', undefined, 'jpn'].map((language) => {
    const audio = ['5.1', '2.0', '2.0', '1.0'].map((channels) => ({ codec: 'aac', channels, language }));
    return fileTags({ Probe: { audio } }).map((t) => t.textContent);
  }));
  for (const tags of audioTags.slice(0, 3)) assert.deepEqual(tags, ['Unknown AAC 5.1', 'Unknown AAC 2.0', 'Unknown AAC 2.0', '+1 audio']);
  assert.deepEqual(audioTags[3], ['Japanese AAC 5.1']);
  await p.route('**/api/v1/features', (r) => r.fulfill({ json: { naming: true, 'manual-import': true } }));
  let applied, correction, scans = 0, impacts = 0, importRevision = 'r1';
  await p.route('**/api/v1/manual-import*', (r) => {
    const body = r.request().postDataJSON();
    let json = { modes: ['adopt', 'copy', 'move', 'hardlink'] };
    if (r.request().url().includes('?id=')) {
      const rows = [
        { file: 'one.mkv', name: 'One', title: 't1', destination: '/movies/One.mkv' },
        { file: 'two.mkv', problem: 'Identity conflict' }
      ];
      if (!scans++) return r.fulfill({ json: { state: 'scanning', completed: 0, total: 2 } });
      const offset = Number(new URL(r.request().url()).searchParams.get('offset'));
      if (correction && offset && importRevision === 'r2') importRevision = 'r3';
      if (importRevision === 'r3') rows.push({ file: 'new.mkv', title: 't3', name: 'New' });
      const end = offset === 0 ? 1 : rows.length;
      json = applied
        ? { state: 'done', completed: 1, total: 1 }
        : { state: 'ready', revision: importRevision, more: end < rows.length, rows: rows.slice(offset, end) };
    }
    if (body?.action === 'preview') json = { id: 'test' };
    if (body?.action === 'correct') {
      correction = body.corrections[0];
      importRevision = 'r2';
    }
    if (body?.action === 'apply') {
      applied = body;
      json = { id: 'test' };
    }
    return r.fulfill({ json });
  });
  let releasePreview, releaseLibrary;
  const pendingPreview = new Promise(resolve => { releasePreview = resolve; });
  const pendingLibrary = new Promise(resolve => { releaseLibrary = resolve; });
  let delayed = false, renamed, confirmation;
  await p.route('**/api/v1/naming?*', async (r) => {
    const body = r.request().postDataJSON();
    if (body?.formats?.file === 'Invalid') return r.fulfill({ json: { errors: { file: 'Missing episode number' } } });
    if (body?.action === 'rename') {
      renamed = body;
      return r.fulfill({ json: { id: 'rename' } });
    }
    const query = new URL(r.request().url()).searchParams;
    if (query.get('id') === 'rename') return r.fulfill({ json: { state: 'done' } });
    if (renamed && query.has('id')) return r.fulfill({ json: { state: 'ready', revision: 'r3', rows: [{ from: 'x', problem: 'Conflict' }] } });
    if (body?.formats?.file === 'Changed') {
      delayed = true;
      await pendingPreview;
    } else if (delayed && !body) await pendingLibrary;
    if (r.request().url().includes('&id=') && !impacts++)
      return r.fulfill({ json: { state: 'running' } });
    const json = r.request().url().includes('&id=')
      ? Number(query.get('offset'))
        ? { state: 'ready', revision: 'r2', rows: [{ from: 'd.mkv', problem: 'Occupied' }] }
        : { state: 'ready', more: true, rows: [{ from: 'a.mkv', to: 'b.mkv' }, { from: 'c.mkv', problem: 'Probe required' }], revision: 'r2' }
      : body?.action === 'impact'
        ? { id: 'impact' }
        : body
          ? {
              preview: [body.formats.file + '.mkv'],
              changes: [{ from: 'a.mkv', to: 'b.mkv' }],
              revision: 'r2'
            }
          : {
              fields: [{ id: 'file', label: 'File format', value: 'Base' }],
              tokens: [{ token: '{Year}', description: 'Release year' }]
            };
    return r.fulfill({ json });
  });
  await p.reload();
  await p.getByText('The Glass Harbor').first().waitFor();
  await p.locator('#menu').click();
  await p.locator('#manual').click();
  await button('Add a file').click();
  const mount = await p.locator('.picker-list button').first().innerText();
  const containerPath = p.getByLabel('Open container path');
  await containerPath.fill(mount + '/../outside');
  await containerPath.press('Enter');
  await p.getByText(/Choose a container path under/).waitFor();
  await containerPath.fill(mount + '/Example2/Example.mkv');
  await containerPath.press('Enter');
  await p.locator('dialog.picker').waitFor({ state: 'detached' });
  assert.equal(await p.getByLabel('Source file').inputValue(), mount + '/Example2/Example.mkv');
  await button('Remove file').click();
  await p.getByLabel('Source folder').fill('/data/incoming');
  await p.locator('#content').getByRole('combobox', { name: 'Library', exact: true }).selectOption('movies');
  await button('Preview files').click();
  await p.getByText('scanning · 0 of 2').waitFor();
  assert(await button('Preview files').isDisabled());
  await p.getByLabel('Select all', { exact: true }).uncheck();
  await button('Load more').click();
  await p.getByText('Identity conflict').waitFor();
  assert(!(await p.getByLabel('two.mkv').isChecked()));
  await p.getByLabel('Select all', { exact: true }).check();
  assert(await button('Confirm import').isDisabled());
  await p.getByLabel('two.mkv').uncheck();
  assert(await button('Confirm import').isEnabled());
  await p.getByText('Review title and episodes').first().click();
  await p.getByLabel('Find a library title').first().fill('Glass Harbor');
  await button('Find titles').click();
  await p.getByRole('button', { name: /^The Glass Harbor ·/ }).click();
  await button('Use this match').click();
  await p.getByText(/Review updated matches/).waitFor();
  assert.equal(correction.file, 'one.mkv');
  const restarted = p.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname.endsWith('/manual-import') && url.searchParams.get('offset') === '0';
  });
  await button('Load more').click();
  await restarted;
  await button('Load more').click();
  await p.getByText('Identity conflict').waitFor();
  assert(!(await p.getByLabel('two.mkv').isChecked()));
  assert(await p.getByLabel('one.mkv').isChecked());
  assert(!(await p.getByLabel('new.mkv').isChecked()));
  p.once('dialog', (d) => d.accept());
  await button('Confirm import').click();
  await p.getByText('done · 1 of 1').waitFor();
  assert.deepEqual(applied.selected, ['one.mkv']);
  assert.equal(applied.revision, 'r3');
  await p.locator('#close').click();
  if (!(await p.locator('#settingsHome').isVisible())) await p.locator('#menu').click();
  await p.locator('#settingsHome').click();
  await p.locator('.settings-area button').filter({ hasText: 'Naming' }).click();
  await p.getByText('Base.mkv').waitFor();
  await p.getByLabel('Find a token').fill('year');
  await p.getByRole('button', { name: /Release year/ }).click();
  await p.getByText(/Year.*mkv/).waitFor();
  await button('Preview existing files').click();
  await p.getByText('running', { exact: true }).waitFor();
  assert(await p.getByLabel('Find a token').isDisabled());
  await p.getByText('Probe required').waitFor();
  assert.equal(await button('Rename files').count(), 0);
  await button('Load more').click();
  await p.getByText('1 ready to rename · 2 skipped').waitFor();
  p.once('dialog', d => { confirmation = d.message(); return d.accept(); });
  await button('Rename files').click();
  await button('Undo rename').waitFor();
  assert.match(confirmation, /1 ready to rename · 2 skipped/);
  assert.equal(renamed.revision, 'r2');
  assert.equal(renamed.titles, 'all');
  await button('Preview existing files').click();
  await p.getByText('0 ready to rename · 1 skipped').waitFor();
  assert.equal(await button('Rename files').count(), 0);
  await p.getByLabel('File format').fill('Invalid');
  await p.getByText('Missing episode number').waitFor();
  assert.equal(await p.getByLabel('File format').getAttribute('aria-invalid'), 'true');
  assert.equal(await button('Rename files').count(), 0);
  const request = p.waitForRequest(r => r.url().includes('/naming?') && r.postDataJSON()?.formats?.file === 'Changed');
  await p.getByLabel('File format').fill('Changed');
  await request;
  assert.equal(await button('Rename files').count(), 0);
  const tabs = p.getByRole('group', { name: 'Library', exact: true });
  const target = tabs.locator('button[aria-pressed=false]').first();
  const value = await target.getAttribute('value');
  p.once('dialog', d => d.accept());
  await target.click();
  await p.getByText('Loading formats…').waitFor();
  releasePreview();
  await p.getByText('Changed.mkv').waitFor();
  // Only the pending library load may unlock the other tabs.
  assert(await tabs.locator('button[aria-pressed=false]').nth(1).isDisabled());
  assert.equal(await p.getByText('Loading formats…').count(), 1);
  releaseLibrary();
  await p.getByText('Base.mkv').waitFor();
  assert.equal(await tabs.locator('button[aria-pressed=true]').getAttribute('value'), value);
  console.log('Fixture only: conflict, selection recheck, revision, token insertion and stale impact OK');
};
