// Importing a folder, from an empty account to titles on the shelf. Only what
// the metadata providers would answer is simulated.
// web/tests/beta.sh folders
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const out = process.env.CURATOR_SHOTS;
if (out) fs.mkdirSync(out, { recursive: true });
const media = process.env.CURATOR_BROWSE_ROOTS;
for (const folder of ['Second Shore (2020) {tmdb-9124}', 'The Long Tide (2021) {tmdb-9126}', 'Lanterns', 'Notes {tmdb-9125}']) {
  fs.mkdirSync(path.join(media, folder));
  if (!folder.startsWith('Notes')) fs.writeFileSync(path.join(media, folder, folder.split(' {')[0] + '.mkv'), 'x');
}
fs.writeFileSync(path.join(media, 'loose.mkv'), 'x');
const before = fs.readdirSync(media, { recursive: true }).sort();
(async () => {
  const browser = await chromium.launch({ channel: 'chromium' });
  try {
    const p = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
    p.setDefaultTimeout(15000);
    const errors = [];
    p.on('pageerror', (e) => errors.push(e.message));
    const shot = async (name) => { if (out) await p.screenshot({ path: path.join(out, name + '.png') }); };
    await p.goto('http://127.0.0.1:5598/');
    await p.getByText('Create the admin account').waitFor();
    await p.locator('[name=username]').fill('testadmin');
    for (const name of ['password', 'confirm']) await p.locator('[name=' + name + ']').fill('disposable test account');
    await p.locator('#submit').click();
    await p.getByText('The Glass Harbor').first().waitFor();
    const button = (name, exact = true) => p.getByRole('button', { name, exact });

    await p.route('**/api/v1/folder-import?*', async (r) => {
      const response = await r.fetch(), page = await response.json();
      for (const row of page.rows) if (row.path.endsWith('/Lanterns') && row.state === 'unsure') {
        row.reason = '2 titles are named "Lanterns"; pick one';
        row.candidates = [{ id: { Provider: 'tmdb', Value: '9125' }, name: 'Paper Lanterns', year: 2018 }, { id: { Provider: 'tmdb', Value: '9126' }, name: 'The Long Tide', year: 2021 }];
      }
      await r.fulfill({ response, json: page });
    });
    await p.locator('#importLibrary').click();
    const from = p.getByLabel('Import from');
    assert.equal(await from.inputValue(), 'folder');
    for (const app of ['sonarr', 'radarr', 'scryer']) {
      await from.selectOption(app);
      await p.getByLabel('Server URL').waitFor();
      assert(await p.getByText('Add a folder', { exact: true }).isHidden());
    }
    await from.selectOption('folder');
    await button('Show list for ' + media).click();
    await p.getByText('Not scanned yet.').waitFor();
    await button('Scan').click();

    const row = (name) => p.locator('.found > li').filter({ has: p.locator('.folder b', { hasText: name }) });
    await p.getByText('4 new folders · 1 already in Curator').waitFor({ timeout: 90000 });
    await p.getByText('1 video directly in this folder').waitFor();
    if (process.env.DEBUG_ROWS) console.log(await p.locator('.found').innerText());
    await row('Second Shore').getByText('TMDB 9124 · tmdb-9124 tag').waitFor();
    assert(await row('Second Shore').getByRole('checkbox').isChecked());
    assert.equal(await row('Notes').getByRole('checkbox').isChecked(), false); // nothing to import in it
    const lanterns = row('Lanterns');
    await lanterns.getByText('2 titles are named "Lanterns"; pick one.').waitFor();
    assert(await lanterns.getByRole('checkbox').isDisabled());
    await shot('folders-list');
    await button('Import 2 titles').waitFor();
    await lanterns.getByLabel('Title for Lanterns', { exact: true }).selectOption({ label: 'Paper Lanterns (2018) · TMDB 9125' });
    await lanterns.getByText('TMDB 9125 · your choice').waitFor();
    await button('Import 3 titles').waitFor();
    await lanterns.getByRole('button', { name: 'Clear' }).click();
    await p.route('**/api/v1/manage', (r) => r.request().method() === 'POST' ?
      r.fulfill({ json: { Results: [{ Name: 'Paper Lanterns', Year: 2018, ID: { Provider: 'tmdb', Value: '9125' } }] } }) : r.fallback());
    await button('Search for the title for Lanterns').click();
    await lanterns.getByRole('button', { name: 'Search', exact: true }).click();
    await shot('folders-search');
    await button('Use Paper Lanterns (2018) TMDB 9125').click();
    await p.unroute('**/api/v1/manage');

    // Choices for all ticked folders, then one of them on its own.
    const bulk = p.locator('.bulk');
    await bulk.getByLabel('Track').selectOption('none');
    await bulk.getByLabel('Quality profile').selectOption({ label: 'Films in HD' });
    await p.getByLabel('Track for Lanterns').selectOption('all');
    assert.equal(await p.getByLabel('Track for Second Shore').inputValue(), 'none');
    await row('The Long Tide').getByRole('checkbox').uncheck();
    await shot('folders-ready');
    // What the shelf behind the panel asks for.
    let shelf = [];
    p.on('request', (r) => { if (r.url().includes('/api/v1/titles?library=')) shelf.push(new URL(r.url()).searchParams); });
    const sent = p.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/folder-import'));
    await button('Import 2 titles').click();
    const body = (await sent).postDataJSON();
    assert.equal(body.rows.length, 2);
    assert.deepEqual(body.rows.map((r) => [r.track, !!r.profile, r.match?.value]).sort(), [['all', true, '9125'], ['none', true, undefined]]);

    await row('Second Shore').getByText('Imported', { exact: true }).waitFor();
    await row('Lanterns').getByText('Imported', { exact: true }).waitFor();
    await row('The Long Tide').getByText('Ready', { exact: true }).waitFor();
    await p.getByText('2 new folders · 3 already in Curator').waitFor();
    assert(await button('Import 0 titles').isDisabled()); // what was left out stays out

    // Closing the import panel, and nothing before, reads the shelf again as it was set.
    assert.equal(shelf.length, 0);
    await p.evaluate(() => { $('search').value = 'Lanterns'; $('tracked').value = 'true'; offset = 60; });
    await p.locator('#close').click();
    await p.locator('#list [data-title]').filter({ hasText: 'Paper Lanterns' }).waitFor();
    assert.deepEqual([shelf[0].get('search'), shelf[0].get('tracked'), shelf[0].get('offset')], ['Lanterns', 'true', '60']);
    await p.evaluate(() => { $('search').value = $('tracked').value = ''; importPage(); });
    await button('Show list for ' + media).click();
    await row('Lanterns').getByText('Imported', { exact: true }).waitFor();
    await shot('folders-done');
    await p.setViewportSize({ width: 390, height: 844 });
    await shot('folders-phone');
    assert(await p.evaluate(() => document.querySelector('dialog').scrollWidth <= document.querySelector('dialog').clientWidth));
    await p.setViewportSize({ width: 1440, height: 1000 });
    const titles = await p.evaluate(() => api('titles?search=').then((d) => d.titles));
    const of = (name) => titles.find((t) => t.Name === name);
    assert.equal(of('Second Shore').Tracked, false);
    assert.equal(of('Paper Lanterns').Tracked, true);
    assert.equal(of('The Long Tide'), undefined);
    const detail = await p.evaluate((id) => api('titles/' + id), of('Paper Lanterns').ID);
    assert.equal(detail.assigned, 'title');
    assert.deepEqual(fs.readdirSync(media, { recursive: true }).sort(), before); // nothing moved

    shelf = [];
    // The panel reopening as a title page, and that page closing, leave the shelf alone.
    await row('Lanterns').getByRole('button', { name: 'Open title' }).click();
    await p.locator('#detailName').filter({ hasText: 'Paper Lanterns' }).waitFor();
    // The user's own AniDB account for looking up files.
    await p.locator('#close').click();
    await p.waitForTimeout(500);
    assert.equal(shelf.length, 0);
    await p.evaluate(() => preferencesPage('Metadata providers'));
    const mode = p.getByLabel('Check files at AniDB');
    await mode.waitFor();
    assert.equal(await mode.inputValue(), 'off');
    await mode.selectOption('unsure');
    await button('Save file check').click();
    await p.getByText(/^To check files, enter your AniDB user name/).waitFor();
    await p.getByLabel('AniDB user name').fill('someone');
    await p.getByLabel('AniDB password').fill('disposable');
    await p.getByLabel('UDP client name').fill('testudp');
    await p.getByLabel('UDP client version').fill('1');
    await button('Save file check').click();
    await p.getByText(/sends your password unencrypted/).waitFor();
    assert.equal(await p.getByLabel('AniDB password').inputValue(), '');
    await p.getByLabel('UDP API key (optional)').fill('disposable');
    await button('Save file check').click();
    await p.getByText(/sends your password unencrypted/).waitFor({ state: 'detached' });
    assert(!(await (await p.request.get('http://127.0.0.1:5598/api/v1/anidb')).text()).includes('disposable'));
    await p.getByLabel('UDP client name').scrollIntoViewIfNeeded();
    await shot('anidb-files');
    await p.setViewportSize({ width: 390, height: 844 });
    await p.getByLabel('UDP client name').scrollIntoViewIfNeeded();
    await shot('anidb-files-phone');
    assert(await p.evaluate(() => document.querySelector('dialog').scrollWidth <= document.querySelector('dialog').clientWidth));
    await p.setViewportSize({ width: 1440, height: 1000 });
    await button('Remove password').click();
    await p.waitForFunction(() => document.querySelector('#content form select')?.value === 'off');
    await p.locator('#close').click();
    await p.waitForTimeout(500);
    assert.equal(shelf.length, 0); // nor does closing another panel read it

    // A list whose files are still being checked, then the answer.
    await p.unroute('**/api/v1/folder-import?*');
    let answered = false, rescanned = false;
    const folder = (id, name, extra) => ({ id, path: '/anime/' + name, files: 12, provider: 'tvdb', providerID: '700' + id, name, year: 2015, matchedBy: 'title and year', reason: '',
      candidates: [], state: 'found', track: 'all', message: '', fileCheck: answered ? 'done' : 'waiting', checkNote: '', ...extra });
    await p.route('**/api/v1/folder-import?*', (r) => r.fulfill({ json: rescanned ? {
      scan: { id: '2', state: 'ready', total: 1, existing: 0, loose: 0, message: '' }, counts: { found: 1 }, checking: 0, more: false,
      rows: [folder('9', 'Newly Found', { fileCheck: 'done' })],
    } : {
      scan: { id: '1', state: 'ready', total: 4, existing: 0, loose: 0, message: '' }, counts: answered ? { found: 4 } : { unsure: 1, found: 3 }, checking: answered ? 0 : 4, more: false,
      rows: [
        folder('2', 'Nobody Knows', answered ? { providerID: '5000', name: 'Show Two', matchedBy: 'file known to AniDB as anidb-100', fileCheck: 'matched' } :
          { provider: '', providerID: '', name: '', year: 0, matchedBy: '', reason: 'no series named "Nobody Knows" found', state: 'unsure' }),
        folder('3', 'Left Alone'), folder('4', 'Ticked Early'), folder('5', 'Left Out'),
      ] } }));
    await p.evaluate(() => importPage());
    await button('Show list for /anime').click();
    await p.getByText('Checking files at AniDB · 4 folders left').waitFor();
    // What still waits for AniDB isn't ticked by itself. The user's ticks stay.
    const tick = (name) => row(name).getByRole('checkbox');
    for (const name of ['Left Alone', 'Ticked Early', 'Left Out']) assert.equal(await tick(name).isChecked(), false, name);
    await tick('Ticked Early').check();
    await tick('Left Out').check();
    await tick('Left Out').uncheck();
    await p.evaluate(() => document.activeElement.blur());
    await shot('folders-checking');
    answered = true;
    await p.getByText('TVDB 5000 · file known to AniDB as anidb-100').waitFor({ timeout: 20000 });
    await button('Import 3 titles').waitFor();
    for (const [name, on] of [['Nobody Knows', true], ['Left Alone', true], ['Ticked Early', true], ['Left Out', false]]) assert.equal(await tick(name).isChecked(), on, name);
    // Scanned again elsewhere while this list is open: only the new list counts.
    answered = false;
    await p.evaluate(() => importPage());
    await button('Show list for /anime').click();
    await row('Left Alone').waitFor();
    rescanned = true;
    await row('Newly Found').waitFor({ timeout: 20000 });
    assert.equal(await p.locator('.found > li').count(), 1);
    await button('Import 1 title').waitFor();

    // One failed read offers Try again, and what the user chose stays through it.
    await p.unroute('**/api/v1/folder-import?*');
    let fail = false, later = false;
    await p.route('**/api/v1/folder-import?*', (r) => {
      if (fail) { fail = false; return r.fulfill({ status: 500, json: { error: 'The list is busy.' } }); }
      return r.fulfill({ json: {
        scan: { id: '3', state: 'ready', total: 2, existing: 0, loose: 0, message: '' }, counts: { unsure: 1, found: 1 }, checking: later ? 0 : 1, more: false,
        rows: [
          folder('6', 'Unclear', { provider: '', providerID: '', name: '', year: 0, matchedBy: '', state: 'unsure', fileCheck: '',
            candidates: [{ id: { Provider: 'tmdb', Value: '9125' }, name: 'Paper Lanterns', year: 2018 }] }),
          folder('7', 'Known', { fileCheck: '', matchedBy: later ? 'tvdb-7007 tag' : 'title and year' }),
        ] } });
    });
    await p.evaluate(() => importPage());
    await button('Show list for ' + media).click();
    await row('Unclear').getByLabel('Title for Unclear', { exact: true }).selectOption({ label: 'Paper Lanterns (2018) · TMDB 9125' });
    await row('Known').getByRole('checkbox').uncheck();
    await p.getByLabel('Track for Unclear').selectOption('none');
    await p.getByLabel('Quality profile for Unclear').selectOption({ label: 'Films in HD' });
    const chosen = async () => {
      await row('Unclear').getByText('TMDB 9125 · your choice').waitFor();
      assert(await row('Unclear').getByRole('checkbox').isChecked());
      assert.equal(await row('Known').getByRole('checkbox').isChecked(), false);
      assert.equal(await p.getByLabel('Track for Unclear').inputValue(), 'none');
      assert.equal(await p.getByLabel('Quality profile for Unclear').locator('option:checked').textContent(), 'Films in HD');
    };
    fail = later = true; // the next look at the files fails
    await button('Try again').waitFor({ timeout: 20000 });
    await p.getByText('The list is busy.').waitFor();
    await chosen();
    await button('Try again').click();
    await row('Known').getByText('TVDB 7007 · tvdb-7007 tag').waitFor();
    await button('Try again').waitFor({ state: 'detached' });
    assert(await p.getByText('The list is busy.').isHidden());
    await chosen();
    await button('Import 1 title').waitFor();

    // The profiles can fail to load too.
    await p.evaluate(() => importPage());
    await button('Show list for ' + media).waitFor();
    await p.route('**/api/v1/profiles?*', (r) => r.fulfill({ status: 500, json: { error: 'No profiles just now.' } }), { times: 1 });
    await button('Show list for ' + media).click();
    await p.getByText('No profiles just now.').waitFor();
    assert(await p.getByText('Reading the list…').isHidden());
    await button('Try again').click();
    await row('Known').waitFor();

    // An import that finishes rereads the folder rows, and leaves the library page alone.
    await p.unroute('**/api/v1/folder-import?*');
    let phase = 'checking';
    await p.route('**/api/v1/folder-import?*', (r) => {
      const offset = Number(new URL(r.request().url()).searchParams.get('offset'));
      if (fail && !offset) { fail = false; return r.fulfill({ status: 500, json: { error: 'The list is busy.' } }); }
      const importing = phase === 'importing', done = phase === 'done';
      const rows = [
        folder('8', 'Going In', { fileCheck: '', state: done ? 'imported' : importing ? 'importing' : 'found' }),
        folder('9', 'Staying Out', { fileCheck: '' }),
      ];
      return r.fulfill({ json: {
        scan: { id: '4', state: importing ? 'importing' : 'ready', total: 2, existing: 0, loose: 0, message: '' },
        counts: done ? { imported: 1, found: 1 } : importing ? { importing: 1, found: 1 } : { found: 2 },
        checking: phase === 'checking' ? 1 : 0, more: false, rows: rows.slice(offset),
      } });
    });
    await p.evaluate(() => importPage());
    await button('Show list for ' + media).click();
    await row('Staying Out').getByRole('checkbox').uncheck();
    await p.getByLabel('Track for Staying Out').selectOption('none');
    let titleReads = 0;
    p.on('request', (r) => { if (r.url().includes('/api/v1/titles?')) titleReads++; });
    await p.evaluate(() => {
      const real = load;
      window.loads = 0;
      window.load = (...args) => { window.loads++; return real(...args); };
      document.title = 'Before the import';
      document.querySelector('.found').dataset.kept = 'yes';
    });
    phase = 'importing'; // started elsewhere, seen at the next look
    await p.getByText('1 folder left. You can close this window.').waitFor({ timeout: 20000 });
    phase = 'done';
    fail = true; // the reread of the rows fails once
    await button('Try again').waitFor();
    const leftOut = async () => {
      assert.equal(await row('Staying Out').getByRole('checkbox').isChecked(), false);
      assert.equal(await p.getByLabel('Track for Staying Out').inputValue(), 'none');
    };
    await button('Try again').click();
    await row('Going In').getByText('Imported', { exact: true }).waitFor();
    await leftOut();
    assert(await p.locator('.found[data-kept]').isVisible()); // the same list, not a new one
    assert.deepEqual([await p.evaluate(() => window.loads), titleReads, await p.title()], [0, 0, 'Before the import']);
    assert.deepEqual(errors, []);
    console.log('Folder import: scan, pick, search, choices and import OK');
  } finally { await browser.close(); }
})().catch((e) => { console.error(e); process.exitCode = 1; });
