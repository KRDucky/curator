// Only used against the new, loopback-only instance started by beta.sh.
module.exports = async function weaverKey(browser) {
  const p = await browser.newPage();
  p.setDefaultTimeout(15000);
  try {
    const endpoint = process.env.CURATOR_WEAVER_URL;
    if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(endpoint) || !process.env.WEAVER_SETUP)
      throw new Error('No local Weaver fixture');
    await p.goto(endpoint);
    const pass = require('crypto').randomBytes(24).toString('hex');
    for (const [i, value] of ['testadmin', pass, pass, process.env.WEAVER_SETUP].entries())
      await p.locator('input').nth(i).fill(value);
    await p.getByText('Finish setup').click();
    await p.getByText('Skip setup').click();
    await p.locator('a[href="/settings"]').first().click();
    await p.locator('a[href="/settings/security"]').first().click();
    await p
      .getByText(/Add API key/i)
      .first()
      .click();
    await p.getByText('Control the queue', { exact: true }).first().waitFor();
    await p.locator('input:visible').last().fill('Curator-test');
    await p.getByText('Create key', { exact: true }).click();
    await p.getByText('Copy key', { exact: true }).waitFor();
    const key = await p.locator('input:visible').last().inputValue();
    if (key.length < 20) throw new Error('Missing test key');
    return key;
  } finally {
    await p.close();
  }
};
