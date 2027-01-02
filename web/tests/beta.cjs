// Run against a new, disposable local Curator with the beta fixture only.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const out = process.env.CURATOR_SHOTS;
if (out) fs.mkdirSync(out, { recursive: true });
(async () => {
  const browser = await chromium.launch({ channel: 'chromium' });
  try {
    const p = await browser.newPage();
    p.setDefaultTimeout(15000);
    const errors = [];
    const violations = [];
    if (process.env.CURATOR_AXE) await p.addInitScript({ path: require.resolve('axe-core/axe.min.js') });
    p.on('pageerror', (e) => {
      console.error(e.message);
      errors.push(e.message);
    });
    await p.route('https://image.tmdb.org/**', (r) =>
      r.request().url().endsWith('alternate')
        ? r.fulfill({
            contentType: 'image/svg+xml',
            body: '<svg xmlns="http://www.w3.org/2000/svg" width="200" height="300"><rect width="200" height="300" fill="#325456"/><circle cx="134" cy="78" r="36" fill="#ffce96"/><path d="M0 151L84 112L200 159V300H0" fill="#152d39"/><text x="14" y="245" fill="white" font-size="21">Glass Harbor</text></svg>'
          })
        : r.abort()
    );
    await p.goto('http://127.0.0.1:5598/');
    await p.getByText('Create the admin account').waitFor();
    await p.locator('[name=username]').fill('testadmin');
    for (const name of ['password', 'confirm'])
      await p.locator('[name=' + name + ']').fill('disposable test account');
    await p.locator('#submit').click();
    const title = p.getByText('The Glass Harbor').first();
    await title.waitFor();
    for (const endpoint of ['preferences', 'features']) {
      const url = '**/api/v1/' + endpoint;
      await p.route(url, r => r.abort());
      await p.reload();
      await title.waitFor();
      await p.locator('#error').filter({ hasText: 'Some settings are unavailable' }).waitFor();
      await p.unroute(url);
    }
    await p.reload();
    await title.waitFor();
    const button = (name) => p.getByRole('button', { name, exact: true });
    const toLibrary = () => p.locator('#tabs button[data-library=""]').click();
    const settingsSection = (name) => p.locator('#sections').getByRole('button', { name, exact: true }).click();
    const sort = p.getByLabel('Sort titles');
    const firstTitle = p.locator('#list .row b').first();
    assert.equal(await p.locator('#list .cover').count(), await p.locator('#list .row').count());
    for (const [view, on] of [['Table', false], ['Overview', false], ['Posters', true]]) {
      await button(view).click();
      assert.equal(await p.locator('#list').evaluate((e) => e.classList.contains('posters')), on);
    }
    assert(await p.locator('#staging').isHidden());
    await sort.selectOption('name-desc');
    await p.waitForFunction(() => document.querySelector('#list .row b')?.textContent.startsWith('Northern Lights'));
    await sort.selectOption('release');
    await title.waitFor();
    await p.waitForFunction(() => document.querySelector('#list .row b')?.textContent.startsWith('The Glass Harbor'));
    assert.match(await firstTitle.innerText(), /2024/);
    const release = await p.evaluate(() => {
      const saved = display;
      display = {Date:'day',Zone:'America/Los_Angeles'};
      try {
        return row({Name:'Example', Library:'movies', SortDate:'2024-06-03'}).querySelector('small').textContent;
      } finally { display = saved; }
    });
    assert.equal(release, '03/06/2024');
    await sort.selectOption('episode');
    await p.getByText('No known air date').first().waitFor();
    const dates = await p.evaluate(() => {
      const saved = display;
      display = {Date:'iso',Zone:'America/Los_Angeles'};
      try {
        return ['2024-06-03T00:00:00Z','2024-06-03T03:00:00Z'].map(SortDate =>
          row({Name:'Example', Library:'tv', SortDate}).querySelector('small').textContent);
      } finally { display = saved; }
    });
    assert.deepEqual(dates, ['Last aired 2024-06-03','Last aired 2024-06-02']);
    await sort.selectOption('name');
    await button('Calendar').press('Enter');
    assert.match(p.url(), /#calendar$/);
    assert.equal(await button('Calendar').getAttribute('aria-current'), 'page');
    assert.equal(await p.title(), 'Calendar · Curator');
    await button('Days').click();
    await p.locator('.upcoming select').selectOption('anime');
    const schedule = p.locator('.upcoming .airing').filter({hasText:'Moonlit Echo'});
    await schedule.waitFor();
    assert.match(await schedule.innerText(), /AniList · Episode 2/);
    assert.doesNotMatch(await schedule.innerText(), /Missing|S00/);
    assert.equal(await p.locator('.undated').count(),0);
    assert(await p.evaluate(() => !!dayOf('2024-06-03T00:00:00Z', true).clock));
    await button('Month').click();
    await p.locator('.upcoming button[title*="AniList"]').first().waitFor();
    await button('All missing').click();
    await p.getByText('Nothing missing').waitFor();
    await button('Days').click();
    await schedule.click();
    console.log('Upcoming AniList broadcast and missing-file exclusion OK');
    await p.getByText('AniList reports 2 episodes.').waitFor();
    await button('Find episode listing').click();
    await p.getByText(/TVDB lists 2 episodes/).waitFor();
    p.once('dialog', d => d.accept());
    await button('Apply episode change').click();
    // Only the episodes come from TVDB now; AniList still describes the title.
    await p.getByText('Metadata source · AniList').click();
    await p.getByText(/Its seasons and episodes come from TVDB 9900124/).waitFor();
    await p.getByText('Season 1', {exact:true}).first().waitFor();
    await p.getByText(/The lost signal/).waitFor();
    await p.getByText(/The reply/).waitFor();
    // And back to AniList's own numbers.
    const numbers = p.getByLabel('Seasons and episodes from');
    await numbers.selectOption({ label: 'AniList 9900123' });
    await button('Preview episode change').click();
    await button('Apply episode change').waitFor();
    p.once('dialog', d => d.accept());
    await button('Apply episode change').click();
    await p.getByText('Metadata source · AniList').click();
    await p.getByText('This title uses AniList 9900123.', {exact:true}).waitFor();
    // Its whole source can change too, and with it the folder's tag.
    await p.getByLabel('Change metadata source').selectOption({ label: 'TVDB 9900124' });
    await p.getByText(/the provider tag in the folder’s name/).waitFor();
    await p.locator('#close').click();
    await p.locator('#fileFilter').selectOption('source');
    await p.getByText('Episode list shrank').first().waitFor();
    await p.getByText('Moonlit Echo').filter({ visible: true }).first().waitFor({ state: 'detached' });
    await p.getByText('Northern Lights').first().click();
    await p.getByText('TVDB no longer lists season 2 of this title. The list wasn\'t used, so nothing was removed.').waitFor();
    await button('Use the new episode list').waitFor();
    await button('Choose another source').click();
    await p.getByText('This title uses TVDB 321.', {exact:true}).waitFor();
    await p.locator('#close').click();
    await p.locator('#fileFilter').selectOption('');
    console.log('Back to AniList, source warning and its filter OK');
    console.log('Anime episode listing recovery with linked provider and confirmation OK');
    await button('Library settings').click();
    await settingsSection('Metadata providers');
    const firstProvider = p.getByLabel('First choice');
    await firstProvider.waitFor();
    const provider = (await firstProvider.inputValue()) === 'tvdb' ? 'tmdb' : 'tvdb';
    await firstProvider.selectOption(provider);
    await button('Save provider order').click();
    await p.getByText('Provider order saved.').waitFor();
    assert.equal(await firstProvider.inputValue(), provider);
    const episodesFrom = p.getByLabel('Seasons and episodes from');
    assert.equal(await episodesFrom.inputValue(), '');
    await episodesFrom.selectOption('tmdb');
    await button('Save episode source').click();
    await p.getByText('Episode source saved. It applies to new titles.').waitFor();
    await button('Preview for existing titles').click();
    await p.getByText(/^0 ready, 0 applied, 1 needs you\.$/).waitFor();
    await p.getByText(/Northern Lights · Needs you · no provider chosen/).waitFor();
    assert.equal(await p.getByRole('button', { name: /^Apply to/ }).count(), 0);
    // Going to another library stops asking about the first one's preview.
    let asked = 0;
    await p.route(/episode-source\?library=anime/, (r) => {
      // One refresh that fails doesn't end the updates.
      if (++asked === 2) return r.fulfill({ status: 500, json: { error: 'Test refresh failure' } });
      return r.fulfill({ json: { titles: [{ Name: 'Northern Lights', State: 'waiting', Provider: '', Files: 0, Moved: 0, Reason: '' }] } });
    });
    const shelf = p.locator('label', { hasText: /^Library/ }).locator('select');
    await shelf.selectOption('tv');
    await shelf.selectOption('anime');
    await p.getByText('0 of 1 titles done.').waitFor();
    await p.getByText('Test refresh failure').waitFor();
    await p.getByText('Test refresh failure').waitFor({ state: 'detached' });
    await p.getByText('0 of 1 titles done.').waitFor();
    await shelf.selectOption('tv');
    await episodesFrom.waitFor();
    const before = asked;
    await p.waitForTimeout(3500);
    assert.equal(asked, before, 'the preview of a library no longer shown is still asked for');
    await p.unroute(/episode-source\?library=anime/);
    await shelf.selectOption('anime');
    await episodesFrom.waitFor();
    await episodesFrom.selectOption('');
    await button('Save episode source').click();
    await p.getByText(/0 of 200 requests used in the last 24 hours · 2 titles waiting/).waitFor();
    await p.getByText(/^Paused until .+ Test pause\./).waitFor();
    await p.getByText(/no AniDB client registration yet/).waitFor();
    const aniCap = p.getByLabel('Requests a day');
    await p.getByLabel('Your AniDB client (optional)').fill('unsaved');
    await aniCap.fill('150');
    await aniCap.press('Tab');
    await p.getByText(/0 of 150 requests used/).waitFor();
    await aniCap.fill('500');
    await aniCap.press('Tab');
    await p.getByText('Choose between 1 and 200 requests a day.').waitFor();
    assert.equal(await aniCap.inputValue(), '150');
    // Saving another setting, or failing to, keeps what was typed.
    assert.equal(await p.getByLabel('Your AniDB client (optional)').inputValue(), 'unsaved');
    await p.getByLabel('Use AniDB for anime').uncheck();
    await p.locator('#notice').getByText(/^Saved/).waitFor();
    assert.equal(await p.getByLabel('Use AniDB for anime').isChecked(), false);
    await p.getByText(/^Paused until/).waitFor();
    await p.getByLabel('Your AniDB client (optional)').fill('My client');
    await p.getByLabel('Client version').fill('2');
    await button('Save client').click();
    await p.getByText(/^Enter the client name and version you registered/).waitFor();
    await p.getByLabel('Your AniDB client (optional)').fill('myclient');
    await button('Save client').click();
    await p.getByText(/no AniDB client registration yet/).waitFor({ state: 'detached' });
    await p.getByText(/^Paused until/).waitFor();
    assert.equal(await p.getByLabel('Your AniDB client (optional)').inputValue(), 'myclient');
    await p.getByLabel('Your AniDB client (optional)').fill('');
    await button('Save client').click();
    await p.getByText(/no AniDB client registration yet/).waitFor();
    console.log('AniDB settings, queue, pause and own client shown and saved OK');
    await toLibrary();
    console.log('Library sorting and provider priority saved OK');
    await button('Library settings').click();
    await settingsSection('Quality profiles');
    await button('Profile wizard').click();
    await p.getByLabel('Profile name').fill('Japanese WEB');
    assert.equal(await p.getByLabel('Start from').inputValue(), 'local');
    await p.getByLabel('Start from').selectOption('trash');
    await p.getByText(/No templates from this guide/).waitFor();
    await button('Continue').click();
    await button('Preview profile').click();
    await p.getByText(/No suitable accepted/).waitFor();
    await button('Back').click();
    await button('Back').click();
    await p.getByLabel('Start from').selectOption('local');
    await button('Continue').click();
    const source = p.getByLabel('Allowed sources');
    await source.selectOption('remux');
    await p.getByRole('combobox', {name:'Resolution', exact:true}).selectOption('720p');
    assert.equal(await source.inputValue(),'');
    assert(await source.locator('option[value=remux]').evaluate((o) => o.disabled));
    await button('Preview profile').click();
    await p.getByText('Choose an allowed source for this resolution.').waitFor();
    await p.getByRole('combobox', {name:'Resolution', exact:true}).selectOption('1080p');
    await source.selectOption('web');
    await p.getByLabel('Spoken language').selectOption('japanese');
    assert.match(await p.getByLabel('Spoken language').locator('option:checked').innerText(), /ja.*jpn/);
    await button('Preview profile').click();
    await p.getByText(/Best first · webdl-1080p/).waitFor();
    await p.route('**/profiles?*', route => route.fulfill({status:409, json:{
      error:'Preview again.', conflicts:[{text:'Guide changed during save.'}]
    }}), {times:1});
    await button('Create profile').click();
    await p.getByText('Guide changed during save.').waitFor();
    assert.equal(await button('Create profile').count(),0);
    await button('Back').click();
    await button('Preview profile').click();
    await button('Create profile').click();
    await p.getByText('Profile saved.').waitFor();
    await button('Save profile').waitFor();
    assert.equal(await p.getByLabel('Spoken language').inputValue(),'japanese');
    await p.getByLabel('Spoken language').selectOption('english');
    const saved = p.waitForResponse(r=>r.url().includes('/profiles?') && r.request().method()==='GET');
    await button('Save profile').click();
    await saved;
    await p.waitForFunction(()=>document.querySelector('#content select option[value=english]:checked'));
    await toLibrary();
    console.log('Profile wizard, missing guide, ISO language and saved edits OK');
    await p.evaluate(() => preferencesPage('General'));
    await p.getByLabel('Log format').selectOption('json');
    await p.locator('#notice').getByText(/^Saved/).waitFor();
    await p.evaluate(() => preferencesPage('Remote access'));
    await p.getByText(/^From here a password is always needed\. This comes from Curator's own machine/).waitFor();
    const noProxy = p.getByLabel('No reverse proxy leads to Curator');
    const own = p.getByLabel('Your password');
    assert.equal(await noProxy.isVisible(), false);
    await p.getByLabel('No password for local addresses').check();
    assert.equal(await noProxy.isChecked(), false);
    await own.fill('not the password');
    await button('Save').click();
    await p.getByText('Enter your password to change this.').waitFor();
    // A wrong password keeps the form.
    assert.equal(await p.getByLabel('No password for local addresses').isChecked(), true);
    await own.fill('disposable test account');
    await button('Save').click();
    await p.locator('#notice').getByText(/^List your reverse proxy, or confirm/).waitFor();
    await p.getByLabel(/^Reverse proxies/).fill('nginx');
    assert.equal(await noProxy.isVisible(), false);
    await button('Save').click();
    await p.getByText(/^Enter each proxy as an IP address/).waitFor();
    await p.getByLabel(/^Reverse proxies/).fill('172.18.0.5, 10.1.0.0/24');
    await p.getByLabel(/^Names Curator/).fill('curator.example.com');
    await button('Save').click();
    await p.locator('#notice').getByText(/^Saved/).waitFor();
    assert.equal(await own.inputValue(), '');
    await p.evaluate(() => preferencesPage('Remote access'));
    await p.getByText(/^You are at/).waitFor();
    assert.equal(await p.getByLabel(/^Reverse proxies/).inputValue(), '172.18.0.5/32, 10.1.0.0/24');
    await p.getByLabel(/^Reverse proxies/).fill('');
    await p.getByText(/^List your reverse proxy above/).waitFor();
    await noProxy.check();
    assert.equal(await p.getByText(/^List your reverse proxy above/).isVisible(), false);
    await own.fill('disposable test account');
    await button('Save').click();
    await p.locator('#notice').getByText(/^Saved/).waitFor();
    assert.equal(await noProxy.isChecked(), true);
    await toLibrary();
    console.log('Trusted proxies, local addresses and log format saved OK');
    for (const [width, height] of [
      [1440, 960],
      [800, 1024],
      [390, 844]
    ]) {
      await p.setViewportSize({ width, height });
      async function screen(name) {
        const overflow = await p.evaluate(() =>
          [...document.querySelectorAll('dialog[open],.page:not([hidden]),body')]
            .filter((x) => x.scrollWidth > x.clientWidth + 2)
            .map((x) => [x.tagName, x.scrollWidth, x.clientWidth])
        );
        assert.deepEqual(overflow, [], name + ' overflow ' + JSON.stringify(overflow));
        if (process.env.CURATOR_AXE) {
          const issues = await p.evaluate(async () => {
            // A window that is still fading in has too little contrast.
            await Promise.all(document.getAnimations().filter((x) => x.effect.getComputedTiming().iterations !== Infinity).map((x) => x.finished.catch(() => {})));
            const result = await axe.run(document, {
              runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
            });
            return result.violations.map((v) => [v.id, v.nodes.map((n) => n.target).slice(0, 4)]);
          });
          if (issues.length) violations.push([width, name, issues]);
        }
        if (out) await p.screenshot({ path: out + '/' + name + '-' + width + '.png' });
      }
      async function settings() {
        if (await p.locator('.menu:visible').count()) await p.locator('.menu:visible').click();
        await p.locator('#settingsHome').click();
        await p.getByLabel('Find a setting').waitFor();
      }
      await screen('library-controls');
      await button('Library settings').click();
      await settingsSection('Quality profiles');
      await button('Profile wizard').click();
      await p.getByLabel('Profile name').fill('Review only');
      await p.getByLabel('Start from').selectOption('local');
      await button('Continue').focus();
      await p.keyboard.press('Enter');
      await p.getByLabel('Spoken language').waitFor();
      await screen('profile-wizard');
      await button('Cancel wizard').click();
      await button('Profile wizard').waitFor();
      await settings();
      await screen('settings');
      await p.getByLabel('Find a setting').fill('general');
      await p.keyboard.press('Tab');
      assert.equal(await p.evaluate(() => document.activeElement.textContent.includes('General')), true);
      await p.keyboard.press('Enter');
      await p.getByLabel('Date format').selectOption('iso');
      await p.locator('#notice').getByText(/Saved/).waitFor();
      await screen('general');
      await p.locator('#close').click();
      await p.locator('.settings-area button').filter({ hasText: 'Remote access' }).click();
      await p.getByLabel('No reverse proxy leads to Curator').waitFor();
      await p.getByLabel('No reverse proxy leads to Curator').uncheck();
      await screen('remote-access');
      await p.locator('#close').click();
      // Every page that Settings links to has its own address, leads back, and is marked in the list of sections.
      const areas = p.locator('.settings-area button:enabled');
      const pages = await areas.allInnerTexts();
      assert(pages.length > 8);
      for (let i = 0; i < pages.length; i++) {
        await areas.nth(i).click();
        assert.match(p.url(), /#settings\/[a-z-]+$/);
        const name = pages[i].replace(/\s*›$/, '');
        assert.equal(await p.locator('#detailName').innerText(), name);
        assert.equal(await p.locator('#sections [aria-current=page]').innerText(), name);
        assert.equal(await p.locator('#settingsHome').getAttribute('aria-current'), 'page');
        if (width !== 800) await screen('settings-' + p.url().split('/').pop());
        await p.locator('#close').click();
        await p.getByLabel('Find a setting').waitFor();
      }
      assert.equal(await p.locator('#close').isVisible(), false);
      await p.locator('.settings-area button').filter({ hasText: 'Files & folders' }).click();
      await button('Root folders').click();
      await button('Browse').click();
      await p.locator('.picker-list button').first().click();
      await p.locator('.picker').getByLabel('Filter this folder').fill('Example2');
      await button('Example2/').click();
      await p.getByText('No subfolders here.').waitFor();
      await screen('picker');
      await button('Use this folder').click();
      assert.match(await p.locator('#content').getByLabel('Folder inside Curator').inputValue(), /Example2$/);
      // Escape never throws away a form.
      await p.keyboard.press('Escape');
      assert.match(p.url(), /#settings\/root-folders$/);
      for (const id of ['agenda', 'downloads', 'unmatched']) {
        await p.evaluate((name) => document.getElementById(name).click(), id);
        await p.locator('#content').getByRole('status').first().waitFor({ state: 'attached' }).catch(() => {});
        await p.waitForTimeout(150);
        await screen(id);
      }
      await toLibrary();
      await p.locator('#library [data-go="library/add"]').click();
      await p.getByLabel('Title or provider ID').waitFor();
      await screen('add-title');
      await button('Library').click();
      await title.click();
      await p.locator('#content').getByText('Verified movie overview.').waitFor();
      await p.getByText('Metadata source · TMDB').click();
      await p.getByText(/No other verified source/).waitFor();
      await button('Check linked providers').waitFor();
      if (width === 1440) {
        // Only the external provider lookup is simulated. Reload the real presentation.
        await p.route('**/titles/*/source', r => r.fulfill({json:{notes:['Test lookup complete']}}), {times:1});
        await button('Check linked providers').click();
        await p.getByText('Test lookup complete').waitFor();
        assert(await button('Check linked providers').isVisible());
      }
      await p.getByText('Metadata source · TMDB').click();
      await p.getByText('Metadata & artwork').click();
      await p.getByText(/Maria Shore/).waitFor();
      await p.waitForFunction(() => document.querySelector('.art-poster')?.naturalWidth === 200);
      await screen('movie');
      if (width === 1440) {
        await p.getByText('Poster · 2').click();
        await p.locator('.art-options button').nth(1).click();
        await p.getByText('Poster saved.').waitFor();
      }
      await p.locator('#close').click();
      await p.getByText('Northern Lights').first().click();
      assert.match(p.url(), /#title\//);
      await p.getByText('Season 1', { exact: true }).first().waitFor();
      await p.getByText('A winter expedition begins.').waitFor();
      await screen('episodes');
      // A page under the title: Back and Forward, a reload and the way up.
      const at = p.url();
      await button('Search releases').click();
      await button('Show releases').waitFor();
      assert.equal(p.url(), at + '/releases');
      await screen('releases');
      await p.goBack();
      await p.getByText('A winter expedition begins.').waitFor();
      await p.goForward();
      await button('Show releases').waitFor();
      await p.reload();
      await button('Show releases').waitFor();
      await p.locator('#close').click();
      await p.getByText('A winter expedition begins.').waitFor();
      assert.equal(p.url(), at);
      await p.locator('#close').click();
      console.log(width, 'settings, keyboard, folder navigation, metadata OK');
    }
    // Addresses work on a reload, and one that leads nowhere shows the library.
    await p.goto('http://127.0.0.1:5598/#settings/indexers');
    await p.getByLabel('Feed name').waitFor();
    await p.reload();
    await p.getByLabel('Feed name').waitFor();
    await p.goto('http://127.0.0.1:5598/#library/movies');
    await p.locator('#page').waitFor({ state: 'hidden' });
    assert.equal(await p.locator('#tabs [aria-current=page]').getAttribute('data-library'), 'movies');
    for (const wrong of ['nothing/here', 'constructor']) {
      await p.goto('http://127.0.0.1:5598/#' + wrong);
      await p.waitForFunction(() => location.hash.startsWith('#library'));
      assert(await p.locator('#page').isHidden());
    }
    await toLibrary();
    console.log('Addresses, Back, Forward and reload OK');
    await p.locator('#menu').click();
    await p.locator('#settingsHome').click();
    await p.route('**/api/v1/access', r => r.abort(), { times: 1 });
    await p.locator('.settings-area button').filter({ hasText: 'API access' }).click();
    await p.getByText(/Could not load service keys/).waitFor();
    assert(await button('Create key').isDisabled());
    await button('Reload service keys').click();
    await p.getByText('No service keys yet.').waitFor();
    await p.getByLabel('Service name').fill('Archive reader');
    await p.getByLabel('Read access').selectOption('radarr');
    let created = false;
    await p.route('**/api/v1/access', r => {
      if (r.request().method() === 'POST') created = true;
      else if (created) return r.abort();
      return r.continue();
    });
    await button('Create key').click();
    await p.getByText(/Key change saved/).waitFor();
    assert(await button('Create key').isDisabled());
    await p.unroute('**/api/v1/access');
    await button('Reload service keys').click();
    const key = await p.getByLabel(/Copy this key now/).inputValue();
    const read = () =>
      p.request.get('http://127.0.0.1:5598/radarr/api/v3/movie', { headers: { 'X-Api-Key': key } });
    const movies = await (await read()).json();
    assert.equal(movies[0].tmdbId, 123);
    assert.equal(movies[0].movieFile.quality.quality.resolution, 1080);
    await button('Hide key').click();
    p.once('dialog', (d) => d.accept());
    await button('Revoke').click();
    await p.getByText(/radarr · Revoked/).waitFor();
    assert.equal((await read()).status(), 401);
    await p.locator('#close').click();
    await p.locator('.settings-area button').filter({ hasText: 'Connections & notifications' }).click();
    await p.getByText('Add connection', { exact: true }).click();
    await p.getByLabel('Connection name').fill('Sample webhook');
    await p.getByRole('combobox', { name: 'Service' }).selectOption('webhook');
    await p.getByLabel('Webhook URL').fill('https://example.invalid/hidden-value');
    await button('Save connection').click();
    await button('Enable').click();
    await button('Disable').click();
    await button('Enable').waitFor();
    assert(!(await p.locator('#content').innerText()).includes('hidden-value'));
    p.once('dialog', (d) => d.accept());
    await button('Remove').click();
    await p.getByText('No connections yet.').waitFor();
    if (process.env.CURATOR_UI_NZB) {
      await p.locator('#close').click();
      await p.locator('.settings-area button').filter({ hasText: 'Download clients' }).click();
      await p.getByRole('combobox', { name: 'New client' }).selectOption('nzbget');
      await p.getByLabel('Server URL').fill(process.env.CURATOR_UI_NZB);
      await p.locator('#content').getByLabel('Username').fill('example');
      await p.getByLabel('Password or Weaver API key').fill('disposable');
      assert.equal(await button('Browse').count(), 1);
      await button('Test connection').click();
      await p
        .locator('#notice')
        .filter({ hasText: /Connected to NZBGet/ })
        .waitFor();
      console.log('NZBGet connection from browser OK');
      const key = await require('./weaver.cjs')(browser);
      await p.getByLabel('Server URL').fill(process.env.CURATOR_WEAVER_URL);
      await p.locator('#content').getByLabel('Username').fill('');
      await p.getByLabel('Password or Weaver API key').fill(key);
      await button('Test connection').click();
      await p
        .locator('#notice')
        .filter({ hasText: /Connected to Weaver/ })
        .waitFor();
      console.log('Weaver connection from browser OK');
      await p.getByLabel('Client name').fill('Weaver trial');
      await p.getByLabel('Client folder').fill('/downloads');
      await p.getByLabel('Curator folder').fill(process.env.CURATOR_TEST_COMPLETED);
      await p.getByLabel('Priority (1–50)').fill('7');
      await p.locator('#content').getByLabel('TV', { exact: true }).fill('trial-series');
      await p.getByRole('combobox', { name: 'Import method' }).selectOption('copy');
      await button('Test and add').click();
      const saved = p
        .locator('details')
        .filter({ has: p.locator('summary').filter({ hasText: 'Weaver trial' }) })
        .first();
      await saved.locator('summary').first().click();
      assert.equal(await saved.getByLabel('Priority (1–50)').inputValue(), '7');
      assert.equal(await saved.getByLabel('TV', { exact: true }).inputValue(), 'trial-series');
      assert.equal(await saved.getByLabel('Curator folder').inputValue(), process.env.CURATOR_TEST_COMPLETED);
      assert.equal(await saved.getByLabel('Client folder').inputValue(), '/downloads');
      assert.equal(await saved.getByLabel('Password or Weaver API key').inputValue(), '');
      assert.equal(await saved.getByRole('combobox', { name: 'Import method' }).inputValue(), 'copy');
      const response = await p.request.get('http://127.0.0.1:5598/api/v1/clients');
      assert(response.ok() && !(await response.text()).includes(key));
      await button('Test saved connection').click();
      await p
        .locator('#notice')
        .filter({ hasText: /^Connected to Weaver/ })
        .waitFor();
      console.log('Saved Weaver mapping, category, credential isolation, import and priority OK');
    }
    await require('./contracts.cjs')(p);
    assert.deepEqual(errors, []);
    assert.deepEqual(violations, [], JSON.stringify(violations));
    console.log('API key create, read and revoke OK');
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
